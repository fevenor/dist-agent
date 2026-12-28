import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import {
  classifyHostVersion,
  computeOverviewBadge,
  filterTasks,
  shortSessionId, groupAgentSessions, formatSummaryPreview,
  sortTasks,
  nextCronRun,
  resolveScope,
  validateCron,
} from '../src/utils.js';
import { apply as applyClient } from '../src/client.js';

test('task sorting and overview badge follow agreed priority rules', () => {
  const tasks = [
    { state: 'completed', started_at: '2026-12-10T12:00:00Z', request: { dispatch_id: 'done' } },
    { state: 'running', started_at: '2026-12-10T08:00:00Z', request: { dispatch_id: 'running' } },
    { state: 'waiting_input', started_at: '2026-12-10T09:00:00Z', request: { dispatch_id: 'waiting' } },
  ];
  assert.deepEqual(sortTasks(tasks).map(x => x.request.dispatch_id), ['waiting', 'running', 'done']);
  const version = host => ({ upgradable: host.host_id === 'worker' });
  assert.deepEqual(computeOverviewBadge({
    hosts: [{ host_id: 'worker', state: 'unreachable' }],
    tasks,
    classifyVersion: version,
  }), { kind: 'unreachable', count: 1 });
  assert.deepEqual(computeOverviewBadge({
    hosts: [{ host_id: 'worker', state: 'online' }],
    tasks,
    classifyVersion: version,
  }), { kind: 'upgradable', count: 1 });
  assert.equal(computeOverviewBadge({ hosts: [], tasks: [] }), null);
});

test('validateCron and nextCronRun handle standard 5-field expressions and empty disable', () => {
  assert.deepEqual(validateCron(''), { valid: true, disabled: true, spec: null });
  assert.equal(validateCron('0 9,21 * * *').valid, true);
  assert.equal(validateCron('*/15 8-18 * * 1-5').valid, true);
  assert.equal(validateCron('0 9 * *').valid, false);
  assert.equal(validateCron('60 9 * * *').valid, false);
  assert.equal(validateCron('@daily').valid, false);

  const base = new Date('2026-12-08T08:30:00');
  const next = nextCronRun('0 9,21 * * *', base);
  assert.ok(next instanceof Date);
  assert.equal(next.getHours(), 9);
  assert.equal(next.getMinutes(), 0);

  const afterMorning = nextCronRun('0 9,21 * * *', new Date('2026-12-08T09:00:00'));
  assert.equal(afterMorning.getHours(), 21);
});

test('classifyHostVersion detects binary hash upgrades, missing packages, and up-to-date hosts', () => {
  const release = {
    version: 'dev',
    platforms: {
      'linux-amd64': { ready: true, binary_hash: 'aaaa1111' },
      'darwin-arm64': { ready: false },
    },
  };
  assert.equal(
    classifyHostVersion({ state: 'online', os: 'linux', arch: 'amd64', daemon_version: 'dev', binary_hash: 'aaaa1111' }, 'dev', 'aaaa1111', release).kind,
    'latest',
  );
  const up = classifyHostVersion({ state: 'online', os: 'linux', arch: 'amd64', daemon_version: 'dev', binary_hash: 'bbbb2222' }, 'dev', 'aaaa1111', release);
  assert.equal(up.kind, 'upgradable');
  assert.equal(up.upgradable, true);

  assert.equal(
    classifyHostVersion({ state: 'online', os: 'darwin', arch: 'arm64', daemon_version: 'dev', binary_hash: 'cccc3333' }, 'dev', 'aaaa1111', release).kind,
    'missing_pkg',
  );
  assert.equal(
    classifyHostVersion({ state: 'unreachable', os: 'linux', arch: 'amd64' }, 'dev', 'aaaa1111', release).kind,
    'unreachable',
  );
});

