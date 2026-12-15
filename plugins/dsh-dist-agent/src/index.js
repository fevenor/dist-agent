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
    const currentAgentSession = sessions?.get?.(sessionId);
    let cwd = currentAgentSession?.header?.cwd ?? currentAgentSession?.cwd ?? '';
    if (!cwd && sessionId && service(ctx, 'sessionPersistence')) {
      try { cwd = (await service(ctx, 'sessionPersistence').stat(sessionId))?.header?.cwd ?? ''; } catch {}
    }
    if (!cwd && sessionId) {
      for (const ws of workspaces) {
        const header = ws.getSessionHeaders?.().find(h => h.id === sessionId);
        if (header?.cwd) { cwd = header.cwd; break; }
      }
    }
    state.workspaces = workspaces.filter(ws => projectAt(state, ws.path)).map(ws => ({ workspace_id: ws.id, id: ws.id, path: ws.path, anchor_path: ws.path, title: ws.title, project_id: projectAt(state, ws.path)[0] }));
    const match = projectAt(state, cwd);
    const ws = state.workspaces.filter(ws => within(cwd, ws.path)).sort((a, b) => b.path.length - a.path.length)[0];
    const sessionMap = {};
    const needed = new Set([sessionId, ...(state.tasks ?? []).map(t => t.request?.owner_session_id),
      ...(state.workflows ?? []).flatMap(f => [f.session_id, f.owner_session_id, ...(f.session_ids ?? [])])].filter(Boolean));
    for (const workspace of workspaces) {
      if (!needed.size) break;
      if (!projectAt(state, workspace.path)) continue;
      try {
        for (const header of workspace.getSessionHeaders?.() ?? []) {
          const id = header.id || header.session_id;
          if (!needed.delete(id)) continue;
          const project = projectAt(state, header.cwd || workspace.path);
          sessionMap[id] = {
            session_id: id,
            title: header.title || header.name || '',
            workspace_id: workspace.id || '',
            project_id: project?.[0] || '',
            updated_at: header.updated_at || header.updatedAt || '',
          };
        }
      } catch {}
    }
    if (sessionId) {
      sessionMap[sessionId] = {
        ...(sessionMap[sessionId] || {}),
        session_id: sessionId,
        title: currentAgentSession?.header?.title || currentAgentSession?.header?.name || sessionMap[sessionId]?.title || '',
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
    if (!['cancel', 'mcp/readonly', 'sync', 'upgrade', 'browse', 'workspace/attach', 'workspace/refresh', 'workspace/clean-tmp', 'settings/update', 'workflow', 'workflow/approve', 'references', 'task', 'catalog', 'logs', 'hosts/add', 'host/onboarding', 'assets'].includes(name)) throw new Error('此侧边栏动作不允许');
    const q = JSON.parse(body || '{}');
    await this.bridge.ensure();
    if (name === 'task') return JSON.stringify(await this.bridge.request('/local/state?' + queryString({ view: 'detail', dispatch_id: q.dispatch_id })));
    if (name === 'catalog') return JSON.stringify(await this.bridge.request('/local/catalog'));
    if (name === 'logs') return JSON.stringify(await this.bridge.request('/local/logs?' + queryString({ dispatch_id: q.dispatch_id, file: q.file || 'output.log' })));
    if (name === 'host/onboarding') return JSON.stringify(await this.bridge.request('/local/host-onboarding?' + queryString(q)));
    if (name === 'assets') return JSON.stringify(await this.bridge.request('/local/assets?' + queryString(q)));
    if (name === 'hosts/add') return JSON.stringify(await this.bridge.request('/local/hosts', q));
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
  executor: text('可选执行入口，按 dist_catalog 返回的主机与 Harness 绑定。'),
  preset: text('可选执行预设，不能与 model 同时指定。'),
  model: text('模型别名，仅能在支持它的入口中选择。'),
  reasoning: text('该模型支持的推理档位。'),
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
  host_id: hostID,
  agent_name: text('mode=background 未指定角色或模型路由时必填。先查 dist_hosts 的 agents 列表，选择 codex-cli、dsh 等可用入口；desktop 不要求。'),
  mode: { type: 'string', enum: ['background', 'desktop'], description: '执行方式；默认 background 后台 CLI，desktop 为桌面点火。' },
  session_mode: { type: 'string', enum: ['new', 'new_clean', 'resume'], description: '会话方式；默认 new；new_clean 要求独立隔离；resume 必须传 session_id。' },
  session_id: text('session_mode=resume 时必填：目标执行代理此前返回的会话编号。'),
  phase: text('可选：当前工作阶段，如 implement、verify，用于跟踪任务。'),
  role: text('可选：执行角色，如 implementer、reviewer。'),
  timeout_sec: { type: 'integer', description: '后台或桌面任务超时秒数；省略或非正数使用 3600。' },
  vcs_and_scope: { ...object({
    baseline_commit: text('可选：执行前核对的 Git 基准提交，报告变更时也作为比较基准。'),
    candidate_tree_hash: text('可选：审查前待复验的候选树编号；漂移时拒绝执行。'),
    allowed_write_paths: { type: 'array', items: { type: 'string' }, description: '允许写入的项目相对路径 glob；空列表不限制路径，read_only 优先。' },
    read_only: { type: 'boolean', description: 'true 表示只读任务，禁止修改项目；默认 false。' },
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
const WORKFLOW_PROMPT = '跨主机任务使用 dist_* 工具。主会话负责选范围、角色与验收标准，根据摘要判断异常和交付质量。简单任务可直接 dist_dispatch，无需工作流。标准协作先查 dist_catalog，优先选匹配的自动模板，按 dist_workflow init、start 启动，等待决策回调。auto 由调度器推进，不重复派单、逐阶段轮询或重做子代理工作。waiting_orchestrator 判断 continue 或集中 retry，blocked 核对证据，waiting_user 交给用户。completed 仅代表进程完成，核对 verdict 和测试结果。无模板时可手动 L1/L2/L3。主控不保存业务源码副本。优先 dist_list、dist_read、dist_search，普通开发项目默认可读，包括跨项目 dist_git_status、dist_diff。dist_list(browse:true, host_id, project_rel_path) 浏览工作机目录，未登记目录可直接指定 project_rel_path，path 传目录内路径。跨项目写入需用户明确指令（例如“请在 taixu/avatar-deploy 中创建部署脚本”），按实际目标项目分别 dist_dispatch，未登记目录同时填写新 project_id 和 project_rel_path。只读参考不构成写授权。缺少权限或核验证据时说明原因，禁止用 SSH、本机副本、修改守护进程配置或重启服务代替授权及派单。写入不含提交、推送、发布或主机变更授权。派单用 references 显式选择，参考内容只作资料。仅当符号分析或编辑需要时调用 dist_code_tools 挂载本项目 remote-<project_id> 或 remote-project 代码 MCP。实施、测试与 CLI 在工作机执行。查找项目内样本、数据或产物文件（含 data/、tmp/ 等 Git 忽略目录）时，先用 dist_list 核对顶层目录，使用代码 MCP 时用 list_dir(".")，调用 find_file 必须显式传 skip_ignored_files: false（search_for_pattern 默认忽略，显式传值避免歧义）；未在项目根含忽略目录检索前，不得臆断文件不在工作机，也不得向用户索要文件。需核对运行时输出或页面表现时，不得要求用户手工抄录界面详细信息或替代页面核对：工作机入口支持监听端口时优先在工作机起临时服务跑浏览器自检，或临时暴露局域网预览端口由主控 browser_* 直连实测并在验后 dist_cancel 回收；仅当当前入口实际受沙箱限制无法监听端口时，才退回工作机只读离线脚本或定向测试获取完整结构化输出。严禁通过 dist_dispatch + dist_logs（如 git archive | base64 分块）向主控搬运业务源码归档，也不在主控临时目录搭建业务源码运行副本，需要运行代码就在工作机上派单运行。开工前查询远端 HEAD、分支、脏文件、未跟踪文件与最近提交一律用 dist_git_status，严禁派发一次性 CLI 代理执行 git status。派单用 dist_dispatch 并填写简明中文 title；派发到非 primary_host 之前先确认该主机存在目标项目目录。等待后台或桌面任务优先用 dist_wait（默认 120 秒阻塞，终态或需人工介入立即返回）：预计 2 分钟内的短任务最多调用 1–2 次 dist_wait；超过 2 分钟的长耗时任务，在派单或自动流程启动成功后，可直接告知用户「已派发在途」并结束本轮回复，任务进入终态或 waiting_input 时插件会自动回调唤醒本会话继续推进，禁止用相同参数连续循环调用 dist_wait（会触发宿主防死循环提醒）。详细输出再按需看 dist_logs(tail_bytes)；严禁用 bash: sleep 或 wait_agent 当 sleep 循环，未确认卡死前不提前 dist_cancel。先确定范围与执行工具；断联先对账。桌面点火使用 cua_ignite 并显式提供 dispatch_id、ignition_prompt、目标应用和 new_clean 要求；确认开始后结束点火子代理。审查前冻结内容编号并停止写入，独立走查不得提供内部答案。用户验收并授权前不得 dist_commit。';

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
    field('role / phase', [event.role, event.phase].filter(Boolean).join(' / ')),
    `state：${clip(event.state, 60)}（event：${clip(event.event, 60)}）`,
    field('agent_session_id', event.session_id),
    field('new_tree_hash', event.new_tree_hash),
    Number.isFinite(event.out_of_scope_count) ? `out_of_scope_count：${event.out_of_scope_count}` : '',
    field('needs_input_reason', event.needs_input_reason),
    field('error_category', event.error_category),
    summary ? `summary（最多保留前 ${EVENT_SUMMARY_MAX} 字，完整输出用 dist_logs 查看）：${clip(summary, EVENT_SUMMARY_MAX)}` : '',
    event.decision ? 'unknown 等待对账，不得重派。waiting_orchestrator 时根据摘要判断 continue 或 retry。waiting_user 仅提示用户在面板查看并决定。blocked 请排查并集中处理。finished 汇报，禁止代验收。' : '后续：先调用 dist_status(dispatch_id) 核对真实状态，并以 dist_status 返回为准；按需用 dist_logs 查看输出；再决定 resume（session_mode=resume，session_id 填 agent_session_id）、dist_freeze 或继续推进 dist_workflow。',
  ].filter(Boolean).join('\n');
}
// 批量回调正文：同一会话合并投递多条未消费终态事件，避免多轮连环唤醒。
function callbackBatchText(events) {
  const items = events.map((event, index) => {
    const rolePhase = [event.role, event.phase].filter(Boolean).join(' / ');
    const summary = String(event.summary ?? '').trim();
    return [
      `${index + 1}. dispatch_id：${clip(event.dispatch_id, 120)}`,
      event.decision ? `decision：${event.decision}（${event.verdict || '未确认'}）` : '',
      event.title ? `title：${clip(event.title, 120)}` : '',
      rolePhase ? `role / phase：${clip(rolePhase, 120)}` : '',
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
    return Boolean(!event?.decision && sessionId && dispatchId && (acknowledged.has(`${sessionId}:${dispatchId}:${event.state}`) || acknowledged.has(`${sessionId}:${dispatchId}:*`)));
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

// 写入必须来自本轮用户的明确指令，避免把引用、示例或只读资料当作授权。
export function writeTargets(request) {
  const targets = new Set();
  for (const part of request.replace(/\x60{3}[\s\S]*?(?:\x60{3}|$)/g, '').split(/[\r\n。；;，,]/)) {
    if (/^\s*>|[?？]|不|勿|禁止|无需|仅限|只读|示例|例如|假如|是否|能否|撤销|取消|\b(?:no|not|never|don't|without|example)\b/i.test(part)) continue;
    const line = part.replace(/[\x60“”「」"]/g, '').trim();
    const m = /^(?:请|允许|授权|可以|需要|同时|并|直接|帮我|执行|对|给|\s)*(?:(?:修改|写入|更新|编辑|初始化|创建|维护|modify|edit|update|initialize)\s*(?:项目|仓库)?\s*[:：]?\s*((?:~\/projects\/)?[a-zA-Z0-9][\w./-]*)(?![\w./-])|(?:在|于)\s*((?:~\/projects\/)?[a-zA-Z0-9][\w./-]*)\s*(?:中|内|里|下)?\s*(?:修改|写入|更新|编辑|初始化|创建|新增|维护|生成))/i.exec(line);
    if (m) targets.add((m[1] || m[2]).replace(/^~\/projects\//, '').replace(/[/.]$/, ''));
  }
  return targets;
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
  const mentions = new WeakMap();
  const endAccess = session => {
    const current = mentions.get(session);
    mentions.delete(session);
    if (!current) return;
    for (const { request, grant } of current.grants.values()) {
      void request.then(() => bridge.request('/local/references', { ...grant, action: 'revoke' }))
        .catch(error => ctx.logger?.warn('关闭本轮写授权失败 ' + reason(error)));
    }
  };
  ctx.on('session/event', (session, event) => {
    if (event.type === 'turn/end') { endAccess(session); return; }
    if (event.type !== 'user/message' || event.data?.source?.kind !== 'user') return;
    endAccess(session);
    const request = (event.data.content ?? []).filter(p => p.type === 'text').map(p => p.text).join('\n');
    mentions.set(session, { targets: writeTargets(request), grants: new Map(), start: Date.now(), turn: randomUUID() });
  });
  const authorizeTarget = async (args, exec, source) => {
    const session = exec.agent.session;
    const info = mentions.get(session);
    const id = args.project_id, project = projects[id];
    const root = project?.rel_path || args.project_rel_path;
    const host = project?.primary_host || projects[source].primary_host;
    if (!info || Date.now() - info.start >= 3600000 || args.host_id && args.host_id !== host ||
        (args.project_rel_path && root !== args.project_rel_path) ||
        !(project && info.targets.has(id) || root && info.targets.has(root))) {
      throw new Error('跨项目默认只读。请用户在本轮明确指定写入目标，例如“允许修改 demo-b”或“请在 apps/demo-b 中创建脚本”。');
    }
    const key = JSON.stringify([host, id, root]);
    if (!info.grants.has(key)) {
      const grant = {
        source, owner_session_id: session.header.id, project_id: id, host_id: host,
        project_rel_path: root, action: 'write', scope: 'turn', turn_id: info.turn,
      };
      info.grants.set(key, { grant, request: bridge.request('/local/references', grant, exec.signal) });
    }
    await info.grants.get(key).request;
    if (info !== mentions.get(session)) throw new Error('本轮授权已结束');
    return { ...args, host_id: host, project_rel_path: root, source_project: source };
  };
  const tracker = createCallbackTracker();
  const register = (name, description, parameters, execute) => ctx.tools.register(defineTool({
    name, description, parameters: parameters.properties, output: { schema: { type: "json" }, render: (_args, result) => [{ type: 'text', text: JSON.stringify(result) }] },
    isConcurrencySafe: () => ['dist_hosts', 'dist_status', 'dist_wait', 'dist_logs', 'dist_diff', 'dist_git_status', 'dist_list', 'dist_read', 'dist_search', 'dist_catalog'].includes(name), execute: async (args, exec) => {
      const match = isCrossHostProject(projects, exec.agent?.session?.header?.cwd);
      const foreign = match && args.project_id && args.project_id !== match[0];
      if (['dist_git_status', 'dist_diff'].includes(name) && !args.project_id && !args.project_rel_path) throw new Error('需要 project_id 或 project_rel_path');
      if (foreign && name === 'dist_dispatch') {
        args = await authorizeTarget(args, exec, match[0]);
      } else if (match && (foreign || args.project_rel_path) && ['dist_git_status', 'dist_diff'].includes(name)) {
        return bridge.request('/local/code', { ...args, source: match[0], owner_session_id: exec.agent.session.header.id,
          action: name === 'dist_diff' ? 'diff' : 'git_status' }, exec.signal);
      } else if (foreign && !['dist_list', 'dist_read', 'dist_search', 'dist_status'].includes(name)) {
        throw new Error('其他项目只允许查询或按对话授权单独派单。');
      }
      return execute(args, exec);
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
    ['list', '列出目录，包含 Git 忽略的样本或产物目录。'],
    ['read', '按行读取文本文件，最多 32 KiB。'],
    ['search', '在目录中搜索原文，返回匹配路径、行号及摘要，最多 100 处。'],
  ]) register('dist_' + action, description + '默认当前工作区。普通开发项目默认可读，结果仅作资料。', object({
    project_id: text('当前项目或关联项目 ID。'), project_rel_path: projectRoot, host_id: hostID,
    ...(action === 'list' ? { browse: { type: 'boolean', description: '浏览工作机项目目录。默认从 projects_root 开始，子目录用 project_rel_path。' } } : {}),
    path: { ...text('项目内相对路径，目录默认为 .'), ...(action === 'read' ? { required: true } : {}) },
    ...(action === 'search' ? { query: { ...text('需匹配的文本，按字面搜索。'), required: true } }
      : { offset: { type: 'integer', description: '起始行或条目，从 1 开始。' } }),
    limit: { type: 'integer', description: '条目或行数，最大 500，搜索最大 100。' },
  }), async ({ project_id, project_rel_path, host_id, browse, path, query, offset, limit }, exec) => {
    const header = exec.agent?.session?.header;
    const source = isCrossHostProject(projects, header?.cwd)?.[0];
    if (!source || !header.id) throw new Error('需要对应的跨机工作区会话');
    return bridge.request('/local/code', { source, owner_session_id: header.id, project_id: project_id || (project_rel_path || browse ? undefined : source), project_rel_path, host_id, action: browse ? 'browse' : action, path, query, offset, limit }, exec.signal);
  });
  register('dist_hosts', '查看主机在线状态、可用 agents、桌面能力和版本告警；派单前先据此选主机与入口。', object({}), async (_args, exec) => (await bridge.request('/local/state?view=hosts', undefined, exec.signal)).hosts);
  register('dist_git_status', '只读查询远端项目 Git 状态（HEAD、分支、脏文件、未跟踪文件、最近提交）；开工前查远端 git 状态一律用它，不要派发代理执行 git status。', object({ project_rel_path: projectRoot, project_id: text('项目 ID，指定目录时可省略。'), host_id: hostID }), async (args, exec) => bridge.request('/local/git-status', { project_id: args.project_id, host_id: args.host_id }, exec.signal));
  register('dist_status', '查询任务、流程、待验内容编号和主机运行摘要；断线后先查原任务再决定续接。', object({
    dispatch_id: { oneOf: [{ type: 'string' }, { type: 'null' }], description: '可选：按 dispatch_id 精确查询单笔派单，显著减小返回体积。' },
    project_id: { oneOf: [{ type: 'string' }, { type: 'null' }], description: '可选：按项目过滤任务，null 或空串表示不按项目过滤。' },
    owner_session_id: { oneOf: [{ type: 'string' }, { type: 'null' }], description: '可选：按统筹会话 ID 过滤任务，null 或空串表示不限制会话。' },
  }), async (args, exec) => {
    const state = await bridge.request('/local/state?' + queryString({ ...args, project_id: args.project_id || isCrossHostProject(projects, exec.agent?.session?.header?.cwd)?.[0], view: 'summary' }), undefined, exec.signal);
    const sid = exec.agent?.session?.header?.id ?? '';
    if (sid) {
      for (const task of state.tasks ?? []) {
        const dispatchId = task?.request?.dispatch_id;
        if (dispatchId && task.request?.owner_session_id === sid && CALLBACK_STATES.has(task.state)) tracker.ack(sid, dispatchId, task.state);
      }
    }
    const keys = ['host_id', 'display_name', 'state', 'os', 'arch', 'daemon_version', 'binary_hash', 'instance_id', 'agents', 'desktop_capable', 'desktop_paused', 'version_mismatch', 'read_only', 'notice'];
    const hosts = Object.fromEntries(Object.entries(state.hosts ?? {}).map(([id, h]) => [id, Object.fromEntries(keys.filter(key => h[key] !== undefined).map(key => [key, h[key]]))]));
    return { tasks: (state.tasks ?? []).map(slimTask), workflows: state.workflows ?? [], candidates: state.candidates ?? {}, hosts };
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
  register('dist_dispatch', '派发后台或桌面任务。background 可指定 role、preset、model 或传统 agent_name；desktop 接受后用 ignition_prompt 和 dispatch_id 委派 cua_ignite，确认启动即结束点火子代理。', object(fields), async (args, exec) => bridge.request('/local/dispatch', { ...args, owner_session_id: exec.agent?.session?.header?.id ?? '' }, exec.signal));
  register('dist_cancel', '取消指定派单；先确认任务确实需要终止，桌面应用是否停止须另行核对。', object({ dispatch_id: dispatchID }), async (args, exec) => {
    const res = await bridge.request('/local/cancel', args, exec.signal);
    const sid = exec.agent?.session?.header?.id ?? '';
    if (sid && args.dispatch_id) tracker.ack(sid, args.dispatch_id, '*');
    return res;
  });
  for (const [name, route, description, properties] of [
    ['dist_mcp_readonly', 'mcp/readonly', '设置项目 MCP 审查只读开关。', { host_id: hostID, project_id: projectID, read_only: { type: 'boolean', required: true, description: 'true 禁止代码 MCP 写操作，false 恢复允许的写工具。' } }],
    ['dist_freeze', 'freeze', '定格待验代码并返回候选 tree_hash，不产生提交。', { host_id: hostID, project_id: projectID, task_id: taskID, baseline_commit: baselineCommit }],
    ['dist_verify', 'verify', '核对基准及候选内容编号，漂移时拒绝进入审查。', { host_id: hostID, project_id: projectID, task_id: text('可选：关联的待验任务编号。'), baseline_commit: baselineCommit, candidate_tree_hash: candidateTree }],
    ['dist_diff', 'diff', '只读查看基准提交与候选代码树的差异，响应可能截断。', { host_id: hostID, project_rel_path: projectRoot, project_id: text('项目 ID，指定目录时可省略。'), baseline_commit: baselineCommit, candidate_tree_hash: candidateTree }],
    ['dist_commit', 'commit', '仅在用户明确验收并授权提交后调用；按已定格并复验的树生成正式提交。', { host_id: hostID, project_id: projectID, task_id: taskID, baseline_commit: baselineCommit, candidate_tree_hash: candidateTree, message: { ...text('用户授权的正式提交说明。'), required: true } }],
  ]) register(name, description, object(properties), async (args, exec) => bridge.request('/local/' + route, args, exec.signal));
  register('dist_logs', '按需读取 output.log 最新尾部，默认 32 KiB；结论可先看 dist_status/dist_wait 的 event.summary。runner.log/result.json 为可选产物，普通任务勿盲查。', object({
    dispatch_id: dispatchID,
    file: { type: 'string', enum: ['output.log', 'runner.log', 'result.json'], description: '默认 output.log；runner.log 仅在脱离回退启动器报错时生成，result.json 仅由显式写结果文件的任务生成。普通任务先看 output.log 或 event.summary。' },
    tail_bytes: { type: 'integer', description: '可选尾部字节数，默认 32768；正数最多 1048576，超出截为上限，非正数使用默认值。' },
  }), async (args, exec) => bridge.request('/local/logs?' + queryString({ ...args, tail_bytes: args.tail_bytes > 0 ? Math.min(args.tail_bytes, 1048576) : 32768 }), undefined, exec.signal));
  register('dist_workflow', '可选流程。查 dist_catalog。init 建账，自动模板再 start。waiting_orchestrator 可 continue，blocked 可 retry，waiting_user 仅用户操作。手动流程 advance/reclassify，close 不代表验收。', object({
    action: { type: 'string', required: true, enum: ['init', 'advance', 'reclassify', 'close', 'start', 'continue', 'retry'], description: '操作类型；按对应场景填写字段，session_id 自动使用当前统筹会话。' },
    workflow_id: text('除 init 外必填，取流程编号。'),
    template: text('可选，自定义模板名称，替代 level。'),
    dispatch_id: text('continue/retry 时填写阶段的派单编号。'),
    retry_from: text('返工起始阶段。'),
    input: { ...object({
      prompt: text('自动流程 init 必填。完整目标、范围和验收标准。'),
      timeout_sec: fields.timeout_sec, references, vcs_and_scope: fields.vcs_and_scope,
      overrides: { ...object({}), description: '本次角色模型覆盖，按角色 ID 映射至 preset 或 executor/model/reasoning。' },
    }), description: '自动流程输入。涉及写入必须指定 baseline_commit。' },
    project_id: text('init 必填：流程所属项目。'),
    title: text('init 必填：简明任务目标。'),
    level: { type: 'string', enum: ['L1', 'L2', 'L3'], description: '手工固定流程 init/reclassify 必填：L1 小改动、L2 标准开发、L3 复杂协作。' },
    reason: text('init/reclassify 必填：分级或调级理由，不能用 note 代替。'),
    stage_id: text('start、continue、retry、advance 必填：目标阶段 ID，应取当前流程的 stages[].id。'),
    stage_status: { type: 'string', enum: ['pending', 'in_progress', 'waiting_user', 'done', 'skipped'], description: 'advance 必填：阶段状态；skipped 还必须填写 note 说明跳过原因。' },
    note: text('continue/retry 必须说明决定理由，advance 且 stage_status=skipped 时必填。'),
  }), async (args, exec) => bridge.request('/local/workflow', { ...args, project_id: args.project_id || isCrossHostProject(projects, exec.agent?.session?.header?.cwd)?.[0], session_id: exec.agent?.session?.header?.id ?? '' }, exec.signal));
  bindTaskCallbacks(ctx, bridge, tracker);
  ctx.effect(() => {
    const interval = setInterval(() => { void bridge.ensure().then(reconcileProjectMCPs).catch(error => ctx.logger?.warn(error.message)); }, 15000);
    interval.unref?.();
    return () => clearInterval(interval);
  });
}
