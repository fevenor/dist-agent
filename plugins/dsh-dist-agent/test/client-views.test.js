import test from 'node:test';
import assert from 'node:assert/strict';
import React from 'react';
import zh from '../locale/zh.json' with { type: 'json' };
import { groupAgentSessions } from '../src/utils.js';
import en from '../locale/en.json' with { type: 'json' };
import * as views from '../src/views.js';
import { Formation } from '../src/formation.js';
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
  for (const name of ['toneForTask', 'toneForHost', 'toneForLevel', 'workflowStageLabel', 'resolveTaskTitle']) {
    assert.equal(typeof views[name], 'function', name);
  }
});

test('resolveTaskTitle prefers explicit title, then workflow title with phase/role, then first non-probe summary line', () => {
  const base = { dispatch_id: 'dsp-1', project_id: 'demo', phase: 'implement', role: 'implementer' };
  // 1. 显式 request.title 优先（去首尾空白；仅含空白视为未提供）
  assert.equal(views.resolveTaskTitle({ request: { ...base, title: '  双门禁后端与前端实现  ' } }, '登录限流'), '双门禁后端与前端实现');
  assert.equal(views.resolveTaskTitle({ request: { ...base, title: '   ' } }, '登录限流'), '登录限流 · implement (implementer)');
  // 2. 无显式标题时用 workflowTitle 组合 phase / role
  assert.equal(views.resolveTaskTitle({ request: base }, '登录限流'), '登录限流 · implement (implementer)');
  assert.equal(views.resolveTaskTitle({ request: { phase: 'verify' } }, '登录限流'), '登录限流 · verify');
  assert.equal(views.resolveTaskTitle({ request: { role: 'reviewer' } }, '登录限流'), '登录限流 · reviewer');
  assert.equal(views.resolveTaskTitle({ request: {} }, '登录限流'), '登录限流');
  // 3. 无工作流标题：过滤以 "== " 开头的探针行与空行后取首行摘要
  const probe = { request: { ...base, phase: '', role: '' }, event: { summary: '== git status probe ==\n   \n== HEAD abc ==\n实现完成，单测通过\n补充说明' } };
  assert.equal(views.resolveTaskTitle(probe, ''), '实现完成，单测通过');
  assert.equal(views.resolveTaskTitle({ request: {}, event: { summary: '== only probe ==\n' } }, ''), '');
  // 4. 依次回退 phase/role → project_id → dispatch_id → 空
  assert.equal(views.resolveTaskTitle({ request: { phase: 'verify', role: 'reviewer' } }, ''), 'verify (reviewer)');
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
    request: { dispatch_id: 'd-' + index, host_id: 'host', agent_name: 'agent', role: 'dev',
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

test('WorkflowCard focuses wf.current_stage and the in_progress stage over a legacy waiting_user stage', () => {
  const tr = makeT();
  const stages = [
    { id: 'intake', status: 'done' },
    { id: 'detail_design', status: 'done' },
    { id: 'implement', status: 'done' },
    { id: 'deliver', status: 'waiting_user', note: '遗留的待确认' },
    { id: 'verify', status: 'in_progress', note: '审查进行中' },
  ];
  const render = wf => createRenderer().render(h(views.WorkflowCard, { wf: { workflow_id: 'wf-1', title: '登录限流', project_id: 'demo', level: 'L2', ...wf }, t: tr }));
  const nowCopy = tree => textOf([findAll(tree, node => hasClass(node, 'da-stage-now-copy'))[0]]);
  const nowBox = tree => findAll(tree, node => hasClass(node, 'da-stage-now'))[0];
  const step = (tree, id) => findAll(tree, node => hasClass(node, 'da-progress-step') && node.props.title === tr(`workflow.stage.${id}`))[0];
  const focused = '当前环节：独立审查 · 3/5';

  // 遗留 deliver = waiting_user 不得掩盖 current_stage 指向的 verify = in_progress
  const legacy = render({ current_stage: 'verify', stages });
  assert.equal(nowBox(legacy).props['data-waiting'], 'false');
  assert.equal(nowCopy(legacy), focused);
  assert.equal(textOf(legacy).split('审查进行中').length, 2);
  assert.equal(textOf([step(legacy, 'verify')]), '5.审查');
  assert.equal(step(legacy, 'verify').props['aria-pressed'], true);
  assert.equal(step(legacy, 'verify').props['data-status'], 'in_progress');
  assert.equal(step(legacy, 'deliver').props['data-status'], 'waiting_user');

  // 未提供 current_stage，或 current_stage 指向非活跃阶段时，按 in_progress > waiting_user > pending 回退
  for (const wf of [{ stages }, { current_stage: 'implement', stages }]) {
    assert.equal(nowCopy(render(wf)), focused);
    assert.equal(step(render(wf), 'verify').props['aria-pressed'], true);
  }

  // 仅剩 waiting_user 时才展示「等待确认」
  const waiting = render({ stages: stages.map(stage => (stage.id === 'verify' ? { id: 'verify', status: 'pending' } : stage)) });
  assert.equal(nowBox(waiting).props['data-waiting'], 'true');
  assert.equal(nowCopy(waiting), '等待确认：交付验收 · 3/5');
});

test('MainTabBar shows the overview badge only for unreachable / upgradable / running alerts', () => {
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
        phase: 'implement', role: 'implementer', session_mode: 'resume', agent_name: 'dsh' },
      event: { summary: '实现完成', session_id: '01a25d79-aaaa-4b1e-9a2d-abcdef123456' },
    }],
    workflows: [{ workflow_id: 'wf-1', title: '登录限流', project_id: 'demo', session_id: 's-old', owner_session_id: 's-old', level: 'L2',
      stages: [{ id: 'implement', status: 'done' }, { id: 'verify', status: 'in_progress' }] }],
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
  const render = () => renderer.render(h(panelView, { sessionId: 's-new', active: true }));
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

  let tree;
  // 首帧尚未拿到状态：只有三个主 Tab，不再有范围切换分段按钮或项目下拉
  tree = render();
  assert.equal(tabs(tree).length, 3);
  assert.equal(findAll(tree, node => hasClass(node, 'da-seg-sm')).length, 0);
  tree = await resync();
  assert.deepEqual(calls[0], ['state', 'session_id=s-new']);

  // 新会话自动回退到所属工作区时的提示横幅仍然渲染
  assert.match(textOf(tree), /新会话尚未开始，已自动展示当前工作区「demo」的任务/);
  assert.equal(tabs(tree).length, 3);
  assert.equal(findAll(tree, node => hasClass(node, 'da-seg-sm')).length, 0);
  assert.deepEqual(findAll(tree, node => node.type === 'select').map(n => n.props['aria-label']), ['开发工作机']);
  assert.match(textOf(tree), /关联项目.*浏览目录/);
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

  // 总览 Tab：三台主机均在线且无在途任务时不出现任何数字角标
  tabs(tree)[1].props.onClick();
  tree = render();
  assert.match(textOf(tree), /总览态势/);
  assert.doesNotMatch(textOf(tree), /流程: 登录限流/);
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

  // 设置页：Cron 草稿与下次检查预览、校验失败提示、默认主工作机候选与默认 MCP 后端
  tabs(tree)[2].props.onClick();
  tree = render();
  const cronInput = () => findAll(tree, node => node.type === 'input' && node.props.id === 'da-sync-cron-settings')[0];
  assert.equal(cronInput().props.value, '0 9,21 * * *');
  assert.match(textOf(tree), /仅在有差异时同步 · 下次检查：/);
  assert.equal(buttonByText(tree, zh.ui['settings.save']).props.disabled, false);
  cronInput().props.onChange({ target: { value: '0 9' } });
  tree = render();
  assert.ok(textOf(tree).includes(zh.ui['settings.cronFields']));
  assert.equal(buttonByText(tree, zh.ui['settings.save']).props.disabled, true);
  cronInput().props.onChange({ target: { value: '' } });
  tree = render();
  assert.ok(textOf(tree).includes(zh.ui['settings.cronDisabledHint']));
  assert.equal(buttonByText(tree, zh.ui['settings.save']).props.disabled, false);
  // 默认主工作机候选排除 control-local；默认 MCP 后端三选一
  assert.deepEqual(findAll(tree, node => node.type === 'option' && node.props.value).map(node => node.props.value),
    ['linux-main', 'win-dev', 'serena', 'desktop-commander', 'none']);
  for (const label of ['actions.refreshAll', 'sync', 'actions.cleanTmp']) assert.ok(buttonByText(tree, zh.ui[label]), label);
});