test('resolveScope keeps new empty sessions strictly isolated to session scope', () => {
  const state = {
    current_session: { session_id: 's-new', project_id: 'pdf-text-layer', has_activity: false },
    tasks: [
      { request: { dispatch_id: 'd1', owner_session_id: 's-old', project_id: 'pdf-text-layer' } },
      { request: { dispatch_id: 'd2', owner_session_id: 's-other', project_id: 'kw05' } },
    ],
    workflows: [
      { workflow_id: 'w1', session_id: 's-old', project_id: 'pdf-text-layer' },
    ],
  };

  const resolved = resolveScope({ manualScope: '', sessionId: 's-new', state });
  assert.equal(resolved.scope, 'session');
  assert.equal(resolved.autoFallback, false);
  assert.equal(resolved.currentProjectId, 'pdf-text-layer');

  const filtered = filterTasks({
    tasks: state.tasks,
    workflows: state.workflows,
    scope: resolved.scope,
    sessionId: 's-new',
    currentProjectId: resolved.currentProjectId,
  });
  assert.deepEqual(filtered.tasks, []);
  assert.deepEqual(filtered.workflows, []);
  assert.equal(filtered.effectiveProjectId, 'pdf-text-layer');

  const activeSessionState = {
    ...state,
    current_session: { session_id: 's-old', project_id: 'pdf-text-layer', has_activity: true },
  };
  const resolvedActive = resolveScope({ manualScope: '', sessionId: 's-old', state: activeSessionState });
  assert.equal(resolvedActive.scope, 'session');
  assert.equal(resolvedActive.autoFallback, false);
});

test('applyClient registers directoryFlow holes and shell.overlay when host services are present, and disposes cleanly', async () => {
  const slots = [];
  const tabTypes = [];
  const disposers = [];

  function runEffectResult(res) {
    if (res && typeof res.next === 'function') {
      const items = [...res];
      return () => { for (const d of items.reverse()) if (typeof d === 'function') d(); };
    }
    return res;
  }

  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: {
      register(_ns, dictionaries) {
        assert.equal(dictionaries.zh.title, '跨机协作');
        return () => {};
      },
      bind() { return key => key; },
    },
    remote: { $mount: async () => async () => {}, distAgent: { state: async () => ({ ok: true, value: '{}' }) } },
    uiWorkspace: {
      listDirectory: async () => ({ path: '/', home: '/', crumbs: [], entries: [] }),
      createDirectory: async () => '/new',
      openWorkspace: async () => {},
    },
    effect(fn) { disposers.push(fn()); },
    sidebarRightTabs: {
      register(def) {
        tabTypes.push(def);
        return () => { tabTypes.splice(tabTypes.indexOf(def), 1); };
      },
    },
    slots: {
      entries: () => [],
      inject(_slot, fn) { disposers.push(runEffectResult(fn())); },
      register(options, component) {
        const entry = { ...options, component };
        slots.push(entry);
        return () => {
          const idx = slots.indexOf(entry);
          if (idx >= 0) slots.splice(idx, 1);
        };
      },
    },
  };

  await applyClient(ctx);
  const names = slots.map(s => s.name);
  assert.ok(names.includes('shell.overlay'));
  assert.ok(names.includes('conversation.view'));
  assert.ok(names.includes('sidebar.right.pane.tab'));
  assert.ok(names.includes('sidebar.right.pane.tab.title'));
  assert.ok(names.includes('conversation.hero.workspace.directoryFlow'));
  assert.ok(names.includes('sidebar.workspaces.directoryFlow'));
  assert.ok(names.includes('workspace.picker.directoryFlow'));
  assert.equal(tabTypes.length, 1);

  for (const dispose of disposers.reverse()) {
    if (typeof dispose === 'function') await dispose();
  }
  assert.equal(slots.length, 0);
  assert.equal(tabTypes.length, 0);
});

test('overview badge reports running tasks and keeps unreachable above upgradable and running', () => {
  const release = { version: 'v1', platforms: { 'linux-amd64': { ready: true, binary_hash: 'aaaa1111' } } };
  const classifyVersion = host => classifyHostVersion(host, 'v1', 'aaaa1111', release);
  const online = { host_id: 'worker', state: 'online', os: 'linux', arch: 'amd64', daemon_version: 'dev', binary_hash: 'bbbb2222' };
  const tasks = [{ state: 'running' }, { state: 'running' }, { state: 'completed' }];
  assert.deepEqual(computeOverviewBadge({ hosts: [], tasks }), { kind: 'running', count: 2 });
  assert.deepEqual(computeOverviewBadge({ hosts: [online], tasks, classifyVersion }), { kind: 'upgradable', count: 1 });
  assert.deepEqual(computeOverviewBadge({ hosts: [{ ...online, state: 'unreachable' }], tasks, classifyVersion }), { kind: 'unreachable', count: 1 });
  // control-local 与离线主机不产生可升级角标
  assert.deepEqual(computeOverviewBadge({ hosts: [{ ...online, host_id: 'control-local' }], tasks: [], classifyVersion }), null);
  assert.deepEqual(computeOverviewBadge({ hosts: [{ ...online, state: 'offline' }], tasks: [], classifyVersion }), null);
});

