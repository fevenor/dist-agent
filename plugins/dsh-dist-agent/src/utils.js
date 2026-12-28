export function safeParseJSON(text, fallback = null) {
  try { return JSON.parse(text); } catch { return fallback; }
}

export function shortHash(hash, len = 8) {
  if (!hash) return '';
  const clean = String(hash).replace(/^sha256:/, '');
  return clean.slice(0, len);
}

// 提示文案规范化：压缩空白，用于判断两条提示是否重复。
export function normalizeMessage(text) {
  return String(text ?? '').replace(/\s+/g, ' ').trim();
}

// 两条文案相同或互相包含时视为重复；过短的片段不做包含判断，避免误吞有效提示。
export function sameMessage(a, b) {
  const x = normalizeMessage(a);
  const y = normalizeMessage(b);
  if (!x || !y) return false;
  if (x === y) return true;
  const [short, long] = x.length <= y.length ? [x, y] : [y, x];
  return short.length >= 6 && long.includes(short);
}

// 阶段对齐提示仅在有内容、且未在流程级或阶段级告警里出现过时展示，避免同一报错重复渲染。
export function stageHint(stage, shown = []) {
  const hint = normalizeMessage(stage?.reasoning_note) || normalizeMessage(stage?.alignment_note);
  if (!hint) return '';
  return shown.some(msg => sameMessage(hint, msg)) ? '' : hint;
}

