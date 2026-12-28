import test from 'node:test';
import assert from 'node:assert/strict';
import React from 'react';
import zh from '../locale/zh.json' with { type: 'json' };
import {
  alignReasoningLevel,
  basicFromSettings,
  canonicalHarness,
  canonicalModelKey,
  classifyHostVersion,
  collectHarnessChoices,
  collectModelFamilies,
  collectModelPool,
  computeOverviewBadge,
  dedupeModels,
  distinctFamilyModels,
  formatModelLabel,
  groupAgentSessions,
  harnessOptionsForTarget,
  inferModelFamily,
  injectableSkills,
  normalizePresets,
  reasoningOptionsForTarget,
  stageHint,
  validateAgentsDraft,
  workflowTemplateList,
} from '../src/utils.js';
import en from '../locale/en.json' with { type: 'json' };
import * as views from '../src/views.js';
import { Formation, WorkflowDecision, formatTimelineRange, formationRows, TIMELINE_WINDOW_MS } from '../src/formation.js';
import { AddHostModal, AssetsModal } from '../src/modals.js';
import { apply as applyClient } from '../src/client.js';

const h = React.createElement;
const settle = () => new Promise(resolve => setTimeout(resolve, 0));

// 以真实 zh 文案构造 t：顺带校验被测组件引用的 locale key 均已存在
const makeT = (dict = zh.ui) => (key, params = {}) => {
  assert.ok(key in dict, `locale 缺少 key: ${key}`);
  return String(dict[key]).replace(/\{(\w+)\}/g, (_, name) => params?.[name] ?? '');
};

// 无 DOM 环境下的极简渲染器：不依赖 react-dom，按深度优先顺序复用组件实例的 hook 槽位，
// 支持 useState / useRef / useMemo / useCallback / useEffect（flush 执行副作用，unmount 执行清理）。
function createRenderer() {
  const internals = React.__SECRET_INTERNALS_DO_NOT_USE_OR_YOU_WILL_BE_FIRED;
  const sameDeps = (a, b) => Boolean(a && b) && a.length === b.length && a.every((v, i) => Object.is(v, b[i]));
  let previous = [];
  let instances = [];
  let cursor = 0;
  let current = null;
  let pending = [];
  const effectHooks = new Set();
  const useHook = create => {
    const hook = current.hooks[current.index] ?? create();
    current.hooks[current.index] = hook;
    current.index += 1;
    return hook;
  };
  const dispatcher = {
    useState(init) {
      const hook = useHook(() => ({ value: typeof init === 'function' ? init() : init }));
      return [hook.value, next => { hook.value = typeof next === 'function' ? next(hook.value) : next; }];
    },
    useRef(init) { return useHook(() => ({ current: init })); },
    useMemo(fn, deps) {
      const hook = useHook(() => ({}));
      if (!sameDeps(hook.deps, deps)) { hook.value = fn(); hook.deps = deps; }
      return hook.value;
    },
    useCallback(fn, deps) { return dispatcher.useMemo(() => fn, deps); },
    useEffect(fn, deps) {
      const hook = useHook(() => ({}));
      if (!sameDeps(hook.deps, deps)) { hook.deps = deps; pending.push({ hook, fn }); }
    },
  };
  function callComponent(element) {
    const reused = previous[cursor];
    const instance = reused && reused.type === element.type ? reused : { type: element.type, hooks: [] };
    cursor += 1;
    instance.index = 0;
    instances.push(instance);
    const savedCurrent = current;
    const savedDispatcher = internals.ReactCurrentDispatcher.current;
    current = instance;
    internals.ReactCurrentDispatcher.current = dispatcher;
    try { return instance.type(element.props); } finally {
      internals.ReactCurrentDispatcher.current = savedDispatcher;
      current = savedCurrent;
    }
  }
  function visit(node) {
    if (node == null || typeof node === 'boolean') return [];
    if (typeof node === 'string' || typeof node === 'number') return [{ kind: 'text', text: String(node) }];
    if (Array.isArray(node)) {
      const keys = node.filter(el => React.isValidElement(el) && el.key != null).map(el => el.key);
      assert.equal(new Set(keys).size, keys.length, '相邻组件不能复用 key，刷新会残留旧节点');
      return node.flatMap(visit);
    }
    if (node.type === React.Fragment) return visit(node.props.children);
    if (typeof node.type === 'function') return visit(callComponent(node));
    return [{ kind: 'el', type: node.type, props: node.props ?? {}, children: visit(node.props?.children) }];
  }
  return {
    render(element) {
      previous = instances; instances = []; cursor = 0;
      return visit(element);
    },
    flush() {
      const due = pending; pending = [];
      for (const { hook, fn } of due) {
        if (typeof hook.cleanup === 'function') hook.cleanup();
        hook.cleanup = fn();
        effectHooks.add(hook);
      }
    },
    unmount() {
      for (const hook of effectHooks) if (typeof hook.cleanup === 'function') hook.cleanup();
      effectHooks.clear(); previous = []; instances = [];
    },
  };
}

const isEl = node => node?.kind === 'el';
const hasClass = (node, name) => isEl(node) && String(node.props.className ?? '').split(/\s+/).includes(name);
const isButton = node => isEl(node) && node.type === 'button';
function findAll(nodes, pred) {
  const found = [];
  for (const node of nodes) {
    if (!isEl(node)) continue;
    if (pred(node)) found.push(node);
    found.push(...findAll(node.children, pred));
  }
  return found;
}
// 文本提取跳过内联样式与图标，避免 CSS 注释干扰断言
function textOf(nodes) {
  let text = '';
  for (const node of nodes) {
    if (node.kind === 'text') text += node.text;
    else if (isEl(node) && node.type !== 'style' && node.type !== 'svg') text += textOf(node.children);
  }
  return text;
}
// 挂载一个根元素：render 同步渲染，sync 执行副作用并等待异步请求落地后再渲染
function mount(element) {
  const renderer = createRenderer();
  let last = element;
  return {
    render(next = last) { last = next; return renderer.render(next); },
    async sync() { renderer.flush(); await settle(); return renderer.render(last); },
    unmount() { renderer.unmount(); },
  };
}
const buttonByText = (nodes, label) => findAll(nodes, node => isButton(node) && textOf([node]) === label)[0];
const roleTabs = nodes => findAll(nodes, node => isButton(node) && node.props.role === 'tab');
const selectedTabs = nodes => roleTabs(nodes).filter(node => node.props['aria-selected'] === true).map(node => textOf([node]));
// 展平 select 下的 option（含 optgroup 分组），返回 [value, 文本, title]
const optionsOf = select => findAll([select], node => node.type === 'option').map(node => [node.props.value, textOf([node]), node.props.title ?? '']);
const optgroupsOf = select => findAll([select], node => node.type === 'optgroup').map(node => node.props.label);
const selectByLabel = (nodes, label) => findAll(nodes, node => node.type === 'select' && node.props['aria-label'] === label)[0];
const inputByLabel = (nodes, label) => findAll(nodes, node => node.type === 'input' && node.props['aria-label'] === label)[0];

test('编队时序显示真实起止时间，角色和派单回报可联动', () => {
  const tasks = ['analyst', 'reviewer'].map((role, i) => ({
    request: { dispatch_id: 'test-' + i, host_id: 'worker', role, payload: { prompt: '要求-' + role } },
    state: 'completed', event: { session_id: 'session-' + i, summary: '结果-' + role, structured_result: { verdict: 'pass' } },
    started_at: '2026-12-14T09:0' + i + ':12Z', updated_at: '2026-12-14T09:0' + i + ':34Z',
  }));
  const panel = mount(h(Formation, { tasks, hostMap: {}, sessionMap: {}, workflowMap: {}, t: makeT() }));
  const nodes = panel.render();
  const lanes = textOf(findAll(nodes, node => hasClass(node, 'da-lanes')));
  for (const time of [tasks[0].started_at, tasks[1].updated_at]) {
    assert.ok(lanes.includes(new Date(time).toLocaleTimeString([], { hourCycle: 'h23' })));
  }
  const analyst = findAll(nodes, node => hasClass(node, 'da-member') && textOf([node]).includes('analyst'))[0];
  analyst.props.onClick();
  const focused = textOf(panel.render());
  assert.match(focused, /要求-analyst/);
  assert.match(focused, /结果-analyst/);
  assert.doesNotMatch(focused, /要求-reviewer/);
  panel.unmount();
});

test('views.js exposes every pure presentation component and helper', () => {
  for (const name of ['Badge', 'Icon', 'PanelHeader', 'MainTabBar', 'WorkspaceContextBar', 'WorkflowCard', 'TaskCard', 'LogDrawer',
    'OverviewTaskTreeSection', 'OverviewHostsSection', 'OverviewAssetsSection', 'SettingsView']) {
    assert.equal(typeof views[name], 'function', name);
  }
  for (const name of ['toneForTask', 'toneForHost', 'toneForTemplate', 'workflowStageLabel', 'resolveTaskTitle']) {
    assert.equal(typeof views[name], 'function', name);
  }
});

test('resolveTaskTitle prefers explicit title, then workflow title with stage_id/role, then first non-probe summary line', () => {
  const base = { dispatch_id: 'dsp-1', project_id: 'demo', stage_id: 'implement', role: 'implementer' };
  // 1. 显式 request.title 优先（去首尾空白；仅含空白视为未提供）
  assert.equal(views.resolveTaskTitle({ request: { ...base, title: '  双门禁后端与前端实现  ' } }, '登录限流'), '双门禁后端与前端实现');
  assert.equal(views.resolveTaskTitle({ request: { ...base, title: '   ' } }, '登录限流'), '登录限流 · implement (implementer)');
  // 2. 无显式标题时用 workflowTitle 组合 stage_id / role
  assert.equal(views.resolveTaskTitle({ request: base }, '登录限流'), '登录限流 · implement (implementer)');
  assert.equal(views.resolveTaskTitle({ request: { stage_id: 'verify' } }, '登录限流'), '登录限流 · verify');
  assert.equal(views.resolveTaskTitle({ request: { role: 'reviewer' } }, '登录限流'), '登录限流 · reviewer');
  assert.equal(views.resolveTaskTitle({ request: {} }, '登录限流'), '登录限流');
  // 3. 无工作流标题：过滤以 "== " 开头的探针行与空行后取首行摘要
  const probe = { request: { ...base, stage_id: '', role: '' }, event: { summary: '== git status probe ==\n   \n== HEAD abc ==\n实现完成，单测通过\n补充说明' } };
  assert.equal(views.resolveTaskTitle(probe, ''), '实现完成，单测通过');
  assert.equal(views.resolveTaskTitle({ request: {}, event: { summary: '== only probe ==\n' } }, ''), '');
  // 4. 依次回退 stage_id/role → project_id → dispatch_id → 空
  assert.equal(views.resolveTaskTitle({ request: { stage_id: 'verify', role: 'reviewer' } }, ''), 'verify (reviewer)');
  assert.equal(views.resolveTaskTitle({ request: { role: 'reviewer' } }, ''), 'reviewer');
  assert.equal(views.resolveTaskTitle({ request: { project_id: 'demo' } }, ''), 'demo');
  assert.equal(views.resolveTaskTitle({ request: { dispatch_id: 'dsp-9' } }, ''), 'dsp-9');
  assert.equal(views.resolveTaskTitle({}, ''), '');
});

test('Task cards show isolation only for new_clean, localize errors and reveal raw summaries', () => {
  const id = 'session-9d2841f4-e259-7100-b858-28fb4299bc30';
  const summary = '522 {"type":"api_error","request_id":"","error":{"type":"api_error","message":""}}';
  const render = (session_mode, category = 'network_error', dict = zh.ui) => {
    const task = { state: 'failed', request: { dispatch_id: 'dsp-1', title: '复查', session_mode, session_id: 'req' },
      event: { session_id: id, summary, error_category: category } };
    return mount(h(views.TaskCard, { task, t: makeT(dict) }));
  };
  for (const mode of ['resume', 'new']) {
    const app = render(mode);
    const tree = app.render();
    assert.equal(findAll(tree, n => hasClass(n, 'da-session-pill')).length, 0);
    assert.ok(findAll(tree, n => n.props.title === id && textOf([n]) === '9d28..bc30').length);
    assert.ok(findAll(tree, n => n.props.title === 'network_error' && textOf([n]) === '网络或上游服务异常').length);
    buttonByText(tree, '上游服务返回 HTTP 522 (api_error)').props.onClick();
    assert.ok(textOf(app.render()).includes(summary));
  }
  const isolated = render('new_clean', 'future_error').render();
  const pill = findAll(isolated, n => hasClass(n, 'da-session-pill'))[0];
  assert.equal(pill.props.title, id);
  assert.equal(textOf([pill]), '独立上下文');
  assert.match(textOf(isolated), /future_error/);
  for (const key of ['quota_exceeded', 'network_error', 'tool_error', 'business_or_test_failed', 'runtime_crash', 'out_of_scope']) {
    for (const dict of [zh.ui, en.ui]) assert.ok(textOf(render('new', key, dict).render()).includes(dict['errorCategory.' + key]));
  }
});