test('workflow ownership matches session_ids while tasks keep filtering by owner_session_id', () => {
  const tasks = [
    { request: { dispatch_id: 'd-now', owner_session_id: 's-now', project_id: 'demo' } },
    { request: { dispatch_id: 'd-old', owner_session_id: 's-old', project_id: 'demo' } },
    { request: { dispatch_id: 'd-free', project_id: 'demo' } },
  ];
  const workflows = [
    { workflow_id: 'wf-created', project_id: 'demo', session_id: 's-old', owner_session_id: 's-old' },
    { workflow_id: 'wf-joined', project_id: 'demo', session_id: 's-old', owner_session_id: 's-old', session_ids: ['s-old', 's-now'] },
    { workflow_id: 'wf-other', project_id: 'demo', session_id: 's-other', owner_session_id: 's-other', session_ids: ['s-x'] },
  ];
  // 未提供 current_session.has_activity 时，由 session_ids 推导出当前会话已有流程活动，不再回退到工作区
  const state = { tasks, workflows, current_session: { session_id: 's-now', project_id: 'demo' } };
  const resolved = resolveScope({ manualScope: '', sessionId: 's-now', state });
  assert.equal(resolved.scope, 'session');
  assert.equal(resolved.hasSessionActivity, true);
  assert.equal(resolved.autoFallback, false);
  const filtered = filterTasks({ tasks, workflows, scope: resolved.scope, sessionId: 's-now', currentProjectId: resolved.currentProjectId });
  assert.deepEqual(filtered.tasks.map(x => x.request.dispatch_id), ['d-now']);
  assert.deepEqual(filtered.workflows.map(x => x.workflow_id), ['wf-joined']);
  // 首发会话与归属会话仍然匹配；其它会话不会被不相干的 session_ids 命中
  const owner = filterTasks({ tasks, workflows, scope: 'session', sessionId: 's-old', currentProjectId: 'demo' });
  assert.deepEqual(owner.workflows.map(x => x.workflow_id), ['wf-created', 'wf-joined']);
  assert.deepEqual(owner.tasks.map(x => x.request.dispatch_id), ['d-old']);
  assert.deepEqual(filterTasks({ tasks, workflows, scope: 'session', sessionId: 's-other', currentProjectId: '' }).workflows.map(x => x.workflow_id), ['wf-other']);
  assert.deepEqual(filterTasks({ tasks, workflows, scope: 'session', sessionId: 's-zzz', currentProjectId: '' }), { tasks: [], workflows: [], effectiveProjectId: '' });
  // 工作区范围按当前项目过滤，不再叠加已移除的手动项目选择
  const workspace = filterTasks({ tasks, workflows, scope: 'workspace', sessionId: 's-now', currentProjectId: 'demo' });
  assert.deepEqual(workspace.workflows.map(x => x.workflow_id), ['wf-created', 'wf-joined', 'wf-other']);
  assert.deepEqual(workspace.tasks.map(x => x.request.dispatch_id), ['d-now', 'd-old', 'd-free']);
  assert.equal(workspace.effectiveProjectId, 'demo');
  const global = filterTasks({ tasks, workflows, scope: 'global', sessionId: '', currentProjectId: '' });
  assert.equal(global.tasks.length, 3);
  assert.equal(global.workflows.length, 3);
  assert.equal(global.effectiveProjectId, '');
  // 会话范围下任务与流程仍按会话收窄，但上下文条展示当前会话所属的工作区（不随范围消失）
  assert.equal(filtered.effectiveProjectId, 'demo');
  assert.equal(owner.effectiveProjectId, 'demo');
  // 无会话（全局）时不展示上下文条；会话不在跨机工作区内时同样为空
  assert.equal(global.effectiveProjectId, '');
  assert.equal(filterTasks({ tasks, workflows, scope: 'session', sessionId: 's-now', currentProjectId: '' }).effectiveProjectId, '');
  // 即使 has_activity=false，存在明确 sessionId 时也保持会话严格隔离，不回退带入旧会话编队
  const idle = resolveScope({ manualScope: '', sessionId: 's-now', state: { ...state, current_session: { session_id: 's-now', project_id: 'demo', has_activity: false } } });
  assert.equal(idle.scope, 'session');
  assert.equal(idle.autoFallback, false);
});