export function formatDuration(startISO, endISO) {
  if (!startISO) return '';
  const start = Date.parse(startISO);
  if (Number.isNaN(start)) return '';
  const end = endISO ? Date.parse(endISO) : Date.now();
  const sec = Math.max(0, Math.floor(((Number.isNaN(end) ? Date.now() : end) - start) / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rem = sec % 60;
  if (min < 60) return `${min}m ${rem}s`;
  const hr = Math.floor(min / 60);
  return `${hr}h ${min % 60}m`;
}

export function sortTasks(tasks = []) {
  const priority = state => ['running', 'waiting_input', 'paused'].includes(state) ? 0 : 1;
  const timestamp = task => {
    const value = task?.started_at || task?.updated_at || task?.event?.started_at || '';
    const parsed = Date.parse(value);
    return Number.isNaN(parsed) ? 0 : parsed;
  };
  return [...tasks].sort((a, b) =>
    priority(a?.state) - priority(b?.state) ||
    timestamp(b) - timestamp(a) ||
    String(a?.request?.dispatch_id || '').localeCompare(String(b?.request?.dispatch_id || '')));
}

export function computeOverviewBadge({ hosts = [], tasks = [], classifyVersion = () => ({}) } = {}) {
  const unreachable = hosts.filter(host => host.state === 'unreachable').length;
  if (unreachable) return { kind: 'unreachable', count: unreachable };
  const upgradable = hosts.filter(host => host.host_id !== 'control-local' && classifyVersion(host).upgradable).length;
  if (upgradable) return { kind: 'upgradable', count: upgradable };
  const running = tasks.filter(task => task.state === 'running').length;
  if (running) return { kind: 'running', count: running };
  return null;
}

export function formatTaskStart(startISO, endISO, {
  running = false,
  locale = 'zh',
  now = new Date(),
} = {}) {
  if (!startISO) return '';
  const start = new Date(startISO);
  if (Number.isNaN(start.getTime())) return '';
  const sameDay = start.toDateString() === now.toDateString();
  const yesterday = new Date(now);
  yesterday.setDate(yesterday.getDate() - 1);
  const isYesterday = start.toDateString() === yesterday.toDateString();
  const dateLabel = locale === 'en'
    ? (sameDay ? 'Today' : isYesterday ? 'Yesterday' : start.toLocaleDateString('en', { month: 'short', day: 'numeric' }))
    : (sameDay ? '今天' : isYesterday ? '昨天' : `${start.getMonth() + 1}月${start.getDate()}日`);
  const clock = `${String(start.getHours()).padStart(2, '0')}:${String(start.getMinutes()).padStart(2, '0')}`;
  const label = locale === 'en' ? (running ? 'running' : 'duration') : (running ? '已运行' : '耗时');
  return `${dateLabel} ${clock} · ${label} ${formatDuration(startISO, running ? undefined : endISO)}`;
}

export function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return '';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export async function copyText(value) {
  const text = String(value ?? '');
  if (!text) return false;
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {}
  return false;
}

const CRON_BOUNDS = [
  { name: 'minute', min: 0, max: 59 },
  { name: 'hour', min: 0, max: 23 },
  { name: 'dom', min: 1, max: 31 },
  { name: 'month', min: 1, max: 12 },
  { name: 'dow', min: 0, max: 7 },
];

function parseCronField(field, min, max, isDow = false) {
  const values = new Set();
  const parts = field.split(',');
  if (!parts.length) return null;
  for (const raw of parts) {
    if (!raw) return null;
    const [rangePart, stepPart, extra] = raw.split('/');
    if (extra !== undefined) return null;
    let step = 1;
    if (stepPart !== undefined) {
      if (!/^\d+$/.test(stepPart)) return null;
      step = Number(stepPart);
      if (step <= 0) return null;
    }
    let start, end;
    if (rangePart === '*') {
      start = min;
      end = max;
    } else if (rangePart.includes('-')) {
      const [a, b, more] = rangePart.split('-');
      if (more !== undefined || !/^\d+$/.test(a) || !/^\d+$/.test(b)) return null;
      start = Number(a);
      end = Number(b);
      if (start > end || start < min || end > max) return null;
    } else {
      if (!/^\d+$/.test(rangePart)) return null;
      start = Number(rangePart);
      end = stepPart !== undefined ? max : start;
      if (start < min || start > max) return null;
    }
    for (let v = start; v <= end; v += step) {
      values.add(isDow && v === 7 ? 0 : v);
    }
  }
  return values.size ? values : null;
}

export function validateCron(expr) {
  const trimmed = String(expr ?? '').trim();
  if (!trimmed) return { valid: true, disabled: true, spec: null };
  const fields = trimmed.split(/\s+/);
  if (fields.length !== 5) return { valid: false, disabled: false, error: 'cronFields' };
  const parsed = [];
  for (let i = 0; i < 5; i++) {
    const b = CRON_BOUNDS[i];
    const set = parseCronField(fields[i], b.min, b.max, i === 4);
    if (!set) return { valid: false, disabled: false, error: 'cronSyntax' };
    parsed.push(set);
  }
  return { valid: true, disabled: false, spec: { fields, sets: parsed } };
}

export function nextCronRun(expr, fromDate = new Date()) {
  const check = validateCron(expr);
  if (!check.valid || check.disabled) return null;
  const [minutes, hours, doms, months, dows] = check.spec.sets;
  const domWild = check.spec.fields[2] === '*';
  const dowWild = check.spec.fields[4] === '*';
  const probe = new Date(fromDate.getTime());
  probe.setSeconds(0, 0);
  probe.setMinutes(probe.getMinutes() + 1);
  // Bounded 366-day scan keeps preview synchronous and fast in browser UI.
  for (let i = 0; i < 366 * 24 * 60; i++) {
    const mon = probe.getMonth() + 1;
    if (!months.has(mon)) {
      probe.setMonth(probe.getMonth() + 1, 1);
      probe.setHours(0, 0, 0, 0);
      continue;
    }
    const dom = probe.getDate();
    const dow = probe.getDay();
    const dayMatch = domWild && dowWild
      ? true
      : domWild ? dows.has(dow)
      : dowWild ? doms.has(dom)
      : doms.has(dom) || dows.has(dow);
    if (!dayMatch) {
      probe.setDate(probe.getDate() + 1);
      probe.setHours(0, 0, 0, 0);
      continue;
    }
    const hr = probe.getHours();
    if (!hours.has(hr)) {
      probe.setHours(hr + 1, 0, 0, 0);
      continue;
    }
    if (minutes.has(probe.getMinutes())) return probe;
    probe.setMinutes(probe.getMinutes() + 1);
  }
  return null;
}

// 流程归属判断：首发会话、归属会话或后续接力过的会话（session_ids）任一命中即视为当前会话的流程
export function workflowBelongsToSession(wf, sessionId) {
  if (!sessionId || !wf) return false;
  const joined = Array.isArray(wf.session_ids) ? wf.session_ids : [];
  return wf.session_id === sessionId || wf.owner_session_id === sessionId || joined.includes(sessionId);
}

export function resolveScope({ manualScope, sessionId, state }) {
  const tasks = state?.tasks ?? [];
  const workflows = state?.workflows ?? [];
  const cs = state?.current_session;
  const currentProjectId = cs?.project_id || '';
  const hasSessionActivity = cs?.has_activity ?? (
    Boolean(sessionId) && (
      tasks.some(t => t.request?.owner_session_id === sessionId) ||
      workflows.some(wf => workflowBelongsToSession(wf, sessionId))
    )
  );
  if (manualScope) {
    return { scope: manualScope, autoFallback: false, currentProjectId, hasSessionActivity };
  }
  if (!sessionId) {
    return { scope: currentProjectId ? 'workspace' : 'global', autoFallback: false, currentProjectId, hasSessionActivity: false };
  }
  // 存在明确 sessionId 时始终严格隔离到本会话，不再自动回退展示旧会话遗留在工作区里的编队/历史任务；看全工作区统一走「总览」Tab。
  return { scope: 'session', autoFallback: false, currentProjectId, hasSessionActivity };
}

export function platformKey(host) {
  if (!host?.os || !host?.arch) return '';
  const base = `${host.os}-${host.arch}`;
  return host.os === 'windows' ? `${base}.exe` : base;
}

export function classifyHostVersion(host, controlVersion, controlHash, release) {
  const pKey = platformKey(host);
  const pkg = release?.platforms?.[pKey];
  const currentVer = host?.daemon_version || 'dev';
  const currentHash = shortHash(host?.binary_hash);
  const targetVer = release?.version || controlVersion || 'dev';
  const targetHash = shortHash(pkg?.binary_hash || (pKey ? '' : controlHash));
  if (host?.host_id === 'control-local') {
    return { kind: 'latest', currentVer, currentHash, targetVer: controlVersion || targetVer, targetHash: controlHash || targetHash, pKey, upgradable: false };
  }
  if (host?.state === 'offline' || host?.state === 'unreachable') {
    return { kind: host.state, currentVer, currentHash, targetVer, targetHash, pKey, upgradable: false };
  }
  if (pkg && !pkg.ready) {
    return { kind: 'missing_pkg', currentVer, currentHash, targetVer, targetHash, pKey, upgradable: false };
  }
  if (pkg?.ready) {
    const hashDiff = targetHash && currentHash && targetHash !== currentHash;
    const verDiff = targetVer && currentVer !== targetVer;
    if (hashDiff || verDiff) {
      return { kind: 'upgradable', currentVer, currentHash, targetVer, targetHash, pKey, upgradable: true };
    }
    if (currentHash || targetHash) {
      return { kind: 'latest', currentVer, currentHash, targetVer, targetHash, pKey, upgradable: false };
    }
  }
  if (host?.version_mismatch || (controlHash && currentHash && controlHash !== currentHash)) {
    return { kind: 'mismatch', currentVer, currentHash, targetVer, targetHash, pKey, upgradable: Boolean(pkg?.ready) };
  }
  return { kind: 'latest', currentVer, currentHash, targetVer, targetHash, pKey, upgradable: false };
}

export function filterTasks({ tasks = [], workflows = [], scope, sessionId, currentProjectId }) {
  // 范围已收口为主 Tab：任务与流程的过滤规则由 scope 决定，不再有手动选择项目的入口。
  // 仅「当前工作区」按当前项目收窄任务与流程。
  const projectFilter = (scope === 'workspace' && currentProjectId) || '';
  const filteredTasks = tasks.filter(task => {
    // 任务始终按派单时的归属会话（request.owner_session_id）过滤
    if (scope === 'session' && sessionId && task.request?.owner_session_id !== sessionId) return false;
    if (scope === 'workspace' && projectFilter && task.request?.project_id !== projectFilter) return false;
    return true;
  });
  const filteredWorkflows = workflows.filter(wf => {
    if (scope === 'session' && sessionId && !workflowBelongsToSession(wf, sessionId)) return false;
    if (scope === 'workspace' && projectFilter && wf.project_id !== projectFilter) return false;
    return true;
  });
  // 上下文条展示当前会话所属的跨机工作区（会话范围下同样保留只读开关、定格条、tmp 与资产入口）；
  // 无会话（global）时不展示。任务与流程是否按项目收窄仍只取决于上面的 projectFilter。
  const contextProjectId = scope === 'global' ? '' : (currentProjectId || '');
  return { tasks: filteredTasks, workflows: filteredWorkflows, effectiveProjectId: contextProjectId };
}

// UUIDv7 的开头可能相同，保留末尾随机位。分组与操作始终使用完整编号。
export function shortSessionId(id, len = 8) {
  const bare = String(id || '').replace(/^session-/, '');
  if (bare.length <= len) return bare;
  if (/^[a-f\d]{8}-(?:[a-f\d]{4}-){3}[a-f\d]{12}$/i.test(bare)) {
    const half = Math.ceil(len / 2);
    return bare.slice(0, half) + '..' + bare.slice(half - len);
  }
  return bare.slice(0, len);
}

export const agentSessionId = task => task.event?.session_id || task.request?.session_id || '';
const activeTask = task => ['running', 'waiting_input', 'paused'].includes(task.state);
const startTime = task => Date.parse(task.started_at || task.event?.started_at || task.updated_at) || 0;

export function groupAgentSessions(tasks) {
  const groups = new Map();
  for (const task of tasks) {
    const req = task.request ?? {};
    const id = agentSessionId(task);
    const key = JSON.stringify([req.project_id, req.owner_session_id, id, id ? null : req.dispatch_id]);
    if (!groups.has(key)) groups.set(key, { key, id, tasks: [] });
    groups.get(key).tasks.push(task);
  }
  for (const group of groups.values()) {
    group.tasks.sort((a, b) => startTime(a) - startTime(b));
    group.latest = group.tasks.at(-1);
    group.active = group.tasks.findLast(activeTask);
    group.state = (group.active || group.latest).state || 'unknown';
    group.updated = Math.max(...group.tasks.map(task => Date.parse(task.updated_at) || startTime(task)));
  }
  return [...groups.values()].sort((a, b) => Number(!!b.active) - Number(!!a.active) || b.updated - a.updated);
}

export function formatSummaryPreview(text, t) {
  const plain = String(text || '').replace(/^\s*```[^\n]*$/gm, '').replace(/^\s*#{1,6}\s+/gm, '')
    .replace(/\*\*|__|`/g, '').replace(/\s+/g, ' ').trim();
  // 只收起空的 API 错误壳，保留有诊断价值的 message 与 request_id。
  return plain.replace(/\b(5\d\d)\s+\{\s*"type"\s*:\s*"api_error".*$/, (raw, code) => {
    const json = raw.slice(raw.indexOf('{'));
    if (!/^\{\s*"type"\s*:\s*"api_error"\s*(?:,\s*"request_id"\s*:\s*""\s*)?(?:,\s*"error"\s*:\s*\{\s*"type"\s*:\s*"api_error"\s*(?:,\s*"message"\s*:\s*""\s*)?\}?)?\}?…?$/.test(json)) return raw;
    return t ? t('tasks.upstream', { code }) : `上游服务返回 HTTP ${code} (api_error)`;
  });
}

// 平台标签 → 下载路由名：windows-amd64.exe 等发布包文件名去掉 .exe 后缀
export function platformRoute(platform) {
  return String(platform ?? '').replace(/\.exe$/, '');
}

// 平台标签 → 主控 onboarding 响应中的安装命令字段
export function platformCommandKey(platform) {
  if (platform === 'linux-amd64') return 'linux_cmd';
  if (platform === 'windows-amd64.exe') return 'windows_ps_cmd';
  if (platform === 'darwin-arm64' || platform === 'darwin-amd64') return 'macos_cmd';
  return '';
}

// 经 DSH 宿主鉴权路由直接下载对应平台安装包（由 Host 侧 bindReleaseDownloads 转发）
export function releaseDownloadUrl(platform) {
  return `/api/dist-agent/releases/${platformRoute(platform)}`;
}

// 统一预设结构：兼容数组 [{ id, label }] 与对象 { [id]: { label } }。
export function normalizePresets(raw) {
  if (!raw) return [];
  if (Array.isArray(raw)) {
    return raw
      .filter(item => item && (item.id || item.name))
      .map(item => ({ id: String(item.id || item.name), label: String(item.label || item.name || item.id) }));
  }
  if (typeof raw === 'object') {
    return Object.entries(raw).map(([id, cfg]) => ({
      id,
      label: String(cfg?.label || cfg?.name || id),
    }));
  }
  return [];
}

// 提取指定主机已上报的 Harness 能力列表（兼容 host.harnesses 与 state.harnesses）。
export function collectHostHarnesses(state, hostId) {
  const result = [];
  const seen = new Set();
  const push = (item, fallbackHost = '') => {
    if (!item || typeof item !== 'object') return;
    const hId = item.host_id || fallbackHost || '';
    if (hostId && hId && hId !== hostId) return;
    const name = item.name || item.harness || '';
    if (!name) return;
    const key = `${hId}::${name}`;
    if (seen.has(key)) return;
    seen.add(key);
    result.push({ ...item, name, host_id: hId });
  };
  const host = hostId ? state?.hosts?.[hostId] : null;
  if (Array.isArray(host?.harnesses)) {
    for (const item of host.harnesses) push(item, hostId);
  }
  const top = state?.harnesses;
  if (Array.isArray(top)) {
    for (const item of top) push(item, item?.host_id || '');
  } else if (top && typeof top === 'object') {
    for (const [k, v] of Object.entries(top)) {
      if (Array.isArray(v)) {
        for (const item of v) push(item, k);
      } else if (v && typeof v === 'object') {
        push({ name: v.name || k, ...v }, v.host_id || '');
      }
    }
  }
  return result;
}

export function decodeModelId(modelId) {
  const raw = String(modelId ?? '');
  if (!raw) return '';
  try { return decodeURIComponent(raw); } catch { return raw; }
}

// 展示名优选：同一模型在不同工具下有大小写或冗余差异时，优先保留含大写字母且更短清晰的展示名。
function pickBetterLabel(current, candidate) {
  const next = String(candidate ?? '').trim();
  if (!next) return current;
  if (!current) return next;
  const curUpper = /[A-Z]/.test(current);
  const nextUpper = /[A-Z]/.test(next);
  if (nextUpper !== curUpper) return nextUpper ? next : current;
  if (next.length !== current.length) return next.length < current.length ? next : current;
  return next.localeCompare(current) < 0 ? next : current;
}

export function formatModelLabel(modelId, label = '') {
  const decodedId = decodeModelId(modelId).trim();
  const cleanLabel = decodeModelId(label).trim();
  const source = cleanLabel && cleanLabel !== decodedId ? cleanLabel : decodedId;
  if (!source) return '';
  let name = source;
  let planTag = '';
  const slashIdx = source.lastIndexOf('/');
  if (slashIdx > 0 && slashIdx < source.length - 1) {
    const prefix = source.slice(0, slashIdx);
    name = source.slice(slashIdx + 1).trim();
    planTag = prefix.includes('coding-plan') ? 'coding' : prefix.includes('start-plan') ? 'start' : '';
  }
  const colonIdx = name.lastIndexOf(': ');
  if (colonIdx >= 0 && colonIdx + 2 < name.length) {
    name = name.slice(colonIdx + 2).trim();
  }
  return planTag ? `${name} · ${planTag}` : name;
}

export function dedupeModels(models = []) {
  const out = [];
  const byKey = new Map();
  const byLabel = new Map();
  for (const m of models) {
    if (!m) continue;
    const mid = typeof m === 'string' ? m : (m.id || m.model || '');
    if (!mid) continue;
    const rawLabel = (typeof m === 'object' && (m.label || m.name)) || mid;
    const cleaned = formatModelLabel(mid, rawLabel) || mid;
    const key = canonicalModelKey(mid);
    const labelKey = cleaned.toLowerCase();
    const hitIdx = byKey.has(key) ? byKey.get(key) : (labelKey && byLabel.has(labelKey) ? byLabel.get(labelKey) : undefined);
    if (hitIdx !== undefined) {
      const prev = out[hitIdx];
      const prevMid = typeof prev === 'string' ? prev : (prev.id || prev.model || '');
      const prevRaw = (typeof prev === 'object' && (prev.label || prev.name)) || prevMid;
      const prevCleaned = formatModelLabel(prevMid, prevRaw) || prevMid;
      const better = pickBetterLabel(prevCleaned, cleaned);
      if (typeof prev === 'object') {
        const nextObj = { ...prev };
        if (better !== prevCleaned) nextObj.label = better;
        if (typeof m === 'object') {
          if (!nextObj.reasoning_levels?.length && m.reasoning_levels?.length) nextObj.reasoning_levels = m.reasoning_levels;
          if (!nextObj.default_reasoning && m.default_reasoning) nextObj.default_reasoning = m.default_reasoning;
          if (!nextObj.is_default && m.is_default) nextObj.is_default = m.is_default;
        }
        out[hitIdx] = nextObj;
      } else if (better !== prevCleaned) {
        out[hitIdx] = better;
      }
      continue;
    }
    const idx = out.length;
    out.push(m);
    if (key) byKey.set(key, idx);
    if (labelKey) byLabel.set(labelKey, idx);
  }
  return out;
}

// 汇总全部在线/可用主机上的模型能力池（按主机+工具+模型与重复展示名去重）。
export function collectModelPool(state) {
  const entries = [];
  const seen = new Set();
  const addHarness = (harness, fallbackHost = '') => {
    if (!harness || harness.available === false) return;
    const hostId = harness.host_id || fallbackHost || '';
    const harnessName = harness.name || harness.harness || '';
    if (!harnessName) return;
    const models = dedupeModels(Array.isArray(harness.models) ? harness.models : []);
    for (const m of models) {
      if (!m) continue;
      const modelId = typeof m === 'string' ? m : (m.id || m.model || '');
      if (!modelId) continue;
      const key = `${hostId}::${harnessName}::${modelId}`;
      if (seen.has(key)) continue;
      seen.add(key);
      const levels = Array.isArray(m.reasoning_levels)
        ? m.reasoning_levels
        : (Array.isArray(m.reasoning) ? m.reasoning : []);
      const rawLabel = (typeof m === 'object' && (m.label || m.name)) || modelId;
      entries.push({
        key,
        host_id: hostId,
        harness: harnessName,
        driver: harness.driver || '',
        surface: harness.surface || 'cli',
        model: modelId,
        label: formatModelLabel(modelId, rawLabel),
        raw_label: rawLabel,
        provider: (typeof m === 'object' && m.provider) || '',
        reasoning_levels: levels,
        default_reasoning: (typeof m === 'object' && m.default_reasoning) || levels[0] || '',
      });
    }
  };
  for (const [hostId, host] of Object.entries(state?.hosts ?? {})) {
    if (Array.isArray(host?.harnesses)) {
      for (const hItem of host.harnesses) addHarness(hItem, hostId);
    }
  }
  const top = state?.harnesses;
  if (Array.isArray(top)) {
    for (const hItem of top) addHarness(hItem, hItem?.host_id || '');
  } else if (top && typeof top === 'object') {
    for (const [k, v] of Object.entries(top)) {
      if (Array.isArray(v)) {
        for (const hItem of v) addHarness(hItem, k);
      } else if (v && typeof v === 'object') {
        addHarness({ name: v.name || k, ...v }, v.host_id || '');
      }
    }
  }
  return entries;
}

// 为流程单步生成可选模型列表，优先按 surface 与所在主机排序。
export function modelOptionsForStage(state, stage, wf) {
  const pool = collectModelPool(state);
  const surface = stage?.surface || stage?.execution?.surface || '';
  const preferredHost = stage?.host_id || stage?.execution?.host_id || wf?.host_id || '';
  let list = surface ? pool.filter(item => item.surface === surface) : pool;
  if (!list.length) list = pool;
  return [...list].sort((a, b) => {
    const aHost = a.host_id === preferredHost ? 0 : 1;
    const bHost = b.host_id === preferredHost ? 0 : 1;
    return aHost - bHost
      || String(a.label).localeCompare(String(b.label))
      || String(a.harness).localeCompare(String(b.harness));
  });
}

// 计划单步模型下拉按「主机 · 工具」分组，首选主机所在组排在最前，避免上百项平铺。
export function groupModelOptions(options, preferredHost = '') {
  const groups = new Map();
  for (const opt of options) {
    const key = `${opt.host_id}::${opt.harness}`;
    if (!groups.has(key)) {
      groups.set(key, { key, host_id: opt.host_id, harness: opt.harness, preferred: Boolean(preferredHost) && opt.host_id === preferredHost, options: [] });
    }
    groups.get(key).options.push(opt);
  }
  return [...groups.values()].sort((a, b) => Number(b.preferred) - Number(a.preferred));
}

// 与 Go 端 CanonicalHarnessName 一致的工具名归一。
export function canonicalHarness(name) {
  const trimmed = String(name ?? '').trim();
  switch (trimmed.toLowerCase()) {
    case 'agy': return 'agy-cli';
    case 'codex': return 'codex-cli';
    default: return trimmed;
  }
}

const low = value => String(value ?? '').toLowerCase();

// 与 Go 端 CanonicalModelKey 一致：URL 解码、去掉「账号/套餐/」前缀并转小写，
// 同一模型在不同工具下的 ID 可能不同（zcode-cli 的 account%3A…/GLM-5.4 与 dsh 的 glm-5.4）。
export function canonicalModelKey(modelId) {
  let raw = String(modelId ?? '').trim();
  if (!raw) return '';
  try { raw = decodeURIComponent(raw); } catch { /* 非法转义保留原值 */ }
  const slashIdx = raw.lastIndexOf('/');
  if (slashIdx >= 0 && slashIdx < raw.length - 1) raw = raw.slice(slashIdx + 1);
  return raw.toLowerCase();
}

// 家族内去重后的具体模型清单（跨主机 / 工具按归一化 ID 合并），附可运行的工具，供岗位「具体模型」下拉使用。
export function distinctFamilyModels(family) {
  const out = [];
  const byKey = new Map();
  for (const entry of family?.models ?? []) {
    const key = canonicalModelKey(entry.model);
    if (!key) continue;
    let item = byKey.get(key);
    if (!item) {
      item = { key, label: '', harnesses: [], cliHarnesses: [], desktopHarnesses: [], hosts: [], levels: [], defaults: [] };
      byKey.set(key, item);
      out.push(item);
    }
    const label = formatModelLabel(entry.model, entry.label || entry.raw_label || key) || key;
    item.label = pickBetterLabel(item.label, label);
    const harness = canonicalHarness(entry.harness);
    const desktop = (entry.surface || 'cli') === 'desktop';
    for (const [list, value] of [
      [item.harnesses, harness], [item.cliHarnesses, desktop ? '' : harness], [item.desktopHarnesses, desktop ? harness : ''],
      [item.hosts, entry.host_id], ...entry.reasoning_levels.map(lvl => [item.levels, lvl]), [item.defaults, entry.default_reasoning],
    ]) {
      if (value && !list.includes(value)) list.push(value);
    }
  }
  return out.sort((a, b) => a.label.localeCompare(b.label) || a.key.localeCompare(b.key));
}

// 推断探测池条目所属的模型家族：provider 或模型 ID 含家族名才算。
// 同一工具常同时提供多个厂商的模型（codebuddy 上有 DeepSeek 也有 MiniMax），不能按「工具是哪个家族的默认载体」归类。
export function inferModelFamily(routing = {}, harness = '', modelId = '', provider = '') {
  const families = Object.keys(routing ?? {});
  const byProvider = provider && families.find(family => low(family) === low(provider));
  if (byProvider) return byProvider;
  const id = low(modelId);
  return families.find(family => id.includes(low(family))) || '';
}

// 模型家族清单：载体路由里的全部家族 + 探测池中推断出的家族，并汇总各家族在探测池里的模型、工具与思考档位。
export function collectModelFamilies(state, routing = {}) {
  const order = Object.keys(routing ?? {});
  const info = new Map();
  const ensure = family => {
    if (!info.has(family)) info.set(family, { family, models: [], harnesses: [], levels: [], defaults: [] });
    return info.get(family);
  };
  for (const family of order) ensure(family);
  const add = (entry, family) => {
    const item = ensure(family);
    // 工具名归一（agy → agy-cli、codex → codex-cli），与载体路由里的写法保持一致，方便下拉直接比对。
    const harness = canonicalHarness(entry.harness);
    item.models.push({ ...entry, harness });
    for (const [list, value] of [[item.harnesses, harness], [item.defaults, entry.default_reasoning], ...entry.reasoning_levels.map(lvl => [item.levels, lvl])]) {
      if (value && !list.includes(value)) list.push(value);
    }
    return harness;
  };
  for (const entry of collectModelPool(state)) {
    const family = inferModelFamily(routing, entry.harness, entry.model, entry.provider);
    if (family) add(entry, family);
  }
  const rank = family => {
    const index = order.indexOf(family);
    return index < 0 ? order.length : index;
  };
  // 探测池里有模型的家族排前面，其后按路由声明顺序。
  return [...info.values()].sort((a, b) =>
    Number(!a.models.length) - Number(!b.models.length) || rank(a.family) - rank(b.family) || a.family.localeCompare(b.family));
}

// 槽位对应的家族与具体模型：未选具体模型时 model 为 null（沿用家族默认，族内型号由探测顺序决定）。
export function familyModelByKey(families, target = {}) {
  const byFamily = families.find(item => item.family === target.model_family);
  const family = byFamily ?? families.find(item => item.models.some(entry => entry.model === target.model)) ?? null;
  if (!target.model) return { family, model: null };
  const key = canonicalModelKey(target.model);
  const model = distinctFamilyModels(family).find(item => item.key === key)
    // 配置里写了但探测池里没有的型号：保留为可选项，避免下拉丢值。
    ?? { key, label: target.model, harnesses: [], cliHarnesses: [], desktopHarnesses: [], hosts: [], levels: [], defaults: [], unprobed: true };
  return { family, model };
}

const FALLBACK_REASONING = ['minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

// 槽位可选思考档位：已选定具体模型且该模型在探测池中存在时，严格只返回该模型自身探测到的档位
// （若该模型为固定推理策略且未上报档位，返回空数组，绝不借用同家族其他模型或通用兜底表）。
// 仅在未选具体模型时汇总家族档位；仅在模型或家族完全未探测时才回退通用档位表。
export function reasoningOptionsForTarget(families, target = {}) {
  const { family, model } = familyModelByKey(families, target);
  const harness = low(canonicalHarness(target.harness));
  const inScope = entry => (!harness || low(canonicalHarness(entry.harness)) === harness)
    && (!model || canonicalModelKey(entry.model) === model.key);
  const scoped = (family?.models ?? []).filter(inScope);
  if (model && !model.unprobed && scoped.length > 0) {
    const levels = [];
    for (const entry of scoped) {
      for (const lvl of entry.reasoning_levels ?? []) if (lvl && !levels.includes(lvl)) levels.push(lvl);
    }
    if (!levels.length) return target.reasoning ? [target.reasoning] : [];
    if (target.reasoning && !levels.includes(target.reasoning)) levels.push(target.reasoning);
    return [...levels].sort((a, b) => (REASONING_RANK[a] ?? 99) - (REASONING_RANK[b] ?? 99));
  }
  const levels = [];
  for (const entry of scoped.length ? scoped : (family?.models ?? [])) {
    for (const lvl of entry.reasoning_levels ?? []) if (lvl && !levels.includes(lvl)) levels.push(lvl);
  }
  if (!levels.length) levels.push(...FALLBACK_REASONING);
  // 当前值不在候选里时仍保留为可选项（排在已知档位之后），避免受控下拉丢值。
  if (target.reasoning && !levels.includes(target.reasoning)) levels.push(target.reasoning);
  return [...levels].sort((a, b) => (REASONING_RANK[a] ?? 99) - (REASONING_RANK[b] ?? 99));
}

// 判定目标是否指向「已探测且内置固定推理策略（无可选档位）」的具体模型。
export function isFixedReasoningModel(families, target = {}) {
  const { family, model } = familyModelByKey(families, target);
  if (!model || model.unprobed) return false;
  const harness = low(canonicalHarness(target.harness));
  const scoped = (family?.models ?? []).filter(entry =>
    (!harness || low(canonicalHarness(entry.harness)) === harness)
    && canonicalModelKey(entry.model) === model.key);
  return scoped.length > 0 && scoped.every(entry => !Array.isArray(entry.reasoning_levels) || entry.reasoning_levels.length === 0);
}

// 槽位可选工具：选了具体模型时只列探测到该模型的工具，否则列该家族的全部工具；当前值始终保留。
export function harnessOptionsForTarget(families, target = {}) {
  const { family, model } = familyModelByKey(families, target);
  const pool = model ? [...model.cliHarnesses, ...model.desktopHarnesses] : (family?.harnesses ?? []);
  return [...new Set([...pool, ...(target.harness ? [target.harness] : [])])];
}

// 岗位可注入的全局 Skill：来自主控 global-sync 同步包（同步到工作机 synced/dev/skills），没有 dev 同步包时为空。
export function injectableSkills(state) {
  const files = state?.sync?.bundles?.dev?.files;
  if (!Array.isArray(files)) return [];
  const names = [];
  for (const file of files) {
    const matched = /^skills\/([^/]+)\/SKILL\.md$/.exec(String(file));
    if (matched && !names.includes(matched[1])) names.push(matched[1]);
  }
  return names.sort();
}

// 角色可屏蔽的工具原生能力（与 Worker runtime_env 识别的 block_native 键一致）。
export const BLOCK_NATIVE_OPTIONS = ['repo-context', 'memory', 'hooks', 'skills', 'mcp', 'default-roots'];

export const STANDARD_CLI_HARNESSES = ['codex-cli', 'agy-cli', 'zcode-cli', 'codebuddy', 'dsh'];
export const STANDARD_DESKTOP_HARNESSES = ['chatgpt-desktop', 'antigravity-app', 'zcode-desktop'];
export const ARCHETYPES = ['plan', 'interactive', 'execute', 'review', 'walkthrough'];
export const ISOLATIONS = ['standard', 'independent_ro', 'zero_spoiler'];

// 载体路由可选工具：内置标准清单在前，各主机探测到的工具名按 CLI / 桌面分列补充。
export function collectHarnessChoices(state) {
  const cli = [...STANDARD_CLI_HARNESSES];
  const desktop = [...STANDARD_DESKTOP_HARNESSES];
  for (const item of collectHostHarnesses(state)) {
    const name = canonicalHarness(item.name);
    const list = item.surface === 'desktop' ? desktop : cli;
    if (name && !list.includes(name)) list.push(name);
  }
  return { cli, desktop };
}

// 保存前的本地预检，与 Go 端 ValidateAgentsConfig 的硬性约束对齐，返回中文提示；空串表示可保存。
export function validateAgentsDraft(data, t = key => key) {
  for (const [id, preset] of Object.entries(data?.presets ?? {})) {
    const targets = [['default', preset.default], ...Object.entries(preset.slots ?? {})];
    if (!preset.default && targets.length === 1) return t('settings.presetEmpty', { id });
    for (const [slot, target] of targets) {
      if (target && !(target.model_family || target.model || target.harness)) return t('settings.presetTargetRequired', { id, slot });
    }
  }
  // 载体只按模型族配置：每个家族至少保留 cli 或 desktop 之一（与 Go 端 validateCarrier 一致）。
  for (const [family, carrier] of Object.entries(data?.model_routing ?? {})) {
    if (!carrier?.cli && !carrier?.desktop) return t('settings.routingEmpty', { family });
  }
  return '';
}

// 基础设置表单初值：取自主控 /local/state 的 settings（control.yaml 当前生效值）。
export function basicFromSettings(settings = {}) {
  return {
    sync_cron: settings.sync_cron ?? '',
    default_primary_host: settings.default_primary_host ?? '',
    default_mcp_backend: settings.default_mcp_backend ?? 'serena',
    no_progress_min: String(settings.no_progress_min ?? 0),
  };
}

const REASONING_RANK = { minimal: 0, low: 1, medium: 2, high: 3, xhigh: 4, max: 5 };

// 切换模型时按档位高低就近对齐目标模型支持的思考档位。
export function alignReasoningLevel(currentReasoning, supportedLevels = [], defaultReasoning = '') {
  const levels = Array.isArray(supportedLevels) ? supportedLevels.filter(Boolean) : [];
  if (!levels.length) return currentReasoning || defaultReasoning || '';
  if (currentReasoning && levels.includes(currentReasoning)) return currentReasoning;
  if (currentReasoning && Object.hasOwn(REASONING_RANK, currentReasoning)) {
    const targetRank = REASONING_RANK[currentReasoning];
    let best = '';
    let bestDist = Infinity;
    for (const lvl of levels) {
      if (!Object.hasOwn(REASONING_RANK, lvl)) continue;
      const dist = Math.abs(REASONING_RANK[lvl] - targetRank);
      if (dist < bestDist || (dist === bestDist && REASONING_RANK[lvl] < (REASONING_RANK[best] ?? Infinity))) {
        best = lvl;
        bestDist = dist;
      }
    }
    if (best) return best;
  }
  if (defaultReasoning && levels.includes(defaultReasoning)) return defaultReasoning;
  return levels[0];
}

// 与 Go 端 NormalizeArchetype 一致：归一为标准 5 类岗位类型。
export function normalizeArchetype(value) {
  return low(value).trim();
}

export const WORKFLOW_TEMPLATE_ORDER = ['l1-quick', 'l2-standard', 'l3-full'];
export const DEFAULT_PREVIEW_TEMPLATE = 'l2-standard';

// 模板清单：内置 L1 / L2 / L3 在前，自定义模板按 ID 排序在后。
export function workflowTemplateList(source) {
  const templates = source?.workflow_previews && Object.keys(source.workflow_previews).length
    ? source.workflow_previews
    : (source?.workflow_templates ?? (source && typeof source === 'object' && !('hosts' in source) ? source : {}));
  const rank = id => {
    const index = WORKFLOW_TEMPLATE_ORDER.indexOf(id);
    return index < 0 ? WORKFLOW_TEMPLATE_ORDER.length : index;
  };
  return Object.keys(templates)
    .sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
    .map(id => ({ id, label: templates[id]?.label || id, max_fix_rounds: templates[id]?.max_fix_rounds ?? 0 }));
}