test('current session and overview tree fold ended history and expand only active branches', () => {
  const t = makeT();
  const sid = 'session-9d2841f4-e259-7100-b858-28fb4299bc30';
  const tasks = ['completed', 'failed'].map((state, index) => ({
    state, started_at: `2026-12-10T08:0${index}:00Z`,
    request: { dispatch_id: 'd-' + index, host_id: 'host', harness: 'agent', role: 'dev',
      title: '轮次' + index, session_id: sid, session_mode: index ? 'resume' : 'new' },
    event: { summary: '结论' + index },
  }));
  const calls = [];
  const props = { t, onLogs: id => calls.push('log:' + id), onCopy: id => calls.push('copy:' + id), onCancel: id => calls.push('cancel:' + id) };
  const current = () => mount(h(views.AgentSessionCard, { ...props, group: groupAgentSessions(tasks)[0] }));
  const app = current();
  let tree = app.render();
  assert.match(textOf(tree), /轮次1.*失败.*2 次派单.*结论1/);
  assert.doesNotMatch(textOf(tree), /结论0/);
  buttonByText(tree, '最新日志').props.onClick();
  findAll(tree, n => hasClass(n, 'da-group-toggle'))[0].props.onClick();
  tree = app.render();
  assert.match(textOf(tree), /#1 新建.*结论0.*#2 续接.*结论1/);
  buttonByText(tree, '复制编号').props.onClick();
  buttonByText(tree, '日志').props.onClick();
  assert.deepEqual(calls, ['log:d-1', 'copy:d-0', 'log:d-0']);
  const overview = () => mount(h(views.OverviewTaskTreeSection, {
    ...props, groups: [{ projectId: 'demo', sessions: new Map([['session-main', tasks]]), direct: [] }],
    sessionMap: { 'session-main': { title: '主会话' } },
  }));
  const panel = overview();
  const rows = nodes => findAll(nodes, n => hasClass(n, 'da-tree-session-head'));
  tree = panel.render();
  // 闲置工作区默认折叠，点开后看到主会话行
  const wsBtn = findAll(tree, n => isButton(n) && hasClass(n, 'da-tree-ws-toggle'))[0];
  assert.equal(wsBtn.props['aria-expanded'], false);
  wsBtn.props.onClick();
  tree = panel.render();
  assert.equal(rows(tree).length, 1);
  assert.match(textOf(tree), /主会话main1 个子会话 · 2 个任务/);
  rows(tree)[0].props.onClick();
  tree = panel.render();
  assert.equal(rows(tree).length, 2);
  assert.doesNotMatch(textOf(tree), /结论0/);
  rows(tree)[1].props.onClick();
  tree = panel.render();
  assert.equal(findAll(tree, n => hasClass(n, 'da-task-detail')).length, 2);
  assert.doesNotMatch(textOf(tree), /会话: /);
  for (const state of ['running', 'paused', 'waiting_input']) {
    tasks[0].state = state;
    tree = current().render();
    assert.match(textOf(tree), /结论0/);
    buttonByText(tree, '取消').props.onClick();
    assert.equal(calls.at(-1), 'cancel:d-0');
    assert.deepEqual(rows(overview().render()).map(n => n.props['aria-expanded']), [true, true]);
  }
});

test('WorkflowCard focuses wf.current_stage and the running stage over an earlier waiting_user stage', () => {
  const tr = makeT();
  const stages = [
    { id: 'analyze', label: '拆解要求', status: 'done' },
    { id: 'design', label: '出方案', status: 'done' },
    { id: 'execute', label: '动手执行', status: 'done' },
    { id: 'accept', label: '最终验收', status: 'waiting_user', note: '等待拍板' },
    { id: 'review', label: '独立检查', status: 'running', note: '审查进行中' },
  ];
  const render = wf => createRenderer().render(h(views.WorkflowCard, { wf: { workflow_id: 'wf-1', title: '登录限流', project_id: 'demo', template: 'l2-standard', mode: 'automatic', ...wf }, t: tr }));
  const nowCopy = tree => textOf([findAll(tree, node => hasClass(node, 'da-stage-now-copy'))[0]]);
  const nowBox = tree => findAll(tree, node => hasClass(node, 'da-stage-now'))[0];
  const step = (tree, label) => findAll(tree, node => hasClass(node, 'da-progress-step') && node.props.title === label)[0];
  const focused = '独立检查 · 执行中 · 3/5';

  // 更早的 accept = waiting_user 不得掩盖 current_stage 指向的 review = running
  const running = render({ current_stage: 'review', stages });
  assert.equal(nowBox(running).props['data-waiting'], 'false');
  assert.equal(nowCopy(running), focused);
  assert.equal(textOf(running).split('审查进行中').length, 2);
  assert.equal(textOf([step(running, '独立检查')]), '5.独立检查');
  assert.equal(step(running, '独立检查').props['aria-pressed'], true);
  assert.equal(step(running, '独立检查').props['data-status'], 'running');
  assert.equal(step(running, '最终验收').props['data-status'], 'waiting_user');

  // 自动流程以 current_stage 为准：即使它指向已完成阶段也不被 running 阶段抢占
  const authoritative = render({ current_stage: 'execute', stages });
  assert.equal(nowCopy(authoritative), '动手执行 · 已完成 · 3/5');
  assert.equal(step(authoritative, '动手执行').props['aria-pressed'], true);

  // 当前阶段等待人工拍板时，当前环节区块进入等待态
  const waiting = render({ current_stage: 'accept', stages: stages.map(stage => (stage.id === 'review' ? { id: 'review', label: '独立检查', status: 'pending' } : stage)) });
  assert.equal(nowBox(waiting).props['data-waiting'], 'true');
  assert.equal(nowCopy(waiting), '最终验收 · 待确认 · 3/5');
});

test('MainTabBar shows current/overview/settings tabs and overview badge only for unreachable / upgradable / running alerts', () => {
  const tr = makeT();
  const render = (overviewBadge, extra = {}) => createRenderer().render(h(views.MainTabBar, {
    mainTab: 'current', onSelectTab() {}, currentRunningCount: 0, currentWaitingCount: 0, overviewBadge, t: tr, ...extra,
  }));
  const pills = tree => findAll(roleTabs(tree)[1].children, node => hasClass(node, 'da-pill-count'));
  const selected = [];
  const quiet = render(null, { onSelectTab: tab => selected.push(tab) });
  assert.deepEqual(roleTabs(quiet).map(tab => tab.props['aria-selected']), [true, false, false]);
  assert.deepEqual(roleTabs(quiet).map(tab => textOf([tab])), ['当前', '总览', '设置']);
  assert.equal(pills(quiet).length, 0);
  roleTabs(quiet)[1].props.onClick();
  roleTabs(quiet)[2].props.onClick();
  assert.deepEqual(selected, ['overview', 'settings']);
  // 选中态跟随 mainTab
  assert.deepEqual(roleTabs(render(null, { mainTab: 'settings' })).map(tab => tab.props['aria-selected']), [false, false, true]);
  // 「当前」Tab 自己的运行角标不会串到「总览」
  assert.equal(pills(render(null, { currentRunningCount: 2 })).length, 0);

  for (const [badge, tone, label] of [
    [{ kind: 'unreachable', count: 2 }, 'da-pill-error', '2 失联'],
    [{ kind: 'upgradable', count: 1 }, 'da-pill-warn', '1 可升级'],
    [{ kind: 'running', count: 3 }, 'da-pill-brand', '3 运行中'],
  ]) {
    const tree = render(badge);
    assert.equal(pills(tree).length, 1);
    assert.ok(hasClass(pills(tree)[0], tone), tone);
    assert.equal(textOf(pills(tree)), label);
  }
});

test('WorkspaceContextBar shows the home-relative path and asset entry points without stray spec/backend tags', () => {
  const tr = makeT();
  const opened = [];
  const tree = createRenderer().render(h(views.WorkspaceContextBar, {
    projectId: 'demo',
    project: { id: 'demo', rel_path: 'apps/demo', mcp_backend: 'serena', has_openspec: true, has_agents_md: true, tmp_count: 2,
      remote_skills: ['a'], local_skills: ['b', 'c'], asset_counts: { skills: 3, mcp: 2, agents_docs: 1 } },
    hostName: 'Linux 主开发机', hostId: 'linux-main', readOnly: true, candidate: { baseline_commit: 'aaaa1111bbbb', tree_hash: 'cccc2222dddd' },
    copiedKey: '', busy: false, onToggleReadOnly() {}, onCleanTmp() {}, onCopyCandidate() {},
    onOpenAssets: tab => opened.push(tab), t: tr,
  }));
  const text = textOf(tree);
  assert.match(text, /Linux 主开发机/);
  assert.match(text, /~\/projects\/apps\/demo/);
  assert.doesNotMatch(text, /OpenSpec|serena/i);
  assert.match(text, /aaaa1111bb/);
  assert.match(text, /cccc2222dd/);
  assert.match(text, /tmp \(2\)/);
  const assetButtons = findAll(tree, node => isButton(node) && hasClass(node, 'da-asset-btn'));
  assert.deepEqual(assetButtons.map(node => textOf([node])), ['Skills (3)', 'MCP (2)', 'AGENTS (1)']);
  for (const button of assetButtons) button.props.onClick();
  assert.deepEqual(opened, ['skills', 'mcp', 'agents']);
  assert.equal(findAll(tree, node => node.props?.role === 'switch')[0].props['aria-checked'], true);
  // 未定位到工作区时不渲染上下文条；未提供 asset_counts 时回退到项目字段推导
  assert.equal(createRenderer().render(h(views.WorkspaceContextBar, { projectId: '', t: tr })).length, 0);
  const derived = textOf(createRenderer().render(h(views.WorkspaceContextBar, { projectId: 'demo',
    project: { id: 'demo', mcp_backend: 'none', remote_skills: ['a'], local_skills: [] }, t: tr })));
  for (const label of ['Skills (1)', 'MCP (0)', 'AGENTS (0)', '~/projects/demo']) assert.ok(derived.includes(label), label);
});

test('AssetsModal opens on initialTab and re-initialises the active tab every time it opens', async () => {
  const tr = makeT();
  const calls = [];
  const assets = { skills: [{ name: 'dist-orchestrator' }], mcp: [{ name: 'serena', read_tools: ['find_symbol'] }], agents_docs: [{ title: 'AGENTS.md' }] };
  const bridge = { action: async (name, body) => { calls.push([name, JSON.parse(body)]); return JSON.stringify(assets); } };
  const modal = extra => h(AssetsModal, { bridge, onClose() {}, t: tr, ...extra });
  const mounted = mount(modal({ open: true, projectId: 'demo', initialTab: 'mcp' }));
  let tree = mounted.render();
  assert.deepEqual(calls, []);
  tree = await mounted.sync();
  assert.deepEqual(calls, [['assets', { project_id: 'demo' }]]);
  assert.deepEqual(selectedTabs(tree), ['MCP (1)']);
  assert.match(textOf(tree), /find_symbol/);

  // 用户手动切到 AGENTS 后，下一次以其它 initialTab 打开时重新初始化；关闭期间不重新加载
  roleTabs(tree)[2].props.onClick();
  assert.deepEqual(selectedTabs(mounted.render()), ['AGENTS (1)']);
  assert.equal(mounted.render(modal({ open: false, projectId: 'demo', initialTab: 'skills' })).length, 0);
  tree = await mounted.sync();
  assert.deepEqual(calls, [['assets', { project_id: 'demo' }]]);
  mounted.render(modal({ open: true, projectId: '', initialTab: 'skills' }));
  tree = await mounted.sync();
  assert.deepEqual(selectedTabs(tree), ['Skills (1)']);
  assert.deepEqual(calls.at(-1), ['assets', {}]);
  mounted.unmount();

  // 缺省与非法 initialTab 均落到 skills
  for (const initialTab of [undefined, 'nope']) {
    const fresh = mount(modal({ open: true, projectId: 'demo', initialTab }));
    assert.deepEqual(selectedTabs(fresh.render()), ['Skills (0)']);
    fresh.unmount();
  }
});

test('AddHostModal maps platform tabs to download routes and shows install commands read-only', async () => {
  const tr = makeT();
  const calls = [];
  const onboarding = {
    host_id: 'new-worker', sync_bundle: 'dev', worker_yaml: 'host_id: "new-worker"\n',
    linux_cmd: 'set -e\nLINUX_INSTALL', macos_cmd: 'set -e\nMAC_INSTALL', windows_ps_cmd: "$ErrorActionPreference = 'Stop'\nWIN_INSTALL",
    release: { version: 'dev', platforms: { 'linux-amd64': { ready: true }, 'darwin-arm64': { ready: true }, 'darwin-amd64': { ready: false }, 'windows-amd64.exe': { ready: false } } },
  };
  const bridge = { action: async (name, body) => { calls.push([name, JSON.parse(body)]); return JSON.stringify(onboarding); } };
  // 面板状态快照：Intel 包未就绪，Windows 包就绪
  const state = { release: { platforms: { 'linux-amd64': { ready: true }, 'darwin-arm64': { ready: true }, 'darwin-amd64': { ready: false }, 'windows-amd64.exe': { ready: true } } } };
  const modal = extra => h(AddHostModal, { open: true, bridge, onClose() {}, onDone() {}, t: tr, ...extra });
  const downloadLinks = tree => findAll(tree, node => node.type === 'a' && hasClass(node, 'da-btn'));
  const downloadHint = tree => textOf(findAll(tree, node => hasClass(node, 'da-banner') && textOf([node]).includes(zh.ui['host.downloadHint'])));
  const pres = tree => findAll(tree, node => node.type === 'pre').map(node => textOf(node.children));
  const ROUTE = '/api/dist-agent/releases/';

  const mounted = mount(modal({ state }));
  let tree = mounted.render();
  assert.deepEqual(roleTabs(tree).map(node => node.props['aria-selected']), [true, false, false, false]);
  assert.equal(downloadLinks(tree).length, 1);
  assert.equal(downloadLinks(tree)[0].props.href, `${ROUTE}linux-amd64`);
  assert.equal(downloadLinks(tree)[0].props.download, true);
  assert.equal(textOf(downloadLinks(tree)), '下载安装包');
  assert.doesNotMatch(downloadHint(tree), /尚未就绪/);
  assert.deepEqual(pres(tree), []);

  // windows-amd64.exe → 路由名 windows-amd64
  roleTabs(tree)[3].props.onClick();
  tree = mounted.render();
  assert.equal(downloadLinks(tree)[0].props.href, `${ROUTE}windows-amd64`);
  roleTabs(tree)[1].props.onClick();
  tree = mounted.render();
  assert.equal(downloadLinks(tree)[0].props.href, `${ROUTE}darwin-arm64`);
  // 未就绪的平台（darwin-amd64）显示禁用态提示且不给出可点链接
  roleTabs(tree)[2].props.onClick();
  tree = mounted.render();
  assert.equal(downloadLinks(tree).length, 0);
  const disabled = findAll(tree, node => hasClass(node, 'da-btn') && node.props['aria-disabled'] === 'true');
  assert.equal(disabled.length, 1);
  assert.equal(textOf(disabled), '下载安装包');
  assert.match(downloadHint(tree), /该平台发布包尚未就绪/);
  mounted.unmount();

  // 拿不到发布包就绪状态时不做就绪判断
  const bare = mount(modal());
  assert.equal(downloadLinks(bare.render()).length, 1);
  bare.unmount();

  // 「生成安装命令」后：worker.yaml 预览 + 所选平台的只读安装命令
  const session = mount(modal({ state }));
  tree = session.render();
  buttonByText(tree, zh.ui['host.showCommand']).props.onClick();
  tree = await session.sync();
  assert.deepEqual(calls.at(-1), ['host/onboarding', { host_id: '', sync_bundle: 'dev' }]);
  assert.deepEqual(pres(tree), [onboarding.worker_yaml, onboarding.linux_cmd]);
  assert.match(textOf(tree), /worker\.yaml 预览/);
  assert.match(textOf(tree), /安装命令（脱敏）/);
  roleTabs(tree)[1].props.onClick();
  tree = session.render();
  assert.deepEqual(pres(tree), [onboarding.worker_yaml, onboarding.macos_cmd]);
  roleTabs(tree)[3].props.onClick();
  tree = session.render();
  assert.deepEqual(pres(tree), [onboarding.worker_yaml, onboarding.windows_ps_cmd]);
  // onboarding 响应自带的 release 优先于面板快照：Windows 包按最新结果显示未就绪
  assert.equal(downloadLinks(tree).length, 0);
  // 保留「生成安装命令 / 复制（脱敏）/ 复制命令（含 Token）」；含 Token 的结果明确标注
  for (const label of ['host.showCommand', 'host.copyMasked', 'host.copyWithToken']) {
    assert.equal(findAll(tree, node => isButton(node) && textOf([node]) === zh.ui[label]).length, 1, label);
  }
  buttonByText(tree, zh.ui['host.copyWithToken']).props.onClick();
  tree = await session.sync();
  assert.deepEqual(calls.at(-1), ['host/onboarding', { host_id: '', sync_bundle: 'dev', include_token: 'true' }]);
  assert.match(textOf(tree), /安装命令（含 Token，注意保密）/);
  session.unmount();
});

test('Panel renders through views.js without the scope switcher and keeps auto-fallback, workflow titles, logs and modals', async t => {
  const tr = makeT();
  const state = {
    version: 'dev', control_binary_hash: 'aaaa1111bbbb',
    hosts: {
      'control-local': { host_id: 'control-local', display_name: '主控本机', state: 'online', os: 'linux', arch: 'amd64' },
      'linux-main': { host_id: 'linux-main', display_name: 'Linux 主开发机', state: 'busy', os: 'linux', arch: 'amd64', read_only: { demo: true } },
      'win-dev': { host_id: 'win-dev', display_name: 'Windows 开发机', state: 'online', os: 'windows', arch: 'amd64' },
    },
    tasks: [{
      state: 'completed', started_at: '2026-12-10T08:00:00Z', updated_at: '2026-12-10T08:05:00Z',
      request: { dispatch_id: 'dsp-1', project_id: 'demo', host_id: 'linux-main', owner_session_id: 's-old', workflow_id: 'wf-1',
        stage_id: 'implement', role: 'implementer', session_mode: 'resume', harness: 'dsh' },
      event: { summary: '实现完成', session_id: '01a25d79-aaaa-4b1e-9a2d-abcdef123456' },
    }],
    workflows: [{ workflow_id: 'wf-1', title: '登录限流', project_id: 'demo', session_id: 's-old', owner_session_id: 's-old', level: 'L2',
      stages: [{ id: 'implement', status: 'done' }, { id: 'verify', status: 'running' }] }],
    candidates: {}, assets: { managed_skills: ['dist-orchestrator'] }, sync: { bundles: { dev: { hash: 'sha256:abcd', files: ['AGENTS.md'] } } },
    projects: { demo: { id: 'demo', rel_path: 'apps/demo', primary_host: 'linux-main', mcp_backend: 'serena', has_agents_md: true, has_openspec: true, tmp_count: 2, remote_skills: ['a'], local_skills: ['b'] } },
    sessions: { 's-old': { session_id: 's-old', title: '旧会话', project_id: 'demo', updated_at: '2026-12-10T08:00:00Z' } },
    current_session: { session_id: 's-new', project_id: 'demo', has_activity: false },
    settings: { sync_cron: '0 9,21 * * *', default_primary_host: 'linux-main', default_mcp_backend: 'serena', local_api: '127.0.0.1:7701', control_listen: '0.0.0.0:7700' },
  };
  const calls = [];
  const remote = {
    state: async query => { calls.push(['state', query]); return { ok: true, value: JSON.stringify(state) }; },
    action: async (name, body) => { calls.push(['action', name, body]); return { ok: true, value: JSON.stringify({ text: 'runner output' }) }; },
    logs: async id => { calls.push(['logs', id]); return { ok: true, value: JSON.stringify({ text: 'output line' }) }; },
  };
  const slots = [];
  const disposers = [];
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return tr; } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { disposers.push(fn()); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: {
      entries: () => [],
      inject(_slot, fn) { disposers.push(fn()); },
      register(options, component) { slots.push({ ...options, component }); return () => {}; },
    },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const overlayView = slots.find(slot => slot.name === 'shell.overlay').component;
  const renderer = createRenderer();
  const overlay = createRenderer();
  t.after(() => {
    renderer.unmount(); overlay.unmount();
    for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose();
  });
  let overlayTree;
  let activeSessionId = 's-new';
  const render = () => renderer.render(h(panelView, { sessionId: activeSessionId, active: true }));
  // 执行上一轮渲染登记的副作用 → 等待轮询/请求落地 → 重新渲染
  const resync = async () => { renderer.flush(); await settle(); return render(); };
  const tabs = tree => roleTabs(tree);
  const tabPills = (tree, index) => findAll(tabs(tree)[index].children, node => hasClass(node, 'da-pill-count'));
  const cardTitles = tree => findAll(tree, node => hasClass(node, 'da-card-title')).map(node => textOf(node.children));
  const contextBar = () => findAll(tree, node => hasClass(node, 'da-context-bar'))[0];
  const clickRefresh = async () => {
    findAll(tree, node => isButton(node) && node.props['aria-label'] === zh.ui.refresh)[0].props.onClick();
    tree = await resync();
  };
  const lastAction = name => [...calls].reverse().find(call => call[0] === 'action' && call[1] === name);

  // 先确认新会话 s-new 严格隔离为空态，不展示旧会话编队/任务
  let emptyTree = render();
  assert.equal(tabs(emptyTree).length, 3);
  assert.equal(findAll(emptyTree, node => hasClass(node, 'da-seg-sm')).length, 0);
  emptyTree = await resync();
  assert.deepEqual(calls[0], ['state', 'session_id=s-new']);
  assert.doesNotMatch(textOf(emptyTree), /已自动展示当前工作区/);
  assert.match(textOf(emptyTree), /当前筛选范围暂无任务/);

  // 切换到有活动的 s-old 继续验证任务卡、日志抽屉与模态框
  activeSessionId = 's-old';
  let tree = render();
  tree = await resync();
  assert.equal(tabs(tree).length, 3);
  assert.equal(tabs(tree).length, 3);
  assert.equal(findAll(tree, node => hasClass(node, 'da-seg-sm')).length, 0);
  // 未进入设置 Tab 时不读取 agents 配置；当前 Tab 已彻底移除关联项目（References）
  assert.equal(calls.filter(call => call[0] === 'action' && call[1] === 'config/get').length, 0);
  assert.deepEqual(findAll(tree, node => node.type === 'select').map(n => n.props['aria-label']), ['默认模型预设']);
  assert.doesNotMatch(textOf(tree), /关联项目/);
  assert.match(textOf([contextBar()]), /Linux 主开发机/);
  assert.match(textOf([contextBar()]), /~\/projects\/apps\/demo/);
  assert.doesNotMatch(textOf([contextBar()]), /OpenSpec|serena/i);
  // 任务卡显示关联的工作流标题与子会话短编号
  assert.deepEqual(cardTitles(tree), ['demo', '登录限流', '登录限流 · implement (implementer)']);
  assert.match(textOf(tree), /流程: 登录限流/);
  assert.match(textOf(tree), /01a2\.\.3456/);
  assert.match(textOf(tree), /会话: 旧会话/);
  // 无异常：两个主 Tab 均无数字角标（总览绝不渲染静态主机数量）
  assert.equal(tabPills(tree, 0).length, 0);
  assert.equal(tabPills(tree, 1).length, 0);

  // 日志：任务卡带入的时间元数据写入 log，切换 runner.log 时沿用
  buttonByText(tree, zh.ui['tasks.latestLogs']).props.onClick();
  tree = await resync();
  const drawer = () => findAll(tree, node => hasClass(node, 'da-log-box'))[0];
  const logTime = () => textOf(findAll(drawer().children, node => hasClass(node, 'da-log-time')));
  assert.deepEqual(calls.findLast(call => call[0] === 'logs'), ['logs', 'dsp-1']);
  assert.deepEqual(lastAction('task'), ['action', 'task', '{"dispatch_id":"dsp-1"}']);
  assert.match(logTime(), /^开始 2026-12-10T08:00:00Z · 结束 2026-12-10T08:05:00Z · 耗时 5m 0s$/);
  assert.equal(textOf(findAll(drawer().children, node => node.type === 'pre')), 'output line');
  const firstTimeMeta = logTime();
  buttonByText(drawer().children, 'runner.log').props.onClick();
  tree = await resync();
  assert.deepEqual(calls.at(-1), ['action', 'logs', '{"dispatch_id":"dsp-1","file":"runner.log"}']);
  assert.equal(logTime(), firstTimeMeta);
  assert.equal(textOf(findAll(drawer().children, node => node.type === 'pre')), 'runner output');
  findAll(drawer().children, node => isButton(node) && node.props['aria-label'] === zh.ui['common.close'])[0].props.onClick();
  tree = render();
  assert.equal(findAll(tree, node => hasClass(node, 'da-log-box')).length, 0);

  // 审查只读开关：按工作区上下文条传入的主机与项目下发
  findAll(tree, node => node.props?.role === 'switch')[0].props.onClick();
  tree = await resync();
  assert.deepEqual(lastAction('mcp/readonly'), ['action', 'mcp/readonly', '{"project_id":"demo","host_id":"linux-main","read_only":false}']);

  // 资产入口按需跳转 Tab，并经 OverlayHost 透传 initialTab
  buttonByText(contextBar().children, 'MCP (1)').props.onClick();
  const syncOverlay = async () => {
    overlay.render(h(overlayView, null));
    overlay.flush();
    await settle();
    overlayTree = overlay.render(h(overlayView, null));
  };
  await syncOverlay();
  assert.deepEqual(selectedTabs(overlayTree), ['MCP (0)']);
  assert.deepEqual(lastAction('assets'), ['action', 'assets', '{"project_id":"demo"}']);

  // 总览 Tab：三台主机均在线且无在途任务时不出现任何数字角标；闲置工作区默认折叠
  tabs(tree)[1].props.onClick();
  tree = render();
  assert.match(textOf(tree), /总览态势/);
  assert.doesNotMatch(textOf(tree), /流程: 登录限流/);
  const wsBtn = findAll(tree, node => isButton(node) && hasClass(node, 'da-tree-ws-toggle'))[0];
  assert.equal(wsBtn.props['aria-expanded'], false);
  wsBtn.props.onClick();
  tree = render();
  assert.match(textOf(tree), /旧会话/);
  assert.equal(tabPills(tree, 1).length, 0);
  assert.doesNotMatch(textOf([tabs(tree)[1]]), /\d/);

  // 出现在途任务后角标为「运行中」；取消按钮下发 dispatch_id
  state.tasks.push({ state: 'running', started_at: '2026-12-10T09:00:00Z',
    request: { dispatch_id: 'dsp-2', title: '双门禁首轮审查', project_id: 'demo', host_id: 'linux-main', owner_session_id: 's-old', workflow_id: 'wf-1', phase: 'review' } });
  await clickRefresh();
  assert.equal(textOf(tabPills(tree, 1)), '1 运行中');
  assert.ok(cardTitles(tree).includes('双门禁首轮审查'));
  buttonByText(tree, zh.ui['tasks.cancel']).props.onClick();
  await settle();
  assert.deepEqual(lastAction('cancel'), ['action', 'cancel', '{"dispatch_id":"dsp-2"}']);
  // 主机失联后按优先级改显示「失联」
  state.tasks.pop();
  state.hosts['win-dev'].state = 'unreachable';
  await clickRefresh();
  assert.equal(textOf(tabPills(tree, 1)), '1 失联');
  assert.ok(hasClass(tabPills(tree, 1)[0], 'da-pill-error'));

  // 总览的全局资产入口：projectId 为空、initialTab = skills
  buttonByText(tree, zh.ui['assets.openGlobal']).props.onClick();
  await syncOverlay();
  assert.deepEqual(selectedTabs(overlayTree), ['Skills (0)']);
  assert.deepEqual(lastAction('assets'), ['action', 'assets', '{}']);
});

test('the workspace context bar stays visible once the session owns dispatches, and the overview tree shows distinct session hashes', async t => {
  // 回归：会话一有派单就进入「当前会话」范围；此前上下文条（只读开关、定格条、tmp、资产入口）会随之消失。
  const state = {
    hosts: { 'linux-main': { host_id: 'linux-main', display_name: 'Linux 主开发机', state: 'online' } },
    tasks: [
      { state: 'completed', started_at: '2026-12-11T02:26:31Z', updated_at: '2026-12-11T02:26:58Z',
        request: { dispatch_id: 'dsp-mine', title: '自动回调链路部署验证', project_id: 'demo', host_id: 'linux-main', owner_session_id: 'session-a649a3c1-cbe5-45ee-b91c-75493b736f0e', session_mode: 'new', harness: 'dsh' },
        event: { summary: '完成', session_id: '01a262ec-6e19-7650-9b86-f353d1569a49' } },
      { state: 'completed', started_at: '2026-12-10T08:00:00Z', updated_at: '2026-12-10T08:05:00Z',
        request: { dispatch_id: 'dsp-theirs', project_id: 'demo', host_id: 'linux-main', owner_session_id: 'session-0f58688e-d550-4d32-8456-e4f47a511e56', session_mode: 'resume', session_id: '01a25d79-54de-73d0-b858-28fb4299a3c3' },
        event: { summary: '完成', session_id: '01a25d79-54de-73d0-b858-28fb4299a3c3' } },
    ],
    workflows: [],
    candidates: { demo: { baseline_commit: 'e81d4bf8e726216c7e637e229fc6fdfca4959e52', tree_hash: 'e1bcd8565f4e147bda4eb9499d025dc76f2c45b2' } },
    projects: { demo: { id: 'demo', rel_path: 'apps/demo', primary_host: 'linux-main', mcp_backend: 'serena', has_agents_md: true, tmp_count: 0, remote_skills: ['a'], local_skills: [] } },
    sessions: {},
    current_session: { session_id: 'session-a649a3c1-cbe5-45ee-b91c-75493b736f0e', project_id: 'demo', has_activity: true },
    settings: {},
  };
  const remote = {
    state: async () => ({ ok: true, value: JSON.stringify(state) }),
    action: async () => ({ ok: true, value: '{}' }),
    logs: async () => ({ ok: true, value: '{"text":""}' }),
  };
  const slots = [];
  const disposers = [];
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return makeT(); } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: { entries: () => [], inject(_slot, fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const renderer = createRenderer();
  t.after(() => { renderer.unmount(); for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose(); });
  let tree;
  const resync = async () => { renderer.flush(); await settle(); return renderer.render(h(panelView, { sessionId: 'session-a649a3c1-cbe5-45ee-b91c-75493b736f0e', active: true })); };
  tree = await resync();
  tree = await resync();

  // 已是「当前会话」范围：没有自动回退横幅，任务只含本会话的派单
  assert.doesNotMatch(textOf(tree), /已自动展示当前工作区/);
  assert.doesNotMatch(textOf(tree), /dsp-theirs/);
  assert.match(textOf(tree), /dsp-mine/);
  // 但工作区上下文条仍在，并带上只读开关、定格条、tmp 与资产入口
  const bar = findAll(tree, node => hasClass(node, 'da-context-bar'))[0];
  assert.ok(bar, '会话范围下工作区上下文条不应消失');
  const barText = textOf([bar]);
  assert.match(barText, /^demo\s*Linux 主开发机\s*~\/projects\/apps\/demo/);
  assert.match(barText, /审查只读/);
  assert.match(barText, /e81d4bf8e7/);
  assert.match(barText, /e1bcd8565f/);
  assert.match(barText, /Skills \(1\)/);
  assert.match(barText, /MCP \(1\)/);
  assert.match(barText, /AGENTS \(1\)/);
  assert.equal(findAll(bar.children, node => node.props?.role === 'switch').length, 1);

  // 总览树：闲置工作区默认折叠，展开后两个 DSH 会话的短标识不再都退化为「session-」
  roleTabs(tree)[1].props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 'session-a649a3c1-cbe5-45ee-b91c-75493b736f0e', active: true }));
  findAll(tree, node => isButton(node) && hasClass(node, 'da-tree-ws-toggle'))[0].props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 'session-a649a3c1-cbe5-45ee-b91c-75493b736f0e', active: true }));
  const ids = findAll(tree, node => hasClass(node, 'da-tree-session-head')).map(node => textOf(node.children));
  assert.equal(ids.length, 2);
  assert.deepEqual(ids.map(label => label.match(/[0-9a-f]{4}\.\.[0-9a-f]{4}/g)), [['a649..6f0e'], ['0f58..1e56']]);
  assert.doesNotMatch(textOf(tree), /session-/);
});

test('six workflow steps show short labels and only one copy of the note in both modes', () => {
  const note = '独立审查说明'.repeat(60);
  const stages = ['intake', 'detail_design', 'implement', 'freeze_smoke', 'verify', 'deliver'].map(id => ({
    id, status: id === 'verify' ? 'waiting_user' : 'pending', note: id === 'verify' ? note : '',
  }));
  const app = mount(h(views.WorkflowCard, { wf: { stages, current_stage: 'verify' }, t: makeT() }));
  const tree = app.render();
  const steps = findAll(tree, n => hasClass(n, 'da-progress-step'));
  assert.deepEqual(steps.map(n => textOf([n])), ['1.需求', '2.方案', '3.实施', '4.自检', '5.审查', '6.验收']);
  assert.equal(textOf(tree).split(note).length, 2);
  buttonByText(tree, zh.ui['workflow.showStages']).props.onClick();
  assert.equal(textOf(app.render()).split(note).length, 2);
});

test('26 finished dispatches in one owner session leave only a single overview row', () => {
  const tasks = Array.from({ length: 26 }, (_, i) => ({
    request: { dispatch_id: 'd-' + i, session_id: 'session-child-' + (i % 6) }, state: 'completed',
  }));
  const panel = mount(h(views.OverviewTaskTreeSection, {
    t: makeT(), groups: [{ projectId: 'demo', sessions: new Map([['session-owner', tasks]]), direct: [] }],
  }));
  let tree = panel.render();
  // 无活跃工作流或任务的闲置工作区默认折叠为单行摘要
  const wsBtn = findAll(tree, n => isButton(n) && hasClass(n, 'da-tree-ws-toggle'))[0];
  assert.equal(wsBtn.props['aria-expanded'], false);
  wsBtn.props.onClick();
  tree = panel.render();
  const rows = nodes => findAll(nodes, n => hasClass(n, 'da-tree-session-head'));
  assert.equal(rows(tree).length, 1);
  assert.match(textOf(tree), /6 个子会话 · 26 个任务/);
  rows(tree)[0].props.onClick();
  const expanded = panel.render();
  assert.equal(rows(expanded).length, 7);
  assert.equal(findAll(expanded, n => hasClass(n, 'da-task-detail')).length, 0);
});

