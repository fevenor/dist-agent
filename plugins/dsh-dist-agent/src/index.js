import { resolve, relative, isAbsolute, join, dirname, sep } from 'node:path';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { readFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { randomUUID } from 'node:crypto';
import { defineTool } from '@deepseek-ai/dsh-tools';
import { Remote, RemoteError, TypertRemoteService } from '@deepseek-ai/dsh-typert-protocol';
import schema from '@deepseek-ai/schemastery';
import { createBridge } from './bridge.js';

export const name = 'dist-agent';
export const inject = ['tools', 'systemPrompt'];
export const Config = schema.object({
  controlApiUrl: schema.string().default('http://127.0.0.1:7701'),
  eagerProjectMCP: schema.boolean().default(false),
  autoStartControl: schema.boolean().default(true), binaryPath: schema.string().default('dist-agent'), home: schema.string(),
});
const initializers = [];
const queryString = args => new URLSearchParams(Object.entries(args ?? {}).filter(([, value]) => value !== null && value !== undefined && value !== '')).toString();
const within = (cwd, anchor) => {
  if (!cwd || !anchor) return false;
  const rel = relative(resolve(anchor), resolve(cwd));
  return rel === '' || (!isAbsolute(rel) && rel !== '..' && !rel.startsWith('../') && !rel.startsWith('..\\'));
};
const projectEntries = state => Array.isArray(state.projects) ? state.projects.map(p => [p.id, p]) : Object.entries(state.projects ?? {});
const projectAt = (state, cwd) => projectEntries(state).filter(([, p]) => within(cwd, p.anchor_path)).sort((a, b) => b[1].anchor_path.length - a[1].anchor_path.length)[0];
const service = (ctx, name) => ctx.get?.(name);
// 仅已挂载的跨机项目（primary_host 存在且非主控本机）开放协作工具与提示词；返回匹配项，否则返回 undefined。
const isCrossHostProject = (projects, cwd) => {
  const match = projectAt({ projects }, cwd);
  return match?.[1]?.primary_host && match[1].primary_host !== 'control-local' ? match : undefined;
};

class DistAgentRemote extends TypertRemoteService {
  constructor(ctx, bridge, reconcile) {
    super(ctx, 'distAgent'); this.bridge = bridge; this.hostContext = ctx; this.reconcile = reconcile;
    for (const initialize of initializers) initialize.call(this);
  }
  async state(query) {
    await this.bridge.ensure();
    const params = new URLSearchParams(query || '');
    const sessionId = params.get('session_id') || '';
    params.set('view', 'panel');
    const state = await this.bridge.request('/local/state?' + params);
    const ctx = this.hostContext;
    const workspaces = await service(ctx, 'workspaceRegistry')?.list() ?? [];
    const sessions = service(ctx, 'sessions');
    const persistence = service(ctx, 'sessionPersistence');
    const bareSessionId = id => String(id || '').replace(/^session-/, '');
    const sessionIdCandidates = id => {
      const raw = String(id || '');
      if (!raw) return [];
      const bare = bareSessionId(raw);
      return raw === bare ? [raw, `session-${bare}`] : [raw, bare];
    };
    const headerTitle = header => header?.title || header?.name || header?.summary || '';
    const sessionTitleSvc = service(ctx, 'sessionTitle');
    const projCacheSvc = service(ctx, 'sessionProjectionCache');
    const projCacheDir = join(homedir(), '.dsh', 'storages', 'session_projcache', 'sessions');
    const titleFromProjRecord = rec => {
      const rows = rec?.record?.rows ?? rec?.rows;
      return rows?.title?.val || rows?.titleSnapshot?.val?.title || '';
    };
    const readCachedSessionTitle = id => {
      for (const cand of sessionIdCandidates(id)) {
        try {
          const hit = titleFromProjRecord(projCacheSvc?.table?.get?.(cand));
          if (hit) return hit;
        } catch {}
        if (!/^[A-Za-z0-9._-]+$/.test(cand)) continue;
        try {
          const raw = readFileSync(join(projCacheDir, `${cand}.json`), 'utf8');
          const hit = titleFromProjRecord(JSON.parse(raw));
          if (hit) return hit;
        } catch {}
      }
      return '';
    };
    const readSessionTitle = (origId, liveSession, header) => {
      if (liveSession) {
        try {
          const snap = sessionTitleSvc?.get?.(liveSession);
          if (snap?.title) return snap.title;
        } catch {}
      }
      return headerTitle(header) || readCachedSessionTitle(origId) || '';
    };
    const getSessionObj = id => {
      for (const cand of sessionIdCandidates(id)) {
        const hit = sessions?.get?.(cand);
        if (hit) return hit;
      }
      return undefined;
    };
    const statSessionObj = async id => {
      if (!persistence?.stat) return undefined;
      for (const cand of sessionIdCandidates(id)) {
        try {
          const hit = await persistence.stat(cand);
          if (hit) return hit;
        } catch {}
      }
      return undefined;
    };
    const currentAgentSession = getSessionObj(sessionId);
    let cwd = currentAgentSession?.header?.cwd ?? currentAgentSession?.cwd ?? '';
    if (!cwd && sessionId) {
      const stat = await statSessionObj(sessionId);
      cwd = stat?.header?.cwd ?? stat?.cwd ?? '';
    }
    if (!cwd && sessionId) {
      const candidates = new Set(sessionIdCandidates(sessionId));
      for (const ws of workspaces) {
        try {
          const header = (ws.getSessionHeaders?.() ?? []).find(h => candidates.has(h.id || h.session_id));
          if (header?.cwd) { cwd = header.cwd; break; }
        } catch {}
      }
    }
    state.workspaces = workspaces.filter(ws => projectAt(state, ws.path)).map(ws => ({ workspace_id: ws.id, id: ws.id, path: ws.path, anchor_path: ws.path, title: ws.title, project_id: projectAt(state, ws.path)[0] }));
    const match = projectAt(state, cwd);
    const ws = state.workspaces.filter(ws => within(cwd, ws.path)).sort((a, b) => b.path.length - a.path.length)[0];
    const sessionMap = {};
    const collectWorkflowSessions = list => (list ?? []).flatMap(f => [f?.session_id, f?.owner_session_id, ...(f?.session_ids ?? [])]);
    const needed = new Set([
      sessionId,
      ...(state.tasks ?? []).map(t => t.request?.owner_session_id),
      ...collectWorkflowSessions(state.workflows),
      ...collectWorkflowSessions(state.recent_workflows),
    ].filter(Boolean));
    for (const workspace of workspaces) {
      if (!needed.size) break;
      try {
        for (const header of workspace.getSessionHeaders?.() ?? []) {
          const hid = header.id || header.session_id;
          if (!hid) continue;
          const candidates = new Set(sessionIdCandidates(hid));
          const matched = [...needed].filter(origId => candidates.has(origId));
          if (!matched.length) continue;
          const project = projectAt(state, header.cwd || workspace.path);
          const updatedAt = header.updated_at || header.updatedAt || '';
          for (const origId of matched) {
            const title = readSessionTitle(origId, getSessionObj(origId), header);
            needed.delete(origId);
            sessionMap[origId] = {
              session_id: origId,
              title,
              workspace_id: workspace.id || '',
              project_id: project?.[0] || '',
              updated_at: updatedAt,
            };
          }
        }
      } catch {}
    }
    for (const origId of [...needed]) {
      const live = getSessionObj(origId);
      const liveHdr = live?.header ?? live;
      let hdr = liveHdr;
      let title = readSessionTitle(origId, live, liveHdr);
      if (!title) {
        const stat = await statSessionObj(origId);
        const statHdr = stat?.header ?? stat;
        if (statHdr) {
          hdr = hdr || statHdr;
          title = readSessionTitle(origId, live, statHdr) || title;
        }
      }
      if (hdr || title) {
        needed.delete(origId);
        const project = projectAt(state, hdr?.cwd);
        sessionMap[origId] = {
          session_id: origId,
          title,
          workspace_id: sessionMap[origId]?.workspace_id || '',
          project_id: project?.[0] || '',
          updated_at: hdr?.updated_at || hdr?.updatedAt || '',
        };
      }
    }
    if (sessionId) {
      const curHdr = currentAgentSession?.header ?? currentAgentSession;
      sessionMap[sessionId] = {
        ...(sessionMap[sessionId] || {}),
        session_id: sessionId,
        title: readSessionTitle(sessionId, currentAgentSession, curHdr) || sessionMap[sessionId]?.title || '',
        workspace_id: ws?.id || sessionMap[sessionId]?.workspace_id || '',
        project_id: match?.[0] || sessionMap[sessionId]?.project_id || '',
      };
    }
    state.sessions = { ...(state.sessions || {}), ...sessionMap };
    state.current_session = { session_id: sessionId, title: state.sessions[sessionId]?.title || '', cwd, workspace_id: ws?.id ?? '', project_id: match?.[0] ?? '', host_id: match?.[1]?.primary_host || '', rel_path: match?.[1]?.rel_path || '', has_activity: !!sessionId && ((state.tasks ?? []).some(t => t.request?.owner_session_id === sessionId) || (state.workflows ?? []).some(f => f.session_id === sessionId || f.owner_session_id === sessionId || (f.session_ids ?? []).includes(sessionId))) };
    state.mcp_statuses = {};
    for (const entry of await service(ctx, 'mcpManager')?.list() ?? []) {
      if (!entry.name.startsWith('remote-')) continue;
      const id = entry.name.slice(7), status = entry.status?.state ?? 'unknown';
      state.mcp_statuses[id] = status;
      const project = projectEntries(state).find(([key]) => key === id)?.[1];
      if (project) project.mcp_status = status;
    }
    return JSON.stringify(state);
  }
  async action(name, body) {
    if (!['cancel', 'mcp/readonly', 'sync', 'upgrade', 'browse', 'workspace/attach', 'workspace/refresh', 'workspace/clean-tmp', 'settings/update', 'preset/active', 'capabilities/refresh', 'workflow/plan', 'workflow/preview', 'workflow/update-node', 'workflow/start', 'workflow/triage', 'workflow/approve', 'workflow/close', 'workflow/artifact', 'task', 'catalog', 'logs', 'hosts/add', 'host/onboarding', 'assets', 'config/get', 'config/save', 'extend'].includes(name)) throw new Error('此侧边栏动作不允许');
    const q = JSON.parse(body || '{}');
    await this.bridge.ensure();
    if (name === 'task') return JSON.stringify(await this.bridge.request('/local/state?' + queryString({ view: 'detail', dispatch_id: q.dispatch_id })));
    if (name === 'catalog') return JSON.stringify(await this.bridge.request('/local/catalog'));
    if (name === 'logs') return JSON.stringify(await this.bridge.request('/local/logs?' + queryString({ dispatch_id: q.dispatch_id, file: q.file || 'output.log' })));
    if (name === 'host/onboarding') return JSON.stringify(await this.bridge.request('/local/host-onboarding?' + queryString(q)));
    // 阶段完整报告只读查询（本机环回免鉴权）；不存在或已随归档清理时由控制端返回 404 文案。
    if (name === 'workflow/artifact') return JSON.stringify(await this.bridge.request('/local/workflow/artifact?' + queryString({ workflow_id: q.workflow_id, stage_id: q.stage_id })));
    if (name === 'assets') return JSON.stringify(await this.bridge.request('/local/assets?' + queryString(q)));
    if (name === 'hosts/add') return JSON.stringify(await this.bridge.request('/local/hosts', q));
    if (name === 'config/get') {
      if (q.kind !== 'agents' && q.kind !== 'workflows') throw new Error('不支持的配置类别');
      return JSON.stringify(await this.bridge.request('/local/config/' + q.kind));
    }
    const result = await this.bridge.request('/local/' + (name === 'settings/update' ? 'settings' : name), q);
    if (name === 'workspace/attach' && result.ok) {
      const ws = await service(this.hostContext, 'workspaceRegistry')?.create(result.anchor_path, result.title || result.project.id);
      await this.reconcile();
      result.workspace_id = ws?.id ?? '';
    }
    if (name === 'workspace/refresh') await this.reconcile();
    return JSON.stringify(result);
  }
  async logs(dispatchId) { await this.bridge.ensure(); return JSON.stringify(await this.bridge.request('/local/logs?' + queryString({ dispatch_id: dispatchId }))); }
}
for (const name of ['state', 'action', 'logs']) Remote(DistAgentRemote.prototype[name], {
  kind: 'method', name, static: false, private: false, addInitializer: fn => initializers.push(fn),
});
function slimTask(task) {
  const payload = task?.request?.payload;
  if (!payload || !Object.hasOwn(payload, 'prompt')) return task;
  const { prompt, ...rest } = payload;
  return { ...task, request: { ...task.request, payload: { ...rest, ...(typeof prompt === 'string' && prompt.length ? { prompt_chars: prompt.length } : {}) } } };
}
const object = properties => ({ type: 'object', properties, additionalProperties: true });
const text = description => ({ type: 'string', description });
const projectRoot = text('工作机 projects_root 下的项目相对目录，例如 taixu/avatar-deploy。未登记的目录必填。');
const projectID = { ...text('项目标识；使用已登记的跨机工作区 project_id。'), required: true };
const hostID = text('目标主机 host_id；省略时使用项目的主工作机，先查 dist_hosts。');
const taskID = { ...text('待验任务 task_id；冻结和验收提交必须使用同一编号。'), required: true };
const dispatchID = { ...text('已有派单 dispatch_id，可从 dist_status 查询。'), required: true };
const baselineCommit = { ...text('基准 Git commit 内容编号；与实现或冻结时的基准一致。'), required: true };
const candidateTree = { ...text('dist_freeze 返回的待验 tree_hash；复验、差异和提交使用同一编号。'), required: true };
const references = { type: 'array', items: { type: 'string' }, description: '可选只读参考项目 ID。按需显式选择，独立会话禁用。' };
const selection = {
  harness: text('可选执行工具（CLI 或桌面应用），按 dist_catalog 返回的主机与 Harness 绑定。按角色派单默认省略，除非用户本轮明确要求换工具否则严禁擅填。'),
  preset: text('可选执行预设，不能与 model 同时指定。'),
  model: text('可选模型 ID，默认跟随角色与当前生效预设；除非用户本轮明确要求换模型否则严禁擅填覆写。'),
  reasoning: text('可选：该模型支持的推理档位。'),
};
const fields = {
  ...selection, references, project_rel_path: projectRoot,
  require_verdict: { type: 'boolean', description: '要求执行代理给出明确业务结论；completed 只表示进程完成。' },
  title: text('可选：面向用户的简短中文任务标题，例如“双门禁后端与前端实现”、“门禁实现首轮审查”。'),
  workflow_id: text('可选：关联 dist_workflow 创建的活跃流程 workflow_id。'),
  stage_id: text('可选：该流程内的阶段 ID，例如 implement、verify。'),
  dispatch_id: text('幂等派单编号；省略自动生成。查询或重试已有派单须保留原编号。'),
  task_id: text('任务编号；省略自动生成，后续冻结与验收时复用。'),
  project_id: projectID,
  host_id: text('可选：目标主机 host_id。常规开发任务省略时使用项目主工作机；桌面/走查角色（如 role="walkthrough_verifier", mode="desktop"）默认省略，由底座自动选在线桌面机（走查机离线自动回落本机桌面）。'),
  mode: { type: 'string', enum: ['background', 'desktop'], description: '执行方式；默认 background 后台 CLI，desktop 为桌面点火。' },
  session_mode: { type: 'string', enum: ['new', 'new_clean', 'resume'], description: '会话方式；standard 角色续接同任务后续工作时默认省略（底座按同主机/工具/模型自动复用该角色最近已完成会话）；需全新无关会话时显式传 new；new_clean 要求独立隔离；resume 必须传 session_id。' },
  session_id: text('session_mode=resume 时必填：目标执行代理此前返回的会话编号。'),
  role: text('可选：执行角色（如 analyst、designer、implementer、reviewer）。按角色派单默认只传 role 跟随当前生效预设，除非用户明确指定否则不要填 model/harness。'),
  timeout_sec: { type: 'integer', description: '后台或桌面任务超时秒数；省略或非正数使用 3600。' },
  vcs_and_scope: { ...object({
    baseline_commit: text('可选：执行前核对的 Git 基准提交，报告变更时也作为比较基准。zero_spoiler 桌面走查任务不要传此字段。'),
    candidate_tree_hash: text('可选：审查前待复验的候选树编号；漂移时拒绝执行。'),
    allowed_write_paths: { type: 'array', items: { type: 'string' }, description: '允许写入的项目相对路径 glob；空列表不限制路径，read_only 优先。' },
    read_only: { type: 'boolean', description: 'true 表示只读任务，禁止修改或写入任何文件（提示词中也不得要求写 tmp/）；默认 false。' },
  }), description: '可选：基准、候选内容编号及读写授权范围。' },
  payload: { ...object({
    prompt: { ...text('交给执行代理的完整任务、约束与验收要求。'), required: true },
    attachments: { type: 'array', items: { type: 'string' }, description: '可选：相对于远端项目目录的附件路径。' },
    completion_mode: { type: 'string', enum: ['process_exit', 'hook', 'file_sentinel'], description: 'background 仅支持且默认 process_exit；desktop 支持 hook（默认）或 file_sentinel。' },
  }), required: true, description: '任务内容；必须包含 prompt，completion_mode 按执行 mode 选择。' },
  reporting: { ...object({
    require_changed_files: { type: 'boolean', description: '是否在完成后核对并报告 Git 变更文件。' },
    require_tree_hash: { type: 'boolean', description: '是否在完成后计算并报告当前代码树编号。' },
  }), description: '可选：完成时需要的 Git 变更证据；项目须能执行相应 Git 核对。' },
};
// 同步回调每次重读，配置文件变更在下一轮提示词装配时生效。
function localOrchestratorText(path) {
  try {
    const extra = readFileSync(path, 'utf8').trim();
    if (!extra) return '';
    const bytes = Buffer.from(extra, 'utf8');
    let text = extra;
    if (bytes.length > 16 * 1024) {
      let end = 16 * 1024;
      while (end > 0 && (bytes[end] & 0xc0) === 0x80) end--;
      text = bytes.subarray(0, end).toString('utf8') + '\n[orchestrator.local.md 已截断，超过 16 KiB]';
    }
    return '\n\n## 本机统筹补充（orchestrator.local.md）\n' + text;
  } catch { return ''; }
}
// 跨机协作提示词正文：仅注入已挂载跨机项目内的会话（按 agent 作用域注册）。
const WORKFLOW_PROMPT = [
  '跨主机任务使用 dist_* 工具。主会话负责听懂用户需求、自主定级、选范围和验收，覆盖写代码、深度调研、写报告、文档审校、数据处理、跨机运维、网页/桌面操作等各类任务（含普通非 Git 文件夹）。',
  '简单小事可直接 dist_dispatch 派单，不必硬套流程；复杂协作先查 dist_catalog，由主控自主定级并直接按当前生效预设（active_preset）调用 dist_plan(action: "create") 合成具体计划表给用户看（不要先用问答让用户选择模型额度或手选 L1/L2/L3 模板；仅在存在影响交付目标的真实业务歧义时再提问），用户可在侧边栏一键切换预设或微调单步模型和思考档位，确认后调 dist_plan(action: "start") 开跑；L1 做到一半发现比预想复杂时，用 dist_plan(action: "escalate", escalate_from: 原编号) 升级为 L2/L3 并带入已有基准与事实。',
  '轻读建表、重活委派：主控会话仅做轻量定向了解（读提案/目标概要与 dist_git_status）即调 dist_plan(action: "create") 合成计划表供用户确认，或按需派发 analyst（分析）/ reviewer（审查）角色执行；严禁主控自己做大范围源码巡检或深度可行性分析，也严禁在建计划前擅自手工 dist_dispatch 跑预检查。严禁擅改角色预设模型与自相矛盾只读派单：dist_dispatch(role: ...) 默认只传 role 走当前生效预设，非用户明确指示不填 model/harness；read_only: true 任务不得要求写任何文件（含 tmp/），OpenSpec 校验优先用 dist_code_tools 的 dist_openspec。',
  '标准流程启动后由底座自动交接推进，绝不重复派单、逐阶段轮询或替子代理重做。遇到普通实现小毛病（未破读写边界且未满熔断轮次），调 dist_workflow(action: "triage", triage_action: "auto_fix") 在内部修好复查，别拿小问题烦人；有争议用 triage_action: "dispute" 请中立复核；遇到模型/工具/通道异常且未配置降级规则时，严禁未经用户明确确认就擅自跨模型族 takeover 或用 update_node 改写后续阶段配置，必须先用 triage_action: "ask_user" 说明真实故障根因与可选方案等用户拍板；若识别出连续理解偏差、架构漂移、画蛇添足或违背分层红线等能力错配问题（不必死等满 2 轮熔断），同样立即用 triage_action: "ask_user" 把证据与建议交给用户拍板是否中途通过 triage_action: "takeover" 换模型接着干，绝不搬运旧聊天记录；独立审查除功能与测试外须同时核查最小必要与分层边界，涉及界面时以实机核验为准；确认可交差时用 triage_action: "ready_to_deliver"。',
  '遇到 needs_ignition 或需桌面应用（含自带浏览器）干活时，把 dispatch_id、ignition_prompt、目标应用、指定模型/思考档位、permission_mode(autonomous)、workspace_mode 与 new_clean 要求交给 cua_ignite；派发桌面/走查角色（如 role: "walkthrough_verifier", mode: "desktop"）默认省略 host_id 与 baseline_commit，单台桌面机离线时由底座自动回落本机或其他在线桌面机，绝不因单机离线就停住等人。委派 cua_ignite 时不要要求等待 60 秒等过长观察，交由内置 15–20 秒短检后立刻退出，绝不傻等。',
  '走查发现与会话复用：走查或盲测返回非阻断缺陷或改进项时，主控须先主动交给原 designer（复用会话）评估归类后再汇总请用户拍板，严禁主控代为裁剪范围。同任务后续 designer / implementer 派单默认省略 session_mode（自动复用同角色最近已完成会话）或显式传 session_mode: "resume" 与 agent_session_id；工作流内 reject / auto_fix 会自动复用原阶段会话（首审保持 new_clean 与实现隔离，后续复审续接原审查者会话）。',
  '主控不保存业务源码或大文件副本。看远端项目先用 dist_list、dist_read、dist_search（普通开发项目默认可读；dist_list(browse:true, host_id, project_rel_path) 可浏览工作机目录，未登记目录传 project_rel_path）。查找项目内样本、数据或产物（含 data/、tmp/ 等 Git 忽略目录）时，先用 dist_list 看顶层目录，用代码 MCP（仅符号分析或编辑需要时调用 dist_code_tools 挂载本项目 remote-<project_id> 或 remote-project）时用 list_dir(".")，调 find_file 必须显式传 skip_ignored_files: false；未在项目根含忽略目录检索前不得臆断文件不在或向用户索要。开工前查远端 Git 状态一律用 dist_git_status，严禁派发一次性 CLI 代理执行 git status。核对运行时输出或页面表现时，不得让用户手工抄录界面：支持监听端口时起临时服务自检或暴露预览端口由主控 browser_* 实测并在验后 dist_cancel 回收；端口受限时改派工作机只读离线脚本或定向测试拿结构化输出。严禁通过 dist_dispatch + dist_logs（如 git archive | base64 分块）向主控搬运源码归档或在主控搭运行副本。',
  '开发目录默认可读；涉及跨项目或未登记运维目录的写入须遵循用户在对话中的自然语言明确授权，再传入 project_id 与 project_rel_path 派单（写入不含提交、推送、发布或主机变更授权）。派单填写简明中文 title，派到非 primary_host 前先确认目标主机存在目标项目目录。',
  '等待后台或桌面任务优先用 dist_wait（默认 120 秒阻塞，终态或需人工介入立即返回）：预计 2 分钟内的短任务最多调用 1–2 次 dist_wait；超过 2 分钟的长耗时任务在派单或流程启动后直接告知用户「已派发在途」并结束本轮回复，任务进入终态或 waiting_input 时插件会自动回调唤醒本会话，禁止用相同参数连续循环调用 dist_wait。详细输出按需看 dist_logs(tail_bytes)；严禁用 bash: sleep 或 wait_agent 当 sleep 循环，未确认卡死前不提前 dist_cancel。断联先对账；审查前定格内容编号（Git 树哈希或非 Git 目录指纹）并停写，独立盲测不得提供内部答案；用户明确验收并授权前不得 dist_commit。',
  '精简白话汇报：面向用户汇报先用 1–2 句白话说清「当前进展、卡在哪、是否需要你拍板或动手」；需用户决策时把选项收成 2–3 行直白对比。内部派单号（dsp-*）、树哈希、逐文件改动与零碎测试明细默认省略，仅在异常排障或用户追问时展开。',
].join(' ');

// 仅改变远端锚点内的读取；本地目录、附件及锚点 tmp 始终交回原生服务。
function bindWorkspaceFiles(ctx, bridge, getProjects) {
  ctx.inject(['workspaceFiles'], scope => {
    const files = scope.workspaceFiles;
    const originals = new Map();
    const stopped = new AbortController();
    const target = (fileScope, path = '.') => {
      const root = fileScope?.workspaceRoot;
      if (!root || typeof path !== 'string' || path.includes('\0')) return null;
      const match = projectAt({ projects: getProjects() }, root);
      const project = match?.[1];
      if (!project?.primary_host || project.primary_host === 'control-local') return null;
      const absolute = resolve(root, path);
      if (!within(absolute, root)) return null;
      const relPath = relative(resolve(project.anchor_path), absolute).split(sep).join('/');
      if (relPath === 'tmp' || relPath.startsWith('tmp/')) return null;
      return { projectId: match[0], project, root, absolute, relPath, prefix: relative(project.anchor_path, root).split(sep).join('/') };
    };
    const call = async (route, data, path, signal) => {
      signal?.throwIfAborted();
      try { return await bridge.request('/local/files/' + route, data, signal); }
      catch (error) {
        const match = /\[(workspace-file\/[a-z-]+)\]\s*([\s\S]*)/.exec(error?.message || '');
        if (!match) throw error;
        const details = { path };
        if (match[1] === 'workspace-file/too-large') details.limit = route === 'read' ? 2 * 1024 * 1024 : 4 * 1024 * 1024;
        if (['workspace-file/not-regular-file', 'workspace-file/not-directory'].includes(match[1])) details.kind = /符号链接/.test(match[2]) ? 'symlink' : 'other';
        throw new RemoteError(match[1], match[2], details);
      }
    };
    for (const name of ['list', 'stat', 'read', 'readBytes', 'search', 'changes']) {
      const original = files[name];
      if (typeof original !== 'function') continue;
      originals.set(name, { original, descriptor: Object.getOwnPropertyDescriptor(files, name) });
      if (name === 'changes') {
        files[name] = async function* (fileScope, path, signal) {
          if (!target(fileScope, path)) { yield* Reflect.apply(original, files, [fileScope, path, signal]); return; }
          const combined = signal ? AbortSignal.any([signal, stopped.signal]) : stopped.signal;
          if (combined.aborted) return;
          yield { kind: 'ready' };
          await new Promise(resolve => {
            if (combined.aborted) { resolve(); return; }
            combined.addEventListener('abort', resolve, { once: true });
          });
        };
        continue;
      }
      files[name] = async function (...args) {
        const [fileScope, pathOrRequest, options, lastSignal] = args;
        const search = name === 'search';
        let selected = target(fileScope, search ? '.' : pathOrRequest);
        if (name === 'readBytes' && options?.baseFile !== undefined) {
          const base = target(fileScope, options.baseFile);
          if (!base || typeof pathOrRequest !== 'string' || !pathOrRequest || isAbsolute(pathOrRequest) || /^[a-z][a-z\d+.-]*:/i.test(pathOrRequest)) {
            return Reflect.apply(original, files, args);
          }
          selected = target(fileScope, resolve(dirname(base.absolute), pathOrRequest));
          if (selected) selected.baseFile = base.relPath;
        }
        if (!selected) return Reflect.apply(original, files, args);
        const signal = name === 'read' || name === 'readBytes' ? lastSignal : options;
        const q = { project_id: selected.projectId };
        if (search) {
          const request = pathOrRequest ?? {};
          const result = await call('search', { ...q, path: selected.relPath, query: request.query, excluded_paths: request.excludedPaths ?? [], include_hidden: Boolean(request.includeHidden), respect_gitignore: request.respectGitignore !== false }, '', signal);
          return { matches: result.matches ?? [], truncated: Boolean(result.truncated), incomplete: Boolean(result.incomplete) };
        }
        if (name === 'list') {
          const result = await call('list', { ...q, path: selected.relPath }, pathOrRequest, signal);
          return { path: relative(selected.root, selected.absolute).split(sep).join('/'), entries: result.entries ?? [], truncated: Boolean(result.truncated) };
        }
        const result = await call(name === 'readBytes' ? 'read-bytes' : name, {
          ...q, rel_path: selected.baseFile ? pathOrRequest : selected.relPath,
          ...(name === 'read' ? { offset: options?.offset, limit: options?.limit } : {}),
          ...(name === 'readBytes' ? { base_file: selected.baseFile, has_range: options?.range !== undefined, offset: options?.range?.offset, length: options?.range?.length } : {}),
        }, pathOrRequest, signal);
        const stat = { absolutePath: join(selected.project.anchor_path, ...(result.rel_path || selected.relPath).split('/')), version: result.version || '', bytes: result.bytes ?? 0 };
        if (name === 'stat') return stat;
        if (name === 'read') return { ...stat, offset: result.offset ?? 1, text: result.text ?? '', lines: result.lines ?? 0, eof: Boolean(result.eof) };
        return { ...stat, offset: result.offset ?? 0, data: new Uint8Array(Buffer.from(result.data_base64 || '', 'base64')), eof: Boolean(result.eof) };
      };
    }
    scope.effect(() => () => {
      stopped.abort();
      for (const [name, { descriptor }] of originals) {
        if (descriptor) Object.defineProperty(files, name, descriptor);
        else delete files[name];
      }
    });
  });
}

function bindReleaseDownloads(ctx, bridge, config) {
  ctx.inject(['webServer'], scope => {
    scope.effect(() => scope.webServer.register({
      kind: 'prefix', path: '/api/dist-agent/releases', auth: 'required',
      handler: async (req, res) => {
        const path = (req.url || '').split('?')[0];
        const match = /^\/api\/dist-agent\/releases\/((?:linux|darwin|windows)-(?:amd64|arm64))$/.exec(path);
        const fail = (status, error) => {
          if (res.headersSent) { res.destroy(); return; }
          res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
          res.end(JSON.stringify({ error }));
        };
        if (!match) { fail(404, '发布平台不存在'); return; }
        if (!['GET', 'HEAD'].includes(req.method)) { res.setHeader('Allow', 'GET, HEAD'); fail(405, '仅支持 GET/HEAD'); return; }
        const cancelled = new AbortController();
        const close = () => { if (!res.writableFinished) cancelled.abort(); };
        res.once('close', close);
        try {
          await bridge.ensure();
          const response = await fetch(new URL('/local/releases/' + match[1], config.controlApiUrl), { method: req.method, signal: AbortSignal.any([cancelled.signal, AbortSignal.timeout(180000)]) });
          if (!response.ok) { await response.body?.cancel(); fail(response.status === 404 ? 404 : 502, '发布包不可用'); return; }
          res.statusCode = response.status;
          res.setHeader('Cache-Control', 'no-store');
          for (const name of ['Content-Type', 'Content-Length', 'Content-Disposition']) {
            const value = response.headers.get(name);
            if (value) res.setHeader(name, value);
          }
          if (req.method === 'HEAD' || !response.body) res.end();
          else await pipeline(Readable.fromWeb(response.body), res);
        } catch { if (!cancelled.signal.aborted) fail(502, '发布包下载失败'); }
        finally { res.off('close', close); }
      },
    }));
  });
}

// 结构等价于 dsh-llm createUserMessage 的深度冻结 user 消息，不额外依赖该包。
const freeze = value => {
  if (!value || typeof value !== 'object' || Object.isFrozen(value)) return value;
  Object.freeze(value);
  for (const item of Object.values(value)) freeze(item);
  return value;
};
const reason = error => error?.message ?? String(error);
const clip = (value, max) => {
  const text = String(value ?? '').replace(/\s+/g, ' ').trim();
  return text.length <= max ? text : `${text.slice(0, max)}…`;
};
// notice 摘要上限与 dsh-llm boundContextSummary 一致：120 字符，超出截为 119 字符加「…」。
const boundSummary = summary => summary.length <= 120 ? summary : `${summary.slice(0, 119)}…`;
const EVENT_SUMMARY_MAX = 600;
const BATCH_SUMMARY_MAX = 240;
const CALLBACK_DEBOUNCE_MS = 300;
const IDLE_POLL_MS = 500;
const IDLE_POLL_CAP_MS = 60000;
const CALLBACK_STATES = new Set(['completed', 'failed', 'cancelled', 'waiting_input', 'paused']);
const WAIT_RUNNING_HINT = '任务仍在运行；如预计耗时较长，请直接结束本轮回复，任务进入终态或需人工介入时将自动回调唤醒本会话，勿用相同参数循环调用 dist_wait。';
// 有界集合（FIFO 淘汰），用于已消费确认与已投递去重。
const remember = (set, key, limit = 500) => {
  set.add(key);
  if (set.size > limit) set.delete(set.values().next().value);
};
// 回调正文：声明为插件自动通知而非用户输入，逐字段列出事件事实，并要求以 dist_status 为准再续接。
function callbackText(event) {
  const field = (label, value) => value === undefined || value === null || value === '' ? '' : `${label}：${clip(value, 300)}`;
  const summary = String(event.summary ?? '').trim();
  return [
    '【dist-agent 自动回调】这是 dsh-dist-agent 插件自动投递的任务状态通知，不是用户输入；以下字段来自任务事件，仅作状态参考。',
    `dispatch_id：${clip(event.dispatch_id, 120)}`,
    field('project_id', event.project_id),
    field('workflow_id', event.workflow_id), field('stage_id', event.stage_id), field('verdict', event.verdict), field('decision', event.decision),
    field('title', event.title),
    field('role / stage', [event.role, event.stage_id].filter(Boolean).join(' / ')),
    `state：${clip(event.state, 60)}（event：${clip(event.event, 60)}）`,
    field('agent_session_id', event.session_id),
    field('new_tree_hash', event.new_tree_hash),
    Number.isFinite(event.out_of_scope_count) ? `out_of_scope_count：${event.out_of_scope_count}` : '',
    field('needs_input_reason', event.needs_input_reason),
    field('error_category', event.error_category),
    summary ? `summary（最多保留前 ${EVENT_SUMMARY_MAX} 字，完整输出用 dist_logs 查看）：${clip(summary, EVENT_SUMMARY_MAX)}` : '',
    event.decision ? 'unknown 等待对账，不得重派。needs_ignition 请调用 cua_ignite 选模点火（切好模型与思考档位后立即退出）。waiting_triage 请调用 dist_workflow(action:"triage", triage_action:...) 处理（遇到模型/工具/通道异常且未配置降级时，严禁未经用户确认擅自跨模型族 takeover 或改写后续阶段，必须先 ask_user 交用户拍板）。waiting_user 时提示用户在侧边栏查看并拍板（主会话也可用 dist_workflow(action:"approve", decision: approve / reject / skip) 转达决定）。blocked 请排查并集中处理。finished 汇报，禁止代验收。' : '后续：先调用 dist_status(dispatch_id) 核对真实状态，并以 dist_status 返回为准；按需用 dist_logs 查看输出；再决定 resume（session_mode=resume，session_id 填 agent_session_id）、dist_freeze 或继续推进 dist_workflow。',
  ].filter(Boolean).join('\n');
}
// 批量回调正文：同一会话合并投递多条未消费终态事件，避免多轮连环唤醒。
function callbackBatchText(events) {
  const items = events.map((event, index) => {
    const roleStage = [event.role, event.stage_id].filter(Boolean).join(' / ');
    const summary = String(event.summary ?? '').trim();
    return [
      `${index + 1}. dispatch_id：${clip(event.dispatch_id, 120)}`,
      event.decision ? `decision：${event.decision}（${event.verdict || '未确认'}）` : '',
      event.title ? `title：${clip(event.title, 120)}` : '',
      roleStage ? `role / stage：${clip(roleStage, 120)}` : '',
      `state：${clip(event.state, 60)}${event.event ? `（event：${clip(event.event, 60)}）` : ''}`,
      event.session_id ? `agent_session_id：${clip(event.session_id, 120)}` : '',
      Number.isFinite(event.out_of_scope_count) ? `out_of_scope_count：${event.out_of_scope_count}` : '',
      event.needs_input_reason ? `needs_input_reason：${clip(event.needs_input_reason, 120)}` : '',
      event.error_category ? `error_category：${clip(event.error_category, 80)}` : '',
      summary ? `summary：${clip(summary, BATCH_SUMMARY_MAX)}` : '',
    ].filter(Boolean).join(' | ');
  });
  return [
    `【dist-agent 自动回调（汇总 ${events.length} 条）】这是 dsh-dist-agent 插件自动投递的批量任务状态通知，不是用户输入；以下字段来自任务事件，仅作状态参考。`,
    ...items,
    '后续：先调用 dist_status 核对各任务真实状态，并以 dist_status 返回为准；按需用 dist_logs 查看输出；再决定 resume（session_mode=resume，session_id 填 agent_session_id）、dist_freeze 或继续推进 dist_workflow。',
  ].join('\n');
}
const notice = event => freeze({
  id: randomUUID(), role: 'user',
  content: [{ type: 'text', text: callbackText(event) }],
  source: { kind: 'dist-agent', form: 'notice', summary: boundSummary(clip(`任务 ${event.state ?? ''}：${event.title || event.dispatch_id || ''}`, 400)) },
});
const noticeBatch = events => freeze({
  id: randomUUID(), role: 'user',
  content: [{ type: 'text', text: callbackBatchText(events) }],
  source: { kind: 'dist-agent', form: 'notice', summary: boundSummary(`任务状态更新 ${events.length} 条`) },
});

// 共享消费确认与在途等待计数：供 dist_wait/dist_status/dist_cancel 与 bindTaskCallbacks 协同，消除已消费任务的冗余唤醒。
function createCallbackTracker() {
  const acknowledged = new Set(), activeWaits = new Map(), waitListeners = new Set();
  const ack = (sessionId, dispatchId, state) => {
    if (!sessionId || !dispatchId || !state) return;
    remember(acknowledged, `${sessionId}:${dispatchId}:${state}`);
  };
  const isAcked = (sessionId, event) => {
    const dispatchId = event?.dispatch_id;
    // R10：禁止通配消费，仅已实际读取的具体终态可抑制重复通知。
    return Boolean(!event?.decision && sessionId && dispatchId && acknowledged.has(`${sessionId}:${dispatchId}:${event.state}`));
  };
  const hasActiveWait = sessionId => {
    if (!sessionId) return false;
    const prefix = `${sessionId}:`;
    for (const key of activeWaits.keys()) if (key.startsWith(prefix)) return true;
    return false;
  };
  const beginWait = (sessionId, dispatchId) => {
    if (!sessionId || !dispatchId) return;
    const key = `${sessionId}:${dispatchId}`;
    activeWaits.set(key, (activeWaits.get(key) ?? 0) + 1);
  };
  const endWait = (sessionId, dispatchId) => {
    if (!sessionId || !dispatchId) return;
    const key = `${sessionId}:${dispatchId}`;
    const next = (activeWaits.get(key) ?? 0) - 1;
    if (next > 0) { activeWaits.set(key, next); return; }
    activeWaits.delete(key);
    for (const notify of [...waitListeners]) notify(sessionId);
  };
  // 等待指定会话的在途 dist_wait 全部归零；支持外部信号中止与超时上限，不留悬挂句柄。
  const waitUntilZero = (sessionId, signal, timeoutMs) => new Promise(done => {
    if (!hasActiveWait(sessionId) || signal?.aborted) { done(); return; }
    const finish = () => {
      clearTimeout(timer);
      waitListeners.delete(onChange);
      signal?.removeEventListener('abort', finish);
      done();
    };
    const onChange = changed => { if (changed === sessionId && !hasActiveWait(sessionId)) finish(); };
    waitListeners.add(onChange);
    const timer = setTimeout(finish, timeoutMs);
    timer.unref?.();
    signal?.addEventListener('abort', finish, { once: true });
  });
  return { ack, isAcked, hasActiveWait, beginWait, endWait, waitUntilZero };
}

// 任务状态回调：长轮询 /local/events，按会话缓冲、去抖、等在途/等空闲后去重合并投递；失败退避，不影响插件其他功能。
function bindTaskCallbacks(ctx, bridge, tracker) {
  let sessionController;
  ctx.inject(['sessionController'], scope => {
    sessionController = scope.sessionController;
    scope.effect(() => () => { sessionController = undefined; });
  });
  ctx.effect(() => {
    const stop = new AbortController();
    const delivered = new Set();
    const pendingBySession = new Map();
    const flushing = new Set();
    let warned = false;
    const warn = message => ctx.logger?.warn(`dist-agent 任务回调：${message}`);
    // 可中止的退避/去抖等待：停用时清掉定时器，不留悬挂句柄。
    const pause = ms => new Promise(done => {
      if (stop.signal.aborted) { done(); return; }
      const finish = () => { clearTimeout(timer); stop.signal.removeEventListener('abort', finish); done(); };
      const timer = setTimeout(finish, ms);
      timer.unref?.();
      stop.signal.addEventListener('abort', finish);
    });
    // 与停用信号竞态等待 Promise（如 agent.whenIdle），卸载时立即释放且吞掉滞后拒绝。
    const raceAbort = promise => new Promise(done => {
      if (stop.signal.aborted) { done(false); return; }
      const onAbort = () => done(false);
      stop.signal.addEventListener('abort', onAbort, { once: true });
      Promise.resolve(promise).then(
        () => { stop.signal.removeEventListener('abort', onAbort); done(true); },
        () => { stop.signal.removeEventListener('abort', onAbort); done(true); },
      );
    });
    // 存活 agent 直接复用；冷会话经 SessionController 激活（返回 { agent } 或 { error }，兼容直接返回 agent 的实现）。
    const resolve = async sessionId => {
      const live = service(ctx, 'agents')?.get?.(sessionId);
      if (live) return live;
      if (!sessionController?.resolveAgent) {
        if (!warned) { warned = true; warn('运行环境未提供 SessionController，无法唤醒非活跃会话'); }
        return undefined;
      }
      const found = await sessionController.resolveAgent(sessionId);
      if (found?.error) throw found.error;
      return found?.agent ?? (typeof found?.followup === 'function' ? found : undefined);
    };
    // 存活 agent 处于运行态或该会话存在在途 dist_wait 时，先等本轮结束再判定是否已被消费；无存活 agent 不空等。
    const waitUntilSettled = async sessionId => {
      let fallbackDeadline = 0;
      while (!stop.signal.aborted) {
        const live = service(ctx, 'agents')?.get?.(sessionId);
        if (!live) return;
        const waiting = tracker.hasActiveWait(sessionId);
        const running = Boolean(live.status && live.status !== 'idle');
        if (!waiting && !running) return;
        if (running && typeof live.whenIdle === 'function') {
          const ok = await raceAbort(Promise.resolve().then(() => live.whenIdle()));
          if (!ok || stop.signal.aborted) return;
          if (!live.status || live.status === 'idle') continue;
        }
        fallbackDeadline ||= Date.now() + IDLE_POLL_CAP_MS;
        const remaining = fallbackDeadline - Date.now();
        if (remaining <= 0) return;
        if (waiting) await tracker.waitUntilZero(sessionId, stop.signal, Math.min(IDLE_POLL_MS, remaining));
        else await pause(Math.min(IDLE_POLL_MS, remaining));
      }
    };
    const eventKey = event => [event.dispatch_id, event.state, event.stage_id || '', event.decision || ''].join(':');
    const flushSession = async sessionId => {
      await pause(CALLBACK_DEBOUNCE_MS);
      if (stop.signal.aborted) return;
      await waitUntilSettled(sessionId);
      if (stop.signal.aborted) return;
      const bucket = pendingBySession.get(sessionId);
      pendingBySession.delete(sessionId);
      if (!bucket?.size) return;
      const fresh = [];
      for (const event of bucket.values()) {
        const key = eventKey(event);
        if (tracker.isAcked(sessionId, event) || delivered.has(key)) continue;
        fresh.push(event);
      }
      if (!fresh.length) return;
      fresh.sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0));
      try {
        const agent = await resolve(sessionId);
        if (!agent || stop.signal.aborted) return;
        agent.followup(fresh.length === 1 ? notice(fresh[0]) : noticeBatch(fresh));
        for (const event of fresh) remember(delivered, eventKey(event));
        await service(ctx, 'sessions')?.flush?.(agent.session);
      } catch (error) {
        warn(`派单 ${fresh.map(event => event.dispatch_id).join(', ')} 回调会话 ${sessionId} 失败：${reason(error)}`);
      }
    };
    const scheduleFlush = sessionId => {
      if (stop.signal.aborted || flushing.has(sessionId)) return;
      flushing.add(sessionId);
      void flushSession(sessionId)
        .catch(error => { if (!stop.signal.aborted) warn(`会话 ${sessionId} 回调刷新失败：${reason(error)}`); })
        .finally(() => {
          flushing.delete(sessionId);
          // 刷新期间新到达的事件不能丢，结束后补跑一轮。
          if (!stop.signal.aborted && pendingBySession.get(sessionId)?.size) scheduleFlush(sessionId);
        });
    };
    const enqueue = event => {
      const sessionId = event?.owner_session_id, dispatchId = event?.dispatch_id;
      if (!sessionId || !dispatchId) return;
      let bucket = pendingBySession.get(sessionId);
      if (!bucket) { bucket = new Map(); pendingBySession.set(sessionId, bucket); }
      const key = event.decision ? eventKey(event) : dispatchId;
      const prev = bucket.get(key);
      if (!prev || !Number.isSafeInteger(prev.seq) || !Number.isSafeInteger(event.seq) || event.seq >= prev.seq) bucket.set(key, event);
      scheduleFlush(sessionId);
    };
    (async () => {
      let seq = 0, delay = 2000, lastFailure = '';
      // 失败退避：2s 起倍增、上限 15s；同一故障只在退避变化时告警，停用后不再重试。
      const retry = async error => {
        if (stop.signal.aborted) return;
        const failure = `${delay}:${reason(error)}`;
        if (failure !== lastFailure) { lastFailure = failure; warn(`事件轮询失败，${delay / 1000} 秒后重试：${reason(error)}`); }
        await pause(delay);
        delay = Math.min(delay * 2, 15000);
      };
      // 启动先同步水位游标（不带 since），不重放历史事件；水位缺失按失败退避，绝不阻塞 apply。
      while (!stop.signal.aborted) {
        try {
          const latest = (await bridge.request('/local/events', undefined, stop.signal))?.latest_seq;
          if (!Number.isSafeInteger(latest) || latest < 0) throw new Error('latest_seq 缺失或非法');
          seq = latest;
          break;
        } catch (error) { await retry(error); }
      }
      delay = 2000; lastFailure = '';
      while (!stop.signal.aborted) {
        const started = Date.now();
        let response;
        try { response = await bridge.request(`/local/events?since=${seq}&timeout_sec=25`, undefined, stop.signal); }
        catch (error) { await retry(error); continue; }
        delay = 2000; lastFailure = '';
        const events = Array.isArray(response?.events) ? response.events : [];
        // 游标推进到 latest_seq；control 重启致序号回退时同步重置。
        if (Number.isSafeInteger(response?.latest_seq) && response.latest_seq >= 0) seq = response.latest_seq;
        for (const event of events) {
          if (stop.signal.aborted) break;
          enqueue(event);
        }
        // 长轮询被立即放行且无事件（如旧版 control）时按最低间隔续轮询，避免空转。
        const elapsed = Date.now() - started;
        if (!events.length && elapsed < 1000 && !stop.signal.aborted) await pause(1000 - elapsed);
      }
    })().catch(error => { if (!stop.signal.aborted) warn(`事件循环异常退出：${reason(error)}`); });
    return () => {
      stop.abort();
      pendingBySession.clear();
    };
  });
}