test('the workspace context bar stays visible once the session owns dispatches, and the overview tree shows distinct session hashes', async t => {
  // 回归：会话一有派单就进入「当前会话」范围；此前上下文条（只读开关、定格条、tmp、资产入口）会随之消失。
  const state = {
    hosts: { 'linux-main': { host_id: 'linux-main', display_name: 'Linux 主开发机', state: 'online' } },
    tasks: [
      { state: 'completed', started_at: '2026-12-11T02:26:31Z', updated_at: '2026-12-11T02:26:58Z',
        request: { dispatch_id: 'dsp-mine', title: '自动回调链路部署验证', project_id: 'demo', host_id: 'linux-main', owner_session_id: 'session-a649a3c1-cbe5-45ee-b91c-75493b736f0e', session_mode: 'new', agent_name: 'dsh' },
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

  // 总览树：两个 DSH 会话的短标识不再都退化为「session-」
  roleTabs(tree)[1].props.onClick();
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
  const tree = panel.render();
  const rows = nodes => findAll(nodes, n => hasClass(n, 'da-tree-session-head'));
  assert.equal(rows(tree).length, 1);
  assert.match(textOf(tree), /6 个子会话 · 26 个任务/);
  rows(tree)[0].props.onClick();
  const expanded = panel.render();
  assert.equal(rows(expanded).length, 7);
  assert.equal(findAll(expanded, n => hasClass(n, 'da-task-detail')).length, 0);
});