test('顶部默认模型预设下拉框支持切换并调用 preset/active，视图为当前 / 总览 / 设置三 Tab', async t => {
  const calls = [];
  const state = {
    active_preset: 'balanced-mix',
    presets: {
      'balanced-mix': { label: '日常混编' },
      'gpt-prime': { label: 'GPT 满血期' },
    },
    hosts: {
      'linux-main': {
        host_id: 'linux-main',
        display_name: 'Linux 主工作机',
        state: 'online',
        harnesses: [
          {
            name: 'zcode-cli',
            driver: 'acp',
            surface: 'cli',
            available: true,
            models: [{ id: 'glm-5', label: 'GLM-5', reasoning_levels: ['low', 'medium', 'high'], default_reasoning: 'high' }],
          },
          {
            name: 'codex-cli',
            driver: 'codex',
            surface: 'cli',
            available: true,
            models: [{ id: 'gpt-5.x', label: 'GPT-5.x', reasoning_levels: ['low', 'high', 'xhigh'], default_reasoning: 'high' }],
          },
        ],
      },
    },
    tasks: [],
    workflows: [],
    projects: { demo: { id: 'demo', rel_path: 'demo', primary_host: 'linux-main' } },
    current_session: { session_id: 's-1', project_id: 'demo', has_activity: false },
  };
  const remote = {
    state: async () => ({ ok: true, value: JSON.stringify(state) }),
    action: async (name, body) => {
      calls.push([name, JSON.parse(body || '{}')]);
      if (name === 'preset/active') state.active_preset = JSON.parse(body).preset;
      return { ok: true, value: JSON.stringify({ active_preset: state.active_preset }) };
    },
    logs: async () => ({ ok: true, value: '{"text":""}' }),
  };
  const slots = [];
  const disposers = [];
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return makeT(); } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: { entries: () => [], inject(_slot, fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const renderer = createRenderer();
  t.after(() => { renderer.unmount(); for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose(); });
  const resync = async () => { renderer.flush(); await settle(); return renderer.render(h(panelView, { sessionId: 's-1', active: true })); };
  let tree = await resync();
  tree = await resync();

  assert.deepEqual(roleTabs(tree).map(tab => textOf([tab])), ['当前', '总览', '设置']);
  const presetSelect = findAll(tree, n => n.type === 'select' && n.props['aria-label'] === zh.ui['preset.defaultLabel'])[0];
  assert.ok(presetSelect);
  assert.equal(presetSelect.props.value, 'balanced-mix');
  assert.deepEqual(findAll(presetSelect.children, n => n.type === 'option').map(n => [n.props.value, textOf([n])]), [
    ['balanced-mix', '日常混编'],
    ['gpt-prime', 'GPT 满血期'],
  ]);

  presetSelect.props.onChange({ target: { value: 'gpt-prime' } });
  tree = await resync();
  assert.deepEqual(calls.find(c => c[0] === 'preset/active'), ['preset/active', { preset: 'gpt-prime' }]);
  assert.equal(findAll(tree, n => n.type === 'select' && n.props['aria-label'] === zh.ui['preset.defaultLabel'])[0].props.value, 'gpt-prime');
  assert.equal(normalizePresets(state.presets).length, 2);
});

test('WorkflowCard 在计划草案/待裁决/可接手时内嵌模型与思考档位联动下拉、工具主机微调及提示告警', async () => {
  assert.equal(alignReasoningLevel('xhigh', ['low', 'medium', 'high'], 'medium'), 'high');
  assert.equal(alignReasoningLevel('max', ['low', 'high'], 'low'), 'high');
  assert.equal(alignReasoningLevel('medium', ['low', 'medium', 'high'], 'low'), 'medium');

  const updates = [];
  const state = {
    hosts: {
      'linux-main': {
        host_id: 'linux-main',
        display_name: 'Linux 主工作机',
        state: 'online',
        harnesses: [
          {
            name: 'codex-cli',
            driver: 'codex',
            surface: 'cli',
            available: true,
            models: [{ id: 'gpt-5.x', label: 'GPT-5.x', reasoning_levels: ['low', 'high', 'xhigh'], default_reasoning: 'high' }],
          },
          {
            name: 'zcode-cli',
            driver: 'acp',
            surface: 'cli',
            available: true,
            models: [{ id: 'glm-5', label: 'GLM-5', reasoning_levels: ['low', 'medium', 'high'], default_reasoning: 'high' }],
          },
        ],
      },
      'mac-walk': {
        host_id: 'mac-walk',
        display_name: 'macOS 桌面机',
        state: 'online',
        harnesses: [
          {
            name: 'antigravity-app',
            driver: 'cua-desktop',
            surface: 'desktop',
            available: true,
            models: [{ id: 'gemini-3-pro', label: 'Gemini 3 Pro', reasoning_levels: ['low', 'high'], default_reasoning: 'high' }],
          },
        ],
      },
    },
  };
  assert.equal(collectModelPool(state).length, 3);

  const wf = {
    workflow_id: 'wf-plan-1',
    title: '重构双层界面',
    project_id: 'demo',
    level: 'L2',
    status: 'plan_draft',
    active_preset: 'gpt-prime',
    fix_rounds: 2,
    max_fix_rounds: 2,
    circuit_broken: true,
    warning: '桌面步骤无 GLM 桌面端，已保留可用桌面候选模型',
    escalations: [{ from: 'l1-quick', to: 'l2-standard', reason: '涉及多模块联动' }],
    stages: [
      {
        id: 'execute',
        label: '动手执行与自查',
        role: 'implementer',
        surface: 'cli',
        status: 'pending',
        model_id: 'gpt-5.x',
        reasoning: 'xhigh',
        reasoning_note: '已就近对齐思考档位',
        harness: 'codex-cli',
        host_id: 'linux-main',
      },
      {
        id: 'walkthrough',
        label: '独立试用',
        role: 'walkthrough_verifier',
        surface: 'desktop',
        status: 'pending',
        model_id: 'gemini-3-pro',
        reasoning: 'high',
        harness: 'antigravity-app',
        host_id: 'mac-walk',
      },
    ],
  };

  const card = mount(h(views.WorkflowCard, {
    wf,
    state,
    busy: false,
    onUpdateNode: (w, s, patch) => updates.push({ wfId: w.workflow_id, stageId: s.id, ...patch }),
    t: makeT(),
  }));
  const tree = card.render();
  const txt = textOf(tree);
  assert.match(txt, /l1-quick → l2-standard/);
  assert.match(txt, /已熔断 \(2\/2\)/);
  assert.match(txt, /桌面步骤无 GLM 桌面端/);
  assert.match(txt, /已就近对齐思考档位/);
  assert.match(txt, /计划草案待确认/);

  // 切换执行阶段模型从 gpt-5.x (xhigh) -> glm-5，应自动对齐思考档位为 high，并自动带出 zcode-cli
  const execModelSel = findAll(tree, n => n.type === 'select' && n.props['aria-label'] === '动手执行与自查 模型')[0];
  const execReasonSel = findAll(tree, n => n.type === 'select' && n.props['aria-label'] === '动手执行与自查 思考档位')[0];
  assert.equal(execModelSel.props.value, 'linux-main::codex-cli::gpt-5.x');
  assert.equal(execReasonSel.props.value, 'xhigh');
  // 模型下拉按「主机 · 工具」分组（不再上百项平铺）：选项用解码后的展示名，完整模型 ID 放在 title
  assert.deepEqual(optgroupsOf(execModelSel), ['Linux 主工作机 · zcode-cli', 'Linux 主工作机 · codex-cli']);
  assert.deepEqual(optionsOf(execModelSel), [
    ['linux-main::zcode-cli::glm-5', 'GLM-5', 'glm-5'],
    ['linux-main::codex-cli::gpt-5.x', 'GPT-5.x', 'gpt-5.x'],
  ]);
  // 桌面阶段按 surface 只列桌面工具，分组名带主机显示名
  const walkSel = selectByLabel(tree, '独立试用 模型');
  assert.deepEqual(optgroupsOf(walkSel), ['macOS 桌面机 · antigravity-app']);
  assert.deepEqual(optionsOf(walkSel), [['mac-walk::antigravity-app::gemini-3-pro', 'Gemini 3 Pro', 'gemini-3-pro']]);
  execModelSel.props.onChange({ target: { value: 'linux-main::zcode-cli::glm-5' } });
  assert.deepEqual(updates.at(-1), {
    wfId: 'wf-plan-1',
    stageId: 'execute',
    model: 'glm-5',
    reasoning: 'high',
    harness: 'zcode-cli',
    host_id: 'linux-main',
  });

  // 直接切换思考档位
  execReasonSel.props.onChange({ target: { value: 'low' } });
  assert.deepEqual(updates.at(-1), {
    wfId: 'wf-plan-1',
    stageId: 'execute',
    model: 'gpt-5.x',
    reasoning: 'low',
    harness: 'codex-cli',
    host_id: 'linux-main',
  });

  // 展开微调工具/主机
  const hostSel = findAll(tree, n => n.type === 'select' && n.props['aria-label'] === '动手执行与自查 执行主机')[0];
  assert.ok(hostSel);
  hostSel.props.onChange({ target: { value: 'mac-walk' } });
  assert.equal(updates.at(-1).host_id, 'mac-walk');
  card.unmount();
});

test('WorkflowDecision 支持计划草案一键开跑、批准放行、打回修改与换模型接着干 (takeover)', async () => {
  const actions = [];
  const runAction = (name, body) => actions.push([name, body]);

  // 1. plan_draft 状态：一键确认计划开跑
  const draft = mount(h(WorkflowDecision, {
    wf: { workflow_id: 'wf-draft', project_id: 'demo', status: 'plan_draft', summary: '共 3 步' },
    busy: false,
    runAction,
    t: makeT(),
  }));
  const draftTree = draft.render();
  buttonByText(draftTree, zh.ui['workflow.confirmPlanStart']).props.onClick();
  assert.deepEqual(actions.at(-1), ['workflow/start', { workflow_id: 'wf-draft', project_id: 'demo' }]);
  draft.unmount();

  // 2. waiting_triage / blocked 状态：批准、打回、换模型接着干
  const blocked = mount(h(WorkflowDecision, {
    wf: {
      mode: 'automatic',
      workflow_id: 'wf-run',
      project_id: 'demo',
      status: 'waiting_triage',
      current_stage: 'execute',
      fix_rounds: 2,
      max_fix_rounds: 2,
      circuit_broken: true,
      circuit_reason: '连修 2 轮仍未通过',
      stages: [{
        id: 'execute',
        label: '动手执行',
        status: 'blocked',
        dispatch_id: 'dsp-99',
        result: '额度耗尽',
        model_id: 'glm-5',
        reasoning: 'high',
        harness: 'zcode-cli',
        host_id: 'linux-main',
      }],
    },
    busy: false,
    runAction,
    t: makeT(),
  }));
  let tree = blocked.render();
  assert.match(textOf(tree), /已熔断 \(2\/2\)/);
  assert.match(textOf(tree), /连修 2 轮仍未通过/);

  findAll(tree, n => n.type === 'input' && n.props['aria-label'] === zh.ui['workflow.reason'])[0]
    .props.onChange({ target: { value: '改用备用模型继续' } });
  tree = blocked.render();

  buttonByText(tree, zh.ui['workflow.approve']).props.onClick();
  assert.deepEqual(actions.at(-1), ['workflow/approve', {
    workflow_id: 'wf-run', project_id: 'demo', stage_id: 'execute', dispatch_id: 'dsp-99', decision: 'approve', note: '改用备用模型继续',
  }]);

  buttonByText(tree, zh.ui['workflow.reject']).props.onClick();
  assert.deepEqual(actions.at(-1), ['workflow/approve', {
    workflow_id: 'wf-run', project_id: 'demo', stage_id: 'execute', dispatch_id: 'dsp-99', decision: 'reject', note: '改用备用模型继续',
  }]);

  buttonByText(tree, zh.ui['workflow.takeover']).props.onClick();
  assert.deepEqual(actions.at(-1), ['workflow/triage', {
    workflow_id: 'wf-run',
    project_id: 'demo',
    stage_id: 'execute',
    dispatch_id: 'dsp-99',
    action: 'takeover',
    reset_mode: 'continue_from_diff',
    new_target: {
      model: 'glm-5',
      reasoning: 'high',
      harness: 'zcode-cli',
    },
    host_id: 'linux-main',
    note: '改用备用模型继续',
  }]);
  blocked.unmount();
});

test('OverviewHostsSection 用紧凑折叠行展示已探测工具与去重后的模型池，未就绪工具合并成一行，并提供重新探测模型按钮', () => {
  let refreshed = 0;
  const hosts = [
    {
      host_id: 'linux-main',
      display_name: 'Linux 主工作机',
      state: 'online',
      os: 'linux',
      arch: 'amd64',
      daemon_version: 'dev',
      binary_hash: 'aaaa1111',
      harnesses: [
        // 同一展示名重复出现、且 ID 带 URL 编码：%3A：折叠行只保留一份解码后的标签，完整 ID 放进 title。
        // MiniMax 排在首位且是工具默认型号，但 codebuddy 是 deepseek 家族的载体：预览应优先显示 DeepSeek 系。
        {
          name: 'codebuddy',
          driver: 'acp',
          surface: 'cli',
          available: true,
          models: [
            { id: 'MiniMax-M4', label: 'MiniMax M4', is_default: true },
            { id: 'hy-4.1%3Aflash', label: 'Hy4.1 flash' },
            { id: 'hy-4.1-flash', label: 'Hy4.1 flash' },
            { id: 'deepseek-v4.1-flash', label: 'DeepSeek Flash', reasoning_levels: ['low', 'high', 'max'] },
          ],
        },
        { name: 'zcode-cli', driver: 'acp', surface: 'cli', available: true, models: [{ id: 'glm-5', label: 'GLM-5', reasoning_levels: ['low', 'high'] }] },
        { name: 'agy-cli', driver: 'acp', surface: 'cli', available: false, status: 'unavailable', reason: 'agy: command not found', models: [] },
        { name: 'codex-cli', driver: 'codex', surface: 'cli', available: true, models: [] },
      ],
    },
    {
      host_id: 'mac-walk', display_name: 'macOS 走查机', state: 'online', os: 'darwin', arch: 'amd64', daemon_version: 'dev', binary_hash: 'aaaa1111',
      harnesses: [
        { name: 'agy-cli', driver: 'acp', surface: 'cli', available: false, reason: 'not installed', models: [] },
        { name: 'zcode-cli', driver: 'acp', surface: 'cli', available: false, reason: 'not installed', models: [] },
        { name: 'codebuddy', driver: 'acp', surface: 'cli', available: false, reason: 'not installed', models: [] },
        { name: 'antigravity-app', driver: 'cua-desktop', surface: 'desktop', available: true, models: [{ id: 'gemini-helium', label: 'Gemini Helium', reasoning_levels: ['low', 'high'] }] },
      ],
    },
  ];
  const tree = createRenderer().render(h(views.OverviewHostsSection, {
    hosts,
    tasks: [],
    controlVersion: 'dev',
    controlHash: 'aaaa1111',
    release: null,
    upgradableCount: 0,
    busy: false,
    classifyVersion: () => ({ kind: 'latest', currentVer: 'dev', currentHash: 'aaaa1111' }),
    onAddHost() {},
    onRefreshCapabilities: () => { refreshed += 1; },
    onSyncAll() {},
    onOpenUpgrade() {},
    onSyncOne() {},
    onUpgradeOne() {},
    routing: { deepseek: { cli: 'codebuddy' } },
    t: makeT(),
  }));
  const rows = findAll(tree, node => hasClass(node, 'da-harness-row'));
  assert.equal(rows.length, 3, '只给就绪工具各一行：codebuddy / zcode-cli / antigravity-app');
  for (const row of rows) assert.equal(row.type, 'details', '模型池应收在 <details> 折叠行里');
  const summary = row => textOf(findAll([row], node => node.type === 'summary').flatMap(node => node.children));
  const chips = row => findAll([row], node => hasClass(node, 'da-chip')).map(node => [textOf([node]), node.props.title]);
  // summary：工具名 + 运行面 + 模型数 + 预览型号（家族路由对应的型号优先于排在首位 / 工具默认的 MiniMax）；两个 Hy4.1 flash 只留一条
  assert.equal(summary(rows[0]), 'codebuddycli3 个模型DeepSeek Flash');
  assert.deepEqual(chips(rows[0]).slice(1), [['MiniMax M4', 'MiniMax-M4'], ['Hy4.1 flash', 'hy-4.1%3Aflash'], ['DeepSeek Flash', 'deepseek-v4.1-flash (low / high / max)']]);
  assert.equal(summary(rows[1]), 'zcode-clicli1 个模型GLM-5');
  assert.deepEqual(chips(rows[1]).slice(1), [['GLM-5', 'glm-5 (low / high)']]);
  // 思考档位不再平铺进可见文本（消除 800px 标签墙）
  assert.doesNotMatch(textOf(tree), /low\/high|Hy4\.1 flash.*Hy4\.1 flash/);
  // 未就绪工具（未安装或没探测到模型）合并成一行灰字摘要，不再各占一行；title 带各工具原因
  const idle = findAll(tree, node => hasClass(node, 'da-harness-idle'));
  assert.equal(idle.length, 2);
  const idleSummary = node => textOf(findAll([node], item => item.type === 'summary').flatMap(item => item.children));
  assert.equal(idleSummary(idle[0]), '未就绪 2 项：agy-cli、codex-cli');
  assert.equal(findAll([idle[0]], node => node.type === 'summary')[0].props.title, 'agy-cli：agy: command not found\ncodex-cli：');
  assert.equal(idleSummary(idle[1]), '未就绪 3 项：agy-cli、zcode-cli、codebuddy');
  // 展开后逐项列出原因
  const idleList = findAll([idle[1]], node => hasClass(node, 'da-harness-idle-list'))[0];
  assert.deepEqual(findAll([idleList], node => hasClass(node, 'da-chip')).map(node => textOf([node])), ['agy-cli', 'zcode-cli', 'codebuddy']);
  assert.equal(findAll([idleList], node => hasClass(node, 'da-muted')).length, 3);
  buttonByText(tree, zh.ui['hosts.refreshCapabilities']).props.onClick();
  assert.equal(refreshed, 1);
});

test('preferredPreviewModel 优先挑家族路由对应的型号，其次工具默认型号，最后第一项', () => {
  const models = [
    { id: 'MiniMax-M4', label: 'MiniMax M4', is_default: true },
    { id: 'kimi-k3', label: 'Kimi K3' },
    { id: 'deepseek-v4.1-flash', label: 'DeepSeek Flash', provider: 'deepseek' },
    { id: 'deepseek-v4-pro', label: 'DeepSeek V4 Pro', provider: 'deepseek', is_default: true },
  ];
  // 家族路由 + 家族内的默认型号
  assert.equal(views.preferredPreviewModel(models, 'codebuddy', { deepseek: { cli: 'codebuddy' } }).id, 'deepseek-v4-pro');
  // 家族内没有默认型号时取族内首个；别名 z-cli 归一为 zcode-cli
  assert.equal(views.preferredPreviewModel(models.filter(m => !m.is_default || m.id === 'MiniMax-M4'), 'codebuddy', { deepseek: { cli: 'codebuddy' } }).id, 'deepseek-v4.1-flash');
  // 没有匹配家族的型号（含别名归一后也不匹配）：回退工具默认型号，再回退第一项
  assert.equal(views.preferredPreviewModel(models, 'z-cli', { glm: { cli: 'zcode-cli' } }).id, 'MiniMax-M4');
  assert.equal(views.preferredPreviewModel(models, 'codebuddy', { glm: { cli: 'codebuddy' } }).id, 'MiniMax-M4');
  assert.equal(views.preferredPreviewModel(models.filter(m => !m.is_default), 'codebuddy', {}).id, 'kimi-k3');
  // 桌面工具按原名比对
  assert.equal(views.preferredPreviewModel([{ id: 'glm-5.4', label: 'GLM-5.4' }, { id: 'gpt-6.3-astra', label: 'GPT-6.3-Astra' }], 'chatgpt-desktop', { gpt: { desktop: 'chatgpt-desktop' } }).id, 'gpt-6.3-astra');
});

test('control-local 永远是 latest 且不计入可升级；模型标签解码 %3A 并去掉订阅前缀', () => {
  const release = { version: 'dev', platforms: { 'linux-amd64': { ready: true, binary_hash: 'new99999' } } };
  const local = classifyHostVersion(
    { host_id: 'control-local', state: 'online', os: 'linux', arch: 'amd64', daemon_version: 'dev', binary_hash: 'old11111' }, 'dev', 'new99999', release);
  assert.equal(local.kind, 'latest');
  assert.equal(local.upgradable, false);
  const remote = classifyHostVersion(
    { host_id: 'worker', state: 'online', os: 'linux', arch: 'amd64', daemon_version: 'dev', binary_hash: 'old11111' }, 'dev', 'new99999', release);
  assert.equal(remote.kind, 'upgradable');
  assert.equal(remote.upgradable, true);
  // 总览角标：仅 worker 计为可升级
  const hosts = [
    { host_id: 'control-local', state: 'online', os: 'linux', arch: 'amd64', binary_hash: 'old11111' },
    { host_id: 'worker', state: 'online', os: 'linux', arch: 'amd64', binary_hash: 'new99999' },
  ];
  const classify = host => classifyHostVersion(host, 'dev', 'new99999', release);
  assert.equal(computeOverviewBadge({ hosts, tasks: [], classifyVersion: classify }), null);
  hosts[1].binary_hash = 'old11111';
  assert.deepEqual(computeOverviewBadge({ hosts, tasks: [], classifyVersion: classify }), { kind: 'upgradable', count: 1 });
  assert.equal(formatModelLabel('account%3Abigmodel-individual-coding-plan%2Fglm-5.4', 'glm-5.4'), 'glm-5.4');
  assert.equal(formatModelLabel('provider-a/glm-5.4', ''), 'glm-5.4');
  assert.equal(formatModelLabel('gpt-6.3-astra', ''), 'gpt-6.3-astra');
  assert.doesNotMatch(formatModelLabel('account%3Abigmodel-individual-coding-plan%2Fglm-5.4', ''), /%3A|coding-plan/);
});

test('Formation and WorkflowDecision render v1.4 clocks, extend buttons, termination_pending, evidence badges, and wait_reason', () => {
  const extended = [];
  const baseTask = {
    state: 'running',
    started_at: '2026-12-20T00:00:00Z',
    deadline_at: new Date(Date.now() + 20 * 60000).toISOString(),
    deadline_revision: 4,
    last_progress_at: '2026-12-20T00:05:00Z',
    timeout_source: 'role',
    request: { dispatch_id: 'dsp-1', host_id: 'w-ext', role: 'implementer', payload: { prompt: 'do work' } },
    event: { termination_reason: 'timeout', facts: { termination_pending: true }, evidence_error: 'no git' },
  };
  const withCap = mount(h(Formation, {
    tasks: [baseTask],
    hostMap: { 'w-ext': { host_id: 'w-ext', capabilities: ['task_extend'] } },
    sessionMap: {},
    workflowMap: {},
    bridge: { action: async () => '{}' },
    onExtend: (id, rev, addSec) => extended.push([id, rev, addSec]),
    t: makeT(),
  }));
  const tree = withCap.render();
  assert.match(textOf(tree), /时限来源: role/);
  assert.match(textOf(tree), /已超时/);
  assert.match(textOf(tree), /等待取消确认/);
  assert.match(textOf(tree), /缺少证据/);
  buttonByText(tree, '+15m').props.onClick();
  buttonByText(tree, '+30m').props.onClick();
  assert.deepEqual(extended, [['dsp-1', 4, 900], ['dsp-1', 4, 1800]]);

  const noCap = mount(h(Formation, {
    tasks: [{ ...baseTask, state: 'completed', event: { task_changed_files_known: true, task_changed_files: [] } }],
    hostMap: { 'w-ext': { host_id: 'w-ext', capabilities: ['entries_reload'] } },
    sessionMap: {},
    workflowMap: {},
    bridge: { action: async () => '{}' },
    onExtend: () => {},
    t: makeT(),
  }));
  const noCapTree = noCap.render();
  assert.match(textOf(noCapTree), /确认零改动/);
  assert.equal(findAll(noCapTree, n => n.type === 'button' && textOf([n]) === '+15m').length, 0);

  const decision = mount(h(WorkflowDecision, {
    wf: { mode: 'automatic', workflow_id: 'wf-1', project_id: 'demo', current_stage: 'verify', stages: [{ id: 'verify', status: 'blocked', wait_reason: 'host offline', dispatch_id: 'dsp-x', result: 'wait' }] },
    busy: false,
    runAction: () => {},
    t: makeT(),
  }));
  assert.match(textOf(decision.render()), /等待原因.*host offline/);

  const ctxBar = mount(h(views.WorkspaceContextBar, {
    projectId: 'demo',
    project: { rel_path: 'demo', source: 'discovered' },
    hostName: 'Worker',
    hostId: 'worker',
    t: makeT(),
  }));
  assert.match(textOf(ctxBar.render()), /发现态/);

  const diskBar = mount(h(views.WorkspaceContextBar, {
    projectId: 'demo',
    project: { rel_path: 'demo', source: 'disk' },
    hostName: 'Worker',
    hostId: 'worker',
    t: makeT(),
  }));
  assert.doesNotMatch(textOf(diskBar.render()), /projectSource\.disk|磁盘配置/);

  const errLog = mount(h(views.LogDrawer, {
    log: { id: 'dsp-1', file: 'runner.log', text: '', error: 'runner.log 尚未生成' },
    logFile: 'runner.log',
    busy: false,
    copiedKey: '',
    logRef: null,
    onSwitchFile: () => {},
    onCopy: () => {},
    onClose: () => {},
    t: makeT(),
  }));
  assert.match(textOf(errLog.render()), /runner\.log 尚未生成/);
});

// (旧版 SettingsEditor 四层编辑台测试已移除，由轻量三 Tab、设置页热配置与预设/节点联动测试覆盖)

test('OverviewHostsSection 仅渲染 harnesses 且无 draining 升级提示与禁用', () => {
  const tr = makeT();
  const hosts = [{
    host_id: 'worker',
    display_name: 'Linux worker',
    state: 'online',
    os: 'linux',
    arch: 'amd64',
    daemon_version: 'dev',
    binary_hash: 'aaaa1111',
    harnesses: [
      { name: 'dsh', surface: 'cli', driver: 'acp', runtime: 'dsh', resume: true, available: true, models: [{ id: 'glm-5', label: 'GLM-5' }] },
      { name: 'codex-cli', surface: 'cli', driver: 'codex', runtime: 'codex', resume: true, available: true, models: [{ id: 'gpt-6.3-astra', label: 'GPT-6.3 Astra' }] },
    ],
  }];
  const release = { version: 'dev', platforms: { 'linux-amd64': { ready: true, binary_hash: 'bbbb2222' } } };
  const tree = createRenderer().render(h(views.OverviewHostsSection, {
    hosts,
    controlVersion: 'dev',
    controlHash: 'bbbb2222',
    release,
    upgradableCount: 1,
    busy: false,
    classifyVersion: host => classifyHostVersion(host, 'dev', 'bbbb2222', release),
    onAddHost() {}, onSyncAll() {}, onOpenUpgrade() {}, onSyncOne() {}, onUpgradeOne() {},
    t: tr,
  }));
  const text = textOf(tree);
  assert.doesNotMatch(text, /等待任务结束后升级/);
  assert.doesNotMatch(text, /自定义兼容模板/);
  const harnessNames = findAll(tree, n => hasClass(n, 'da-harness-row')).map(n => textOf(findAll([n], c => c.type === 'summary' ? false : hasClass(c, 'da-chip'))).replace(/(GLM-5|GPT-6\.3 Astra)$/, ''));
  assert.deepEqual(harnessNames, ['dsh', 'codex-cli']);
  const upgradeBtn = buttonByText(tree, zh.ui['actions.upgradeOne']);
  assert.equal(upgradeBtn.props.disabled, false);
});

// 阶段对齐提示：仅有内容且未在流程级/阶段级告警里出现过时展示一次
test('stageHint 与 WorkflowCard 不重复渲染相同的报错文案', () => {
  assert.equal(stageHint({}), '');
  assert.equal(stageHint({ reasoning_note: '   ', alignment_note: '' }), '');
  assert.equal(stageHint({ reasoning_note: '已就近对齐思考档位' }), '已就近对齐思考档位');
  assert.equal(stageHint({ alignment_note: '  档位   对齐 ' }), '档位 对齐');
  assert.equal(stageHint({ reasoning_note: '桌面端没有可用工具载体' }, ['桌面端没有可用工具载体，请切换模型']), '');
  assert.equal(stageHint({ reasoning_note: '额度耗尽' }, ['完全不同的告警']), '额度耗尽');
  const stages = [{ id: 'execute', label: '动手执行', role: 'implementer', status: 'pending', model_id: 'glm-5', reasoning: 'high', harness: 'zcode-cli', host_id: 'linux-main',
    reasoning_note: 'xhigh → high', warning: 'xhigh → high' }];
  const wf = { workflow_id: 'wf-dup', project_id: 'demo', status: 'plan_draft', warning: 'xhigh → high', stages };
  const tree = mount(h(views.WorkflowCard, { wf, state: null, t: makeT() })).render();
  // 流程级 warning、阶段级 warning 与对齐提示是同一句话：整张卡只出现 2 次（流程横幅 + 阶段告警），不再多渲染一行提示
  assert.equal(textOf(tree).split('xhigh → high').length - 1, 2);
  assert.equal(findAll(tree, node => hasClass(node, 'da-banner-warn')).length, 2);
});

// 模型家族、思考档位与工具载体候选：由载体路由 + 探测池推导，供设置页全下拉使用
test('collectModelFamilies / reasoningOptionsForTarget / collectHarnessChoices 汇总探测池并归一工具名', () => {
  const routing = { gpt: { cli: 'codex-cli', desktop: 'chatgpt-desktop' }, glm: { cli: 'zcode-cli', desktop: 'zcode-desktop' }, deepseek: { cli: 'codebuddy' } };
  const state = { hosts: { worker: { host_id: 'worker', harnesses: [
    { name: 'zcode-cli', driver: 'acp', surface: 'cli', available: true, models: [{ id: 'glm-5.4', label: 'GLM-5.4', reasoning_levels: ['low', 'high', 'max'], default_reasoning: 'high' }] },
    { name: 'codebuddy', driver: 'acp', surface: 'cli', available: true, models: [
      { id: 'deepseek-v4.1-flash', label: 'DeepSeek Flash', reasoning_levels: ['low', 'high', 'max'] },
      // 开源模型可换工具：codebuddy 上的 GLM 仍归 glm 家族
      { id: 'glm-5.4-air', label: 'GLM Air', reasoning_levels: ['low', 'high'] }] },
    { name: 'antigravity-app', driver: 'cua-desktop', surface: 'desktop', available: true, models: [{ id: 'gemini-4-neon-high', provider: 'gemini', reasoning_levels: ['low', 'high'] }] },
    { name: 'dsh', driver: 'acp', surface: 'cli', available: false, models: [] },
  ] } } };
  const families = collectModelFamilies(state, routing);
  // 家族候选 = 载体路由里的家族；探测池里有模型的（glm 2 个、deepseek 1 个）排前面并按路由声明顺序，探测池暂无的 gpt 排最后。
  // gemini 的 provider 虽为 gemini，但路由里没有该家族，不能用于预设槽位，故不单列为候选。
  assert.deepEqual(families.map(item => item.family), ['glm', 'deepseek', 'gpt']);
  const glm = families.find(item => item.family === 'glm');
  assert.deepEqual([glm.models.length, [...glm.harnesses].sort(), [...glm.levels].sort()], [2, ['codebuddy', 'zcode-cli'], ['high', 'low', 'max']]);
  // 路由里有但探测池没有模型的家族排在最后，models 为空
  const gpt = families.find(item => item.family === 'gpt');
  assert.equal(gpt.models.length, 0);
  assert.equal(families.at(-1).family, 'gpt');
  // 路由里补上 gemini 后：provider=gemini 的桌面模型归入该家族，并带出其工具与档位
  const withGemini = collectModelFamilies(state, { ...routing, gemini: { desktop: 'antigravity-app' } });
  const gemini = withGemini.find(item => item.family === 'gemini');
  assert.deepEqual([gemini.models.length, gemini.harnesses, gemini.levels, gemini.models[0].label], [1, ['antigravity-app'], ['low', 'high'], 'gemini-4-neon-high']);
  // 思考档位：glm 家族取并集；指定工具 codebuddy 后只剩该工具的档位；探测池为空时回退通用档位表
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'glm' }), ['low', 'high', 'max']);
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'glm', harness: 'codebuddy' }), ['low', 'high']);
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'gpt' }), ['minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
  // 当前值不在候选里时仍保留为可选项（未知档位排在已知档位之后），避免受控下拉丢值
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'glm', reasoning: 'ultra' }), ['low', 'high', 'max', 'ultra']);
  // 路由候选工具：标准清单在前，探测到的按 CLI / 桌面补充（z-cli 归一为 zcode-cli 不重复）
  const choices = collectHarnessChoices(state);
  assert.deepEqual(choices.cli, ['codex-cli', 'agy-cli', 'zcode-cli', 'codebuddy', 'dsh']);
  assert.deepEqual(choices.desktop, ['chatgpt-desktop', 'antigravity-app', 'zcode-desktop']);
  assert.equal(canonicalHarness('agy'), 'agy-cli');
  assert.equal(canonicalHarness(' CODEX '), 'codex-cli');
  assert.equal(canonicalHarness('zcode-cli'), 'zcode-cli');
  assert.equal(collectHarnessChoices({}).cli.length, 5);
  // 具体模型：跨工具按归一化 ID 去重并优先保留含大写字母或更短清晰的展示名，按规范化展示名稳定排序
  assert.equal(canonicalModelKey('account%3Abigmodel-individual-coding-plan/GLM-5.4'), 'glm-5.4');
  assert.equal(canonicalModelKey(' DeepSeek-V4.1-Flash '), 'deepseek-v4.1-flash');
  assert.equal(canonicalModelKey(''), '');
  assert.equal(formatModelLabel('account%3Abigmodel-individual-coding-plan/GLM-5.4', 'BigModel Individual Coding Plan: GLM-5.4'), 'GLM-5.4');
  assert.equal(formatModelLabel('', 'BigModel Individual Coding Plan: GLM-5.4'), 'GLM-5.4');
  assert.deepEqual(dedupeModels([
    { id: 'deepseek-v4-flash', label: 'deepseek-v4-flash' },
    { id: 'DeepSeek-V4-Flash', label: 'DeepSeek-V4-Flash' },
  ]).map(m => m.label), ['DeepSeek-V4-Flash']);
  assert.deepEqual(distinctFamilyModels(glm).map(item => [item.key, item.label, item.harnesses]), [
    ['glm-5.4-air', 'GLM Air', ['codebuddy']], ['glm-5.4', 'GLM-5.4', ['zcode-cli']],
  ]);
  assert.deepEqual(distinctFamilyModels({
    models: [
      { model: 'deepseek-v4-flash', label: 'deepseek-v4-flash', harness: 'dsh', reasoning_levels: ['low'] },
      { model: 'DeepSeek-V4-Flash', label: 'DeepSeek-V4-Flash', harness: 'codebuddy', reasoning_levels: ['high'] },
    ],
  }).map(item => [item.key, item.label, item.harnesses]), [
    ['deepseek-v4-flash', 'DeepSeek-V4-Flash', ['dsh', 'codebuddy']],
  ]);
  assert.deepEqual(harnessOptionsForTarget(families, { model_family: 'glm', model: 'glm-5.4-air' }), ['codebuddy']);
  assert.deepEqual(harnessOptionsForTarget(families, { model_family: 'glm', harness: 'dsh' }), ['zcode-cli', 'codebuddy', 'dsh']);
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'glm', model: 'glm-5.4-air' }), ['low', 'high']);
  // 模型 ID 不含任何家族名时不归入任何家族：不能按「工具是哪个家族的默认载体」硬塞
  assert.equal(inferModelFamily(routing, 'codebuddy', 'minimax-m4', ''), '');
  // 可注入 Skill 来自 dev 同步包里的 skills/<名字>/SKILL.md
  assert.deepEqual(injectableSkills({ sync: { bundles: { dev: { files: ['AGENTS.md', 'skills/clear-expression/SKILL.md', 'skills/human-tone/SKILL.md', 'skills/clear-expression/refs/a.md'] } } } }), ['clear-expression', 'human-tone']);
  assert.deepEqual(injectableSkills({}), []);
});