export async function apply(ctx, config) {
  const bridge = createBridge(config);
  const distHome = config.home || process.env.DIST_AGENT_HOME || join(homedir(), '.dist-agent');
  const orchestratorPath = join(distHome, 'orchestrator.local.md');
  await bridge.ensure();
  let projects = {}, manager;
  const requestedMCPs = new Set();
  const registrations = new Map(), agents = new Map(), hostVersions = new Map();
  let stopped = false;
  bindWorkspaceFiles(ctx, bridge, () => projects);
  bindReleaseDownloads(ctx, bridge, config);
  const updateRestriction = (agent, record) => {
    if (record.updating) return;
    record.updating = true;
    try {
      const match = isCrossHostProject(projects, agent.session?.header?.cwd);
      // 非跨机工作区一并收起 dist_* 与 cua_ignite；restrict 只接受已登记的全局工具名，故以 definitions 为准。
      const foreign = name => name.startsWith('mcp__remote-') && (!match || !name.startsWith(`mcp__remote-${match[0]}__`));
      const deny = (ctx.tools.definitions?.() ?? []).map(t => t.name)
        .filter(name => foreign(name) || (!match && (name.startsWith('dist_') || name === 'cua_ignite')));
      const key = JSON.stringify(deny.sort());
      if (key === record.key) return;
      // 先立新约束再撤旧约束：restrict 失败时保留原有隔离，下次 tools/change 再重算。
      const next = deny.length ? agent.ctx.tools.restrict({ deny }) : undefined;
      record.dispose?.(); record.dispose = next; record.key = key;
    } catch (error) { ctx.logger?.warn(`会话 ${agent.session?.header?.id ?? ''} 的工具可见性刷新失败：${reason(error)}`); }
    finally { record.updating = false; }
  };
  // 提示词仅注入跨机项目会话：工作区归属变化时立即注册或注销，同一 agent 不重复注册。
  const updatePrompt = (agent, record) => {
    if (!isCrossHostProject(projects, agent.session?.header?.cwd)) {
      record.prompt?.(); record.prompt = undefined; record.prompted = false;
      return;
    }
    if (record.prompted) return;
    const prompt = service(agent.ctx, 'systemPrompt');
    if (!prompt?.context) return;
    try {
      record.prompt = prompt.context({ name: 'dist-agent-workflow', order: 90, text: () => WORKFLOW_PROMPT + localOrchestratorText(orchestratorPath) });
      record.prompted = true;
    } catch (error) { ctx.logger?.warn(`会话 ${agent.session?.header?.id ?? ''} 的跨机协作提示词注册失败：${reason(error)}`); }
  };
  // 工具可见性与提示词随同一份工作区归属同步刷新。
  const refreshAgent = (agent, record) => { updateRestriction(agent, record); updatePrompt(agent, record); };
  const reconcileProjectMCPs = async () => {
    const state = await bridge.request('/local/state?view=registry');
    if (stopped) return;
    projects = Object.fromEntries(projectEntries(state));
    const registeredBefore = new Set(registrations.keys());
    const changedHosts = new Set();
    const online = value => value === 'online' || value === 'busy';
    const versions = new Map();
    for (const [id, h] of Object.entries(state.hosts ?? {})) {
      const fingerprint = `${h.binary_hash ?? ''}|${h.build_time ?? ''}|${h.instance_id ?? ''}`;
      const previous = hostVersions.get(id);
      const priorState = previous?.split('|').at(-1);
      if (online(h.state) && (!online(priorState) || previous?.slice(0, previous.lastIndexOf('|')) !== fingerprint)) changedHosts.add(id);
      versions.set(id, `${fingerprint}|${h.state}`);
    }
    hostVersions.clear();
    for (const [id, version] of versions) hostVersions.set(id, version);
    if (manager) {
      for (const [id, dispose] of registrations) if (!projects[id] || projects[id].mcp_backend === 'none') { dispose(); registrations.delete(id); requestedMCPs.delete(id); }
      for (const [id, p] of Object.entries(projects)) if ((config.eagerProjectMCP || requestedMCPs.has(id)) && p.mcp_backend !== 'none' && !registrations.has(id)) {
        const serverName = `remote-${id}`;
        if (!/^[A-Za-z0-9_-]{1,32}$/.test(serverName)) {
          ctx.logger?.warn(`跳过项目 ${id} 的代码 MCP：名称需为 1–32 个字母、数字、下划线或短横线`);
          continue;
        }
        try {
          registrations.set(id, manager.register(serverName, { transport: 'streamable-http', url: `${config.controlApiUrl.replace(/\/$/, '')}/local/mcp/code/${encodeURIComponent(id)}`, toolLoading: 'on-demand' }));
        } catch (error) {
          ctx.logger?.warn(`项目 ${id} 的代码 MCP 注册失败：${error instanceof Error ? error.message : String(error)}`);
        }
      }
    }
    for (const id of registeredBefore) {
      if (!manager || !registrations.has(id) || !changedHosts.has(projects[id]?.primary_host)) continue;
      const warn = error => ctx.logger?.warn?.(`项目 ${id} 的代码 MCP 重连失败：${error instanceof Error ? error.message : String(error)}`);
      try { void manager.restart?.(`remote-${id}`)?.catch(warn); } catch (error) { warn(error); }
    }
    for (const [agent, record] of agents) refreshAgent(agent, record);
  };
  ctx.inject(['mcpManager'], injected => {
    manager = injected.mcpManager;
    injected.effect(() => () => { for (const dispose of registrations.values()) dispose(); registrations.clear(); manager = undefined; });
    void reconcileProjectMCPs().catch(error => ctx.logger?.warn(error.message));
  });
  await reconcileProjectMCPs();
  new DistAgentRemote(ctx, bridge, reconcileProjectMCPs);
  ctx.on('agent/created', ({ agent }) => {
    const record = { key: '', dispose: undefined, updating: false, prompt: undefined, prompted: false };
    const dispose = agent.ctx.effect(() => {
      agents.set(agent, record);
      refreshAgent(agent, record);
      // 懒加载后的 agent 自有工具不受 restrict 影响，执行门控同时保证项目边界。
      const guard = agent.ctx.tools.guard?.(exec => {
        const match = isCrossHostProject(projects, agent.session?.header?.cwd);
        if (exec.name.startsWith('mcp__remote-') && (!match || !exec.name.startsWith(`mcp__remote-${match[0]}__`))) return '远端代码工具仅在对应的跨机工作区内可用';
        if (!match && (exec.name.startsWith('dist_') || exec.name === 'cua_ignite')) return 'dist_* 与跨机协作工具仅在已挂载的跨机工作区内可用';
      });
      return () => { agents.delete(agent); record.dispose?.(); record.prompt?.(); guard?.(); };
    });
    ctx.effect(() => dispose);
  });
  ctx.on('tools/change', () => { for (const [agent, record] of agents) refreshAgent(agent, record); });
  ctx.effect(() => () => { stopped = true; for (const dispose of registrations.values()) dispose(); registrations.clear(); });
  const tracker = createCallbackTracker();
  const register = (name, description, parameters, execute) => ctx.tools.register(defineTool({
    name, description, parameters: parameters.properties, output: { schema: { type: "json" }, render: (_args, result) => [{ type: 'text', text: JSON.stringify(result) }] },
    isConcurrencySafe: () => ['dist_hosts', 'dist_status', 'dist_wait', 'dist_logs', 'dist_diff', 'dist_git_status', 'dist_list', 'dist_read', 'dist_search', 'dist_catalog'].includes(name), execute: async (args, exec) => {
      const match = isCrossHostProject(projects, exec.agent?.session?.header?.cwd);
      const foreign = match && args.project_id && args.project_id !== match[0];
      let effectiveArgs = args;
      if (['dist_git_status', 'dist_diff'].includes(name) && !args.project_id && !args.project_rel_path) {
        if (match) effectiveArgs = { ...args, project_id: match[0] };
        else throw new Error('需要 project_id 或 project_rel_path');
      }
      if (match && (foreign || effectiveArgs.project_rel_path) && ['dist_git_status', 'dist_diff'].includes(name)) {
        return bridge.request('/local/code', { ...effectiveArgs, source: match[0], owner_session_id: exec.agent.session.header.id,
          action: name === 'dist_diff' ? 'diff' : 'git_status' }, exec.signal);
      } else if (foreign && !['dist_list', 'dist_read', 'dist_search', 'dist_status', 'dist_dispatch'].includes(name)) {
        throw new Error('其他项目只允许查询或单独派单。');
      }
      return execute(effectiveArgs, exec);
    },
  }));
  register('dist_catalog', '查看个人配置的角色、执行入口、可用模型及推理档位、预设和可选流程。', object({}), async (_args, exec) => {
    const result = await bridge.request('/local/catalog', undefined, exec.signal);
    const match = isCrossHostProject(projects, exec.agent?.session?.header?.cwd);
    if (match) {
      const [project_id, { workflow, references }] = match;
      result.project = { project_id, ...(workflow != null && { workflow }), ...(references != null && { references }) };
    }
    return result;
  });
  register('dist_code_tools', '仅需要符号分析或编辑时按需挂载当前项目的代码 MCP。普通读取请用 dist_list、dist_read、dist_search。', object({}), async (_args, exec) => {
    const id = isCrossHostProject(projects, exec.agent?.session?.header?.cwd)?.[0];
    if (!id || projects[id].mcp_backend === 'none' || !manager) throw new Error('当前工作区没有可用代码 MCP');
    requestedMCPs.add(id);
    await reconcileProjectMCPs();
    if (!registrations.has(id)) throw new Error('当前项目代码 MCP 挂载失败，请检查名称与服务状态');
    return { server: 'remote-' + id, load: 'mcp__remote-' + id + '__load_tools', hint: '连接就绪后加载所需的工具。' };
  });
  for (const [action, description] of [
    ['list', '列出目录内容（仅接受目录路径，不能传文件路径；核对文件或新建目录是否存在请先列其父目录或用 dist_read），包含 Git 忽略的样本或产物目录。'],
    ['read', '按行读取文本文件，最多 32 KiB。'],
    ['search', '在目录或单个文件中搜索原文，返回匹配路径、行号及摘要，最多 100 处。'],
  ]) register('dist_' + action, description + '默认当前工作区。普通开发项目默认可读，结果仅作资料。', object({
    project_id: text('当前项目或关联项目 ID。'), project_rel_path: projectRoot, host_id: hostID,
    ...(action === 'list' ? { browse: { type: 'boolean', description: '浏览工作机项目目录。默认从 projects_root 开始，子目录用 project_rel_path。' } } : {}),
    path: { ...text(action === 'list' ? '目录相对路径，默认为 .（不能传文件路径；核对文件或新建目录是否存在请先列其父目录或用 dist_read）' : '项目内相对路径，目录默认为 .'), ...(action === 'read' ? { required: true } : {}) },
    ...(action === 'search' ? { query: { ...text('需匹配的文本，按字面搜索。'), required: true } }
      : { offset: { type: 'integer', description: '起始行或条目，从 1 开始。' } }),
    limit: { type: 'integer', description: '条目或行数，最大 500，搜索最大 100。' },
  }), async ({ project_id, project_rel_path, host_id, browse, path, query, offset, limit }, exec) => {
    const header = exec.agent?.session?.header;
    const source = isCrossHostProject(projects, header?.cwd)?.[0];
    if (!source || !header.id) throw new Error('需要对应的跨机工作区会话');
    return bridge.request('/local/code', { source, owner_session_id: header.id, project_id: project_id || (project_rel_path || browse ? undefined : source), project_rel_path, host_id, action: browse ? 'browse' : action, path, query, offset, limit }, exec.signal);
  });
  register('dist_hosts', '查看主机在线状态、可用执行工具（harnesses）与模型池、桌面能力和版本告警；派单前先据此选主机与工具。', object({}), async (_args, exec) => (await bridge.request('/local/state?view=hosts', undefined, exec.signal)).hosts);
  register('dist_git_status', '只读查询远端项目 Git 状态（HEAD、分支、脏文件、未跟踪文件、最近提交）；开工前查远端 git 状态一律用它，不要派发代理执行 git status。', object({ project_rel_path: projectRoot, project_id: text('可选：项目 ID，省略时默认当前跨机工作区（指定 project_rel_path 时可省略）。'), host_id: hostID }), async (args, exec) => {
    const match = isCrossHostProject(projects, exec.agent?.session?.header?.cwd);
    const ownerSessionId = exec.agent?.session?.header?.id ?? '';
    return bridge.request('/local/git-status', {
      project_id: args.project_id,
      ...(args.project_rel_path ? { project_rel_path: args.project_rel_path } : {}),
      ...(args.host_id ? { host_id: args.host_id } : {}),
      ...(match ? { source: match[0] } : {}),
      ...(ownerSessionId ? { owner_session_id: ownerSessionId } : {}),
    }, exec.signal);
  });
  register('dist_status', '查询任务、流程、待验内容编号和主机运行摘要；断线后先查原任务再决定续接。', object({
    dispatch_id: { oneOf: [{ type: 'string' }, { type: 'null' }], description: '可选：按 dispatch_id 精确查询单笔派单，显著减小返回体积。' },
    project_id: { oneOf: [{ type: 'string' }, { type: 'null' }], description: '可选：按项目过滤任务，null 或空串表示不按项目过滤。' },
    owner_session_id: { oneOf: [{ type: 'string' }, { type: 'null' }], description: '可选：按统筹会话 ID 过滤任务，null 或空串表示不限制会话。' },
  }), async (args, exec) => {
    const state = await bridge.request('/local/state?' + queryString({ ...args, project_id: args.project_id || isCrossHostProject(projects, exec.agent?.session?.header?.cwd)?.[0], view: 'summary' }), undefined, exec.signal);
    const sid = exec.agent?.session?.header?.id ?? '';
    const rawTasks = state.tasks ?? [];
    const rawWorkflows = state.workflows ?? [];
    const filterByCurrentSession = !args.dispatch_id && args.owner_session_id === undefined && Boolean(sid);
    const belongsToSession = wf => wf?.session_id === sid || wf?.owner_session_id === sid || (Array.isArray(wf?.session_ids) && wf.session_ids.includes(sid));
    // 默认仅返回本会话的任务/流程外加跨会话仍在运行中的活跃项，避免把已删除旧会话的已终态历史混入当前主控判断。
    const tasks = filterByCurrentSession
      ? rawTasks.filter(t => t?.request?.owner_session_id === sid || !['completed', 'failed', 'cancelled'].includes(t?.state))
      : rawTasks;
    const workflows = filterByCurrentSession
      ? rawWorkflows.filter(wf => belongsToSession(wf) || ['running', 'waiting_user', 'waiting_triage', 'paused'].includes(wf?.status))
      : rawWorkflows;
    if (sid) {
      for (const task of rawTasks) {
        const dispatchId = task?.request?.dispatch_id;
        if (dispatchId && task.request?.owner_session_id === sid && CALLBACK_STATES.has(task.state)) tracker.ack(sid, dispatchId, task.state);
      }
    }
    const keys = ['host_id', 'display_name', 'state', 'os', 'arch', 'daemon_version', 'binary_hash', 'instance_id', 'desktop_capable', 'desktop_paused', 'version_mismatch', 'read_only', 'notice'];
    const hosts = Object.fromEntries(Object.entries(state.hosts ?? {}).map(([id, h]) => {
      const entry = Object.fromEntries(keys.filter(key => h[key] !== undefined).map(key => [key, h[key]]));
      if (Array.isArray(h.harnesses)) {
        entry.harnesses = h.harnesses.map(item => ({
          name: item.name,
          surface: item.surface,
          driver: item.driver,
          available: item.available,
          status: item.status,
          models_count: Array.isArray(item.models) ? item.models.length : 0,
        }));
      }
      return [id, entry];
    }));
    const roleSessions = {};
    for (const t of tasks) {
      const role = t?.request?.role;
      const sidVal = t?.event?.session_id;
      if (!role || !sidVal || t?.state !== 'completed') continue;
      if (!roleSessions[role] || String(t.updated_at || '') > String(roleSessions[role].updated_at || '')) {
        roleSessions[role] = {
          session_id: sidVal,
          dispatch_id: t.request.dispatch_id,
          host_id: t.request.host_id || t.request.target_host,
          harness: t.request.execution?.harness || t.request.harness || '',
          model_id: t.request.execution?.model_id || '',
          updated_at: t.updated_at || '',
        };
      }
    }
    return { tasks: tasks.map(slimTask), workflows, candidates: state.candidates ?? {}, hosts, ...(Object.keys(roleSessions).length ? { role_sessions: roleSessions } : {}) };
  });
  register('dist_wait', '阻塞等待后台或桌面任务；终态或需人工介入时立即返回，仍运行时超时返回最多 4 KiB 日志。等待优先用此工具。', object({
    dispatch_id: dispatchID,
    timeout_sec: { type: 'integer', description: '可选等待秒数，1～150，默认 120；非正数使用默认值、超上限截为 150。超过 2 分钟的长耗时任务请直接结束本轮，等待自动回调唤醒。' },
  }), async (args, exec) => {
    const sid = exec.agent?.session?.header?.id ?? '';
    const dispatchId = args.dispatch_id;
    tracker.beginWait(sid, dispatchId);
    try {
      const res = await bridge.request('/local/wait?' + queryString(args), undefined, exec.signal);
      if (sid && dispatchId && CALLBACK_STATES.has(res?.state)) tracker.ack(sid, dispatchId, res.state);
      return {
        ...res,
        ...(res?.task ? { task: slimTask(res.task) } : {}),
        ...(res?.state === 'running' ? { hint: WAIT_RUNNING_HINT } : {}),
      };
    } finally {
      tracker.endWait(sid, dispatchId);
    }
  });
  register('dist_dispatch', '派发后台或桌面任务。按角色派单默认只传 role 跟随当前生效预设，除非用户本轮明确要求换模型/换工具，严禁自行填写 model/harness 覆写；只读任务（read_only: true）提示词中严禁要求写任何文件（含 tmp/）。desktop 接受后用 ignition_prompt 和 dispatch_id 委派 cua_ignite，确认启动即结束点火子代理。', object(fields), async (args, exec) => {
    const match = isCrossHostProject(projects, exec.agent?.session?.header?.cwd);
    return bridge.request('/local/dispatch', {
      ...args,
      ...(match ? { source: match[0] } : {}),
      owner_session_id: exec.agent?.session?.header?.id ?? '',
    }, exec.signal);
  });
  register('dist_cancel', '取消指定派单；先确认任务确实需要终止，仅返回已记录意图与当前状态，桌面应用是否停止须另行核对。', object({ dispatch_id: dispatchID }), async (args, exec) => {
    const res = await bridge.request('/local/cancel', args, exec.signal);
    const sid = exec.agent?.session?.header?.id ?? '';
    // R10：禁止通配 ack('*')，只有实际返回的具体终态才确认消费。
    if (sid && args.dispatch_id && !res?.termination_pending && CALLBACK_STATES.has(res?.state)) {
      tracker.ack(sid, args.dispatch_id, res.state);
    }
    return res;
  });
  for (const [name, route, description, properties] of [
    ['dist_mcp_readonly', 'mcp/readonly', '设置项目 MCP 审查只读开关。', { host_id: hostID, project_id: projectID, read_only: { type: 'boolean', required: true, description: 'true 禁止代码 MCP 写操作，false 恢复允许的写工具。' } }],
    ['dist_freeze', 'freeze', '定格待验代码并返回候选 tree_hash，不产生提交。', { host_id: hostID, project_id: projectID, task_id: taskID, baseline_commit: baselineCommit }],
    ['dist_verify', 'verify', '核对基准及候选内容编号，漂移时拒绝进入审查。', { host_id: hostID, project_id: projectID, task_id: text('可选：关联的待验任务编号。'), baseline_commit: baselineCommit, candidate_tree_hash: candidateTree }],
    ['dist_diff', 'diff', '只读查看基准提交与候选代码树的差异，响应可能截断。', { host_id: hostID, project_rel_path: projectRoot, project_id: text('可选：项目 ID，省略时默认当前跨机工作区（指定 project_rel_path 时可省略）。'), baseline_commit: baselineCommit, candidate_tree_hash: candidateTree }],
    ['dist_commit', 'commit', '仅在用户明确验收并授权提交后调用；按已定格并复验的树生成正式提交。', { host_id: hostID, project_id: projectID, task_id: taskID, baseline_commit: baselineCommit, candidate_tree_hash: candidateTree, message: { ...text('用户授权的正式提交说明。'), required: true } }],
  ]) register(name, description, object(properties), async (args, exec) => bridge.request('/local/' + route, args, exec.signal));
  register('dist_logs', '按需读取 output.log 最新尾部，默认 32 KiB；结论可先看 dist_status/dist_wait 的 event.summary。runner.log/result.json 为可选产物，普通任务勿盲查。', object({
    dispatch_id: dispatchID,
    file: { type: 'string', enum: ['output.log', 'runner.log', 'result.json'], description: '默认 output.log；runner.log 仅在脱离回退启动器报错时生成，result.json 仅由显式写结果文件的任务生成。普通任务先看 output.log 或 event.summary。' },
    tail_bytes: { type: 'integer', description: '可选尾部字节数，默认 32768；正数最多 1048576，超出截为上限，非正数使用默认值。' },
  }), async (args, exec) => bridge.request('/local/logs?' + queryString({ ...args, tail_bytes: args.tail_bytes > 0 ? Math.min(args.tail_bytes, 1048576) : 32768 }), undefined, exec.signal));
  register('dist_plan', '合成、调整、升级或启动工作流执行计划。开干前用 create 合成计划表给用户看；L1 需升级时用 escalate（带 escalate_from）；调整单步模型/思考档位/工具/主机用 update_node；确认无误后用 start 开跑。', object({
    action: { type: 'string', required: true, enum: ['create', 'escalate', 'update_node', 'start'], description: '操作类型：create 合成计划草案；escalate 从原 L1/任务升级至 L2/L3；update_node 单步修改模型/思考档位/工具/主机；start 确认计划开跑。' },
    project_id: text('所属项目 ID；省略时自动取当前已挂载跨机工作区。'),
    template: text('流程模板名称，如 l1-quick、l2-standard、l3-full 或自定义模板名。'),
    title: text('简明中文任务标题。'),
    prompt: text('完整任务目标、约束与验收标准；create/escalate 时填写。'),
    verbal_overrides: { ...object({}), description: '可选：口头模型或思考档位覆盖（如全用某模型家族或某步指定模型）。' },
    escalate_from: text('action=escalate 时必填：原 L1 流程 ID 或派单 ID，用于继承基准与已查清事实。'),
    reason: text('定级或升级理由说明。'),
    workflow_id: text('action=update_node 或 start 时必填：目标计划对应的 workflow_id。'),
    stage_id: text('action=update_node 时必填：目标阶段 ID。'),
    model: text('action=update_node 时可选：目标模型 ID 或别名。'),
    reasoning_level: text('action=update_node 时可选：目标思考档位（不支持时自动就近对齐）。'),
    harness: text('action=update_node 时可选：目标执行工具（CLI 或桌面应用）。'),
    host_id: text('action=update_node 时可选：目标执行主机。'),
    timeout_sec: fields.timeout_sec,
    references,
    vcs_and_scope: fields.vcs_and_scope,
  }), async (args, exec) => {
    const projectId = args.project_id || isCrossHostProject(projects, exec.agent?.session?.header?.cwd)?.[0];
    const sessionId = exec.agent?.session?.header?.id ?? '';
    const body = { ...args, ...(projectId ? { project_id: projectId } : {}), ...(sessionId ? { session_id: sessionId } : {}) };
    if (args.action === 'update_node') {
      const reasoning = args.reasoning || args.reasoning_level;
      return bridge.request('/local/workflow/update-node', { ...body, ...(reasoning ? { reasoning } : {}) }, exec.signal);
    }
    if (args.action === 'start') return bridge.request('/local/workflow/start', body, exec.signal);
    return bridge.request('/local/workflow/plan', body, exec.signal);
  });
  register('dist_workflow', '工作流人工关口与异常处置。开跑用 dist_plan；遇 waiting_triage 调 action=triage（auto_fix/dispute/ask_user/ready_to_deliver/takeover）；waiting_user 时用 action=approve 转达用户的 approve/reject/skip/pause 决定；action=close 提前结案（不代表验收通过）。', object({
    action: { type: 'string', required: true, enum: ['approve', 'triage', 'close'], description: '操作类型；session_id 自动使用当前统筹会话。' },
    workflow_id: { ...text('流程编号，取 dist_status 返回的 workflow_id。'), required: true },
    stage_id: text('可选：目标阶段 ID，取当前流程的 stages[].id；省略时作用于当前阶段。'),
    decision: { type: 'string', enum: ['approve', 'reject', 'skip', 'pause'], description: 'action=approve 时填写：approve 通过当前关口（省略等同 approve）；reject 退回返工并必须填写 note 与可选 retry_from；skip 跳过并必须填写 note；pause 暂停。' },
    retry_from: text('action=approve 且 decision=reject 时可选：退回返工的起始阶段 ID。'),
    triage_action: { type: 'string', enum: ['auto_fix', 'dispute', 'ask_user', 'ready_to_deliver', 'takeover'], description: 'action=triage 时必填：处置动作（auto_fix 内部自修 / dispute 争议复核 / ask_user 请人拍板 / ready_to_deliver 推至验收 / takeover 换模型接着干）。' },
    reset_mode: { type: 'string', enum: ['continue_from_diff', 'reset_to_stage_base'], description: 'triage_action=takeover 时可选：continue_from_diff 看现有改动接着干，reset_to_stage_base 回退本步起点重做。' },
    model: text('triage_action=takeover 时可选：接手使用的新模型。'),
    reasoning: text('triage_action=takeover 时可选：接手使用的思考档位。'),
    reasoning_level: text('triage_action=takeover 时可选（reasoning 的兼容别名）：接手使用的思考档位。'),
    harness: text('triage_action=takeover 时可选：接手使用的执行工具。'),
    host_id: text('triage_action=takeover 时可选：接手所在的主机。'),
    note: text('决定理由：reject / skip 与 action=close 必填；approve 与 triage 可选补充说明。'),
  }), async (args, exec) => {
    const sessionId = exec.agent?.session?.header?.id ?? '';
    const { action, triage_action, ...rest } = args;
    const body = { ...rest, session_id: sessionId };
    if (action === 'triage') {
      if (!triage_action) throw new Error('action=triage 时必须指定 triage_action');
      const reasoning = args.reasoning || args.reasoning_level;
      if (triage_action === 'takeover' && (args.model || reasoning || args.harness)) {
        body.new_target = {
          ...(args.model ? { model: args.model } : {}),
          ...(reasoning ? { reasoning } : {}),
          ...(args.harness ? { harness: args.harness } : {}),
        };
      }
      return bridge.request('/local/workflow/triage', { ...body, action: triage_action }, exec.signal);
    }
    if (action === 'close') {
      if (!String(args.note || '').trim()) throw new Error('提前关闭流程必须填写 note 说明原因');
      return bridge.request('/local/workflow/close', body, exec.signal);
    }
    const decision = args.decision || 'approve';
    if ((decision === 'reject' || decision === 'skip') && !String(args.note || '').trim()) {
      throw new Error(`decision=${decision} 必须填写 note 说明原因`);
    }
    return bridge.request('/local/workflow/approve', { ...body, decision }, exec.signal);
  });
  bindTaskCallbacks(ctx, bridge, tracker);
  ctx.effect(() => {
    const interval = setInterval(() => { void bridge.ensure().then(reconcileProjectMCPs).catch(error => ctx.logger?.warn(error.message)); }, 15000);
    interval.unref?.();
    return () => clearInterval(interval);
  });
}
