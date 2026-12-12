export function safeParseJSON(text, fallback = null) {
  try { return JSON.parse(text); } catch { return fallback; }
}

export function shortHash(hash, len = 8) {
  if (!hash) return '';
  const clean = String(hash).replace(/^sha256:/, '');
  return clean.slice(0, len);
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
  if (!hasSessionActivity && currentProjectId) {
    return { scope: 'workspace', autoFallback: true, currentProjectId, hasSessionActivity: false };
  }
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