test('validateAgentsDraft 在保存前拦下空槽位与空载体路由', () => {
  const t = makeT();
  const ok = {
    presets: { 'glm-all': { label: '全 GLM', default: { model_family: 'glm', reasoning: 'high' } } },
    model_routing: { glm: { cli: 'zcode-cli' }, deepseek: { cli: 'codebuddy' } },
    roles: {},
  };
  assert.equal(validateAgentsDraft(ok, t), '');
  assert.match(validateAgentsDraft({ ...ok, presets: { empty: { label: '空', slots: {} } } }, t), /empty/);
  assert.match(validateAgentsDraft({ ...ok, presets: { mixed: { label: '混编', slots: { plan: {}, review: { model_family: 'gpt' } } } } }, t), /mixed.*plan/);
  assert.match(validateAgentsDraft({ ...ok, model_routing: { glm: { cli: '', desktop: '' } } }, t), /glm/);
  // 载体只按模型族校验：岗位槽位写明具体 model 并用 harness 覆盖工具属于合法配置
  const pinned = {
    ...ok,
    presets: { custom: { label: '自定义', default: { model_family: 'glm', model: 'glm-5.4', harness: 'dsh', reasoning: 'max' } } },
    model_routing: { glm: { desktop: 'zcode-desktop' } },
  };
  assert.equal(validateAgentsDraft(pinned, t), '');
});

test('formationRows 在跨度超过 24 小时时默认取最近 24 小时窗口，可切换全部历史', () => {
  const HOUR = 60 * 60 * 1000;
  const now = Date.parse('2026-12-26T12:00:00Z');
  const task = (id, start, end, extra = {}) => ({
    state: 'completed', started_at: new Date(start).toISOString(), updated_at: new Date(end).toISOString(),
    request: { dispatch_id: id, host_id: 'worker', role: 'analyst', ...extra }, event: { summary: id },
  });
  // 5 天前的旧任务 + 今天的两次派单：总跨度 5 天
  const tasks = [
    task('old', now - 120 * HOUR, now - 119 * HOUR, { owner_session_id: 's-old' }),
    task('a', now - 2 * HOUR, now - 1.5 * HOUR),
    task('b', now - 1 * HOUR, now - 0.5 * HOUR),
  ];
  const full = formationRows(tasks, now, { fullHistory: true });
  assert.equal(full.overflow, true);
  assert.equal(full.windowed, false);
  const recent = formationRows(tasks, now);
  assert.equal(recent.windowed, true);
  assert.equal(recent.last - recent.first, TIMELINE_WINDOW_MS);
  // 旧任务完全落在窗口之前：隐藏且不占宽度；今天的任务不再被压成细线（各占窗口的 1/48 以上）
  const spans = recent.rows.flatMap(row => row.spans);
  const old = spans.find(span => span.task.request.dispatch_id === 'old');
  assert.equal(old.hidden, true);
  assert.equal(old.width, 0);
  assert.ok(spans.find(span => span.task.request.dispatch_id === 'a').width >= 100 / 48);
  // 跨度不超过 24 小时：不启用窗口
  const small = formationRows(tasks.slice(1), now);
  assert.equal(small.overflow, false);
  assert.equal(small.windowed, false);
  assert.equal(small.first, now - 2 * HOUR);
  // 跨天时起止时间带 MM/DD；同一天只有时刻（时刻格式与轨道标签一致，含秒）
  const clockText = ms => new Date(ms).toLocaleTimeString([], { hourCycle: 'h23' });
  const dayText = ms => new Date(ms).toLocaleDateString('zh', { month: '2-digit', day: '2-digit' });
  const from = Date.parse('2026-12-25T22:30:00'), to = Date.parse('2026-12-26T01:10:00');
  assert.equal(formatTimelineRange(from, to, 'zh'), `${dayText(from)} ${clockText(from)} – ${dayText(to)} ${clockText(to)}`);
  assert.match(formatTimelineRange(from, to, 'zh'), /^\d{2}\/\d{2} .+ – \d{2}\/\d{2} .+$/);
  const sameA = Date.parse('2026-12-26T09:00:00'), sameB = Date.parse('2026-12-26T10:00:00');
  assert.equal(formatTimelineRange(sameA, sameB, 'zh'), `${clockText(sameA)} – ${clockText(sameB)}`);
  assert.doesNotMatch(formatTimelineRange(sameA, sameB, 'zh'), /\d{2}\/\d{2}/);
  assert.equal(formatTimelineRange(Infinity, -Infinity, 'zh'), '—');
});

test('执行时序默认折叠到近 24 小时并提供切换按钮；route 解码模型 ID', () => {
  const HOUR = 60 * 60 * 1000;
  const now = Date.now();
  const mk = (id, start, end, extra = {}) => ({
    state: 'completed', started_at: new Date(start).toISOString(), updated_at: new Date(end).toISOString(),
    request: { dispatch_id: id, host_id: 'worker', execution: { harness: 'zcode-cli', model_id: 'account%3Acoding-plan%2Fglm-5.4', reasoning: 'max' }, ...extra },
    event: { summary: id, session_id: 'sess-' + id },
  });
  const tasks = [mk('old', now - 72 * HOUR, now - 71 * HOUR), mk('new', now - HOUR, now)];
  const panel = mount(h(Formation, { tasks, hostMap: {}, sessionMap: {}, workflowMap: {}, t: makeT() }));
  let tree = panel.render();
  const lanes = () => textOf(findAll(tree, node => hasClass(node, 'da-lanes')));
  // route() 解码 %3A / %2F 并去掉账号前缀；订阅计划以「· coding」后缀标出
  assert.match(textOf(tree), /worker · zcode-cli · glm-5\.4 · coding · max/);
  assert.doesNotMatch(textOf(tree), /%3A|%2F|coding-plan|account/);
  // 默认窗口：旧任务所在轨道给出「窗口之外」提示，不渲染它的 span
  assert.equal(findAll(tree, node => hasClass(node, 'da-span')).length, 1);
  assert.match(lanes(), /该子会话的任务都在当前时间窗之外/);
  const toggle = () => buttonByText(tree, zh.ui['formation.showAllHistory']);
  assert.ok(toggle());
  toggle().props.onClick();
  tree = panel.render();
  assert.equal(findAll(tree, node => hasClass(node, 'da-span')).length, 2);
  assert.ok(buttonByText(tree, zh.ui['formation.recent24h']));
  // 跨度不超过 24 小时：没有切换按钮
  panel.unmount();
  const small = mount(h(Formation, { tasks: [mk('a', now - 2 * HOUR, now - HOUR), mk('b', now - HOUR, now)], hostMap: {}, sessionMap: {}, workflowMap: {}, t: makeT() }));
  assert.equal(buttonByText(small.render(), zh.ui['formation.showAllHistory']), undefined);
  small.unmount();
});

test('WorkflowDecision 提供两步确认的关闭流程按钮，且不重复显示相同的等待原因与阶段结果', async () => {
  const actions = [];
  const runAction = (name, body, okMsg) => actions.push(okMsg ? [name, body, okMsg] : [name, body]);
  const wf = { mode: 'automatic', workflow_id: 'wf-stuck', project_id: 'demo', status: 'waiting_user', current_stage: 'verify',
    stages: [{ id: 'verify', label: '独立审查', status: 'waiting_user', wait_reason: '主机离线，审查无法继续', result: '主机离线，审查无法继续', dispatch_id: 'dsp-1' }] };
  const decision = mount(h(WorkflowDecision, { wf, busy: false, runAction, t: makeT() }));
  let tree = decision.render();
  // wait_reason 与 stage.result 是同一句话：只出现一次（带「等待原因」标签）
  assert.equal(textOf(tree).split('主机离线，审查无法继续').length - 1, 1);
  assert.match(textOf(tree), /等待原因: 主机离线，审查无法继续/);
  // 关闭流程：首次点击只进入确认态，不发请求；备注留空时使用默认说明
  const close = buttonByText(tree, zh.ui['workflow.close']);
  assert.ok(close);
  close.props.onClick();
  tree = decision.render();
  assert.equal(actions.length, 0);
  buttonByText(tree, zh.ui['workflow.closeConfirm']).props.onClick();
  assert.deepEqual(actions[0], ['workflow/close', { workflow_id: 'wf-stuck', project_id: 'demo', note: '人工关闭流程' }, zh.ui['notice.workflowClosed']]);
  decision.unmount();

  // 填写了备注则作为关闭说明；plan_draft 草案也可直接关闭丢弃
  const draft = mount(h(WorkflowDecision, { wf: { workflow_id: 'wf-draft', project_id: 'demo', status: 'plan_draft', summary: '共 3 步' }, busy: false, runAction, t: makeT() }));
  tree = draft.render();
  buttonByText(tree, zh.ui['workflow.close']).props.onClick();
  buttonByText(draft.render(), zh.ui['workflow.closeConfirm']).props.onClick();
  assert.deepEqual(actions[1], ['workflow/close', { workflow_id: 'wf-draft', project_id: 'demo', note: '人工关闭流程' }, zh.ui['notice.workflowClosed']]);
  draft.unmount();
  const noted = mount(h(WorkflowDecision, { wf, busy: false, runAction, t: makeT() }));
  tree = noted.render();
  findAll(tree, n => n.type === 'input' && n.props['aria-label'] === zh.ui['workflow.reason'])[0].props.onChange({ target: { value: ' 旧流程作废 ' } });
  buttonByText(noted.render(), zh.ui['workflow.close']).props.onClick();
  buttonByText(noted.render(), zh.ui['workflow.closeConfirm']).props.onClick();
  assert.equal(actions[2][1].note, '旧流程作废');
  // 批准 / 打回仍带上同一备注
  buttonByText(noted.render(), zh.ui['workflow.reject']).props.onClick();
  assert.deepEqual(actions[3], ['workflow/approve', { workflow_id: 'wf-stuck', project_id: 'demo', stage_id: 'verify', dispatch_id: 'dsp-1', decision: 'reject', note: '旧流程作废' }]);
  noted.unmount();
});

// ---------- 设置 Tab：轻量热配置（模型优先、全下拉） ----------

const agentsFixture = () => ({
  model_routing: {
    deepseek: { cli: 'codebuddy' },
    gemini: { cli: 'agy-cli', desktop: 'antigravity-app' },
    glm: { cli: 'zcode-cli', desktop: 'zcode-desktop' },
    gpt: { cli: 'codex-cli', desktop: 'chatgpt-desktop' },
  },
  presets: {
    'balanced-mix': {
      label: '日常混编',
      slots: { plan: { model_family: 'gemini', reasoning: 'high' }, interactive: { model_family: 'gemini', reasoning: 'high' }, execute: { model_family: 'glm', reasoning: 'high' },
        review: { model_family: 'deepseek', reasoning: 'max' }, walkthrough: { model_family: 'gpt', reasoning: 'medium' } },
    },
    'gpt-prime': { label: 'GPT 满血期', default: { model_family: 'gpt', reasoning: 'xhigh' } },
    'glm-all': { label: '全 GLM', default: { model_family: 'glm', reasoning: 'high' } },
  },
  mcps: { playwright: { transport: 'stdio', cmd: ['npx', '-y', '@playwright/mcp@latest'] } },
  roles: {
    reviewer: { label: '独立检查者', archetype: 'review', surface: 'cli', read_only: true, isolation: 'independent_ro', inject_skills: ['clear-expression'] },
    walkthrough_verifier: { label: '独立试用 / 读者盲测者', archetype: 'walkthrough', surface: 'desktop', read_only: true, isolation: 'standard', inject_skills: ['clear-expression'], enable_mcps: ['playwright'], block_native: [] },
  },
});

const settingsState = () => ({
  hosts: {
    'control-local': { host_id: 'control-local', display_name: '主控本机', state: 'online' },
    worker: { host_id: 'worker', display_name: 'Linux 主工作机', state: 'online', harnesses: [
      { name: 'zcode-cli', driver: 'acp', surface: 'cli', available: true, models: [{ id: 'glm-5.4', label: 'GLM-5.4', reasoning_levels: ['low', 'high', 'max'], default_reasoning: 'high' }] },
      { name: 'codebuddy', driver: 'acp', surface: 'cli', available: true, models: [{ id: 'deepseek-v4.1-flash', label: 'DeepSeek Flash', reasoning_levels: ['low', 'high', 'max'] }] },
    ] },
    'mac-walk': { host_id: 'mac-walk', display_name: 'macOS 桌面机', state: 'online', harnesses: [
      { name: 'antigravity-app', driver: 'cua-desktop', surface: 'desktop', available: true, models: [{ id: 'gemini-3-pro', label: 'Gemini 3 Pro', reasoning_levels: ['low', 'high'] }] },
    ] },
  },
  settings: { sync_cron: '0 9,21 * * *', default_primary_host: 'worker', default_mcp_backend: 'serena', no_progress_min: 10, control_listen: '0.0.0.0:7700', local_api: '127.0.0.1:7701' },
});