test('shortSessionId strips the fixed session- prefix before taking the short hash', () => {
  // DSH 会话 ID 固定以 session- 开头：直接截前 8 位只会得到前缀
  assert.equal(shortSessionId('session-0f58688e-d550-4d32-8456-e4f47a511e56'), '0f58..1e56');
  assert.equal(shortSessionId('session-a649a3c1-cbe5-45ee-b91c-75493b736f0e'), 'a649..6f0e');
  // 非 session- 形态的标识保持原样截取；过短则完整返回
  assert.equal(shortSessionId('01a25d79-54de-73d0'), '01a25d79');
  assert.equal(shortSessionId('abcdef', 8), 'abcdef');
  assert.equal(shortSessionId('', 8), '');
  assert.equal(shortSessionId(undefined), '');
  assert.notEqual(shortSessionId('session-0f58688e-d550'), shortSessionId('session-a649a3c1-cbe5'));
});

test('client.js renders through views.js and leaves no scope switcher or superseded inline components behind', async () => {
  const source = await readFile(new URL('../src/client.js', import.meta.url), 'utf8');
  assert.match(source, /from '\.\/views\.js'/);
  for (const component of ['PanelHeader', 'MainTabBar', 'WorkspaceContextBar', 'WorkflowCard', 'Formation', 'WorkflowDecision', 'LogDrawer',
    'OverviewTaskTreeSection', 'OverviewHostsSection', 'OverviewAssetsSection', 'SettingsView']) {
    assert.match(source, new RegExp(`\\bh\\(${component},`), component);
  }
  assert.doesNotMatch(source, /\bReferences\b/);
  assert.doesNotMatch(source, /\bOverviewWorkflowsSection\b/);
  // 设置 Tab 只保留轻量热配置 SettingsView；旧版重型四层 YAML 编辑台不得回潮
  assert.doesNotMatch(source, /\b(SettingsEditor|settings-editor)\b/);
  // Scope Switcher 及其残留状态已删除
  assert.doesNotMatch(source, /\b(selectedProject|setSelectedProject|setManualScope|manualScope|projectIds|projectMenuOpen|projectMenuRef)\b/);
  assert.doesNotMatch(source, /scope\.(session|workspace|global)['"`]/);
  // 自动回退横幅与唯一的总览角标来源保留
  assert.match(source, /scope\.autoFallbackHint/);
  assert.match(source, /const overviewBadge = computeOverviewBadge\(/);
  assert.match(source, /workflowMap: workflowsById/);
  assert.match(source, /openModal\(\{ type: 'assets', projectId: effectiveProjectId, initialTab \}\)/);
  assert.match(source, /openModal\(\{ type: 'assets', projectId: '', initialTab: 'skills' \}\)/);
  assert.match(source, /async function loadLogs\(dispatchId, file = 'output\.log', timeMeta = ''\)/);
  // 被 views.js 取代的旧内联展示组件不再重复定义
  assert.doesNotMatch(source, /function (Badge|WorkflowCard|TaskCard|toneForTask|toneForHost|toneForLevel|workflowStageLabel)\b/);
  // Remote 接口保持不变
  assert.match(source, /export const inject = \['remote', 'slots', 'locale'\];/);
  assert.match(source, /export async function apply\(ctx\)/);
  assert.match(source, /export function unwrapRemote\(result\)/);
});

test('session grouping uses full IDs, chronological history and separate unassigned tasks', () => {
  const id = 'session-01928374-1111-7111-8111-12345678aaaa';
  const other = id.replace('aaaa', 'bbbb');
  assert.notEqual(shortSessionId(id), shortSessionId(other));
  const tasks = [3, 2, 1, 4, 5].map(n => ({
    started_at: `2026-12-01T10:0${n}:00Z`, state: n === 1 ? 'paused' : 'completed',
    request: { dispatch_id: String(n), session_id: n < 3 ? id : undefined },
    event: { session_id: n === 2 ? other : n === 3 ? id : undefined },
  }));
  const groups = groupAgentSessions(tasks);
  assert.equal(groups.length, 4);
  assert.equal(groups[0].id, id);
  assert.equal(groups[0].state, 'paused');
  assert.deepEqual(groups[0].tasks.map(task => task.request.dispatch_id), ['1', '3']);
  assert.equal(groups[0].latest, tasks[0]);
  assert.equal(groups.filter(g => !g.id).length, 2);
});

test('summary previews strip Markdown while preserving real diagnostics', () => {
  assert.equal(formatSummaryPreview('### **结论**\n```js\nconst x = 2\n```'), '结论 const x = 2');
  assert.equal(formatSummaryPreview('522 {"type":"api_error","request_id":"","error":{"type":"api_error","message":""'), '上游服务返回 HTTP 522 (api_error)');
  assert.match(formatSummaryPreview('522 {"type":"api_error","request_id":"useful"}'), /useful/);
});