test('SettingsView 渲染四个分区：排班预设、模型载体路由、角色装备与基础运行维护', () => {
  const draft = agentsFixture();
  const sections = textOf(findAll(createRenderer().render(h(views.SettingsView, {
    state: settingsState(), draft, revision: 'rev1234567890', builtinPresets: ['balanced-mix', 'gpt-prime'], basic: basicFromSettings(settingsState().settings),
    onAgentsChange() {}, onBasicChange() {}, onSaveAgents() {}, onReloadAgents() {}, onSaveSettings() {}, t: makeT(),
  })), node => hasClass(node, 'da-settings-section')));
  for (const title of ['模型排班预设', '模型载体路由', '岗位角色装备与隔离', '基础运行与维护']) assert.ok(sections.includes(title), title);
  // 基础设置四个可编辑项 + 控制面接口只读展示 + 保存按钮
  const tree = createRenderer().render(h(views.SettingsView, {
    state: settingsState(), draft, revision: 'rev1234567890', builtinPresets: ['balanced-mix', 'gpt-prime'], basic: basicFromSettings(settingsState().settings),
    onAgentsChange() {}, onBasicChange() {}, onSaveAgents() {}, onReloadAgents() {}, onSaveSettings() {}, t: makeT(),
  }));
  const labels = findAll(tree, node => ['input', 'select'].includes(node.type)).map(node => node.props['aria-label']);
  for (const label of ['定时差异同步 (Cron)', '默认开发主机', '默认代码 MCP', '无进展提醒(分钟)']) assert.ok(labels.includes(label), label);
  assert.match(textOf(tree), /0\.0\.0\.0:7700/);
  assert.match(textOf(tree), /127\.0\.0\.1:7701/);
  assert.equal(findAll(tree, node => node.type === 'input' && node.props['aria-label']?.includes('控制面')).length, 0);
  assert.ok(buttonByText(tree, zh.ui['settings.save']));
  // 未改动前两个保存按钮均禁用；revision 以短指纹显示
  assert.equal(buttonByText(tree, zh.ui['settings.save']).props.disabled, true);
  assert.equal(buttonByText(tree, zh.ui['settings.saveAgents']).props.disabled, true);
  assert.match(textOf(tree), /agents\.yaml · #rev12345/);
  // 没有原始 YAML 文本框：编辑全部是下拉 / 短输入
  assert.equal(findAll(tree, node => node.type === 'textarea').length, 0);
  assert.equal(findAll(tree, node => node.type === 'pre').length, 0);
});

// 受控草稿测试台：onAgentsChange 回写当前草稿，用于验证联动后的界面状态（SettingsView 的草稿由 client.js 持有）
function controlledSettings(draft, extra = {}) {
  const changes = [];
  const held = { draft };
  const el = () => h(views.SettingsView, {
    state: settingsState(), draft: held.draft, revision: 'r1', builtinPresets: [], basic: basicFromSettings({}),
    onAgentsChange: next => { changes.push(next); held.draft = next; },
    onBasicChange() {}, onSaveAgents() {}, onReloadAgents() {}, onSaveSettings() {}, t: makeT(),
    ...extra,
  });
  const app = mount(el());
  return { changes, el, draft: () => held.draft, render: () => app.render(el()), unmount: () => app.unmount() };
}

// 排班方式卡片 / 下拉多选 / 隔离级别单选卡片的定位辅助
const modeCard = (nodes, title) => findAll(nodes, node => isButton(node) && hasClass(node, 'da-mode-card')
  && textOf(findAll([node], child => hasClass(child, 'da-mode-title'))) === title)[0];
const pressedModes = tree => findAll(tree, node => isButton(node) && hasClass(node, 'da-mode-card') && node.props['aria-pressed'] === true)
  .map(node => textOf(findAll([node], child => hasClass(child, 'da-mode-title'))));
// 下拉多选：触发器按「字段名：」前缀定位，选项按「字段名 · 选项」定位；收起时不渲染任何选项。
const multiSelect = (nodes, legend) => findAll(nodes, node => isButton(node) && hasClass(node, 'da-ms-trigger')
  && String(node.props['aria-label']).startsWith(`${legend}：`))[0];
const msText = trigger => textOf(findAll([trigger], child => hasClass(child, 'da-ms-text')));
const msOption = (nodes, label) => findAll(nodes, node => node.props.role === 'option' && node.props['aria-label'] === label)[0];
const msOptions = (nodes, legend) => findAll(nodes, node => node.props.role === 'option' && String(node.props['aria-label']).startsWith(`${legend} · `));
const checkedRadio = nodes => findAll(nodes, node => isButton(node) && node.props.role === 'radio' && node.props['aria-checked'] === true)
  .map(node => textOf(findAll([node], child => hasClass(child, 'da-choice-title'))));

// 同一家族内有顶配 / 快速两档，且同一模型在不同工具下 ID 写法不同；codebuddy 上的 MiniMax 不属于任何家族。
const modelRichState = () => {
  const state = settingsState();
  state.hosts.worker.harnesses = [
    { name: 'zcode-cli', driver: 'acp', surface: 'cli', available: true, models: [
      { id: 'glm-5.4', label: 'GLM-5.4', reasoning_levels: ['low', 'high', 'max'], default_reasoning: 'high' },
      { id: 'account%3Abigmodel-individual-coding-plan/GLM-5.3-Flash', label: 'BigModel Individual Coding Plan: GLM-5.3-Flash', reasoning_levels: ['low', 'high', 'max'] },
    ] },
    { name: 'dsh', driver: 'acp', surface: 'cli', available: true, models: [
      { id: 'glm-5.3-flash', label: 'GLM-5.3-Flash', reasoning_levels: ['off', 'low', 'high', 'max'], default_reasoning: 'high' },
      { id: 'deepseek-v4.1-flash', label: 'DeepSeek V4.1 Flash', reasoning_levels: ['off', 'low', 'high', 'max'] },
    ] },
    { name: 'codebuddy', driver: 'acp', surface: 'cli', available: true, models: [
      { id: 'deepseek-v4-pro', label: 'DeepSeek-V4-Pro', reasoning_levels: ['low', 'high', 'xhigh', 'max'] },
      { id: 'deepseek-v4.1-flash', label: 'DeepSeek-V4.1-Flash', reasoning_levels: ['low', 'high', 'max'] },
      { id: 'minimax-m4', label: 'MiniMax-M4', reasoning_levels: ['low', 'high'] },
    ] },
  ];
  return state;
};

test('SettingsView 排班预设：排班方式卡片有明确选中态；内置预设不可删除；岗位卡片按模型族分组选具体模型、档位联动、覆盖工具默认收起', () => {
  const tr = makeT();
  let saved = null;
  const draft = agentsFixture();
  const ctl = controlledSettings(draft, {
    state: modelRichState(), builtinPresets: ['balanced-mix', 'gpt-prime', 'gemini-all'], agentsDirty: false, t: tr,
    onSaveAgents: data => { saved = data; },
  });
  const changes = ctl.changes;
  let tree = ctl.render();
  // 默认选中首个（内置 balanced-mix）：删除按钮禁用并带说明
  const presetSelect = selectByLabel(tree, zh.ui['settings.presetsTitle']);
  assert.equal(presetSelect.props.value, 'balanced-mix');
  assert.deepEqual(optionsOf(presetSelect).map(([value, text]) => [value, text]), [['balanced-mix', '日常混编'], ['gpt-prime', 'GPT 满血期'], ['glm-all', '全 GLM']]);
  const deleteBtn = buttonByText(tree, zh.ui['settings.deletePreset']);
  assert.equal(deleteBtn.props.disabled, true);
  assert.equal(deleteBtn.props.title, zh.ui['settings.presetBuiltin']);
  // 排班方式是两张带单选标记与说明的卡片：只有选中的那张 aria-pressed=true
  assert.deepEqual(pressedModes(tree), [zh.ui['settings.presetModeMix']]);
  assert.equal(modeCard(tree, zh.ui['settings.presetModeDefault']).props['aria-pressed'], false);
  assert.match(textOf([modeCard(tree, zh.ui['settings.presetModeMix'])]), new RegExp(zh.ui['settings.presetModeMixHint']));

  // 混编 5 张岗位卡片（两行紧凑卡片，不再有 5 列平铺的网格行）
  const execute = zh.ui['settings.archetype.execute'];
  const slotCards = () => findAll(tree, node => hasClass(node, 'da-slot-card'));
  const execCard = () => [slotCards().find(node => node.props['data-archetype'] === 'execute')];
  const execModel = () => selectByLabel(execCard(), `${execute} · ${zh.ui['settings.specificModel']}`);
  const execReason = () => selectByLabel(execCard(), zh.ui['workflow.nodeReasoning'].replace('{stage}', execute));
  const execHarness = () => selectByLabel(execCard(), `${execute} · ${zh.ui['settings.harnessOverride']}`);
  const overrideToggle = () => findAll(execCard(), node => isButton(node) && hasClass(node, 'da-slot-toggle'))[0];
  const routeTag = () => findAll(execCard(), node => hasClass(node, 'da-route-tag'))[0];
  assert.equal(slotCards().length, 5);
  assert.equal(findAll(tree, node => hasClass(node, 'da-slot-row')).length, 0);
  // 「覆盖工具」默认收起：只写了家族的旧配置槽位没有显式 harness，工具下拉不渲染
  assert.equal(overrideToggle().props['aria-expanded'], false);
  assert.equal(findAll(execCard(), node => node.type === 'select' && node.props['aria-label'] === `${execute} · ${zh.ui['settings.harnessOverride']}`).length, 0);
  // 首行载体标签：按草稿解析出的家族 CLI 首选；只写家族属于软提醒，不转黄
  assert.equal(textOf([routeTag()]), '→ zcode-cli');
  assert.equal(routeTag().props['data-warn'], 'false');
  // 未指定具体模型时下拉不再注入旧占位项
  assert.equal(execModel().props.value, '');
  assert.doesNotMatch(textOf(execCard()), /未指定具体模型/);
  // 具体模型下拉按模型族 <optgroup> 分组：探测池有模型的家族按路由顺序在前；不再展示顶配档/快速档后缀
  assert.deepEqual(findAll([execModel()], node => node.type === 'optgroup').map(node => node.props.label), ['deepseek', 'gemini', 'glm', `gpt · ${zh.ui['settings.familyNoModels']}`]);
  assert.deepEqual(optionsOf(execModel()).map(([value, text]) => [value, text]), [
    ['deepseek::deepseek-v4.1-flash', 'DeepSeek V4.1 Flash'],
    ['deepseek::deepseek-v4-pro', 'DeepSeek-V4-Pro'],
    ['gemini::gemini-3-pro', 'Gemini 3 Pro'],
    ['glm::glm-5.3-flash', 'GLM-5.3-Flash'],
    ['glm::glm-5.4', 'GLM-5.4'],
  ]);
  assert.doesNotMatch(textOf([execModel()]), /顶配档|快速档/);
  // 未选具体模型：档位取家族并集
  assert.deepEqual(optionsOf(execReason()).map(([value]) => value), ['', 'low', 'high', 'max', 'off']);
  assert.equal(execReason().props.value, 'high');
  // 选具体模型：同步写入 model_family + model，草稿里不再有旧配置的「未指定」状态
  execModel().props.onChange({ target: { value: 'glm::glm-5.3-flash' } });
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].slots.execute, { model_family: 'glm', reasoning: 'high', model: 'glm-5.3-flash' });
  assert.equal(execModel().props.value, 'glm::glm-5.3-flash');
  // 档位严格联动到新型号在探测池里出现过的档位；当前档位仍可用则保留
  assert.deepEqual(optionsOf(execReason()).map(([value]) => value), ['', 'low', 'high', 'max', 'off']);
  assert.equal(execReason().props.value, 'high');
  assert.equal(routeTag().props['data-warn'], 'false');
  assert.doesNotMatch(textOf(execCard()), /建议选定一个具体模型/);
  // 跨族选型：选仅 codebuddy 提供的 deepseek-v4-pro，家族随型号一起改写
  execModel().props.onChange({ target: { value: 'deepseek::deepseek-v4-pro' } });
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].slots.execute, { model_family: 'deepseek', reasoning: 'high', model: 'deepseek-v4-pro' });
  assert.deepEqual(optionsOf(execReason()).map(([value]) => value), ['', 'low', 'high', 'xhigh', 'max']);
  assert.equal(textOf([routeTag()]), '→ codebuddy');
  // 切模型时用 alignReasoningLevel 就近对齐思考档位：xhigh 换到只支持 low/high/max 的 GLM-5.4 时就近对齐为 high
  execReason().props.onChange({ target: { value: 'xhigh' } });
  tree = ctl.render();
  execModel().props.onChange({ target: { value: 'glm::glm-5.4' } });
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].slots.execute, { model_family: 'glm', reasoning: 'high', model: 'glm-5.4' });
  // 「覆盖工具」点开后才出现工具下拉；候选只列提供该型号的工具，当前值始终保留
  overrideToggle().props.onClick();
  tree = ctl.render();
  assert.equal(overrideToggle().props['aria-expanded'], true);
  assert.deepEqual(optionsOf(execHarness()).map(([value]) => value), ['', 'zcode-cli']);
  execHarness().props.onChange({ target: { value: 'zcode-cli' } });
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].slots.execute, { model_family: 'glm', reasoning: 'high', model: 'glm-5.4', harness: 'zcode-cli' });
  // 显式指定了工具的槽位：工具覆盖区默认展开
  assert.equal(overrideToggle().props['aria-expanded'], true);
  // 其余 4 个岗位与路由 / 角色原样保留
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].slots.plan, { model_family: 'gemini', reasoning: 'high' });
  assert.deepEqual(changes.at(-1).model_routing, draft.model_routing);
  assert.deepEqual(changes.at(-1).roles, draft.roles);

  // 切到「全局主力」后再切回「按 5 类岗位混编」：完整恢复切换前的 5 类岗位配置，不丢失任何配置
  const savedSlotsBeforeSwitch = structuredClone(changes.at(-1).presets['balanced-mix'].slots);
  modeCard(tree, zh.ui['settings.presetModeDefault']).props.onClick();
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].default, { model_family: 'gemini', reasoning: 'high' });
  assert.equal(changes.at(-1).presets['balanced-mix'].slots, undefined);
  assert.deepEqual(pressedModes(tree), [zh.ui['settings.presetModeDefault']]);
  modeCard(tree, zh.ui['settings.presetModeMix']).props.onClick();
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).presets['balanced-mix'].slots, savedSlotsBeforeSwitch);
  assert.equal(changes.at(-1).presets['balanced-mix'].default, undefined);
  // 本身起始为「全局主力」的预设切到混编时，按 default 初始化 5 个岗位
  selectByLabel(tree, zh.ui['settings.presetsTitle']).props.onChange({ target: { value: 'gpt-prime' } });
  tree = ctl.render();
  modeCard(tree, zh.ui['settings.presetModeMix']).props.onClick();
  tree = ctl.render();
  assert.deepEqual(Object.keys(changes.at(-1).presets['gpt-prime'].slots).sort(), ['execute', 'interactive', 'plan', 'review', 'walkthrough']);
  selectByLabel(tree, zh.ui['settings.presetsTitle']).props.onChange({ target: { value: 'balanced-mix' } });
  tree = ctl.render();

  // 编辑显示名称
  findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.presetLabel'])[0].props.onChange({ target: { value: '日常混编 v2' } });
  assert.equal(changes.at(-1).presets['balanced-mix'].label, '日常混编 v2');
  // 修改的是副本：原始草稿对象不被就地改写
  assert.equal(draft.presets['balanced-mix'].label, '日常混编');

  // 新建预设：ID 校验（非法 / 重复给出不同提示），创建后自动选中新预设并登记草稿
  buttonByText(tree, zh.ui['settings.newPreset']).props.onClick();
  tree = ctl.render();
  const idInput = findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.presetIdPlaceholder'])[0];
  idInput.props.onChange({ target: { value: 'glm-all' } });
  tree = ctl.render();
  assert.match(textOf(tree), new RegExp(zh.ui['settings.presetIdTaken']));
  assert.equal(buttonByText(tree, zh.ui['settings.createPreset']).props.disabled, true);
  idInput.props.onChange({ target: { value: 'Bad ID' } });
  assert.match(textOf(ctl.render()), new RegExp(zh.ui['settings.presetIdInvalid']));
  // 用户自建预设可删除；删除后自动选中首个预设
  selectByLabel(tree, zh.ui['settings.presetsTitle']).props.onChange({ target: { value: 'glm-all' } });
  tree = ctl.render();
  assert.equal(buttonByText(tree, zh.ui['settings.deletePreset']).props.disabled, false);
  buttonByText(tree, zh.ui['settings.deletePreset']).props.onClick();
  tree = ctl.render();
  assert.equal(changes.at(-1).presets['glm-all'], undefined);
  assert.equal(selectByLabel(tree, zh.ui['settings.presetsTitle']).props.value, 'balanced-mix');
  // 未标记 dirty 时保存按钮禁用（组件不在 onClick 里二次拦截，依赖 disabled）
  assert.equal(buttonByText(tree, zh.ui['settings.saveAgents']).props.disabled, true);
  assert.equal(saved, null);
  ctl.unmount();
  const dirty = mount(h(views.SettingsView, {
    state: modelRichState(), draft, revision: 'r1', builtinPresets: ['balanced-mix'], basic: basicFromSettings({}), agentsDirty: true,
    onAgentsChange() {}, onBasicChange() {}, onSaveAgents: data => { saved = data; }, onReloadAgents() {}, onSaveSettings() {}, t: tr,
  }));
  buttonByText(dirty.render(), zh.ui['settings.saveAgents']).props.onClick();
  assert.deepEqual(saved, draft);
  assert.notEqual(saved, draft);
  dirty.unmount();
});

test('SettingsView 模型载体路由：三列家族路由表按探测能力过滤选项并标注「未探测到」，不再有「按模型指定」', () => {
  const draft = agentsFixture();
  const ctl = controlledSettings(draft, { state: modelRichState() });
  const changes = ctl.changes;
  let tree = ctl.render();
  const unset = zh.ui['settings.unset'], carrierNotProbed = zh.ui['settings.carrierNotProbed'];
  const routingCLI = zh.ui['settings.routingCLI'], routingDesktop = zh.ui['settings.routingDesktop'];
  // 表头三列：模型族 / CLI 首选 / 桌面端首选
  const head = findAll(tree, node => hasClass(node, 'da-routing-head'))[0];
  assert.deepEqual(findAll([head], node => node.type === 'span').map(node => textOf([node])), [zh.ui['settings.routingFamily'], routingCLI, routingDesktop]);
  // 每个家族一行三列；只列出探测到该家族模型的工具
  const rows = () => findAll(tree, node => hasClass(node, 'da-routing-row') && !hasClass(node, 'da-routing-head'));
  assert.deepEqual(rows().map(row => textOf(findAll([row], node => hasClass(node, 'da-routing-family-name')))), ['deepseek', 'gemini', 'glm', 'gpt']);
  assert.deepEqual(optionsOf(selectByLabel(tree, `glm · ${routingCLI}`)).map(([value, text]) => [value, text]), [['', unset], ['zcode-cli', 'zcode-cli'], ['dsh', 'dsh']]);
  // glm 的探测模型都在 CLI 端：桌面端候选为空，现有桌面载体 zcode-desktop 标注未探测到
  assert.deepEqual(optionsOf(selectByLabel(tree, `glm · ${routingDesktop}`)).map(([value, text]) => [value, text]), [['', unset], ['zcode-desktop', `zcode-desktop · ${carrierNotProbed}`]]);
  assert.deepEqual(optionsOf(selectByLabel(tree, `deepseek · ${routingCLI}`)).map(([value]) => value), ['', 'dsh', 'codebuddy']);
  assert.deepEqual(optionsOf(selectByLabel(tree, `gemini · ${routingCLI}`)).map(([value]) => value), ['', 'agy-cli']);
  assert.deepEqual(optionsOf(selectByLabel(tree, `gemini · ${routingDesktop}`)).map(([value]) => value), ['', 'antigravity-app']);
  // 已移除「按模型指定」按钮与子模型覆盖行
  assert.equal(findAll(tree, node => isButton(node) && /按模型指定/.test(textOf([node]))).length, 0);
  assert.equal(findAll(tree, node => hasClass(node, 'da-routing-model')).length, 0);
  assert.equal(findAll(tree, node => hasClass(node, 'da-routing-actions')).length, 0);
  // 切换 deepseek 的 CLI 首选：只改这一项，其它家族不动
  selectByLabel(tree, `deepseek · ${routingCLI}`).props.onChange({ target: { value: 'dsh' } });
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).model_routing.deepseek, { cli: 'dsh' });
  assert.deepEqual(changes.at(-1).model_routing.glm, draft.model_routing.glm);
  assert.equal('models' in changes.at(-1).model_routing.glm, false);
  // 清空唯一的一端会让草稿无法保存（validateAgentsDraft 拦截），但界面仍允许先清空再选另一端
  selectByLabel(tree, `deepseek · ${routingCLI}`).props.onChange({ target: { value: '' } });
  tree = ctl.render();
  // 家族行保留（方便再选另一端），但两端都空时保存前会被拦下
  assert.deepEqual(changes.at(-1).model_routing.deepseek, {});
  assert.match(validateAgentsDraft(changes.at(-1), makeT()), /deepseek/);
  ctl.unmount();
});

test('SettingsView 岗位角色：默认折叠成摘要行，点开后用只读开关 / 隔离单选卡片 / 下拉多选配置', () => {
  const draft = agentsFixture();
  const state = modelRichState();
  state.sync = { bundles: { dev: { files: ['AGENTS.md', 'skills/clear-expression/SKILL.md', 'skills/human-tone/SKILL.md'] } } };
  const ctl = controlledSettings(draft, { state });
  const changes = ctl.changes;
  let tree = ctl.render();
  // 角色：卡片显示名称、ID、岗位类型与运行面；「只读」是可编辑开关而不是静态徽标
  const roleCards = () => findAll(tree, node => hasClass(node, 'da-role-card') && node.props['data-isolation']);
  assert.equal(roleCards().length, 2);
  // 角色卡都是 <details>，默认折叠（没有 open 属性）
  for (const card of roleCards()) {
    assert.equal(card.type, 'details');
    assert.equal(card.props.open, undefined, '角色卡默认折叠');
  }
  // 摘要行：角色中文名 · ID · 岗位类型 · 运行面 · 隔离级别 · 只读 · 注入 X
  const summaryText = card => textOf(findAll([card], node => hasClass(node, 'da-role-summary')));
  assert.match(summaryText(roleCards()[0]), /独立检查者reviewer独立审查cli独立只读只读运行注入 1/);
  assert.match(summaryText(roleCards()[1]), /独立试用 \/ 读者盲测者walkthrough_verifier独立走查desktop常规只读运行注入 1/);
  const reviewer = () => roleCards()[0].children;
  assert.match(textOf(reviewer()), /独立检查者reviewer独立审查cli/);
  const readOnlySwitch = nodes => findAll(nodes, node => node.type === 'input' && node.props.type === 'checkbox')[0];
  assert.equal(readOnlySwitch(reviewer()).props.checked, true);
  // 隔离级别是带说明的单选卡片
  const radios = nodes => findAll(nodes, node => isButton(node) && node.props.role === 'radio');
  assert.deepEqual(checkedRadio(reviewer()), [zh.ui['settings.isolation.independent_ro']]);
  assert.match(textOf([radios(reviewer())[1]]), new RegExp(zh.ui['settings.isolationHint.independent_ro']));
  // 注入 Skills：候选来自 dev 同步包；下拉收起时触发器显示已选清单，点开才出现带勾选框的选项
  const skills = zh.ui['settings.injectSkills'];
  const mcp = zh.ui['settings.mcps'];
  const block = zh.ui['settings.blockNative'];
  const skillBox = () => multiSelect(reviewer(), skills);
  assert.equal(skillBox().props['aria-expanded'], false);
  assert.equal(skillBox().props.disabled, false);
  assert.equal(msText(skillBox()), 'clear-expression');
  assert.equal(msOptions(reviewer(), skills).length, 0);
  skillBox().props.onClick();
  tree = ctl.render();
  assert.equal(skillBox().props['aria-expanded'], true);
  assert.deepEqual(msOptions(reviewer(), skills).map(node => [node.props['aria-label'], node.props['aria-selected']]), [
    [`${skills} · clear-expression`, true], [`${skills} · human-tone`, false],
  ]);
  assert.match(textOf([msOption(reviewer(), `${skills} · clear-expression`)]), /clear-expression/);
  msOption(reviewer(), `${skills} · human-tone`).props.onClick();
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).roles.reviewer.inject_skills, ['clear-expression', 'human-tone']);
  // 菜单保持展开以便连续勾选，触发器实时汇总已选项
  assert.equal(skillBox().props['aria-expanded'], true);
  assert.equal(msText(skillBox()), 'clear-expression、human-tone');
  assert.equal(skillBox().props.title, 'clear-expression、human-tone');
  msOption(reviewer(), `${skills} · clear-expression`).props.onClick();
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).roles.reviewer.inject_skills, ['human-tone']);
  skillBox().props.onClick();
  tree = ctl.render();
  assert.equal(skillBox().props['aria-expanded'], false);
  assert.equal(msOptions(reviewer(), skills).length, 0);
  // 屏蔽原生能力：六项固定候选；未选时触发器显示占位文案
  assert.equal(msText(multiSelect(reviewer(), block)), zh.ui['settings.multiSelectNone']);
  multiSelect(reviewer(), block).props.onClick();
  tree = ctl.render();
  assert.equal(msOptions(reviewer(), block).length, 6);
  msOption(reviewer(), `${block} · ${zh.ui['settings.blockNativeItem.memory']}`).props.onClick();
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).roles.reviewer.block_native, ['memory']);
  // 按需 MCP：候选来自 mcps 定义
  multiSelect(reviewer(), mcp).props.onClick();
  tree = ctl.render();
  assert.deepEqual(msOptions(reviewer(), mcp).map(node => node.props['aria-label']), [`${mcp} · playwright`]);
  msOption(reviewer(), `${mcp} · playwright`).props.onClick();
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).roles.reviewer.enable_mcps, ['playwright']);

  // 盲测者：先关掉只读，再切到「独立只读」时按名称约定自动重新开启只读运行
  const blind = () => roleCards()[1].children;
  readOnlySwitch(blind()).props.onChange({ target: { checked: false } });
  tree = ctl.render();
  assert.equal(changes.at(-1).roles.walkthrough_verifier.read_only, false);
  radios(blind())[1].props.onClick();
  tree = ctl.render();
  assert.deepEqual([changes.at(-1).roles.walkthrough_verifier.isolation, changes.at(-1).roles.walkthrough_verifier.read_only], ['independent_ro', true]);
  assert.deepEqual(checkedRadio(blind()), [zh.ui['settings.isolation.independent_ro']]);
  // 切到零剧透时若注入 Skills 下拉正开着：菜单立即收起，两组下拉禁用；屏蔽原生能力仍可勾选
  multiSelect(blind(), skills).props.onClick();
  tree = ctl.render();
  assert.equal(multiSelect(blind(), skills).props['aria-expanded'], true);
  radios(blind())[2].props.onClick();
  tree = ctl.render();
  const { inject_skills, enable_mcps, ...rest } = draft.roles.walkthrough_verifier;
  assert.deepEqual(changes.at(-1).roles.walkthrough_verifier, { ...rest, isolation: 'zero_spoiler', read_only: true });
  assert.equal(multiSelect(blind(), skills).props['aria-expanded'], false);
  assert.equal(msOptions(blind(), skills).length, 0);
  assert.equal(multiSelect(blind(), skills).props.disabled, true);
  assert.equal(multiSelect(blind(), mcp).props.disabled, true);
  assert.equal(multiSelect(blind(), block).props.disabled, false);
  multiSelect(blind(), block).props.onClick();
  const banner = findAll(blind(), node => hasClass(node, 'da-banner-warn'))[0];
  assert.ok(textOf([banner]).includes(zh.ui['settings.zeroSpoilerCleared']));
  // 告警条是角色正文的直接子级（占满整行），不再挤在隔离级别的两列行里
  const roleBody = findAll(blind(), node => hasClass(node, 'da-role-body'))[0];
  assert.ok(roleBody.children.includes(banner));
  assert.ok(findAll(blind(), node => hasClass(node, 'da-kv-row-stack')).length === 0);
  assert.equal(findAll(blind(), node => hasClass(node, 'da-kv-row-stacked')).length, 2);
  // 切回常规：两组下拉重新可用且不会自动弹开，清空后的值不自动恢复
  radios(blind())[0].props.onClick();
  tree = ctl.render();
  assert.equal(multiSelect(blind(), skills).props.disabled, false);
  assert.equal(multiSelect(blind(), skills).props['aria-expanded'], false);
  assert.equal(msText(multiSelect(blind(), skills)), zh.ui['settings.multiSelectNone']);
  multiSelect(blind(), mcp).props.onClick();
  tree = ctl.render();
  assert.deepEqual(msOptions(blind(), mcp).map(node => node.props['aria-selected']), [false]);
  // 原始草稿对象未被就地改写
  assert.deepEqual(draft.roles.walkthrough_verifier.inject_skills, ['clear-expression']);
  ctl.unmount();

  // 原始草稿对象未被就地改写
  assert.deepEqual(draft.roles.walkthrough_verifier.inject_skills, ['clear-expression']);
  ctl.unmount();

  // 没有可选项时下拉禁用：触发器显示空状态短句，说明文字换成「怎么才会有可选项」
  const emptyDraft = agentsFixture();
  delete emptyDraft.roles.reviewer.inject_skills;
  delete emptyDraft.mcps;
  const empty = controlledSettings(emptyDraft);
  const emptyTree = empty.render();
  const emptyReviewer = () => findAll(emptyTree, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[0].children;
  const skillLabel = zh.ui['settings.injectSkills'], mcpLabel = zh.ui['settings.mcps'];
  assert.equal(multiSelect(emptyReviewer(), skillLabel).props.disabled, true);
  assert.equal(msText(multiSelect(emptyReviewer(), skillLabel)), zh.ui['settings.injectSkillsNone']);
  assert.ok(textOf(emptyReviewer()).includes(zh.ui['settings.injectSkillsEmptyHint']));
  assert.equal(multiSelect(emptyReviewer(), mcpLabel).props.disabled, true);
  assert.equal(msText(multiSelect(emptyReviewer(), mcpLabel)), zh.ui['settings.mcpNone']);
  assert.ok(textOf(emptyReviewer()).includes(zh.ui['settings.mcpEmptyHint']));
  empty.unmount();
  // 选项清单里没有、但配置里已写的值：保留在下拉中并标「未找到」，可取消勾选
  const missingState = settingsState();
  missingState.sync = { bundles: { dev: { files: ['skills/clear-expression/SKILL.md'] } } };
  const staleDraft = agentsFixture();
  staleDraft.roles.reviewer.inject_skills = ['ghost-skill'];
  const stale = controlledSettings(staleDraft, { state: missingState });
  const staleTree = stale.render();
  const staleReviewer = () => findAll(staleTree, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[0].children;
  multiSelect(staleReviewer(), skillLabel).props.onClick();
  const openTree = stale.render();
  const openReviewer = () => findAll(openTree, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[0].children;
  const options = msOptions(openReviewer(), skillLabel);
  assert.deepEqual(options.map(node => [node.props['aria-label'], node.props['aria-selected'], node.props.title]), [
    [`${skillLabel} · clear-expression`, false, 'clear-expression'], [`${skillLabel} · ghost-skill`, true, zh.ui['settings.valueMissing']],
  ]);
  assert.equal(findAll([options[1]], node => hasClass(node, 'da-ms-missing')).length, 1);
  options[1].props.onClick();
  // 取消最后一个勾选后清单为空，键直接删除
  assert.equal(stale.changes.at(-1).roles.reviewer.inject_skills, undefined);
  stale.unmount();
});

test('SettingsView 套用到工作流预览：无 bridge 时回退 state.workflow_previews，有 bridge 时防抖调用 workflow/preview 刷新主机/工具/模型/思考档位', async () => {
  const draft = agentsFixture();
  const state = modelRichState();
  state.workflow_previews = {
    'l1-quick': {
      id: 'l1-quick', label: 'L1 轻量直通', max_fix_rounds: 1,
      stages: [{ id: 'execute', label: '执行与局部核对', role: 'implementer', archetype: 'execute', surface: 'cli',
        host_id: 'worker', host_name: 'Linux worker', harness: 'zcode-cli', model_id: 'glm-5.4', model_label: 'GLM-5.4', reasoning: 'high' }],
    },
    'l2-standard': {
      id: 'l2-standard', label: 'L2 标准协作', max_fix_rounds: 2,
      stages: [
        { id: 'design', label: '出方案', role: 'designer', archetype: 'plan', surface: 'cli',
          host_id: 'worker', host_name: 'Linux worker', harness: 'agy-cli', model_id: '', model_label: '', reasoning: 'high',
          human_gate: 'direction', warning: '工具 agy-cli 在主机 worker 上不可用', warning_level: 'warn' },
        { id: 'execute', label: '动手执行与自查', role: 'implementer', archetype: 'execute', surface: 'cli',
          host_id: 'worker', host_name: 'Linux worker', harness: 'zcode-cli', model_id: 'glm-5.4', model_label: 'GLM-5.4', reasoning: 'high',
          freeze_tree: true, smoke_check: true, warning: '未指定具体模型，将沿用 glm 默认型号', warning_level: 'info' },
        { id: 'walkthrough', label: '独立试用', role: 'walkthrough_verifier', archetype: 'walkthrough', surface: 'desktop',
          host_id: 'mac-walk', host_name: 'macOS 走查机', harness: 'chatgpt-desktop', model_id: 'gpt-6.3-astra', model_label: 'GPT-6.3-Astra', reasoning: 'medium',
          parallel_group: 'verify' },
        { id: 'accept', label: '最终验收', gate_only: true, human_gate: 'accept' },
      ],
    },
  };
  state.roles = {
    designer: { label: '方案设计者', archetype: 'plan', surface: 'cli' },
    implementer: { label: '执行者', archetype: 'execute', surface: 'cli' },
    walkthrough_verifier: { label: '独立试用 / 读者盲测者', archetype: 'walkthrough', surface: 'desktop' },
  };
  // 1. 未传 bridge：优雅回退显示 state.workflow_previews，且展示落地主机（Linux worker / macOS 走查机）
  const ctl = controlledSettings(draft, { state });
  let tree = ctl.render();
  const preview = () => findAll(tree, node => hasClass(node, 'da-wf-preview'))[0];
  const stageRows = () => findAll([preview()], node => hasClass(node, 'da-wf-stage'));
  const rowText = id => textOf([stageRows().find(row => textOf(findAll([row], node => hasClass(node, 'da-wf-stage-name'))) === id)]);
  const tabs = () => findAll([preview()], node => node.props.role === 'tab');
  assert.deepEqual(tabs().map(node => [textOf([node]), node.props['aria-selected']]), [['L1', false], ['L2', true]]);
  assert.equal(stageRows().length, 4);
  assert.match(rowText('动手执行与自查'), /动手执行与自查执行者Linux workerzcode-cliGLM-5\.4high定格冒烟未指定具体模型/);
  assert.match(rowText('独立试用'), /独立试用独立试用 \/ 读者盲测者macOS 走查机chatgpt-desktopGPT-6\.3-Astramedium并行 verify/);
  assert.equal(stageRows()[0].props['data-kind'], 'warn');
  assert.match(rowText('出方案'), /工具 agy-cli 在主机 worker 上不可用/);
  assert.match(rowText('最终验收'), /^最终验收人工关口，不派任务/);
  // RouteTag 从实时预览中获取落地主机 + 工具
  const execRouteTag = findAll(tree, node => hasClass(node, 'da-slot-card') && node.props['data-archetype'] === 'execute')
    .flatMap(card => findAll([card], node => hasClass(node, 'da-route-tag')))[0];
  assert.equal(textOf([execRouteTag]), '→ Linux worker · zcode-cli');
  ctl.unmount();

  // 2. 传入 bridge：修改预设/路由后防抖（~150ms）调用 workflow/preview 并刷新实时预览
  const previewCalls = [];
  const bridge = {
    async action(name, body) {
      const parsed = JSON.parse(body || '{}');
      previewCalls.push([name, parsed]);
      return JSON.stringify({
        active_preset: parsed.preset,
        templates: {
          'l2-standard': {
            id: 'l2-standard', label: 'L2 标准协作', max_fix_rounds: 2,
            stages: [{
              id: 'execute', label: '动手执行与自查', role: 'implementer', archetype: 'execute', surface: 'cli',
              host_id: 'worker', host_name: 'Linux worker', harness: 'codebuddy', model_id: 'deepseek-v4-pro', model_label: 'DeepSeek-V4-Pro', reasoning: 'max',
            }],
          },
        },
      });
    },
  };
  let liveDraft = draft;
  const renderer = createRenderer();
  const renderView = () => renderer.render(h(views.SettingsView, {
    state, draft: liveDraft, revision: 'r1', builtinPresets: [], basic: basicFromSettings({}), bridge,
    onAgentsChange: next => { liveDraft = next; }, onBasicChange() {}, onSaveAgents() {}, onReloadAgents() {}, onSaveSettings() {}, t: makeT(),
  }));
  renderView();
  renderer.flush();
  await new Promise(resolve => setTimeout(resolve, 210));
  await settle();
  tree = renderView();
  assert.equal(previewCalls.at(-1)[0], 'workflow/preview');
  assert.deepEqual(previewCalls.at(-1)[1].model_routing, draft.model_routing);
  assert.match(textOf([findAll(tree, node => hasClass(node, 'da-wf-stage'))[0]]), /Linux worker.*codebuddy.*DeepSeek-V4-Pro.*max/);
  renderer.unmount();
});
test('SettingsView 基础运行与维护：Cron 实时校验与下次运行预览、保存设置、三个维护按钮', () => {
  const tr = makeT();
  const calls = [];
  const basicPatches = [];
  let saved = null;
  const state = settingsState();
  const render = (basic, basicDirty) => createRenderer().render(h(views.SettingsView, {
    state, draft: agentsFixture(), revision: 'r1', builtinPresets: [], basic, basicDirty,
    onAgentsChange() {}, onBasicChange: patch => basicPatches.push(patch), onSaveAgents() {}, onReloadAgents() {}, onSaveSettings: values => { saved = values; },
    onRefreshAnchors: () => calls.push('anchors'), onSyncNow: () => calls.push('sync'), onRefreshCapabilities: () => calls.push('probe'), t: tr,
  }));
  const cronInput = tree => findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.syncCron'])[0];
  const hintText = tree => textOf(findAll(tree, node => hasClass(node, 'da-field-hint')));
  const basic = basicFromSettings(state.settings);
  let tree = render(basic, false);
  // 合法 Cron：显示下次检查时间（9 点 / 21 点），当天快捷项高亮
  assert.match(hintText(tree), /仅在有差异时同步 · 下次检查：/);
  assert.deepEqual(findAll(tree, node => isButton(node) && node.props['aria-pressed'] === true && hasClass(node, 'da-btn')).map(node => textOf([node])), [zh.ui['settings.twiceDaily']]);
  // 默认主机下拉列出全部主机；默认代码 MCP 与无进展提醒取自 state.settings
  const hostSelect = selectByLabel(tree, zh.ui['settings.defaultHost']);
  assert.equal(hostSelect.props.value, 'worker');
  assert.deepEqual(optionsOf(hostSelect).map(([value, text]) => [value, text]), [['', zh.ui['settings.unset']], ['control-local', '主控本机'], ['mac-walk', 'macOS 桌面机'], ['worker', 'Linux 主工作机']]);
  assert.equal(selectByLabel(tree, zh.ui['settings.defaultMcp']).props.value, 'serena');
  const minutesInput = tree => findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.noProgressMin'])[0];
  assert.equal(minutesInput(tree).props.value, '10');
  // 非法 Cron：5 段以外的表达式给出字段数提示，关闭则提示已停用
  cronInput(tree).props.onChange({ target: { value: '@daily' } });
  assert.deepEqual(basicPatches.at(-1), { sync_cron: '@daily' });
  tree = render({ ...basic, sync_cron: '@daily' }, true);
  assert.match(hintText(tree), new RegExp(zh.ui['settings.cronFields']));
  assert.equal(buttonByText(tree, zh.ui['settings.save']).props.disabled, true);
  tree = render({ ...basic, sync_cron: '61 9 * * *' }, true);
  assert.match(hintText(tree), new RegExp(zh.ui['settings.cronSyntax']));
  tree = render({ ...basic, sync_cron: '' }, true);
  assert.match(hintText(tree), new RegExp(zh.ui['settings.cronDisabledHint']));
  assert.deepEqual(findAll(tree, node => node.props['aria-pressed'] === true && hasClass(node, 'da-btn')).map(node => textOf([node])), [zh.ui['settings.disabled']]);
  // 快捷项直接写入表达式
  buttonByText(tree, zh.ui['settings.daily']).props.onClick();
  assert.deepEqual(basicPatches.at(-1), { sync_cron: '0 9 * * *' });
  // 无进展提醒拒绝负数；留空按 0 保存
  tree = render({ ...basic, no_progress_min: '-1' }, true);
  assert.match(hintText(tree), new RegExp(zh.ui['settings.noProgressInvalid']));
  assert.equal(buttonByText(tree, zh.ui['settings.save']).props.disabled, true);
  // 保存设置：四个字段按 control.yaml 字段名下发，无进展提醒转为整数
  tree = render({ ...basic, sync_cron: '', default_primary_host: 'mac-walk', default_mcp_backend: 'none', no_progress_min: '25' }, true);
  buttonByText(tree, zh.ui['settings.save']).props.onClick();
  assert.deepEqual(saved, { sync_cron: '', default_primary_host: 'mac-walk', default_mcp_backend: 'none', no_progress_min: 25 });
  // 三个维护按钮
  buttonByText(tree, zh.ui['settings.refreshAnchors']).props.onClick();
  buttonByText(tree, zh.ui['settings.syncNow']).props.onClick();
  buttonByText(tree, zh.ui['hosts.refreshCapabilities']).props.onClick();
  assert.deepEqual(calls, ['anchors', 'sync', 'probe']);
});

test('设置 Tab：进入时读取 agents 配置，保存带 base_revision，草稿切 Tab 不丢，冲突时保留草稿', async t => {
  const calls = [];
  const agents = agentsFixture();
  let revision = 'rev-aaaa';
  const state = { ...settingsState(), hosts: { ...settingsState().hosts, 'win-dev': { host_id: 'win-dev', display_name: 'Windows 开发机', state: 'online' } },
    tasks: [], workflows: [], projects: {}, current_session: { session_id: 's-1', project_id: '', has_activity: false } };
  const remote = {
    state: async () => ({ ok: true, value: JSON.stringify(state) }),
    action: async (name, body) => {
      const parsed = JSON.parse(body || '{}');
      calls.push([name, parsed]);
      if (name === 'config/get') return { ok: true, value: JSON.stringify({ kind: 'agents', revision, data: agents, builtin_presets: ['balanced-mix', 'gpt-prime'] }) };
      if (name === 'config/save') {
        if (parsed.base_revision !== revision) return { ok: true, value: JSON.stringify({ error: '配置文件已被外部修改，请重新加载后再保存', current_revision: revision }) };
        Object.keys(agents.presets).forEach(key => delete agents.presets[key]);
        Object.assign(agents.presets, structuredClone(parsed.data.presets));
        revision = 'rev-bbbb';
        return { ok: true, value: JSON.stringify({ ok: true, kind: 'agents', revision }) };
      }
      return { ok: true, value: JSON.stringify({ ok: true }) };
    },
    logs: async () => ({ ok: true, value: '{"text":""}' }),
  };
  const slots = [];
  const disposers = [];
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return makeT(); } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: { entries: () => [], inject(_slot, fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const renderer = createRenderer();
  t.after(() => { renderer.unmount(); for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose(); });
  // 先渲染登记副作用（切 Tab 后的配置读取等），再 flush 并等待请求落地，最后重新渲染
  const renderNow = () => renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  const resync = async () => { renderNow(); renderer.flush(); await settle(); return renderNow(); };
  let tree = await resync();
  tree = await resync();
  assert.deepEqual(selectedTabs(tree), ['当前']);
  assert.equal(calls.filter(call => call[0] === 'config/get').length, 0);

  // 进入设置 Tab：读取配置，渲染四个分区
  roleTabs(tree)[2].props.onClick();
  tree = await resync();
  assert.deepEqual(selectedTabs(tree), ['设置']);
  assert.deepEqual(calls.find(call => call[0] === 'config/get'), ['config/get', { kind: 'agents' }]);
  assert.match(textOf(tree), /agents\.yaml · #rev-aaaa/);
  // 新建一个用户预设并改其显示名称：草稿标记为未保存
  buttonByText(tree, zh.ui['settings.newPreset']).props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.presetIdPlaceholder'])[0].props.onChange({ target: { value: 'kimi-all' } });
  tree = renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  buttonByText(tree, zh.ui['settings.createPreset']).props.onClick();
  tree = await resync();
  assert.match(textOf(tree), /有未保存的改动/);
  // 切到总览再回来：草稿仍在（未重新读取也不丢改动）
  roleTabs(tree)[1].props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  assert.equal(selectByLabel(tree, zh.ui['settings.presetsTitle']), undefined);
  roleTabs(tree)[2].props.onClick();
  tree = await resync();
  assert.ok(optionsOf(selectByLabel(tree, zh.ui['settings.presetsTitle'])).some(([value]) => value === 'kimi-all'));
  // 轮询刷新不会冲掉未保存的草稿
  await resync();
  assert.ok(optionsOf(selectByLabel(tree, zh.ui['settings.presetsTitle'])).some(([value]) => value === 'kimi-all'));

  // 外部先改了文件（revision 过期）：保存返回冲突，草稿保留并提示重新加载
  revision = 'rev-zzzz';
  buttonByText(tree, zh.ui['settings.saveAgents']).props.onClick();
  tree = await resync();
  const save = calls.findLast(call => call[0] === 'config/save');
  assert.deepEqual([save[1].kind, save[1].base_revision], ['agents', 'rev-aaaa']);
  assert.equal(save[1].data.model_routing.glm.cli, 'zcode-cli');
  assert.ok(save[1].data.presets['kimi-all']);
  assert.match(textOf(tree), /配置文件已被外部修改，请重新加载后再保存/);
  assert.match(textOf(tree), /有未保存的改动/);
  assert.equal(agents.presets['kimi-all'], undefined);
  // 放弃改动并重新加载：草稿回到服务端数据，revision 更新（重新进入设置 Tab 会再读一次配置，但不覆盖未保存草稿）
  const loadsBefore = calls.filter(call => call[0] === 'config/get').length;
  assert.equal(loadsBefore, 2);
  buttonByText(tree, zh.ui['settings.discardAgents']).props.onClick();
  tree = await resync();
  assert.equal(calls.filter(call => call[0] === 'config/get').length, loadsBefore + 1);
  assert.doesNotMatch(textOf(tree), /有未保存的改动/);
  assert.match(textOf(tree), /agents\.yaml · #rev-zzzz/);
  // 重新新建并保存成功：带最新 base_revision，提示已保存并刷新配置
  buttonByText(tree, zh.ui['settings.newPreset']).props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.presetIdPlaceholder'])[0].props.onChange({ target: { value: 'kimi-all' } });
  tree = renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  buttonByText(tree, zh.ui['settings.createPreset']).props.onClick();
  tree = await resync();
  buttonByText(tree, zh.ui['settings.saveAgents']).props.onClick();
  tree = await resync();
  assert.deepEqual(calls.findLast(call => call[0] === 'config/save')[1].base_revision, 'rev-zzzz');
  assert.ok(agents.presets['kimi-all']);
  assert.match(textOf(tree), new RegExp(zh.ui['settings.agentsSaved']));
  assert.match(textOf(tree), /有未保存的改动|agents\.yaml · #rev-zzzz/);
  // 保存成功后重新读取配置：未保存标记消失，revision 更新为保存后的值
  tree = await resync();
  assert.doesNotMatch(textOf(tree), /有未保存的改动/);
  assert.match(textOf(tree), /agents\.yaml · #rev-bbbb/);

  // 基础设置：改 Cron 并保存 → settings/update；维护按钮走对应动作
  const cronInput = () => findAll(tree, node => node.type === 'input' && node.props['aria-label'] === zh.ui['settings.syncCron'])[0];
  cronInput().props.onChange({ target: { value: '0 9 * * *' } });
  tree = await resync();
  buttonByText(tree, zh.ui['settings.save']).props.onClick();
  tree = await resync();
  assert.deepEqual(calls.findLast(call => call[0] === 'settings/update'), ['settings/update', { sync_cron: '0 9 * * *', default_primary_host: 'worker', default_mcp_backend: 'serena', no_progress_min: 10 }]);
  assert.match(textOf(tree), new RegExp(zh.ui['notice.settingsSaved']));
  buttonByText(tree, zh.ui['settings.syncNow']).props.onClick();
  tree = await resync();
  buttonByText(tree, zh.ui['settings.refreshAnchors']).props.onClick();
  tree = await resync();
  buttonByText(tree, zh.ui['hosts.refreshCapabilities']).props.onClick();
  tree = await resync();
  assert.deepEqual(calls.filter(call => ['sync', 'workspace/refresh', 'capabilities/refresh'].includes(call[0])).map(call => call[0]), ['sync', 'workspace/refresh', 'capabilities/refresh']);
});

test('设置 Tab 读取配置失败时给出错误与重试，重试成功后恢复', async t => {
  let fail = true;
  const state = { hosts: {}, tasks: [], workflows: [], projects: {}, current_session: { session_id: 's-1', project_id: '', has_activity: false }, settings: {} };
  const remote = {
    state: async () => ({ ok: true, value: JSON.stringify(state) }),
    action: async name => {
      if (name !== 'config/get') return { ok: true, value: '{}' };
      return fail ? { ok: true, value: JSON.stringify({ error: '读取 agents.yaml 失败' }) } : { ok: true, value: JSON.stringify({ revision: 'r', data: agentsFixture(), builtin_presets: [] }) };
    },
    logs: async () => ({ ok: true, value: '{"text":""}' }),
  };
  const slots = [];
  const disposers = [];
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return makeT(); } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: { entries: () => [], inject(_slot, fn) { const d = fn(); if (typeof d === 'function') disposers.push(d); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const renderer = createRenderer();
  t.after(() => { renderer.unmount(); for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose(); });
  const renderNow = () => renderer.render(h(panelView, { sessionId: 's-1', active: true }));
  const resync = async () => { renderNow(); renderer.flush(); await settle(); return renderNow(); };
  let tree = await resync();
  tree = await resync();
  roleTabs(tree)[2].props.onClick();
  tree = await resync();
  assert.match(textOf(tree), /读取 agents\.yaml 失败/);
  assert.ok(buttonByText(tree, zh.ui['common.retry']));
  assert.equal(selectByLabel(tree, zh.ui['settings.presetsTitle']), undefined);
  fail = false;
  buttonByText(tree, zh.ui['common.retry']).props.onClick();
  tree = await resync();
  assert.doesNotMatch(textOf(tree), /读取 agents\.yaml 失败/);
  assert.ok(selectByLabel(tree, zh.ui['settings.presetsTitle']));
});

// 测试结束

// ---------- 工作流模板 × 预设 的解析预览（与主控 planner 同口径） ----------

const previewState = () => ({
  hosts: {
    worker: {
      host_id: 'worker', state: 'online',
      harnesses: [
        { name: 'agy-cli', driver: 'acp', surface: 'cli', available: true, models: [
          { id: 'gemini-helium', label: 'Gemini Helium', provider: 'gemini', reasoning_levels: ['low', 'medium', 'high', 'xhigh'], default_reasoning: 'high' },
        ] },
        { name: 'zcode-cli', driver: 'acp', surface: 'cli', available: true, models: [
          { id: 'account%3Abigmodel-individual-coding-plan/GLM-5.4', label: 'BigModel Individual Coding Plan: GLM-5.4', provider: 'glm', reasoning_levels: ['low', 'high', 'max'], default_reasoning: 'high', is_default: true },
        ] },
        { name: 'dsh', driver: 'acp', surface: 'cli', available: true, models: [
          { id: 'glm-5.3-flash', label: 'GLM-5.3-Flash', reasoning_levels: ['off', 'low', 'high', 'max'], default_reasoning: 'high' },
          { id: 'deepseek-v4.1-flash', label: 'DeepSeek V4.1 Flash', reasoning_levels: ['off', 'low', 'high', 'max'] },
        ] },
        { name: 'codebuddy', driver: 'acp', surface: 'cli', available: true, models: [
          { id: 'MiniMax-M4', label: 'MiniMax-M4', reasoning_levels: ['low', 'high'], is_default: true },
          { id: 'deepseek-v4.1-flash', label: 'DeepSeek-V4.1-Flash', provider: 'deepseek', reasoning_levels: ['low', 'medium', 'high', 'xhigh', 'max', 'enabled'], default_reasoning: 'max' },
          { id: 'glm-5.4', label: 'GLM-5.4', provider: 'glm', reasoning_levels: ['low', 'medium', 'high', 'xhigh', 'max', 'enabled'] },
        ] },
        { name: 'codex-cli', driver: 'codex', surface: 'cli', available: true, models: [
          { id: 'gpt-6.3-astra', label: 'GPT-6.3-Astra', reasoning_levels: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'], default_reasoning: 'high', is_default: true },
        ] },
      ],
    },
    macos: {
      host_id: 'macos', state: 'online',
      harnesses: [
        { name: 'antigravity-app', driver: 'cua-desktop', surface: 'desktop', available: true, models: [
          { id: 'gemini-helium', label: 'Gemini Helium', reasoning_levels: ['low', 'medium', 'high'] },
        ] },
        { name: 'chatgpt-desktop', driver: 'cua-desktop', surface: 'desktop', available: true, models: [
          { id: 'gpt-6.3-astra', label: 'GPT-6.3-Astra', reasoning_levels: ['low', 'medium', 'high', 'xhigh'] },
        ] },
        { name: 'agy-cli', driver: 'acp', surface: 'cli', available: false, reason: 'agy: command not found', models: [] },
      ],
    },
  },
  settings: { default_primary_host: 'worker' },
  projects: { demo: { id: 'demo', primary_host: 'macos' } },
  workflow_templates: {
    'l1-quick': { label: 'L1 轻量直通', max_fix_rounds: 1, stages: [{ id: 'execute', label: '执行与局部核对', role: 'implementer' }] },
    'l2-standard': { label: 'L2 标准协作', max_fix_rounds: 2, stages: [
      { id: 'analyze', label: '拆解要求', role: 'analyst' },
      { id: 'execute', label: '动手执行与自查', role: 'implementer', freeze_tree: true, smoke_check: true },
      { id: 'review', label: '独立检查', role: 'reviewer' },
      { id: 'accept', label: '最终验收', human_gate: 'accept' },
    ] },
    'l3-full': { label: 'L3 深度复杂协作', max_fix_rounds: 2, stages: [
      { id: 'analyze', label: '需求与边界', role: 'analyst' },
      { id: 'ui_design', label: '界面或版式原型', role: 'ui_designer', human_gate: 'ui_confirm', optional_when: 'ui_changed' },
      { id: 'walkthrough', label: '独立试用', role: 'walkthrough_verifier', parallel_group: 'verify' },
      { id: 'accept', label: '最终验收', human_gate: 'accept' },
    ] },
  },
  roles: {
    analyst: { label: '需求分析者', archetype: 'plan', surface: 'cli' },
    ui_designer: { label: '界面与交互者', archetype: 'interactive', surface: 'desktop' },
    implementer: { label: '执行者', archetype: 'execute', surface: 'cli' },
    reviewer: { label: '独立检查者', archetype: 'review', surface: 'cli' },
    walkthrough_verifier: { label: '独立试用 / 读者盲测者', archetype: 'walkthrough', surface: 'desktop' },
  },
});
const PREVIEW_ROUTING = {
  gpt: { cli: 'codex-cli', desktop: 'chatgpt-desktop' },
  gemini: { cli: 'agy-cli', desktop: 'antigravity-app' },
  glm: { cli: 'zcode-cli', desktop: 'zcode-desktop' },
  deepseek: { cli: 'codebuddy' },
};
const balancedPreset = () => ({
  label: '日常混编',
  slots: {
    plan: { model_family: 'gemini', model: 'gemini-helium', reasoning: 'xhigh' },
    interactive: { model_family: 'gemini', model: 'gemini-helium', reasoning: 'high' },
    execute: { model_family: 'glm', model: 'GLM-5.4', reasoning: 'xhigh' },
    review: { model_family: 'deepseek', model: 'deepseek-v4.1-flash', reasoning: 'max' },
    walkthrough: { model_family: 'gpt', model: 'gpt-6.3-astra', reasoning: 'medium' },
  },
});

const sampleWorkflowPreviews = (preset = 'balanced-mix') => ({
  'l1-quick': {
    id: 'l1-quick', label: 'L1 轻量直通', max_fix_rounds: 1,
    stages: [{ id: 'execute', label: '执行与局部核对', role: 'implementer', archetype: 'execute', surface: 'cli',
      host_id: 'worker', host_name: 'Linux worker',
      harness: preset === 'gpt-prime' ? 'codex-cli' : 'zcode-cli',
      model_id: preset === 'gpt-prime' ? 'gpt-6.3-astra' : 'account%3Abigmodel-individual-coding-plan/GLM-5.4',
      model_label: preset === 'gpt-prime' ? 'GPT-6.3-Astra' : 'GLM-5.4',
      reasoning: preset === 'gpt-prime' ? 'xhigh' : 'max' }],
  },
  'l2-standard': {
    id: 'l2-standard', label: 'L2 标准协作', max_fix_rounds: 2,
    stages: [
      { id: 'analyze', label: '拆解要求', role: 'analyst', archetype: 'plan', surface: 'cli',
        host_id: 'worker', host_name: 'Linux worker',
        harness: preset === 'gpt-prime' ? 'codex-cli' : 'agy-cli',
        model_id: preset === 'gpt-prime' ? 'gpt-6.3-astra' : 'gemini-helium',
        model_label: preset === 'gpt-prime' ? 'GPT-6.3-Astra' : 'Gemini Helium',
        reasoning: 'xhigh' },
      { id: 'execute', label: '动手执行与自查', role: 'implementer', archetype: 'execute', surface: 'cli',
        host_id: 'worker', host_name: 'Linux worker',
        harness: preset === 'gpt-prime' ? 'codex-cli' : 'zcode-cli',
        model_id: preset === 'gpt-prime' ? 'gpt-6.3-astra' : 'account%3Abigmodel-individual-coding-plan/GLM-5.4',
        model_label: preset === 'gpt-prime' ? 'GPT-6.3-Astra' : 'GLM-5.4',
        reasoning: preset === 'gpt-prime' ? 'xhigh' : 'max',
        reasoning_note: preset === 'gpt-prime' ? '' : '思考档位 xhigh 已自动对齐为 max（模型支持：low/high/max）',
        freeze_tree: true, smoke_check: true },
      { id: 'review', label: '独立检查', role: 'reviewer', archetype: 'review', surface: 'cli',
        host_id: 'worker', host_name: 'Linux worker', harness: 'codebuddy', model_id: 'deepseek-v4.1-flash', model_label: 'DeepSeek-V4.1-Flash', reasoning: 'max' },
      { id: 'accept', label: '最终验收', gate_only: true, human_gate: 'accept' },
    ],
  },
  'l3-full': {
    id: 'l3-full', label: 'L3 深度复杂协作', max_fix_rounds: 2,
    stages: [
      { id: 'analyze', label: '需求与边界', role: 'analyst', archetype: 'plan', surface: 'cli',
        host_id: 'worker', host_name: 'Linux worker', harness: 'agy-cli', model_id: 'gemini-helium', model_label: 'Gemini Helium', reasoning: 'xhigh' },
      { id: 'ui_design', label: '界面或版式原型', role: 'ui_designer', archetype: 'interactive', surface: 'desktop',
        host_id: 'macos', host_name: 'macOS 走查机', harness: 'antigravity-app', model_id: 'gemini-helium', model_label: 'Gemini Helium', reasoning: 'high',
        human_gate: 'ui_confirm', optional_when: 'ui_changed' },
      { id: 'walkthrough', label: '独立试用', role: 'walkthrough_verifier', archetype: 'walkthrough', surface: 'desktop',
        host_id: 'macos', host_name: 'macOS 走查机', harness: 'chatgpt-desktop', model_id: 'gpt-6.3-astra', model_label: 'GPT-6.3-Astra', reasoning: 'medium',
        parallel_group: 'verify' },
      { id: 'accept', label: '最终验收', gate_only: true, human_gate: 'accept' },
    ],
  },
});

test('workflowTemplateList、templateShortName 与 presetShortName', () => {
  const state = previewState();
  assert.deepEqual(workflowTemplateList({ ...state, workflow_templates: { ...state.workflow_templates, 'z-custom': { label: '自定义' }, 'a-custom': {} } }).map(item => [item.id, item.label, item.max_fix_rounds]),
    [['l1-quick', 'L1 轻量直通', 1], ['l2-standard', 'L2 标准协作', 2], ['l3-full', 'L3 深度复杂协作', 2], ['a-custom', 'a-custom', 0], ['z-custom', '自定义', 0]]);
  assert.equal(views.templateShortName('l3-full'), 'L3');
  assert.equal(views.templateShortName('z-custom'), 'z-custom');
  assert.equal(views.presetShortName('日常混编（Gemini 出方案 + GLM 执行 + DeepSeek 审查）'), '日常混编');
  assert.equal(views.presetShortName('All DeepSeek (CodeBuddy free tier)'), 'All DeepSeek');
  assert.equal(views.presetShortName('GPT 满血期（慎用，额度较少）'), 'GPT 满血期');
  assert.equal(views.presetShortName('全 GLM（额度充裕）'), '全 GLM');
  assert.equal(views.presetShortName('my-preset'), 'my-preset');
  assert.equal(views.presetShortName('（只有说明）'), '（只有说明）');
  assert.equal(views.presetShortName('（前缀）自定义 预设'), '（前缀）自定义 预设');
  assert.equal(views.presetShortName(''), '');
});

test('TemplateLineupSection：消费 workflow_previews 展示主机/工具/具体模型/思考档位，无任务时默认展开、有任务/活跃流程默认折叠', () => {
  const state = previewState();
  const previews = sampleWorkflowPreviews();
  const element = props => h(views.TemplateLineupSection, {
    previews, templates: state.workflow_templates, presetLabel: '日常混编', roles: state.roles, state, t: makeT(), ...props,
  });
  const renderer = createRenderer();
  const render = (props = {}) => renderer.render(element(props));
  const fresh = props => createRenderer().render(element(props));
  let tree = render();
  const head = () => findAll(tree, node => isButton(node) && hasClass(node, 'da-wf-head'))[0];
  const stageNames = () => findAll(tree, node => hasClass(node, 'da-wf-stage-name')).map(node => textOf([node]));
  assert.equal(head().props['aria-expanded'], true, '默认展开');
  assert.match(textOf([head()]), /工作流模板与当前阵容L1 \/ L2 \/ L3 · 当前预设：日常混编/);
  // 预设名带括号说明时，摘要行只留短名以免窄栏截断，完整名称放 title
  tree = render({ presetLabel: '日常混编（Gemini 出方案 + GLM 执行 + DeepSeek 审查）' });
  const summary = () => findAll([head()], node => hasClass(node, 'da-wf-head-summary'))[0];
  assert.equal(textOf([summary()]), 'L1 / L2 / L3 · 当前预设：日常混编');
  assert.equal(summary().props.title, '日常混编（Gemini 出方案 + GLM 执行 + DeepSeek 审查）');
  tree = render();
  assert.deepEqual(stageNames(), ['拆解要求', '动手执行与自查', '独立检查', '最终验收'], '默认选中 L2');
  // 点标题折叠 / 再展开
  head().props.onClick();
  tree = render();
  assert.equal(head().props['aria-expanded'], false);
  assert.equal(stageNames().length, 0);
  head().props.onClick();
  tree = render();
  assert.equal(stageNames().length, 4);
  // 切到 L3：清晰展示 主机 · 工具 · 具体模型 · 思考档位，含 macOS 走查机 / Linux worker
  const tabs = () => findAll(tree, node => node.props.role === 'tab');
  tabs()[2].props.onClick();
  tree = render();
  assert.deepEqual(tabs().map(node => node.props['aria-selected']), [false, false, true]);
  const rows = () => findAll(tree, node => hasClass(node, 'da-wf-stage'));
  assert.match(textOf([rows()[0]]), /^需求与边界需求分析者Linux workeragy-cliGemini Heliumxhigh/);
  assert.match(textOf([rows()[1]]), /^界面或版式原型界面与交互者macOS 走查机antigravity-appGemini Heliumhigh人工关卡可选/);
  assert.match(textOf([rows()[2]]), /^独立试用独立试用 \/ 读者盲测者macOS 走查机chatgpt-desktopGPT-6\.3-Astramedium并行 verify/);
  // 有活跃流程或任务时默认折叠：只留一句摘要
  const collapsed = fresh({ defaultOpen: false });
  const collapsedHead = findAll(collapsed, node => isButton(node) && hasClass(node, 'da-wf-head'))[0];
  assert.equal(collapsedHead.props['aria-expanded'], false);
  assert.equal(findAll(collapsed, node => hasClass(node, 'da-wf-stage')).length, 0);
  // 换一套预设：预览随 previews 刷新
  const gptOnly = fresh({ previews: sampleWorkflowPreviews('gpt-prime'), presetLabel: 'GPT 满血期' });
  const gptRows = findAll(gptOnly, node => hasClass(node, 'da-wf-stage'));
  assert.match(textOf([gptRows[0]]), /^拆解要求需求分析者Linux workercodex-cliGPT-6\.3-Astraxhigh/);
  // 没有生效预设且无 previews：给出提示
  const none = fresh({ previews: {}, presetLabel: '' });
  assert.ok(textOf(none).includes(zh.ui['current.workflowLineupNoPreset']));
});

test('RecentWorkflowsSection 与 OverviewTaskTreeSection：历史标题按 scope 区分且无「归档」；总览 4 层树展示主会话真实标题、无任务工作流和子任务', () => {
  const recent = [
    { workflow_id: 'wf-a', project_id: 'demo', title: '登录限流', template: 'l2-standard', status: 'completed', updated_at: '2026-12-26T21:34:00+08:00',
      stages: [{ id: 'execute', label: '动手执行', status: 'done', verdict: 'pass', result: '实现完成' }, { id: 'accept', label: '最终验收', status: 'done' }] },
    { workflow_id: 'wf-b', project_id: 'demo', title: '旧任务', status: 'failed', updated_at: '2026-12-26T09:00:00+08:00', stages: [] },
  ];
  const empty = createRenderer().render(h(views.RecentWorkflowsSection, { workflows: [], templates: {}, t: makeT() }));
  assert.equal(empty.length, 0, '没有历史工作流时不渲染');
  let tree = createRenderer().render(h(views.RecentWorkflowsSection, {
    workflows: recent, templates: { 'l2-standard': { label: 'L2 标准协作' } }, projectMap: { demo: { id: 'demo' } }, scope: 'session', t: makeT(),
  }));
  const section = () => findAll(tree, node => hasClass(node, 'da-recent-workflows'))[0];
  assert.equal(section().type, 'details', '默认折叠');
  assert.equal(section().props.open, undefined);
  assert.equal(textOf(findAll([section()], node => hasClass(node, 'da-recent-head'))), '本会话历史工作流 (2)');
  assert.doesNotMatch(textOf(tree), /归档/);
  const wsTree = createRenderer().render(h(views.RecentWorkflowsSection, {
    workflows: recent, templates: { 'l2-standard': { label: 'L2 标准协作' } }, projectMap: { demo: { id: 'demo' } }, scope: 'workspace', t: makeT(),
  }));
  assert.equal(textOf(findAll(wsTree, node => hasClass(node, 'da-recent-head'))), '本工作区历史工作流 (2)');

  // 总览 4 层树：工作区 → 主会话（真实标题）→ 工作流（含无任务工作流）→ 子代理/派单任务
  const tasklessDraft = {
    workflow_id: 'wf-draft-only', project_id: 'demo', title: '尚未开跑的草案', template: 'l3-full', status: 'plan_draft',
    owner_session_id: 'session-1111aaaa', updated_at: '2026-12-26T22:00:00Z',
    stages: [{ id: 'analyze', label: '需求分析', status: 'pending' }],
  };
  const liveWf = {
    workflow_id: 'wf-live-1', project_id: 'demo', title: '跨机日志重构', template: 'l2-standard', status: 'running',
    current_stage: 'execute', owner_session_id: 'session-1111aaaa', updated_at: '2026-12-26T21:50:00Z',
    stages: [{ id: 'analyze', label: '拆解', status: 'done' }, { id: 'execute', label: '执行', status: 'running' }],
  };
  const task = {
    state: 'running', started_at: '2026-12-26T21:45:00Z',
    request: { dispatch_id: 'dsp-sub-1', title: '实现 4 层树', project_id: 'demo', host_id: 'worker', owner_session_id: 'session-1111aaaa', workflow_id: 'wf-live-1', session_id: 'agent-aaaa1111' },
    event: { session_id: 'agent-aaaa1111', summary: '进行中' },
  };
  const overviewTree = createRenderer().render(h(views.OverviewTaskTreeSection, {
    groups: [{
      projectId: 'demo',
      sessions: new Map([['session-1111aaaa', [task]]]),
      direct: [],
      sessionWorkflows: new Map([['session-1111aaaa', [tasklessDraft, liveWf]]]),
      directWorkflows: [],
    }],
    projectMap: { demo: { id: 'demo', rel_path: 'apps/demo', primary_host: 'worker' } },
    hostMap: { worker: { host_id: 'worker', display_name: 'Linux worker' } },
    sessionMap: { 'session-1111aaaa': { session_id: 'session-1111aaaa', title: '重构面板真实标题' } },
    workflowMap: { 'wf-draft-only': tasklessDraft, 'wf-live-1': liveWf },
    templates: { 'l2-standard': { label: 'L2 标准协作' }, 'l3-full': { label: 'L3 深度复杂协作' } },
    onCopy() {}, onLogs() {}, onCancel() {}, t: makeT(),
  }));
  const txt = textOf(overviewTree);
  assert.match(txt, /重构面板真实标题/);
  assert.match(txt, /尚未开跑的草案/);
  assert.match(txt, /跨机日志重构/);
  assert.match(txt, /实现 4 层树/);
  assert.doesNotMatch(txt, /归档/);
  assert.equal(findAll(overviewTree, n => hasClass(n, 'da-tree-ws')).length, 1);
  assert.equal(findAll(overviewTree, n => hasClass(n, 'da-tree-session')).length, 1);
  assert.equal(findAll(overviewTree, n => hasClass(n, 'da-tree-wf')).length, 2);
  assert.equal(findAll(overviewTree, n => hasClass(n, 'da-tree-agent')).length, 1);
});

test('PanelHeader：默认模型预设下拉独占一行；当前 Tab 严格隔离本会话历史且无关联项目；总览 Tab 为统一 4 层树', async t => {
  const header = createRenderer().render(h(views.PanelHeader, {
    logo: '', title: '跨机协作', connected: true, subtitle: '3/3 在线', busy: false, refreshLabel: '刷新', onRefresh() {},
    presets: [{ id: 'balanced-mix', label: '日常混编（Gemini 出方案 + GLM 执行 + DeepSeek 审查）' }, { id: 'gpt-prime', label: 'GPT 满血期' }],
    activePreset: 'balanced-mix', onSelectPreset() {}, t: makeT(),
  }));
  const select = selectByLabel(header, zh.ui['preset.defaultLabel']);
  assert.equal(select.props.title, '日常混编（Gemini 出方案 + GLM 执行 + DeepSeek 审查）');
  assert.equal(select.props.className.includes('da-preset-select'), true);
  assert.equal(findAll(header, node => hasClass(node, 'da-preset-wrap'))[0].type, 'label');
  assert.equal(findAll(header, node => hasClass(node, 'da-header-top')).length, 1, '品牌与刷新按钮在首行，预设下拉独占次行');

  const base = previewState();
  const state = {
    version: 'dev', control_binary_hash: 'aaaa1111bbbb',
    hosts: base.hosts, settings: base.settings, projects: { demo: { id: 'demo', rel_path: 'demo', primary_host: 'worker' } },
    tasks: [], workflows: [], candidates: {}, assets: {}, sync: { bundles: {} },
    workflow_templates: base.workflow_templates, roles: base.roles, model_routing: PREVIEW_ROUTING,
    workflow_previews: sampleWorkflowPreviews('balanced-mix'),
    presets: { 'balanced-mix': balancedPreset(), 'gpt-prime': { label: 'GPT 满血期', default: { model_family: 'gpt', model: 'gpt-6.3-astra', reasoning: 'xhigh' } } },
    active_preset: 'balanced-mix',
    recent_workflows: [
      { workflow_id: 'wf-mine', project_id: 'demo', session_id: 's-demo', owner_session_id: 's-demo', title: '本会话登录限流', template: 'l2-standard', status: 'completed', updated_at: '2026-12-26T21:34:00+08:00', stages: [{ id: 'execute', label: '动手执行', status: 'done', verdict: 'pass', result: '实现完成' }] },
      { workflow_id: 'wf-same-proj-other-session', project_id: 'demo', session_id: 's-old', owner_session_id: 's-old', title: '同项目旧会话流程', template: 'l2-standard', status: 'completed', updated_at: '2026-12-26T20:30:00+08:00', stages: [] },
      { workflow_id: 'wf-other-proj', project_id: 'another', session_id: 's-other', owner_session_id: 's-other', title: '别的项目流程', template: 'l1-quick', status: 'completed', updated_at: '2026-12-26T20:00:00+08:00', stages: [] },
    ],
    sessions: {
      's-demo': { session_id: 's-demo', title: '当前主会话标题', project_id: 'demo', updated_at: '2026-12-26T08:00:00Z' },
      's-old': { session_id: 's-old', title: '旧主会话标题', project_id: 'demo', updated_at: '2026-12-26T07:00:00Z' },
    },
    current_session: { session_id: 's-demo', project_id: 'demo', has_activity: true },
  };
  const actions = [];
  const remote = {
    state: async () => ({ ok: true, value: JSON.stringify(state) }),
    action: async (name, body) => { actions.push([name, body]); return { ok: true, value: JSON.stringify({}) }; },
    logs: async () => ({ ok: true, value: JSON.stringify({ text: '' }) }),
  };
  const slots = [];
  const disposers = [];
  const tr = makeT();
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return tr; } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { disposers.push(fn()); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: { entries: () => [], inject(_slot, fn) { disposers.push(fn()); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const renderer = createRenderer();
  t.after(() => { renderer.unmount(); for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose(); });
  const resync = async () => { renderer.flush(); await settle(); return renderer.render(h(panelView, { sessionId: 's-demo', active: true })); };
  renderer.render(h(panelView, { sessionId: 's-demo', active: true }));
  let tree = await resync();
  // 当前 Tab：无活跃流程时不展示 L1/L2/L3 模板切换卡，改为清晰展示「当前会话未启用工作流」状态条；
  // 严格隔离当前会话的 recentWorkflows，不混入同项目旧会话流程，且无关联项目
  assert.equal(findAll(tree, node => hasClass(node, 'da-wf-lineup')).length, 0);
  const noneBar = findAll(tree, node => hasClass(node, 'da-wf-none-bar'))[0];
  assert.match(textOf([noneBar]), /当前会话未启用工作流/);
  assert.doesNotMatch(textOf(tree), /关联项目/);
  const recentItems = () => findAll(tree, node => hasClass(node, 'da-recent-item')).map(node => textOf(findAll([node], item => hasClass(item, 'da-recent-title'))));
  assert.deepEqual(recentItems(), ['本会话登录限流']);
  assert.match(textOf(findAll(tree, node => hasClass(node, 'da-recent-head'))), /本会话历史工作流 \(1\)/);
  // 顶部预设下拉切换仍调用 preset/active
  selectByLabel(tree, zh.ui['preset.defaultLabel']).props.onChange({ target: { value: 'gpt-prime' } });
  assert.deepEqual(actions.at(-1), ['preset/active', '{"preset":"gpt-prime"}']);
  // 状态条上的「查看默认阵容」按钮直接切到设置 Tab
  buttonByText(tree, zh.ui['current.openSettingsLineup']).props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 's-demo', active: true }));
  assert.equal(roleTabs(tree).find(node => textOf([node]).startsWith(zh.ui['tabs.settings'])).props['aria-selected'], true);
  // 切回当前 Tab，并注入活跃工作流与任务：状态条隐藏，直接展示活跃 WorkflowCard
  roleTabs(tree).find(node => textOf([node]).startsWith(zh.ui['tabs.current'])).props.onClick();
  state.tasks = [{ state: 'running', started_at: '2026-12-26T22:00:00Z', request: { dispatch_id: 'dsp-active', title: '执行中任务', project_id: 'demo', host_id: 'worker', owner_session_id: 's-demo', workflow_id: 'wf-live' } }];
  state.workflows = [{ workflow_id: 'wf-live', project_id: 'demo', session_id: 's-demo', owner_session_id: 's-demo', title: '活跃流程', template: 'l2-standard', status: 'running', current_stage: 'execute', updated_at: '2026-12-26T22:01:00Z', stages: [{ id: 'execute', label: '动手执行', status: 'running' }] }];
  findAll(tree, node => isButton(node) && node.props['aria-label'] === zh.ui.refresh)[0].props.onClick();
  tree = await resync();
  assert.equal(findAll(tree, node => hasClass(node, 'da-wf-none-bar')).length, 0);
  assert.match(textOf(tree), /活跃流程/);

  // 总览 Tab：统一 4 层树，同时展示真实主会话标题、无任务工作流、以及工作流下的子任务；不含独立跨项目工作流分区或「近期归档流程」
  roleTabs(tree).find(node => textOf([node]).startsWith(zh.ui['tabs.overview'])).props.onClick();
  tree = await resync();
  const overviewText = textOf(tree);
  assert.doesNotMatch(overviewText, /近期归档流程/);
  assert.doesNotMatch(overviewText, /跨项目工作流/);
  assert.match(overviewText, /当前主会话标题/);
  assert.match(overviewText, /旧主会话标题/);
  assert.match(overviewText, /活跃流程/);
  assert.match(overviewText, /执行中任务/);
  // 展开「旧主会话标题」，验证其下的无任务历史工作流「同项目旧会话流程」正常挂在里面
  const oldSessionBtn = findAll(tree, node => isButton(node) && hasClass(node, 'da-tree-session-head') && textOf([node]).includes('旧主会话标题'))[0];
  oldSessionBtn.props.onClick();
  tree = renderer.render(h(panelView, { sessionId: 's-demo', active: true }));
  assert.match(textOf(tree), /同项目旧会话流程/);
});

test('MultiSelect：选项来源为空却仍勾着配置值时，收起态标「未找到」并继续展示 emptyHint；无选项无勾选保持空态文案', () => {
  const ghost = agentsFixture();
  delete ghost.mcps;
  ghost.roles.reviewer.enable_mcps = ['ghost-mcp'];
  const ctl = controlledSettings(ghost);
  const tree = ctl.render();
  const reviewer = () => findAll(tree, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[0].children;
  const mcpLabel = zh.ui['settings.mcps'];
  const trigger = multiSelect(reviewer(), mcpLabel);
  assert.equal(msText(trigger), `ghost-mcp（${zh.ui['settings.valueMissing']}）`);
  assert.equal(trigger.props.title, `ghost-mcp（${zh.ui['settings.valueMissing']}）`);
  assert.ok(textOf(reviewer()).includes(zh.ui['settings.mcpEmptyHint']));
  // 残留项仍可打开取消勾选，勾选后键直接删除
  trigger.props.onClick();
  const open = ctl.render();
  const openReviewer = () => findAll(open, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[0].children;
  const ghostOption = msOptions(openReviewer(), mcpLabel)[0];
  assert.equal(ghostOption.props.title, zh.ui['settings.valueMissing']);
  assert.ok(hasClass(findAll([ghostOption], node => hasClass(node, 'da-ms-missing'))[0], 'da-ms-missing'));
  ghostOption.props.onClick();
  assert.equal(ctl.changes.at(-1).roles.reviewer.enable_mcps, undefined);
  ctl.unmount();
  // 既无选项也无勾选：保持原有 emptyText 与 emptyHint
  const plain = agentsFixture();
  delete plain.mcps;
  delete plain.roles.walkthrough_verifier.enable_mcps;
  const plainCtl = controlledSettings(plain);
  const plainTree = plainCtl.render();
  const blind = () => findAll(plainTree, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[1].children;
  assert.equal(msText(multiSelect(blind(), mcpLabel)), zh.ui['settings.mcpNone']);
  assert.equal(multiSelect(blind(), mcpLabel).props.disabled, true);
  assert.ok(textOf(blind()).includes(zh.ui['settings.mcpEmptyHint']));
  plainCtl.unmount();
});

test('SettingsView 岗位角色：偏好主机下拉（首项自动 + 已知主机）与受限写入白名单（仅非只读可编辑）', () => {
  const draft = agentsFixture();
  draft.roles.designer = { label: '方案设计者', archetype: 'plan', surface: 'cli', read_only: false, allowed_write_paths: ['docs/**'] };
  const ctl = controlledSettings(draft);
  const changes = ctl.changes;
  let tree = ctl.render();
  const card = (source, id) => findAll(source, node => hasClass(node, 'da-role-card')).find(node => textOf(findAll([node], item => hasClass(item, 'da-role-summary'))).includes(id)).children;
  const designer = () => card(tree, 'designer');
  const reviewer = () => card(tree, 'reviewer');
  const preferredLabel = zh.ui['settings.preferredHost'];
  const preferredSelect = nodes => findAll(nodes, node => node.type === 'select' && node.props['aria-label']?.endsWith(`· ${preferredLabel}`))[0];
  // 下拉：首项「自动」，其余为当前已知主机（按 host_id 排序）
  const select = preferredSelect(designer());
  assert.ok(select);
  assert.equal(select.props.value, '');
  assert.deepEqual(select.children.map(option => option.props.value), ['', 'control-local', 'mac-walk', 'worker']);
  assert.equal(textOf([select.children[0]]), zh.ui['settings.preferredHostAuto']);
  select.props.onChange({ target: { value: 'worker' } });
  tree = ctl.render();
  assert.equal(changes.at(-1).roles.designer.preferred_host, 'worker');
  // 摘要行显示偏好主机的展示名
  assert.match(textOf([findAll(tree, node => hasClass(node, 'da-role-summary'))[0]]), new RegExp(zh.ui['settings.roleSummaryHost'].replace('{host}', 'Linux 主工作机').replace(/[()]/g, '\\$&')));
  // 改回「自动」直接删键
  preferredSelect(designer()).props.onChange({ target: { value: '' } });
  assert.equal('preferred_host' in changes.at(-1).roles.designer, false);
  tree = ctl.render();
  // 配置里的偏好主机当前未登记：仍作为选项保留并在摘要里提示
  const stale = agentsFixture();
  stale.roles.designer = { label: '方案设计者', archetype: 'plan', surface: 'cli', read_only: false, preferred_host: 'gone-host' };
  const staleCtl = controlledSettings(stale);
  const staleTree = staleCtl.render();
  const staleSelect = preferredSelect(card(staleTree, 'designer'));
  assert.equal(staleSelect.props.value, 'gone-host');
  assert.deepEqual(staleSelect.children.map(option => option.props.value), ['', 'gone-host', 'control-local', 'mac-walk', 'worker']);
  assert.match(textOf([findAll(staleTree, node => hasClass(node, 'da-role-summary'))[0]]), /gone-host/);
  staleCtl.unmount();
  // 写入白名单：非只读角色可编辑，逗号分隔；保留输入中的尾部逗号不吞字，失焦时规整；清空删键；只读角色不显示该项
  const writeLabel = zh.ui['settings.allowedWritePaths'];
  const writeInput = nodes => findAll(nodes, node => node.type === 'input' && node.props['aria-label']?.endsWith(`· ${writeLabel}`))[0];
  assert.equal(writeInput(designer()).props.value, 'docs/**');
  assert.match(textOf([findAll(tree, node => hasClass(node, 'da-role-summary'))[0]]), new RegExp(zh.ui['settings.roleSummaryWrite'].replace('{count}', '1').replace(/[()]/g, '\\$&')));
  writeInput(designer()).props.onChange({ target: { value: 'docs/**, ' } });
  tree = ctl.render();
  assert.equal(writeInput(designer()).props.value, 'docs/**, ', '键入尾部逗号时不得被吞掉');
  assert.deepEqual(changes.at(-1).roles.designer.allowed_write_paths, ['docs/**']);
  writeInput(designer()).props.onChange({ target: { value: 'docs/**, openspec/**' } });
  tree = ctl.render();
  assert.deepEqual(changes.at(-1).roles.designer.allowed_write_paths, ['docs/**', 'openspec/**']);
  writeInput(designer()).props.onChange({ target: { value: 'docs/**, ' } });
  tree = ctl.render();
  writeInput(designer()).props.onBlur();
  tree = ctl.render();
  assert.equal(writeInput(designer()).props.value, 'docs/**', '失焦后规整多余逗号与空格');
  writeInput(designer()).props.onChange({ target: { value: ' docs/**, openspec/**,\ntmp/** ' } });
  assert.deepEqual(changes.at(-1).roles.designer.allowed_write_paths, ['docs/**', 'openspec/**', 'tmp/**']);
  tree = ctl.render();
  writeInput(designer()).props.onChange({ target: { value: '   ' } });
  assert.equal('allowed_write_paths' in changes.at(-1).roles.designer, false);
  assert.equal(writeInput(reviewer()), undefined, '只读角色不展示写入白名单');
  ctl.unmount();
});

test('SettingsView 按需挂载 MCP 卡片：列表展示名称/传输/命令，支持新增、编辑、删除并带校验', () => {
  const draft = agentsFixture();
  const ctl = controlledSettings(draft);
  const changes = ctl.changes;
  let tree = ctl.render();
  const mcpCard = source => findAll(source, node => hasClass(node, 'da-mcp-card'))[0];
  const rows = source => findAll([mcpCard(source)], node => hasClass(node, 'da-mcp-row'));
  const byText = (source, label) => buttonByText([mcpCard(source)], label);
  const inputByLabel = (source, label) => findAll([mcpCard(source)], node => node.type === 'input' && node.props['aria-label'] === label)[0];
  const textareaByLabel = (source, label) => findAll([mcpCard(source)], node => node.type === 'textarea' && node.props['aria-label'] === label)[0];
  const selectByLabel = (source, label) => findAll([mcpCard(source)], node => node.type === 'select' && node.props['aria-label'] === label)[0];
  assert.ok(mcpCard(tree));
  assert.equal(rows(tree).length, 1);
  assert.match(textOf([rows(tree)[0]]), /playwrightstdio/);
  assert.match(textOf([rows(tree)[0]]), /npx -y @playwright\/mcp@latest/);
  // 新增：stdio 只渲染 cmd 与 env（不渲染 headers）；空名称被拦；stdio 缺命令被拦；补齐后写入草稿
  byText(tree, zh.ui['settings.mcpAdd']).props.onClick();
  tree = ctl.render();
  assert.ok(findAll([mcpCard(tree)], node => hasClass(node, 'da-mcp-form'))[0]);
  assert.ok(inputByLabel(tree, zh.ui['settings.mcpCommand']));
  assert.ok(textareaByLabel(tree, zh.ui['settings.mcpEnv']));
  assert.equal(inputByLabel(tree, zh.ui['settings.mcpURL']), undefined);
  assert.equal(textareaByLabel(tree, zh.ui['settings.mcpHeaders']), undefined);
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  tree = ctl.render();
  assert.ok(textOf([mcpCard(tree)]).includes(zh.ui['settings.mcpNameInvalid']));
  inputByLabel(tree, zh.ui['settings.mcpName']).props.onChange({ target: { value: 'db-inspector' } });
  tree = ctl.render();
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  tree = ctl.render();
  assert.ok(textOf([mcpCard(tree)]).includes(zh.ui['settings.mcpCmdRequired']));
  inputByLabel(tree, zh.ui['settings.mcpCommand']).props.onChange({ target: { value: '  mcp-db-inspector --readonly ' } });
  tree = ctl.render();
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  assert.deepEqual(changes.at(-1).mcps['db-inspector'], { name: 'db-inspector', transport: 'stdio', cmd: ['mcp-db-inspector', '--readonly'] });
  assert.deepEqual(changes.at(-1).mcps.playwright, draft.mcps.playwright, '已有定义保持不变');
  tree = ctl.render();
  assert.equal(rows(tree).length, 2);
  assert.equal(findAll([mcpCard(tree)], node => hasClass(node, 'da-mcp-form')).length, 0, '写入后表单收起');
  // 新增远程 MCP：切到 streamable-http 后只渲染 url 与 headers（不渲染 cmd / env）
  byText(tree, zh.ui['settings.mcpAdd']).props.onClick();
  tree = ctl.render();
  inputByLabel(tree, zh.ui['settings.mcpName']).props.onChange({ target: { value: 'remote-search' } });
  tree = ctl.render();
  textareaByLabel(tree, zh.ui['settings.mcpEnv']).props.onChange({ target: { value: 'UNUSED_ENV=1' } });
  assert.equal(selectByLabel(tree, zh.ui['settings.mcpTransport']).children.map(option => option.props.value).join(','), 'stdio,streamable-http,sse');
  selectByLabel(tree, zh.ui['settings.mcpTransport']).props.onChange({ target: { value: 'streamable-http' } });
  tree = ctl.render();
  assert.equal(inputByLabel(tree, zh.ui['settings.mcpCommand']), undefined);
  assert.equal(textareaByLabel(tree, zh.ui['settings.mcpEnv']), undefined);
  assert.ok(inputByLabel(tree, zh.ui['settings.mcpURL']));
  assert.ok(textareaByLabel(tree, zh.ui['settings.mcpHeaders']));
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  tree = ctl.render();
  assert.ok(textOf([mcpCard(tree)]).includes(zh.ui['settings.mcpUrlRequired']));
  inputByLabel(tree, zh.ui['settings.mcpURL']).props.onChange({ target: { value: 'http://127.0.0.1:8765/mcp' } });
  tree = ctl.render();
  textareaByLabel(tree, zh.ui['settings.mcpHeaders']).props.onChange({ target: { value: 'Authorization=Bearer tok\nX-Tenant=demo' } });
  tree = ctl.render();
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  assert.deepEqual(changes.at(-1).mcps['remote-search'], { name: 'remote-search', transport: 'streamable-http', url: 'http://127.0.0.1:8765/mcp', headers: { Authorization: 'Bearer tok', 'X-Tenant': 'demo' } });
  tree = ctl.render();
  assert.equal(rows(tree).length, 3);
  assert.match(textOf([rows(tree)[2]]), new RegExp(zh.ui['settings.mcpHasSecrets'].replace(/[()]/g, '\\$&')));
  // 编辑：改名后旧键删除、定义迁移；重名被拦
  const editButtons = findAll([mcpCard(tree)], node => isButton(node) && textOf([node]) === zh.ui['settings.mcpEdit']);
  // 列表按名称排序：db-inspector / playwright / remote-search，编辑中间的 playwright
  editButtons[1].props.onClick();
  tree = ctl.render();
  assert.equal(inputByLabel(tree, zh.ui['settings.mcpName']).props.value, 'playwright');
  inputByLabel(tree, zh.ui['settings.mcpName']).props.onChange({ target: { value: 'db-inspector' } });
  tree = ctl.render();
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  tree = ctl.render();
  assert.ok(textOf([mcpCard(tree)]).includes(zh.ui['settings.mcpDuplicate'].replace('{name}', 'db-inspector')));
  inputByLabel(tree, zh.ui['settings.mcpName']).props.onChange({ target: { value: 'browser' } });
  tree = ctl.render();
  byText(tree, zh.ui['settings.mcpSave']).props.onClick();
  assert.equal(changes.at(-1).mcps.playwright, undefined);
  assert.equal(changes.at(-1).mcps.browser.cmd[2], '@playwright/mcp@latest');
  tree = ctl.render();
  // 删除：移除定义；取消编辑不改动草稿
  const deleteNamed = findAll([mcpCard(tree)], node => isButton(node) && node.props['aria-label'] === zh.ui['settings.mcpDeleteNamed'].replace('{name}', 'remote-search'))[0];
  deleteNamed.props.onClick();
  assert.equal(changes.at(-1).mcps['remote-search'], undefined);
  assert.deepEqual(Object.keys(changes.at(-1).mcps).sort(), ['browser', 'db-inspector']);
  tree = ctl.render();
  byText(tree, zh.ui['settings.mcpAdd']).props.onClick();
  tree = ctl.render();
  buttonByText([mcpCard(tree)], zh.ui['common.cancel']).props.onClick();
  assert.equal(findAll([ctl.render()], node => hasClass(node, 'da-mcp-form')).length, 0);
  // 原始草稿对象未被就地改写
  assert.deepEqual(draft.mcps, { playwright: { transport: 'stdio', cmd: ['npx', '-y', '@playwright/mcp@latest'] } });
  // 角色卡片的按需 MCP 候选随新增定义实时出现
  const reviewer = () => findAll(tree, node => hasClass(node, 'da-role-card') && node.props['data-isolation'])[0].children;
  multiSelect(reviewer(), zh.ui['settings.mcps']).props.onClick();
  tree = ctl.render();
  assert.deepEqual(msOptions(reviewer(), zh.ui['settings.mcps']).map(node => node.props['aria-label']), [`${zh.ui['settings.mcps']} · browser`, `${zh.ui['settings.mcps']} · db-inspector`]);
  ctl.unmount();
  // 空列表：给出引导文案
  const empty = agentsFixture();
  delete empty.mcps;
  const emptyCtl = controlledSettings(empty);
  const emptyTree = emptyCtl.render();
  assert.equal(rows(emptyTree).length, 0);
  assert.ok(textOf([mcpCard(emptyTree)]).includes(zh.ui['settings.mcpsNone']));
  emptyCtl.unmount();
});

test('阶段有 artifact_path 时提供「查看完整报告」：Panel 通过 workflow/artifact 拉取全文并在日志抽屉展示，缺失时提示不存在', async t => {
  const base = previewState();
  const liveWf = {
    workflow_id: 'wf-live', project_id: 'demo', session_id: 's-demo', owner_session_id: 's-demo', title: '跨机日志重构', template: 'l2-standard', mode: 'automatic', status: 'running',
    current_stage: 'review', updated_at: '2026-12-26T21:50:00Z',
    stages: [
      { id: 'analyze', label: '拆解要求', role: 'analyst', status: 'done', verdict: 'pass', artifact_path: 'artifacts/analyze-report.md', result: '摘要…' },
      { id: 'review', label: '独立检查', role: 'reviewer', status: 'running' },
    ],
  };
  const archivedWf = {
    workflow_id: 'wf-old', project_id: 'demo', session_id: 's-demo', owner_session_id: 's-demo', title: '旧流程', template: 'l1-quick', status: 'completed', updated_at: '2026-12-26T20:00:00Z',
    stages: [{ id: 'execute', label: '执行', role: 'implementer', status: 'done', verdict: 'pass', artifact_path: 'artifacts/execute-report.md', result: '摘要…' }],
  };
  const state = {
    version: 'dev', control_binary_hash: 'aaaa1111bbbb',
    hosts: base.hosts, settings: base.settings, projects: { demo: { id: 'demo', rel_path: 'demo', primary_host: 'worker' } },
    tasks: [], workflows: [liveWf], recent_workflows: [archivedWf], candidates: {}, assets: {}, sync: { bundles: {} },
    workflow_templates: base.workflow_templates, roles: base.roles, model_routing: PREVIEW_ROUTING,
    presets: { 'balanced-mix': balancedPreset() }, active_preset: 'balanced-mix',
    sessions: { 's-demo': { session_id: 's-demo', title: '当前主会话标题', project_id: 'demo', updated_at: '2026-12-26T08:00:00Z' } },
    current_session: { session_id: 's-demo', project_id: 'demo', has_activity: true },
  };
  const actions = [];
  const remote = {
    state: async () => ({ ok: true, value: JSON.stringify(state) }),
    action: async (name, body) => {
      actions.push([name, body]);
      if (name === 'workflow/artifact') {
        const q = JSON.parse(body);
        if (q.stage_id === 'execute') throw new Error('阶段报告不存在或已随归档清理');
        return { ok: true, value: JSON.stringify({ workflow_id: q.workflow_id, stage_id: q.stage_id, path: 'artifacts/analyze-report.md', content: '# 完整报告\n\n结论：通过\n' }) };
      }
      return { ok: true, value: JSON.stringify({}) };
    },
    logs: async () => ({ ok: true, value: JSON.stringify({ text: '' }) }),
  };
  const slots = [];
  const disposers = [];
  const tr = makeT();
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register() { return () => {}; }, bind() { return tr; } },
    remote: { $mount: async () => async () => {}, distAgent: remote },
    effect(fn) { disposers.push(fn()); },
    sidebarRightTabs: { register() { return () => {}; } },
    slots: { entries: () => [], inject(_slot, fn) { disposers.push(fn()); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  const panelView = slots.find(slot => slot.name === 'conversation.view').component;
  const renderer = createRenderer();
  t.after(() => { renderer.unmount(); for (const dispose of disposers.reverse()) if (typeof dispose === 'function') dispose(); });
  const resync = async () => { renderer.flush(); await settle(); return renderer.render(h(panelView, { sessionId: 's-demo', active: true })); };
  renderer.render(h(panelView, { sessionId: 's-demo', active: true }));
  let tree = await resync();
  const reportButtons = () => findAll(tree, node => isButton(node) && hasClass(node, 'da-report-btn'));
  assert.equal(reportButtons().length, 2, '活跃流程与最近流程各一个阶段带报告');
  // 没有报告的阶段不渲染按钮
  assert.equal(reportButtons().some(node => node.props['aria-label'] === zh.ui['workflow.viewReport'].replace('{stage}', '独立检查')), false);
  reportButtons()[0].props.onClick();
  tree = await resync();
  assert.deepEqual(actions.at(-1), ['workflow/artifact', '{"workflow_id":"wf-live","stage_id":"analyze"}']);
  const drawer = () => findAll(tree, node => hasClass(node, 'da-log-box'))[0];
  assert.ok(drawer());
  assert.equal(textOf(findAll([drawer()], node => hasClass(node, 'da-log-title'))), `跨机日志重构 · 拆解要求`);
  assert.equal(textOf(findAll([drawer()], node => hasClass(node, 'da-log-id'))), 'artifacts/analyze-report.md');
  assert.equal(textOf(findAll([drawer()], node => node.type === 'pre')), '# 完整报告\n\n结论：通过\n');
  assert.equal(findAll([drawer()], node => isButton(node) && textOf([node]) === 'output.log').length, 0, '报告模式不提供日志文件切换');
  // 报告已随归档清理：抽屉里显示错误而不是静默
  reportButtons()[1].props.onClick();
  tree = await resync();
  assert.ok(textOf([drawer()]).includes('阶段报告不存在或已随归档清理'));
  // 关闭抽屉
  findAll([drawer()], node => isButton(node) && node.props['aria-label'] === zh.ui['common.close'])[0].props.onClick();
  tree = await resync();
  assert.equal(drawer(), undefined);
});

test('reasoningOptionsForTarget 与 SlotRow 严格按模型区分推理档位且支持固定推理模型', () => {
  const routing = { gemini: { cli: 'agy-cli' } };
  const state = {
    hosts: {
      worker: {
        host_id: 'worker',
        harnesses: [{
          name: 'agy-cli', driver: 'acp', surface: 'cli', available: true,
          models: [
            { id: 'gemini-4-neon', label: 'Gemini Neon', reasoning_levels: ['low', 'medium', 'high', 'xhigh'], default_reasoning: 'high' },
            { id: 'gemini-4-carbon', label: 'Gemini Carbon', reasoning_levels: ['low', 'medium', 'high'], default_reasoning: 'high' },
            { id: 'gemini-pro-orchestrator-neon', label: 'Orchestrator (Neon)' },
          ],
        }],
      },
    },
  };
  const families = collectModelFamilies(state, routing);
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'gemini', model: 'gemini-4-neon' }), ['low', 'medium', 'high', 'xhigh']);
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'gemini', model: 'gemini-4-carbon' }), ['low', 'medium', 'high']);
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'gemini', model: 'gemini-pro-orchestrator-neon' }), []);
  // 家族未选具体模型时才取并集
  assert.deepEqual(reasoningOptionsForTarget(families, { model_family: 'gemini' }), ['low', 'medium', 'high', 'xhigh']);
});
