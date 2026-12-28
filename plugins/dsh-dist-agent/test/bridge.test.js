import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { mkdtemp, writeFile, rm, mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { Context } from '@deepseek-ai/cordis';
import { createBridge } from '../src/bridge.js';
import { apply, Config } from '../src/index.js';
import { apply as applyCUA } from '../src/cua.js';
import { TYPERT } from '../src/typert.js';
import { validateTypertManifest } from '@deepseek-ai/dsh-typert-loader';
import { apply as applyClient, unwrapRemote } from '../src/client.js';

// 轮询等待夹具条件成立，超时即失败。
const until = async (condition, timeout = 5000) => {
  const deadline = Date.now() + timeout;
  while (!condition()) {
    if (Date.now() > deadline) throw new Error('等待夹具条件超时');
    await new Promise(resolve => setTimeout(resolve, 5));
  }
};
// 采集 ctx.logger 的 warn 输出，用于断言失败只告警、不中断。
const collectWarnings = ctx => {
  const warnings = [];
  ctx.logger.exporter({ export: message => { if (message.type === 'warn') warnings.push(message.args.map(arg => typeof arg === 'string' ? arg : String(arg?.message ?? arg)).join(' ')); } });
  return warnings;
};
// 独立 agent 上下文：记录工具约束、执行门控与提示词作用域的注册和注销。
function agentScope() {
  const ctx = new Context(), restrictions = new Set(), guards = new Set(), sections = [];
  ctx.provide('tools', {
    restrict(filter) { restrictions.add(filter); return () => restrictions.delete(filter); },
    guard(fn) { guards.add(fn); return () => guards.delete(fn); },
  });
  ctx.provide('systemPrompt', { context(section) { const entry = { section, live: true }; sections.push(entry); return () => { entry.live = false; }; } });
  return {
    ctx, sections,
    deny: () => [...restrictions].at(-1)?.deny,
    guard: () => [...guards].at(-1),
    prompt: name => sections.filter(entry => entry.live && entry.section.name === name),
  };
}
async function fixture(t) {
  const calls = [];
  const state = { hosts: {}, tasks: [], candidates: {}, projects: {}, workflows: [] };
  // /local/events 替身：push 追加事件并放行等待中的长轮询；restart 清空事件并模拟 control 重启后的序号回退。
  const events = { latest: 0, list: [], waiting: [], failures: 0, blank: false, held: new Map() };
  const flush = () => {
    events.waiting = events.waiting.filter(pending => {
      const ready = events.list.filter(event => event.seq > pending.since);
      if (!ready.length && events.latest >= pending.since) return true;
      pending.res.end(JSON.stringify({ latest_seq: events.latest, events: ready }));
      return false;
    });
  };
  events.push = event => { events.list.push({ ...event, seq: ++events.latest }); flush(); };
  events.restart = latest => { events.list = []; events.latest = latest; flush(); };
  events.fail = () => { for (const pending of events.waiting.splice(0)) { pending.res.statusCode = 503; pending.res.end(JSON.stringify({ error: 'control restarting' })); } };
  // hold 挂起匹配前缀的请求（模拟在途的 /local/wait 等阻塞调用）；release 按放行时刻的状态应答。
  events.hold = prefix => events.held.set(prefix, []);
  events.release = prefix => {
    for (const pending of events.held.get(prefix) ?? []) respond(pending.url, pending.res);
    events.held.delete(prefix);
  };
  const respond = (url, res) => {
    res.setHeader('Content-Type', 'application/json');
    if (url.startsWith('/local/events')) {
      const since = Number(new URL(url, 'http://fixture').searchParams.get('since'));
      if (events.failures > 0) { events.failures--; res.statusCode = 503; res.end(JSON.stringify({ error: 'control restarting' })); return; }
      const ready = events.list.filter(event => event.seq > since);
      // 不带 since 只同步水位（blank 模拟水位缺失）；带 since 且暂无新事件时挂起，模拟长轮询。
      if (!url.includes('since=')) { res.end(JSON.stringify(events.blank ? { events: [] } : { latest_seq: events.latest, events: [] })); return; }
      if (ready.length || events.latest < since) { res.end(JSON.stringify({ latest_seq: events.latest, events: ready })); return; }
      const pending = { since, res };
      events.waiting.push(pending);
      res.on('close', () => { events.waiting = events.waiting.filter(item => item !== pending); });
      return;
    }
    const result = url.startsWith('/local/state') ? state
      : url.startsWith('/local/wait') ? { dispatch_id: new URL(url, 'http://fixture').searchParams.get('dispatch_id'), state: state.tasks[0]?.state, timed_out: false, task: state.tasks[0] }
      : url === '/local/workspace/attach' ? { ok: true, project: state.projects.demo, anchor_path: state.projects.demo.anchor_path, title: 'demo' }
      : url === '/local/cua/call' ? { result: { content: [{ type: 'text', text: 'clicked' }] } }
      : url === '/local/cua/tools' ? { result: { tools: [{ name: 'click' }] } }
      : { ok: true };
    res.end(JSON.stringify(result));
  };
  const server = http.createServer(async (req, res) => {
    let body = ''; for await (const chunk of req) body += chunk;
    calls.push({ path: req.url, body: body ? JSON.parse(body) : undefined, at: Date.now() });
    if (calls.at(-1).body?.base_revision === 'stale') {
      res.writeHead(409, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: '外部修改', current_revision: 'new', conflict_kind: 'workflows', changed_fields: ['workflows.standard'] }));
      return;
    }
    if (calls.at(-1).body?.base_revision === 'invalid') {
      res.writeHead(422, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: '草稿错误', diagnostics: [{ message: '缺少角色' }] }));
      return;
    }
    const held = [...events.held].find(([prefix]) => req.url.startsWith(prefix));
    if (held) { held[1].push({ url: req.url, res }); return; }
    respond(req.url, res);
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => {
    for (const pending of events.waiting.splice(0)) pending.res.destroy();
    for (const pending of events.held.values()) for (const item of pending.splice(0)) item.res.destroy();
    server.closeAllConnections?.(); server.close();
  });
  return { url: `http://127.0.0.1:${server.address().port}`, calls, state, events };
}
test('bridge stays loopback and preserves HTTP errors', async t => {
  assert.throws(() => createBridge({ controlApiUrl: 'http://192.0.2.1:7701' }), /环回/);
  const f = await fixture(t), bridge = createBridge({ controlApiUrl: f.url, autoStartControl: false });
  await bridge.ensure(); assert.deepEqual((await bridge.request('/local/state')).hosts, {});
  const selection = { host_ids: ['linux-main', 'win-dev'] };
  assert.deepEqual(await bridge.request('/local/upgrade', selection), { ok: true });
  assert.deepEqual(f.calls.at(-1).body, selection);
});
test('host tools register on real Cordis context; no orchestration state in plugin', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map();
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); } });
  ctx.provide('systemPrompt', { context() {} });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  assert.equal(tools.size, 19);
  assert.ok(['dist_plan', 'dist_verify', 'dist_logs', 'dist_diff', 'dist_workflow', 'dist_git_status'].every(name => tools.has(name)));
  const exec = { agent: { session: { header: { id: 'main-session' } } }, signal: new AbortController().signal };
  await tools.get('dist_status').execute({ project_id: 'demo', owner_session_id: null }, exec);
  assert.equal(f.calls.at(-1).path, '/local/state?project_id=demo&view=summary');
  for (const [tool, path] of [['dist_verify','verify'],['dist_diff','diff']]) { await tools.get(tool).execute({project_id:'demo',baseline_commit:'base',candidate_tree_hash:'tree'},exec); assert.equal(f.calls.at(-1).path, '/local/'+path); }
  await tools.get('dist_logs').execute({ dispatch_id: 'd one', file: 'runner.log' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/logs?dispatch_id=d+one&file=runner.log&tail_bytes=32768');
  await tools.get('dist_workflow').execute({ action: 'triage', workflow_id: 'wf-1', stage_id: 'review', triage_action: 'auto_fix', note: 'retry' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/triage');
  assert.equal(f.calls.at(-1).body.action, 'auto_fix');
  assert.equal(f.calls.at(-1).body.session_id, 'main-session');
  await tools.get('dist_dispatch').execute({ project_id: 'demo', payload: { prompt: 'fixture' } }, { agent: { session: { header: { id: 'main-session' } } }, signal: new AbortController().signal });
  assert.equal(f.calls.at(-1).body.owner_session_id, 'main-session');
  const remote = ctx.get('distAgent');
  assert.deepEqual(JSON.parse(await remote.state('project_id=demo')).tasks, []);
  await assert.rejects(remote.action('commit', '{}'), /不允许/);
  for (const route of ['browse','workspace/refresh','workspace/clean-tmp','workflow/close','workflow/triage','preset/active','capabilities/refresh','workflow/plan','workflow/update-node','workflow/start','workflow/triage','workflow/approve']) { await remote.action(route,'{}'); assert.equal(f.calls.at(-1).path, route==='workspace/refresh' ? '/local/state?view=registry' : '/local/'+route); }
  await remote.action('catalog', '{}'); assert.equal(f.calls.at(-1).path, '/local/catalog');
  await remote.action('settings/update','{"sync_cron":""}'); assert.equal(f.calls.at(-1).path,'/local/settings');
  await remote.action('config/get','{"kind":"agents"}'); assert.equal(f.calls.at(-1).path,'/local/config/agents');
  await remote.action('config/get','{"kind":"workflows"}'); assert.equal(f.calls.at(-1).path,'/local/config/workflows');
  await assert.rejects(remote.action('config/get','{"kind":"control"}'), /不支持的配置类别/);
  for (const route of ['config/save','workflow/preview','extend']) {
    await remote.action(route,'{}');
    assert.equal(f.calls.at(-1).path, '/local/'+route);
  }
  for (const deprecated of ['workflow/rebind', 'entries/probe', 'entries/reload', 'references', 'config/preview']) {
    await assert.rejects(remote.action(deprecated, '{}'), /不允许/);
  }
  for (const route of ['config/save']) {
    const conflict = JSON.parse(await remote.action(route, '{"base_revision":"stale"}'));
    assert.deepEqual(conflict, { error: '外部修改', current_revision: 'new', conflict_kind: 'workflows', changed_fields: ['workflows.standard'] });
    const invalid = JSON.parse(await remote.action(route, '{"base_revision":"invalid"}'));
    assert.deepEqual(invalid.diagnostics, [{ message: '缺少角色' }]);
  }
  await remote.action('logs','{"dispatch_id":"dsp-a","file":"result.json"}'); assert.equal(f.calls.at(-1).path,'/local/logs?dispatch_id=dsp-a&file=result.json');
  assert.ok(Object.keys(TYPERT.invocations).length || TYPERT.invocations.length);
});
test('CUA uses official MCP content adapter and desktop-only bridge tools with 5-step model selection', async t => {
  const f = await fixture(t), tools = new Map();
  const ctx = { tools: { register(tool) { tools.set(tool.name, tool); } }, get() {} };
  await applyCUA(ctx, { controlApiUrl: f.url });
  assert.deepEqual([...tools.keys()], ['dist_cua_tools', 'dist_cua_report', 'dist_cua_call']);
  assert.match(tools.get('dist_cua_tools').description, /目标模型与思考档位/);
  assert.match(tools.get('dist_cua_report').description, /6 步选模与权限点火规程.*严禁默认模型冒充/);
  assert.match(tools.get('dist_cua_call').description, /模型与思考档位选择器/);
  const result = await tools.get('dist_cua_call').execute({ dispatch_id: 'desktop-a', name: 'click', arguments: {} }, { signal: new AbortController().signal });
  assert.equal(result.content[0].text, 'clicked');
  assert.equal(f.calls.at(-1).body.dispatch_id, 'desktop-a');
  const patch = await (await import('node:fs/promises')).readFile(new URL('../presets/dist-cua-igniter.patch.yml', import.meta.url), 'utf8');
  assert.match(patch, /order: 99/);
  assert.match(patch, /6 步选模与权限点火规程/);
  assert.match(patch, /launch_app/);
  assert.match(patch, /严禁偷偷用默认模型冒充/);
});
test('client contributes a conversation view and right sidebar tab, preserving host navigation', async () => {
  const slots = [], tabTypes = [], disposers = [];
  const ctx = {
    inject(_deps, fn) { fn(this); },
    locale: { register(_ns, dictionaries) { assert.equal(dictionaries.zh.title, '跨机协作'); return () => {}; }, bind() { return key => key; } },
    remote: { $mount: async () => async () => {}, distAgent: {} },
    effect(fn) { disposers.push(fn()); },
    sidebarRightTabs: { register(definition) { tabTypes.push(definition); return () => { tabTypes.splice(tabTypes.indexOf(definition), 1); }; } },
    slots: { inject(_slot, fn) { disposers.push(fn()); }, register(options, component) { slots.push({ ...options, component }); return () => {}; } },
  };
  await applyClient(ctx);
  assert.deepEqual(slots.map(s => s.name), ['conversation.view', 'sidebar.right.pane.tab', 'sidebar.right.pane.tab.title']);
  assert.equal(tabTypes.length, 1); assert.equal(tabTypes[0].kind, 'dist-agent');
  assert.equal(tabTypes[0].guide[0].id, 'dist-agent');
  assert.equal(slots[1].key, tabTypes[0].id);
  assert.equal(typeof tabTypes[0].guide[0].icon, 'function');
  for (const dispose of disposers.reverse()) if (typeof dispose === 'function') await dispose();
  assert.equal(tabTypes.length, 0);
});

test('host remote manifest is accepted by DSH typert loader', () => { assert.ok(validateTypertManifest('dsh-dist-agent', TYPERT)); });

test('client unwraps the DSH RemoteResult envelope', () => { assert.equal(unwrapRemote({ok:true,value:'{}'}), '{}'); assert.throws(() => unwrapRemote({ok:false,error:{message:'denied'}}), /denied/); });

test('package exposes localized bundle and CUA metadata with a valid packaged SVG', async () => {
  const { readFile } = await import('node:fs/promises');
  const manifest = JSON.parse(await readFile(new URL('../package.json', import.meta.url), 'utf8'));
  const zh = JSON.parse(await readFile(new URL('../locale/zh.json', import.meta.url), 'utf8'));
  const en = JSON.parse(await readFile(new URL('../locale/en.json', import.meta.url), 'utf8'));
  assert.equal(zh.meta.title, '跨机协作 (dist-agent)');
  assert.deepEqual(Object.keys(zh.ui).sort(), Object.keys(en.ui).sort());
  assert.equal(manifest.exports['./icon'], './icon.svg');
  assert.equal(manifest.exports['./cua/locale/*.json'], './locale/cua/*.json');
  const icon = await readFile(new URL('../icon.svg', import.meta.url), 'utf8');
  assert.match(icon, /<svg[^>]+viewBox=/); assert.ok(Buffer.byteLength(icon) < 256 * 1024);
  assert.ok(manifest.files.includes('icon.svg') && manifest.files.includes('locale'));
  assert.equal(manifest.version, '1.5.0');
  assert.equal(manifest.engines.dsh, '>=0.3.0-rc.1 <0.5.0-0');
  for (const pkg of ['@deepseek-ai/dsh-tools', '@deepseek-ai/dsh-mcp-client', '@deepseek-ai/dsh-typert-protocol']) {
    assert.match(manifest.peerDependencies[pkg], />=0\.3\.0-rc\.1 <0\.5\.0-0/);
  }
  assert.match(manifest.peerDependencies['@deepseek-ai/cordis'], /^\^4\.2\.0/);
  assert.match(manifest.peerDependencies['@deepseek-ai/schemastery'], /^\^3\.20\.0/);
});

test('workspace attach registers MCP and state binds session cwd with directory boundaries', async t => {
  const f = await fixture(t), ctx = new Context(), registered = new Map(), workspaces = [];
  f.state.projects = { demo: { id:'demo', anchor_path:'/projects/demo', mcp_backend:'serena' }, other:{id:'other',anchor_path:'/projects/other',mcp_backend:'none'} };
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('workspaceRegistry', { list: () => workspaces, async create(path, title) { const ws={id:'ws-demo',path,title};workspaces.push(ws);return ws; } });
  let cwd='/projects/demo/sub';
  ctx.provide('sessions', { get: () => ({header:{id:'session-a',cwd}}) });
  ctx.provide('mcpManager', { register(name, config) { assert.equal(config.toolLoading,'on-demand');registered.set(name,config);return () => registered.delete(name); }, list: () => [...registered.keys()].map(name => ({name,status:{state:'connected'}})) });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({eagerProjectMCP: true, controlApiUrl:f.url,autoStartControl:false}));
  const remote=ctx.get('distAgent');
  const attached=JSON.parse(await remote.action('workspace/attach','{"project_id":"demo"}'));
  assert.equal(attached.workspace_id,'ws-demo');assert.equal(workspaces[0].path,'/projects/demo');
  assert.equal(registered.size,1);assert.equal(registered.get('remote-demo').url,f.url+'/local/mcp/code/demo');
  let state=JSON.parse(await remote.state('session_id=session-a'));
  assert.deepEqual(state.current_session,{session_id:'session-a',title:'',cwd:'/projects/demo/sub',workspace_id:'ws-demo',project_id:'demo',host_id:'',rel_path:'',has_activity:false});
  assert.equal(state.projects.demo.mcp_status,'connected');
  f.state.workflows.push({session_id:'session-a'});
  state=JSON.parse(await remote.state('session_id=session-a'));assert.equal(state.current_session.has_activity,true);
  cwd='/projects/demolition';state=JSON.parse(await remote.state('session_id=session-a'));assert.equal(state.current_session.project_id,'');
  f.state.workflows=[];f.state.tasks.push({request:{owner_session_id:'session-a'}});
  state=JSON.parse(await remote.state('session_id=session-a'));assert.equal(state.current_session.has_activity,true);
  // 跨会话接力：流程的 session_ids 含当前会话同样算有活动；无关会话则不算。
  f.state.tasks=[];f.state.workflows.push({workflow_id:'wf-relay',session_id:'session-other',owner_session_id:'session-other',session_ids:['session-relay-1','session-a']});
  state=JSON.parse(await remote.state('session_id=session-a'));assert.equal(state.current_session.has_activity,true);
  f.state.workflows[0].session_ids=['session-relay-1'];
  state=JSON.parse(await remote.state('session_id=session-a'));assert.equal(state.current_session.has_activity,false);
  f.state.projects.demo.mcp_backend='none';await remote.action('workspace/refresh','{}');assert.equal(registered.size,0);
});

test('agent-scoped restrictions follow late MCP tools and dispose with the plugin', async t => {
  const f=await fixture(t),ctx=new Context(),agentCtx=new Context();
  f.state.projects={demo:{id:'demo',anchor_path:'/projects/demo',primary_host:'worker',mcp_backend:'none'}};
  let definitions=[{name:'local_read'},{name:'dist_hosts'},{name:'cua_ignite'},{name:'mcp__remote-other__load_tools'},{name:'mcp__remote-demo__load_tools'}];
  const restrictions=new Set(),guards=new Set();
  ctx.provide('tools',{register(){return()=>{}},definitions:()=>definitions});
  ctx.provide('systemPrompt',{context(){}});
  agentCtx.provide('tools',{restrict(filter){restrictions.add(filter);return()=>restrictions.delete(filter)},guard(fn){guards.add(fn);return()=>guards.delete(fn)}});
  agentCtx.provide('systemPrompt',{context(){return()=>{}}});
  t.after(()=>agentCtx.fiber.dispose());t.after(()=>ctx.fiber.dispose());
  await apply(ctx,Config({controlApiUrl:f.url,autoStartControl:false}));
  const agent={session:{header:{cwd:'/projects/demo'}},ctx:agentCtx};
  await ctx.serial('agent/created',{agent,source:'test'});
  // 已挂载的跨机项目：本项目 remote 工具、dist_* 与 cua_ignite 均可用，仅收起其他项目的 remote 工具。
  assert.deepEqual([...restrictions][0].deny,['mcp__remote-other__load_tools']);
  definitions.push({name:'mcp__remote-third__load_tools'});ctx.emit('tools/change');
  assert.equal(restrictions.size,1);assert.equal([...restrictions][0].deny.length,2);
  assert.equal([...guards][0]({name:'mcp__remote-demo__read_file'}),undefined);
  assert.match([...guards][0]({name:'mcp__remote-other__read_file'}),/工作区/);
  for (const name of ['local_read','dist_hosts','cua_ignite']) assert.equal([...guards][0]({name}),undefined);
  await ctx.fiber.dispose();assert.equal(restrictions.size,0);assert.equal(guards.size,0);
});

test('MCP reconciliation skips invalid and rejected entries without blocking attach', async t => {
  const f = await fixture(t), ctx = new Context(), registered = new Map(), attempts = [];
  const tooLong = 'x'.repeat(26), maxLength = 'x'.repeat(25);
  f.state.projects = {
    [tooLong]: { id: tooLong, anchor_path: '/projects/long', mcp_backend: 'serena' },
    'bad.id': { id: 'bad.id', anchor_path: '/projects/dot', mcp_backend: 'serena' },
    conflict: { id: 'conflict', anchor_path: '/projects/conflict', mcp_backend: 'serena' },
    [maxLength]: { id: maxLength, anchor_path: '/projects/max', mcp_backend: 'serena' },
    demo: { id: 'demo', anchor_path: '/projects/demo', mcp_backend: 'serena' },
  };
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('workspaceRegistry', { async create(path) { assert.equal(path, '/projects/demo'); return { id: 'ws-demo', path }; } });
  ctx.provide('mcpManager', {
    register(name, config) {
      attempts.push(name);
      assert.match(name, /^[A-Za-z0-9_-]{1,32}$/);
      if (name === 'remote-conflict') throw new Error('fixture duplicate registration');
      assert.equal(config.toolLoading, 'on-demand');
      registered.set(name, config);
      return () => registered.delete(name);
    },
    list() { return []; },
  });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({eagerProjectMCP: true,  controlApiUrl: f.url, autoStartControl: false }));
  assert.ok(attempts.includes('remote-conflict'));
  assert.ok(!attempts.includes(`remote-${tooLong}`) && !attempts.includes('remote-bad.id'));
  assert.deepEqual([...registered.keys()].sort(), ['remote-demo', `remote-${maxLength}`].sort());
  const attached = JSON.parse(await ctx.get('distAgent').action('workspace/attach', '{"project_id":"demo"}'));
  assert.equal(attached.ok, true);
  assert.equal(attached.workspace_id, 'ws-demo');
  assert.deepEqual([...registered.keys()].sort(), ['remote-demo', `remote-${maxLength}`].sort());
});

test('unmapped local sessions hide and deny all remote code tools', async t => {
  for (const cwd of ['/projects/local', '/projects/demolition', undefined]) {
    await t.test(cwd ?? 'missing cwd', async t => {
      const f = await fixture(t), ctx = new Context(), agentCtx = new Context();
      f.state.projects = { demo: { id: 'demo', anchor_path: '/projects/demo', mcp_backend: 'none' } };
      const definitions = [{ name: 'local_read' }, { name: 'mcp__remote-demo__load_tools' }, { name: 'mcp__remote-other__load_tools' }];
      const restrictions = new Set(), guards = new Set();
      ctx.provide('tools', { register() { return () => {}; }, definitions: () => definitions });
      ctx.provide('systemPrompt', { context() {} });
      agentCtx.provide('tools', {
        restrict(filter) { restrictions.add(filter); return () => restrictions.delete(filter); },
        guard(fn) { guards.add(fn); return () => guards.delete(fn); },
      });
      t.after(() => agentCtx.fiber.dispose());
      t.after(() => ctx.fiber.dispose());
      await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
      const agent = { ctx: agentCtx, session: { header: { cwd } } };
      await ctx.serial('agent/created', { agent, source: 'test' });
      assert.deepEqual([...restrictions][0].deny, ['mcp__remote-demo__load_tools', 'mcp__remote-other__load_tools']);
      const guard = [...guards][0];
      assert.equal(guard({ name: 'local_read' }), undefined);
      assert.match(guard({ name: 'mcp__remote-demo__read_file' }), /仅在对应的跨机工作区内可用/);
      assert.match(guard({ name: 'mcp__remote-other__read_file' }), /仅在对应的跨机工作区内可用/);
      definitions.push({ name: 'mcp__remote-later__load_tools' });
      ctx.emit('tools/change');
      assert.equal(restrictions.size, 1);
      assert.equal([...restrictions][0].deny.length, 3);
      assert.match(guard({ name: 'mcp__remote-later__read_file' }), /跨机工作区/);
      await ctx.fiber.dispose();
      assert.equal(restrictions.size, 0);
      assert.equal(guards.size, 0);
    });
  }
});


test('registered project MCPs reconnect only for host recovery or changed build identity', async t => {
  const f = await fixture(t), ctx = new Context(), registered = new Map(), restarts = [];
  f.state.projects = {
    demo: { id: 'demo', anchor_path: '/projects/demo', primary_host: 'worker', mcp_backend: 'serena' },
    other: { id: 'other', anchor_path: '/projects/other', primary_host: 'other-host', mcp_backend: 'serena' },
  };
  f.state.hosts = { worker: { state: 'online', binary_hash: 'hash-a', build_time: 'time-a' }, 'other-host': { state: 'online', binary_hash: 'other', build_time: 'time-a' } };
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('mcpManager', {
    register(name, config) { registered.set(name, config); return () => registered.delete(name); },
    list() { return []; },
    restart(name) { restarts.push(name); return Promise.resolve(); },
  });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({eagerProjectMCP: true,  controlApiUrl: f.url, autoStartControl: false }));
  const refresh = () => ctx.get('distAgent').action('workspace/refresh', '{}');
  assert.deepEqual(restarts, []);
  await refresh(); assert.deepEqual(restarts, []);
  f.state.hosts.worker.state = 'busy'; await refresh(); assert.deepEqual(restarts, []);
  f.state.hosts.worker.state = 'unreachable'; await refresh(); assert.deepEqual(restarts, []);
  f.state.hosts.worker.state = 'online';
  f.state.projects.newcomer = { id: 'newcomer', anchor_path: '/projects/newcomer', primary_host: 'worker', mcp_backend: 'serena' };
  await refresh();
  assert.deepEqual(restarts, ['remote-demo']);
  assert.ok(registered.has('remote-newcomer'));
  restarts.length = 0;
  f.state.hosts.worker.build_time = 'time-b'; await refresh();
  assert.deepEqual(restarts.sort(), ['remote-demo', 'remote-newcomer']);
  restarts.length = 0;
  f.state.projects.newcomer.mcp_backend = 'none';
  f.state.hosts.worker.binary_hash = 'hash-b'; await refresh();
  assert.deepEqual(restarts, ['remote-demo']); assert.ok(!registered.has('remote-newcomer'));
  restarts.length = 0;
  await refresh(); assert.deepEqual(restarts, []);
  f.state.hosts.worker.state = 'offline'; await refresh(); assert.deepEqual(restarts, []);
  f.state.hosts.worker.state = 'busy'; await refresh(); assert.deepEqual(restarts, ['remote-demo']);
  restarts.length = 0;
  delete f.state.projects.demo;
  f.state.hosts.worker.build_time = 'time-c'; await refresh();
  assert.deepEqual(restarts, []); assert.ok(!registered.has('remote-demo'));
});

test('MCP restart rejection does not abort project reconciliation', async t => {
  const f = await fixture(t), ctx = new Context(), restarts = [];
  f.state.projects = Object.fromEntries(['demo', 'other'].map(id => [id, { id, anchor_path: '/projects/' + id, primary_host: 'worker', mcp_backend: 'serena' }]));
  f.state.hosts = { worker: { state: 'online', binary_hash: 'hash-a', build_time: 'time-a' } };
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('mcpManager', {
    register() { return () => {}; }, list() { return []; },
    restart(name) { restarts.push(name); if (name === 'remote-demo') throw new Error('sync failure'); return Promise.reject(new Error('async failure')); },
  });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({eagerProjectMCP: true,  controlApiUrl: f.url, autoStartControl: false }));
  f.state.hosts.worker.binary_hash = 'hash-b';
  const result = JSON.parse(await ctx.get('distAgent').action('workspace/refresh', '{}'));
  assert.equal(result.ok, true); assert.deepEqual(restarts.sort(), ['remote-demo', 'remote-other']);
});

test('all orchestration tools describe fields and require only unconditional inputs', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map(), promptSections = [];
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); } });
  ctx.provide('systemPrompt', { context(section) { promptSections.push(section); } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const required = {
    dist_hosts: [], dist_status: [], dist_wait: ['dispatch_id'], dist_dispatch: ['payload', 'project_id'], dist_cancel: ['dispatch_id'],
    dist_mcp_readonly: ['project_id', 'read_only'], dist_freeze: ['baseline_commit', 'project_id', 'task_id'],
    dist_verify: ['baseline_commit', 'candidate_tree_hash', 'project_id'], dist_diff: ['baseline_commit', 'candidate_tree_hash'],
    dist_commit: ['baseline_commit', 'candidate_tree_hash', 'message', 'project_id', 'task_id'], dist_logs: ['dispatch_id'],
    dist_plan: ['action'], dist_workflow: ['action', 'workflow_id'],
    dist_git_status: [], dist_list: [], dist_search: ['query'], dist_read: ['path'], dist_catalog: [], dist_code_tools: [],
  };
  const inspectFields = (properties, path) => {
    for (const [name, spec] of Object.entries(properties ?? {})) {
      assert.equal(typeof spec.description, 'string', `${path}.${name} description`);
      assert.ok(spec.description.length > 0, `${path}.${name} empty description`);
      if (spec.properties) inspectFields(spec.properties, `${path}.${name}`);
    }
  };
  assert.equal(tools.size, 19);
  for (const [name, tool] of tools) {
    assert.ok(tool.description.length > 0);
    assert.deepEqual([...(tool.parameters.required ?? [])].sort(), required[name]);
    inspectFields(tool.parameters.properties, name);
  }
  const dispatch = tools.get('dist_dispatch').parameters;
  assert.deepEqual(dispatch.properties.payload.required, ['prompt']);
  assert.deepEqual(dispatch.properties.payload.properties.completion_mode.enum, ['process_exit', 'hook', 'file_sentinel']);
  assert.match(dispatch.properties.payload.properties.completion_mode.description, /background.*process_exit.*desktop/);
  assert.equal(dispatch.properties.agent_name, undefined);
  for (const key of ['role', 'harness', 'model', 'reasoning']) assert.ok(dispatch.properties[key], key);
  assert.match(dispatch.properties.model.description, /严禁擅填/);
  assert.match(dispatch.properties.role.description, /默认只传 role/);
  assert.deepEqual(dispatch.properties.mode.enum, ['background', 'desktop']);
  assert.deepEqual(dispatch.properties.session_mode.enum, ['new', 'new_clean', 'resume']);
  assert.equal(dispatch.properties.title.type, 'string');
  assert.match(dispatch.properties.title.description, /^可选.*中文任务标题.*双门禁后端与前端实现.*门禁实现首轮审查/);
  const plan = tools.get('dist_plan').parameters;
  assert.deepEqual(plan.properties.action.enum, ['create', 'escalate', 'update_node', 'start']);
  const workflow = tools.get('dist_workflow').parameters;
  // 流程推进由底座自动完成：工具只保留人工关口审批、异常分诊与提前关闭。
  assert.deepEqual(workflow.properties.action.enum, ['approve', 'triage', 'close']);
  assert.deepEqual(workflow.properties.decision.enum, ['approve', 'reject', 'skip', 'pause']);
  assert.deepEqual(workflow.properties.triage_action.enum, ['auto_fix', 'dispute', 'ask_user', 'ready_to_deliver', 'takeover']);
  for (const legacy of ['init', 'advance', 'reclassify', 'continue', 'retry', 'level', 'stage_status', 'input']) assert.equal(workflow.properties[legacy], undefined);
  assert.match(workflow.properties.note.description, /skip.*必填/);
  assert.match(dispatch.properties.harness.description, /^可选执行工具（CLI 或桌面应用），按 dist_catalog 返回的主机与 Harness 绑定。/);
  assert.equal(tools.get('dist_dispatch').parameters.properties.executor, undefined);
  const exec = { agent: { session: { header: { id: 'main-session' } } }, signal: new AbortController().signal };
  await tools.get('dist_plan').execute({ action: 'create', project_id: 'demo', template: 'l2-standard', prompt: '调研并出报告' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/plan');
  assert.equal(f.calls.at(-1).body.template, 'l2-standard');
  await tools.get('dist_plan').execute({ action: 'escalate', project_id: 'demo', escalate_from: 'wf-l1', template: 'l2-standard' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/plan');
  assert.equal(f.calls.at(-1).body.escalate_from, 'wf-l1');
  await tools.get('dist_plan').execute({ action: 'update_node', workflow_id: 'wf-one', stage_id: 'execute', model: 'glm-5', reasoning_level: 'high' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/update-node');
  assert.equal(f.calls.at(-1).body.model, 'glm-5');
  assert.equal(f.calls.at(-1).body.reasoning, 'high');
  await tools.get('dist_plan').execute({ action: 'start', workflow_id: 'wf-one' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/start');
  await tools.get('dist_workflow').execute({ action: 'triage', workflow_id: 'wf-one', stage_id: 'execute', triage_action: 'auto_fix', note: '修复单测' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/triage');
  assert.equal(f.calls.at(-1).body.action, 'auto_fix');
  await tools.get('dist_workflow').execute({ action: 'triage', workflow_id: 'wf-one', stage_id: 'execute', triage_action: 'takeover', reset_mode: 'continue_from_diff', model: 'gpt-5.x', reasoning_level: 'xhigh', harness: 'codex-cli' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/triage');
  assert.equal(f.calls.at(-1).body.action, 'takeover');
  assert.deepEqual(f.calls.at(-1).body.new_target, { model: 'gpt-5.x', reasoning: 'xhigh', harness: 'codex-cli' });
  await assert.rejects(tools.get('dist_workflow').execute({ action: 'triage', workflow_id: 'wf-one' }, exec), /triage_action/);
  await assert.rejects(tools.get('dist_workflow').execute({ action: 'close', workflow_id: 'wf-one' }, exec), /note/);
  await tools.get('dist_workflow').execute({ action: 'close', workflow_id: 'wf-one', note: '用户取消' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/close');
  await tools.get('dist_workflow').execute({ action: 'approve', workflow_id: 'wf-one', stage_id: 'accept', note: '通过验收' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/approve');
  assert.equal(f.calls.at(-1).body.decision, 'approve');
  await assert.rejects(tools.get('dist_workflow').execute({ action: 'approve', workflow_id: 'wf-one', decision: 'reject' }, exec), /note/);
  await tools.get('dist_dispatch').execute({ project_id: 'demo', mode: 'desktop', payload: { prompt: 'task', completion_mode: 'hook' } }, exec);
  await tools.get('dist_dispatch').execute({ project_id: 'demo', title: '门禁实现首轮审查', payload: { prompt: 'task' } }, exec);
  assert.equal(f.calls.at(-1).path, '/local/dispatch'); assert.equal(f.calls.at(-1).body.title, '门禁实现首轮审查');
  await assert.rejects(tools.get('dist_dispatch').execute({ project_id: 'demo', payload: {} }, exec), /prompt/);
  await assert.rejects(tools.get('dist_dispatch').execute({ project_id: 'demo', payload: { prompt: 'task', completion_mode: 'final_message' } }, exec), /completion_mode/);
  await assert.rejects(tools.get('dist_logs').execute({}, exec), /dispatch_id/);
  await assert.rejects(tools.get('dist_workflow').execute({ level: 'L1' }, exec), /action/);
  // 提示词不再全局注册，只随已挂载跨机项目工作区内的 agent 注入。
  assert.equal(promptSections.length, 0);
  f.state.projects = { demo: { id: 'demo', anchor_path: '/projects/demo', primary_host: 'worker' } };
  await ctx.get('distAgent').action('workspace/refresh', '{}');
  const scope = agentScope();
  t.after(() => scope.ctx.fiber.dispose());
  await ctx.serial('agent/created', { agent: { session: { header: { cwd: '/projects/demo' } }, ctx: scope.ctx }, source: 'test' });
  const registered = scope.prompt('dist-agent-workflow');
  assert.equal(registered.length, 1); assert.equal(promptSections.length, 0);
  const prompt = registered[0].section.text();
  for (const text of ['remote-<project_id>', 'remote-project', 'dist_plan', 'dist_workflow', 'auto_fix', 'ask_user', 'takeover',
    '不要先用问答让用户选择模型额度或手选 L1/L2/L3 模板', 'active_preset',
    '轻读建表、重活委派', '严禁主控自己做大范围源码巡检', '严禁在建计划前擅自手工 dist_dispatch', 'dist_openspec',
    'needs_ignition', 'cua_ignite', '深度调研', '写报告', '非 Git 文件夹',
    'dist_wait', 'dist_logs(tail_bytes)', 'bash: sleep', 'wait_agent', '未确认卡死前',
    '2 分钟内的短任务最多调用 1–2 次 dist_wait', '已派发在途', '自动回调唤醒本会话', '禁止用相同参数连续循环调用 dist_wait', 'waiting_input',
    'dist_git_status', '严禁派发一次性 CLI 代理执行 git status', '简明中文 title', '非 primary_host', '目标项目目录',
    'skip_ignored_files', 'list_dir(".")', '离线脚本', 'git archive', 'base64']) assert.ok(prompt.includes(text), text);
});

test('dist_git_status is a concurrency-safe read-only POST to /local/git-status', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map();
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); } });
  ctx.provide('systemPrompt', { context() {} });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const tool = tools.get('dist_git_status'), exec = { signal: new AbortController().signal };
  assert.equal(tool.isConcurrencySafe({ project_id: 'demo' }), true);
  assert.match(tool.description, /只读查询远端项目 Git 状态.*HEAD.*分支.*脏文件.*未跟踪文件.*最近提交.*不要派发代理执行 git status/);
  assert.deepEqual([...tool.parameters.required ?? []], []);
  assert.equal(tool.parameters.properties.project_rel_path.type, 'string');
  for (const name of ['project_id', 'host_id']) assert.equal(typeof tool.parameters.properties[name].description, 'string');
  assert.deepEqual(await tool.execute({ project_id: 'demo', host_id: 'worker' }, exec), { ok: true });
  assert.equal(f.calls.at(-1).path, '/local/git-status'); assert.deepEqual(f.calls.at(-1).body, { project_id: 'demo', host_id: 'worker' });
  await tool.execute({ project_id: 'demo' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/git-status'); assert.deepEqual(f.calls.at(-1).body, { project_id: 'demo' });
  await assert.rejects(tool.execute({ host_id: 'worker' }, exec), /project_id/);
  // 跨机工作区内调用 dist_git_status({}) 与 dist_diff({}) 自动默认当前 project_id。
  f.state.projects = { demo: { id: 'demo', anchor_path: '/projects/demo', primary_host: 'worker' } };
  await ctx.get('distAgent').action('workspace/refresh', '{}');
  const wsExec = { signal: new AbortController().signal, agent: { session: { header: { id: 's-1', cwd: '/projects/demo' } } } };
  await tool.execute({}, wsExec);
  assert.equal(f.calls.at(-1).path, '/local/git-status');
  assert.equal(f.calls.at(-1).body.project_id, 'demo');
  const diffTool = tools.get('dist_diff');
  await diffTool.execute({ baseline_commit: 'abc', candidate_tree_hash: 'def' }, wsExec);
  assert.equal(f.calls.at(-1).path, '/local/diff');
  assert.equal(f.calls.at(-1).body.project_id, 'demo');
  assert.match(tools.get('dist_list').description, /不能传文件路径/);
});

test('model logs use bounded tails and status omits static state while Remote keeps it', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map();
  Object.assign(f.state, {
    tasks: [{ request: { owner_session_id: 'session-a' }, state: 'running' }], workflows: [{ workflow_id: 'wf-one' }], candidates: { demo: { tree_hash: 'tree' } },
    release: { static: 'release' }, assets: { static: 'assets' }, settings: { static: 'settings' }, sync: { static: 'sync' },
    projects: { demo: { id: 'demo', mcp_backend: 'none' } },
    hosts: { worker: { host_id: 'worker', display_name: '工作机', state: 'busy', os: 'linux', arch: 'amd64', daemon_version: 'dev', binary_hash: 'hash', instance_id: 'process-one', harnesses: [{ name: 'dsh', surface: 'cli', driver: 'acp', available: true, status: 'available', models: [{ id: 'glm-5' }] }], desktop_capable: false, desktop_paused: false, version_mismatch: false, read_only: {}, notice: '', active_runs: ['too long'.repeat(10000)], mcp_base_url: 'http://remote', sync_hash: 'hash' } },
  });
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); } });
  ctx.provide('systemPrompt', { context() {} });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const exec = { signal: new AbortController().signal };
  for (const [tail, expected] of [[undefined, 32768], [8192, 8192], [0, 32768], [2097152, 1048576]]) {
    await tools.get('dist_logs').execute({ dispatch_id: 'dsp-one', ...(tail === undefined ? {} : { tail_bytes: tail }) }, exec);
    assert.equal(f.calls.at(-1).path, `/local/logs?dispatch_id=dsp-one&tail_bytes=${expected}`);
  }
  const status = await tools.get('dist_status').execute({ project_id: 'demo', owner_session_id: null }, exec);
  assert.equal(f.calls.at(-1).path, '/local/state?project_id=demo&view=summary');
  assert.deepEqual(Object.keys(status).sort(), ['candidates', 'hosts', 'tasks', 'workflows']);
  const hostKeys = ['host_id', 'display_name', 'state', 'os', 'arch', 'daemon_version', 'binary_hash', 'instance_id', 'harnesses', 'desktop_capable', 'desktop_paused', 'version_mismatch', 'read_only', 'notice'];
  assert.deepEqual(Object.keys(status.hosts.worker).sort(), hostKeys.sort());
  assert.deepEqual(status.tasks, f.state.tasks); assert.deepEqual(status.workflows, f.state.workflows); assert.deepEqual(status.candidates, f.state.candidates);
  assert.ok(JSON.stringify(status).length < 2000);
  const remote = ctx.get('distAgent');
  const full = JSON.parse(await remote.state('session_id=session-a'));
  for (const key of ['release', 'assets', 'settings', 'sync', 'projects']) assert.deepEqual(full[key], f.state[key]);
  await remote.action('logs', '{"dispatch_id":"dsp-one"}'); assert.equal(f.calls.at(-1).path, '/local/logs?dispatch_id=dsp-one&file=output.log');
  await remote.logs('dsp-one'); assert.equal(f.calls.at(-1).path, '/local/logs?dispatch_id=dsp-one');
});


test('local orchestrator slot reloads synchronously without remount and truncates valid UTF-8', async t => {
  const f = await fixture(t), ctx = new Context(), sections = [];
  const home = await mkdtemp(join(tmpdir(), 'dist-orchestrator-'));
  t.after(() => rm(home, { recursive: true, force: true }));
  f.state.projects = { demo: { id: 'demo', anchor_path: '/projects/demo', primary_host: 'worker' } };
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  const agentCtx = new Context();
  agentCtx.provide('tools', { restrict() { return () => {}; }, guard() { return () => {}; } });
  agentCtx.provide('systemPrompt', { context(section) { sections.push(section); return () => {}; } });
  t.after(() => agentCtx.fiber.dispose());
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false, home }));
  // 本机统筹补充只随跨机项目会话的 dist-agent-workflow 作用域注入。
  const agent = { session: { header: { cwd: '/projects/demo' } }, ctx: agentCtx };
  await ctx.serial('agent/created', { agent, source: 'test' });
  const section = sections.find(s => s.name === 'dist-agent-workflow');
  const base = section.text();
  assert.equal(typeof base, 'string');
  assert.ok(!base.includes('本机统筹补充'));
  const path = join(home, 'orchestrator.local.md');
  await writeFile(path, '  本机规则第一版  \n', { mode: 0o600 });
  assert.equal(section.text(), base + '\n\n## 本机统筹补充（orchestrator.local.md）\n本机规则第一版');
  await writeFile(path, '本机规则第二版 {{literal}}');
  assert.ok(section.text().endsWith('本机规则第二版 {{literal}}'));
  assert.ok(!section.text().includes('第一版'));
  await writeFile(path, ' \n\t'); assert.equal(section.text(), base);
  const long = '中'.repeat(10000);
  await writeFile(path, long);
  const result = section.text(), marker = '\n[orchestrator.local.md 已截断，超过 16 KiB]';
  assert.ok(result.endsWith(marker)); assert.ok(!result.includes('�'));
  const extra = result.slice((base + '\n\n## 本机统筹补充（orchestrator.local.md）\n').length, -marker.length);
  assert.ok(Buffer.byteLength(extra, 'utf8') <= 16384);
  assert.ok(Buffer.byteLength(extra, 'utf8') >= 16381);
  assert.ok(long.startsWith(extra));
  await writeFile(path, 'a'.repeat(16384)); assert.ok(!section.text().endsWith(marker));
  await rm(path); assert.equal(section.text(), base);
  await mkdir(path); assert.equal(section.text(), base);
});


test('instance_id alone refreshes existing project MCP connections', async t => {
  const f=await fixture(t),ctx=new Context(),restarts=[];
  f.state.projects={demo:{id:'demo',anchor_path:'/projects/demo',primary_host:'worker',mcp_backend:'serena'}};
  f.state.hosts={worker:{state:'online',binary_hash:'same',build_time:'same',instance_id:'process-one'}};
  ctx.provide('tools',{register(){return()=>{}},definitions(){return[]}});
  ctx.provide('systemPrompt',{context(){}});
  ctx.provide('mcpManager',{register(){return()=>{}},list(){return[]},restart(name){restarts.push(name);return Promise.resolve()}});
  t.after(()=>ctx.fiber.dispose());
  await apply(ctx,Config({eagerProjectMCP: true, controlApiUrl:f.url,autoStartControl:false}));
  assert.deepEqual(restarts,[]);
  f.state.hosts.worker.instance_id='process-two';
  await ctx.get('distAgent').action('workspace/refresh','{}');
  assert.deepEqual(restarts,['remote-demo']);
  await ctx.get('distAgent').action('workspace/refresh','{}');
  assert.deepEqual(restarts,['remote-demo']);
});

test('dist_wait and dist_status remove prompt text only for model tools', async t => {
  const f=await fixture(t),ctx=new Context(),tools=new Map();
  const prompt='任务说明'.repeat(10000);
  const original={request:{dispatch_id:'one',owner_session_id:'session-a',payload:{prompt,attachments:['public.md'],completion_mode:'process_exit'}},state:'completed',event:{summary:'done'}};
  f.state.tasks=[original];
  ctx.provide('tools',{register(tool){tools.set(tool.name,tool);return()=>tools.delete(tool.name)},definitions(){return[]}});
  ctx.provide('systemPrompt',{context(){}});t.after(()=>ctx.fiber.dispose());
  await apply(ctx,Config({controlApiUrl:f.url,autoStartControl:false}));
  const exec={signal:new AbortController().signal};
  const wait=tools.get('dist_wait');assert.equal(wait.isConcurrencySafe({dispatch_id:'one'}),true);
  assert.deepEqual(wait.parameters.required,['dispatch_id']);assert.equal(wait.parameters.properties.timeout_sec.type,'integer');assert.match(wait.parameters.properties.timeout_sec.description,/150.*120|120.*150/);
  await assert.rejects(wait.execute({},exec),/dispatch_id/);await assert.rejects(wait.execute({dispatch_id:'one',timeout_sec:'wrong'},exec),/timeout_sec/);
  const expected={...original,request:{...original.request,payload:{attachments:['public.md'],completion_mode:'process_exit',prompt_chars:prompt.length}}};
  const result=await wait.execute({dispatch_id:'one',timeout_sec:3},exec);
  assert.equal(f.calls.at(-1).path,'/local/wait?dispatch_id=one&timeout_sec=3');assert.deepEqual(result.task,expected);
  const status=await tools.get('dist_status').execute({dispatch_id:'one',owner_session_id:null},exec);
  assert.equal(f.calls.at(-1).path,'/local/state?dispatch_id=one&view=summary');assert.deepEqual(status.tasks,[expected]);
  assert.ok(JSON.stringify(result).length<1500);assert.equal(original.request.payload.prompt,prompt);
  const remote=JSON.parse(await ctx.get('distAgent').state('session_id=session-a'));
  assert.equal(remote.tasks[0].request.payload.prompt,prompt);
});

test('non-cross-host workspaces hide and block dist tools and receive no workflow prompt', async t => {
  const home = await mkdtemp(join(tmpdir(), 'dist-isolation-'));
  t.after(() => rm(home, { recursive: true, force: true }));
  await writeFile(join(home, 'orchestrator.local.md'), '本机统筹私有补充');
  for (const cwd of ['/projects/local', '/projects/demolition', '/projects/ctl', undefined]) {
    await t.test(cwd ?? 'missing cwd', async t => {
      const f = await fixture(t), ctx = new Context(), warnings = collectWarnings(ctx), scope = agentScope();
      f.state.projects = {
        demo: { id: 'demo', anchor_path: '/projects/demo', primary_host: 'worker', mcp_backend: 'none' },
        local: { id: 'local', anchor_path: '/projects/local', mcp_backend: 'serena' },
        ctl: { id: 'ctl', anchor_path: '/projects/ctl', primary_host: 'control-local' },
      };
      const definitions = ['local_read', 'dist_hosts', 'dist_wait', 'dist_git_status', 'cua_ignite', 'mcp__remote-demo__load_tools', 'mcp__remote-local__load_tools', 'mcp__remote-ctl__load_tools'].map(name => ({ name }));
      ctx.provide('tools', { register() { return () => {}; }, definitions: () => definitions });
      ctx.provide('systemPrompt', { context() { assert.fail('全局作用域不得再注册 dist-agent-workflow'); } });
      t.after(() => scope.ctx.fiber.dispose());
      t.after(() => ctx.fiber.dispose());
      await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false, home }));
      const agent = { session: { header: { id: 'session-iso', cwd } }, ctx: scope.ctx };
      await ctx.serial('agent/created', { agent, source: 'test' });
      // 未挂载跨机项目：收起全部 dist_*、cua_ignite 与 remote 工具，且不注入提示词。
      const blocked = ['cua_ignite', 'dist_git_status', 'dist_hosts', 'dist_wait', 'mcp__remote-ctl__load_tools', 'mcp__remote-demo__load_tools', 'mcp__remote-local__load_tools'];
      assert.deepEqual(scope.deny(), blocked);
      const guard = scope.guard();
      assert.equal(guard({ name: 'local_read' }), undefined);
      for (const name of ['dist_hosts', 'dist_git_status', 'dist_late', 'cua_ignite']) assert.equal(guard({ name }), 'dist_* 与跨机协作工具仅在已挂载的跨机工作区内可用', name);
      for (const name of ['mcp__remote-demo__read_file', 'mcp__remote-local__read_file']) assert.equal(guard({ name }), '远端代码工具仅在对应的跨机工作区内可用', name);
      assert.equal(scope.prompt('dist-agent-workflow').length, 0);
      assert.ok(!scope.sections.some(entry => entry.section.text().includes('本机统筹私有补充')));
      // 后注册的 dist 工具经 tools/change 同样纳入 deny。
      definitions.push({ name: 'dist_late' });
      ctx.emit('tools/change');
      assert.deepEqual(scope.deny(), [...blocked, 'dist_late'].sort());
      // 进入已挂载的跨机项目：放行 dist_*、cua_ignite 与本项目 remote 工具，并注入提示词。
      agent.session.header.cwd = '/projects/demo/sub';
      ctx.emit('tools/change');
      assert.deepEqual(scope.deny(), ['mcp__remote-ctl__load_tools', 'mcp__remote-local__load_tools']);
      for (const name of ['local_read', 'dist_hosts', 'dist_git_status', 'dist_late', 'cua_ignite', 'mcp__remote-demo__read_file']) assert.equal(guard({ name }), undefined, name);
      assert.equal(guard({ name: 'mcp__remote-local__read_file' }), '远端代码工具仅在对应的跨机工作区内可用');
      const registered = scope.prompt('dist-agent-workflow');
      assert.equal(registered.length, 1);
      assert.ok(registered[0].section.text().includes('跨主机任务使用 dist_* 工具') && registered[0].section.text().includes('本机统筹私有补充'));
      // 反复刷新不重复注册同一 agent 的提示词。
      ctx.emit('tools/change');
      await ctx.get('distAgent').action('workspace/refresh', '{}');
      assert.equal(scope.prompt('dist-agent-workflow').length, 1); assert.equal(scope.sections.length, 1);
      // 项目降级为主控本机项目后立即注销提示词并恢复隔离。
      f.state.projects.demo.primary_host = 'control-local';
      await ctx.get('distAgent').action('workspace/refresh', '{}');
      assert.equal(scope.prompt('dist-agent-workflow').length, 0); assert.equal(scope.sections[0].live, false);
      assert.deepEqual(scope.deny(), [...blocked, 'dist_late'].sort());
      assert.deepEqual(warnings, []);
    });
  }
});

test('task transition callbacks wake the owning session by followup and then flush', async t => {
  const f = await fixture(t), ctx = new Context(), warnings = collectWarnings(ctx), resolved = [], followups = [], flushed = [];
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  const agent = { session: { header: { id: 'session-owner' } }, followup: message => followups.push(message) };
  ctx.provide('sessionController', { async resolveAgent(sessionId) { resolved.push(sessionId); return { agent }; } });
  ctx.provide('sessions', { async flush(session) { flushed.push([session, followups.length]); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  // 启动先不带 since 同步水位，随后以 since 游标长轮询。
  await until(() => f.events.waiting.length === 1);
  const polls = () => f.calls.filter(call => call.path.startsWith('/local/events'));
  assert.equal(polls()[0].path, '/local/events'); assert.equal(polls()[0].body, undefined);
  assert.equal(polls()[1].path, '/local/events?since=0&timeout_sec=25');
  const base = { project_id: 'demo', workflow_id: 'wf-one', title: '双门禁后端与前端实现', role: 'implementer', stage_id: 'implement', event: 'completed', summary: '实现完成\n测试通过', session_id: 'agent-session-1', new_tree_hash: 'tree-abc' };
  f.events.push({ ...base, dispatch_id: 'dsp-one', owner_session_id: 'session-owner', state: 'completed', out_of_scope_count: 0 });
  await until(() => flushed.length === 1);
  assert.deepEqual(resolved, ['session-owner']);
  // 先 followup 入队，再等待会话落盘。
  assert.equal(flushed[0][0], agent.session); assert.equal(flushed[0][1], 1);
  const message = followups[0], text = message.content[0].text;
  assert.equal(message.role, 'user'); assert.equal(typeof message.id, 'string'); assert.ok(message.id.length >= 32);
  assert.deepEqual(message.source, { kind: 'dist-agent', form: 'notice', summary: '任务 completed：双门禁后端与前端实现' });
  for (const value of [message, message.content, message.content[0], message.source]) assert.ok(Object.isFrozen(value));
  assert.deepEqual(message.content, [{ type: 'text', text }]);
  for (const part of ['不是用户输入', 'dispatch_id：dsp-one', 'project_id：demo', 'workflow_id：wf-one', 'title：双门禁后端与前端实现', 'role / stage：implementer / implement',
    'state：completed（event：completed）', 'agent_session_id：agent-session-1', 'new_tree_hash：tree-abc', 'out_of_scope_count：0', '实现完成 测试通过',
    'dist_status(dispatch_id)', 'dist_logs', 'resume', 'dist_freeze', 'dist_workflow']) assert.ok(text.includes(part), part);
  assert.ok(!text.includes('needs_input_reason') && !text.includes('error_category'));
  // 失败事件带出越界数与失败类别；超长标题的 summary 与超长正文摘要按上限截断。
  f.events.push({ ...base, dispatch_id: 'dsp-two', owner_session_id: 'session-owner', state: 'failed', event: 'failed', title: 'x'.repeat(150), summary: 'y'.repeat(2000), out_of_scope_count: 2, needs_input_reason: '额度耗尽', error_category: 'business_test_failed', new_tree_hash: '' });
  await until(() => flushed.length === 2);
  const failed = followups[1], failedText = failed.content[0].text;
  assert.equal(failed.source.summary.length, 120); assert.ok(failed.source.summary.startsWith('任务 failed：xxxx') && failed.source.summary.endsWith('…'));
  for (const part of ['state：failed（event：failed）', 'out_of_scope_count：2', 'needs_input_reason：额度耗尽', 'error_category：business_test_failed']) assert.ok(failedText.includes(part), part);
  assert.ok(failedText.includes('y'.repeat(600) + '…') && !failedText.includes('y'.repeat(601)));
  assert.notEqual(followups[0].id, failed.id);
  assert.ok(polls().every(call => call.path === '/local/events' || /^\/local\/events\?since=\d+&timeout_sec=25$/.test(call.path)));
  assert.deepEqual(warnings, []);
});

test('event delivery dedupes transitions, skips ownerless events, survives failures and resets a regressed cursor', async t => {
  const f = await fixture(t), ctx = new Context(), warnings = collectWarnings(ctx), resolved = [];
  const live = { session: {}, followups: [], followup(message) { this.followups.push(message); } };
  const cold = { session: {}, followups: [], followup(message) { this.followups.push(message); } };
  const bare = { session: {}, followups: [], followup(message) { this.followups.push(message); } };
  const throwing = { session: {}, followup() { throw new Error('agent disposed'); } };
  const flushed = [];
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('agents', { get: sessionId => sessionId === 'session-live' ? live : sessionId === 'session-throwing' ? throwing : undefined });
  ctx.provide('sessionController', {
    async resolveAgent(sessionId) {
      resolved.push(sessionId);
      if (sessionId === 'session-gone') return { error: new Error('session deleted') };
      return sessionId === 'session-bare' ? bare : { agent: cold };
    },
  });
  ctx.provide('sessions', { async flush(session) { flushed.push(session); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  await until(() => f.events.waiting.length === 1);
  const owner = (dispatch_id, owner_session_id, state) => f.events.push({ dispatch_id, owner_session_id, state });
  owner('dsp-orphan', '', 'completed');
  owner('dsp-a', 'session-live', 'completed');
  owner('dsp-a', 'session-live', 'completed');
  owner('dsp-b', 'session-cold', 'waiting_input');
  owner('dsp-b', 'session-bare', 'failed');
  owner('dsp-c', 'session-throwing', 'failed');
  owner('dsp-d', 'session-gone', 'completed');
  owner('dsp-e', 'session-live', 'failed');
  await until(() => live.followups.length === 1 && cold.followups.length === 1 && bare.followups.length === 1 && flushed.length === 3 && warnings.length >= 2);
  // 同一 (dispatch_id, state) 只投递一次，且同会话并发终态合并为单次批量通知；无 owner_session_id 不投递；存活 agent（含 followup 抛错者）不经 resolveAgent。
  assert.deepEqual(live.followups[0].source, { kind: 'dist-agent', form: 'notice', summary: '任务状态更新 2 条' });
  assert.deepEqual([...live.followups[0].content[0].text.matchAll(/dispatch_id：(\S+)/g)].map(match => match[1]), ['dsp-a', 'dsp-e']);
  assert.equal(resolved.includes('session-live'), false); assert.equal(resolved.includes('session-throwing'), false);
  assert.deepEqual(resolved, ['session-cold', 'session-bare', 'session-gone']);
  assert.deepEqual(cold.followups[0].source, { kind: 'dist-agent', form: 'notice', summary: '任务 waiting_input：dsp-b' });
  // followup 抛错与会话已删除只告警，不影响后续事件。
  assert.ok(warnings.some(warning => /dsp-c.*session-throwing.*agent disposed/.test(warning)), warnings.join('\n'));
  assert.ok(warnings.some(warning => /dsp-d.*session-gone.*session deleted/.test(warning)), warnings.join('\n'));
  // 冷会话、裸 agent 返回值与存活 agent 均先投递后 flush。
  assert.equal(flushed.length, 3);
  assert.ok(flushed.includes(cold.session) && flushed.includes(bare.session) && flushed.includes(live.session));
  // 全部处理完后游标停在最新序号（8 条事件）。
  await until(() => f.events.waiting.some(pending => pending.since === 8));
  // control 重启后 latest_seq 回退到游标以下：游标随之重置，后续事件仍能收到。
  f.events.restart(1);
  await until(() => f.events.waiting.some(pending => pending.since === 1));
  owner('dsp-f', 'session-live', 'paused');
  await until(() => live.followups.length === 2);
  assert.equal(live.followups[1].source.summary, '任务 paused：dsp-f');
});

test('callbacks skip waking without a SessionController and warn only once', async t => {
  const f = await fixture(t), ctx = new Context(), warnings = collectWarnings(ctx), flushed = [];
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('sessions', { async flush(session) { flushed.push(session); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  await until(() => f.events.waiting.length === 1);
  f.events.push({ dispatch_id: 'dsp-a', owner_session_id: 'session-a', state: 'completed' });
  f.events.push({ dispatch_id: 'dsp-b', owner_session_id: 'session-b', state: 'completed' });
  await until(() => f.events.waiting.some(pending => pending.since === 2) && warnings.length === 1);
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.deepEqual(flushed, []);
  assert.equal(warnings.length, 1); assert.match(warnings[0], /SessionController/);
});

test('event polling retries with backoff, never blocks startup and stops on dispose', { concurrency: 4 }, async t => {
  const setup = async (t, f) => {
    const ctx = new Context(), warnings = collectWarnings(ctx);
    ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
    ctx.provide('systemPrompt', { context() {} });
    t.after(() => ctx.fiber.dispose());
    await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
    return { ctx, warnings };
  };
  await Promise.all([
    t.test('startup failure retries after the 2s floor', async t => {
      const f = await fixture(t); f.events.failures = 1;
      const startedAt = Date.now();
      const { warnings } = await setup(t, f);
      assert.ok(Date.now() - startedAt < 1500, 'apply 不得等待事件通道（失败路径的首次退避为 2 秒）');
      await until(() => f.events.waiting.length === 1);
      const syncs = f.calls.filter(call => call.path === '/local/events');
      assert.equal(syncs.length, 2); assert.ok(syncs[1].at - syncs[0].at >= 1900, '重试不得早于 2 秒退避下限');
      assert.equal(f.calls.at(-1).path, '/local/events?since=0&timeout_sec=25');
      assert.match(warnings[0], /事件轮询失败，2 秒后重试.*control restarting/);
    }),
    t.test('a failed long poll is retried after backoff', async t => {
      const f = await fixture(t);
      const { warnings } = await setup(t, f);
      await until(() => f.events.waiting.length === 1);
      f.events.fail();
      await until(() => f.events.waiting.length === 1 && f.calls.filter(call => call.path.includes('since=')).length === 2);
      const polls = f.calls.filter(call => call.path.includes('since='));
      assert.ok(polls[1].at - polls[0].at >= 1900, '重试不得早于 2 秒退避下限');
      assert.equal(f.events.waiting[0].since, 0); assert.equal(polls[1].path, '/local/events?since=0&timeout_sec=25');
      assert.match(warnings[0], /事件轮询失败，2 秒后重试/);
    }),
    t.test('a missing watermark is retried instead of replaying history', async t => {
      const f = await fixture(t); f.events.blank = true;
      const { warnings } = await setup(t, f);
      await until(() => warnings.some(warning => /latest_seq 缺失或非法/.test(warning)));
      assert.ok(!f.calls.some(call => call.path.includes('since=')), '水位未知时不得开始长轮询');
      f.events.blank = false;
      f.events.push({ dispatch_id: 'dsp-history', owner_session_id: 'session-history', state: 'completed' });
      await until(() => f.events.waiting.length === 1);
      assert.equal(f.events.waiting[0].since, 1);
      assert.ok(!f.calls.some(call => call.path.includes('since=0')), '不得从 0 起回放历史事件');
      assert.ok(!warnings.some(warning => /SessionController/.test(warning)), '历史事件不得触发唤醒');
    }),
    t.test('dispose clears the pending retry and stops polling', async t => {
      const f = await fixture(t); f.events.failures = 1;
      const { ctx, warnings } = await setup(t, f);
      await until(() => warnings.some(warning => /事件轮询失败/.test(warning)));
      await ctx.fiber.dispose();
      const before = f.calls.length;
      await new Promise(resolve => setTimeout(resolve, 2300));
      assert.equal(f.calls.length, before, '停用后不得再发起请求');
      f.events.push({ dispatch_id: 'dsp-late', owner_session_id: 'session-a', state: 'completed' });
      await new Promise(resolve => setTimeout(resolve, 100));
      assert.equal(f.calls.length, before);
    }),
  ]);
});

test('CUA report admits completed only as an explicit final-reply report', async t => {
  const f=await fixture(t),tools=new Map();
  await applyCUA({tools:{register(tool){tools.set(tool.name,tool)}},get(){}},{controlApiUrl:f.url});
  const report=tools.get('dist_cua_report');assert.deepEqual(report.parameters.properties.event.enum,['started','completed','failed','cancelled']);assert.match(report.description,/无 Hook.*最终回复/);
  await report.execute({dispatch_id:'desktop-one',event:'completed',summary:'已收取最终回复'},{signal:new AbortController().signal});
  assert.equal(f.calls.at(-1).path,'/local/desktop/event');assert.equal(f.calls.at(-1).body.event,'completed');assert.equal(f.calls.at(-1).body.error_category,undefined);
});

test('dist_wait attaches stop hint only when running and updates timeout_sec description', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map();
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const wait = tools.get('dist_wait');
  const desc = wait.parameters.properties.timeout_sec.description;
  assert.ok(desc.includes('超过 2 分钟的长耗时任务请直接结束本轮，等待自动回调唤醒'), desc);
  assert.ok(!desc.includes('可继续调用 dist_wait'), desc);
  const exec = { agent: { session: { header: { id: 'session-wait-hint' } } }, signal: new AbortController().signal };
  f.state.tasks = [{ request: { dispatch_id: 'dsp-run', owner_session_id: 'session-wait-hint' }, state: 'running' }];
  const runningRes = await wait.execute({ dispatch_id: 'dsp-run', timeout_sec: 10 }, exec);
  assert.equal(runningRes.state, 'running');
  assert.equal(runningRes.hint, '任务仍在运行；如预计耗时较长，请直接结束本轮回复，任务进入终态或需人工介入时将自动回调唤醒本会话，勿用相同参数循环调用 dist_wait。');
  for (const terminal of ['completed', 'failed', 'cancelled', 'waiting_input', 'paused']) {
    f.state.tasks = [{ request: { dispatch_id: `dsp-${terminal}`, owner_session_id: 'session-wait-hint' }, state: terminal }];
    const res = await wait.execute({ dispatch_id: `dsp-${terminal}`, timeout_sec: 10 }, exec);
    assert.equal(res.state, terminal);
    assert.equal(Object.hasOwn(res, 'hint'), false, `${terminal} 不应携带 hint`);
  }
});

test('callback suppresses redundant wakeup when active dist_wait consumes the task', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map(), warnings = collectWarnings(ctx);
  const followups = [], flushed = [];
  let finishIdle;
  let idlePromise = new Promise(resolve => { finishIdle = resolve; });
  const agent = {
    session: { header: { id: 'session-wait' } },
    status: 'running',
    whenIdle: () => idlePromise,
    followup: message => followups.push(message),
  };
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('agents', { get: id => id === 'session-wait' ? agent : undefined });
  ctx.provide('sessions', { async flush(session) { flushed.push(session); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  await until(() => f.events.waiting.length === 1);
  // 挂起 /local/wait，模拟活跃会话正在执行 dist_wait。
  f.events.hold('/local/wait');
  f.state.tasks = [{ request: { dispatch_id: 'dsp-wait-1', owner_session_id: 'session-wait' }, state: 'completed' }];
  const exec = { agent, signal: new AbortController().signal };
  const pendingWait = tools.get('dist_wait').execute({ dispatch_id: 'dsp-wait-1', timeout_sec: 30 }, exec);
  await until(() => (f.events.held.get('/local/wait')?.length ?? 0) === 1);
  // 等待期间 /local/events 先推来终态，此时 agent 仍 running 且 dist_wait 在途。
  f.events.push({ dispatch_id: 'dsp-wait-1', owner_session_id: 'session-wait', state: 'completed', event: 'completed', title: '等待中的任务' });
  await new Promise(resolve => setTimeout(resolve, 400));
  assert.equal(followups.length, 0);
  // dist_wait 返回 completed 写入 ack，随后本轮结束 agent 回到 idle。
  f.events.release('/local/wait');
  const waitResult = await pendingWait;
  assert.equal(waitResult.state, 'completed');
  agent.status = 'idle';
  idlePromise = Promise.resolve();
  finishIdle();
  await new Promise(resolve => setTimeout(resolve, 150));
  assert.equal(followups.length, 0);
  assert.equal(flushed.length, 0);
  // 验证回调通道仍正常：未消费的新任务仍会触发单条唤醒。
  f.events.push({ dispatch_id: 'dsp-wait-2', owner_session_id: 'session-wait', state: 'completed', event: 'completed', title: '未消费任务' });
  await until(() => followups.length === 1 && flushed.length === 1);
  assert.equal(followups[0].source.summary, '任务 completed：未消费任务');
  assert.deepEqual(warnings, []);
});

test('dist_cancel does not wildcard-suppress unconsumed terminal events; dist_status acknowledges concrete states', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map(), warnings = collectWarnings(ctx);
  const ownerFollowups = [], otherFollowups = [], flushed = [];
  const ownerAgent = { session: { header: { id: 'session-owner' } }, status: 'idle', followup: message => ownerFollowups.push(message) };
  const otherAgent = { session: { header: { id: 'session-other' } }, status: 'idle', followup: message => otherFollowups.push(message) };
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('agents', { get: id => id === 'session-owner' ? ownerAgent : id === 'session-other' ? otherAgent : undefined });
  ctx.provide('sessions', { async flush(session) { flushed.push(session); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  await until(() => f.events.waiting.length === 1);
  const exec = { agent: ownerAgent, signal: new AbortController().signal };
  // 1. R10：dist_cancel 未返回终态时不得通配吞掉后续抢先完成或失败事件。
  await tools.get('dist_cancel').execute({ dispatch_id: 'dsp-cancel' }, exec);
  // 2. dist_status 只确认当前会话已进入回调态的任务，不影响运行中任务与其他会话的任务。
  f.state.tasks = [
    { request: { dispatch_id: 'dsp-seen-done', owner_session_id: 'session-owner' }, state: 'completed' },
    { request: { dispatch_id: 'dsp-seen-wait', owner_session_id: 'session-owner' }, state: 'waiting_input' },
    { request: { dispatch_id: 'dsp-still-run', owner_session_id: 'session-owner' }, state: 'running' },
    { request: { dispatch_id: 'dsp-other', owner_session_id: 'session-other' }, state: 'completed' },
  ];
  await tools.get('dist_status').execute({}, exec);
  // 推送已消费与未消费事件。
  f.events.push({ dispatch_id: 'dsp-cancel', owner_session_id: 'session-owner', state: 'failed', event: 'failed', title: '取消前抢先失败' });
  f.events.push({ dispatch_id: 'dsp-seen-done', owner_session_id: 'session-owner', state: 'completed', event: 'completed' });
  f.events.push({ dispatch_id: 'dsp-seen-wait', owner_session_id: 'session-owner', state: 'waiting_input', event: 'needs_input' });
  f.events.push({ dispatch_id: 'dsp-still-run', owner_session_id: 'session-owner', state: 'completed', event: 'completed', title: '先前运行中现已完工' });
  f.events.push({ dispatch_id: 'dsp-other', owner_session_id: 'session-other', state: 'completed', event: 'completed', title: '其他会话任务' });
  await until(() => ownerFollowups.length === 1 && otherFollowups.length === 1);
  await new Promise(resolve => setTimeout(resolve, 400));
  assert.equal(ownerFollowups.length, 1);
  assert.ok(ownerFollowups[0].content[0].text.includes('dispatch_id：dsp-cancel'));
  assert.ok(ownerFollowups[0].content[0].text.includes('dispatch_id：dsp-still-run'));
  assert.ok(!ownerFollowups[0].content[0].text.includes('dispatch_id：dsp-seen-done'));
  assert.ok(!ownerFollowups[0].content[0].text.includes('dispatch_id：dsp-seen-wait'));
  assert.equal(otherFollowups.length, 1);
  assert.ok(otherFollowups[0].content[0].text.includes('dispatch_id：dsp-other'));
  assert.deepEqual(warnings, []);
});

test('batch callback merges 3 unconsumed events, dedupes batch repeats, and preserves single notice', async t => {
  const f = await fixture(t), ctx = new Context(), warnings = collectWarnings(ctx);
  const followups = [], flushed = [];
  const agent = { session: { header: { id: 'session-batch' } }, status: 'idle', followup: message => followups.push(message) };
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('agents', { get: id => id === 'session-batch' ? agent : undefined });
  ctx.provide('sessions', { async flush(session) { flushed.push(session); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  await until(() => f.events.waiting.length === 1);
  // 连续到达 3 个未消费终态（且 dsp-b1 同任务先 waiting_input 后 completed，按最新 seq 保留）。
  f.events.push({ dispatch_id: 'dsp-b1', owner_session_id: 'session-batch', state: 'waiting_input', event: 'needs_input', title: '后端实现' });
  f.events.push({ dispatch_id: 'dsp-b1', owner_session_id: 'session-batch', state: 'completed', event: 'completed', title: '后端实现', role: 'implementer', stage_id: 'implement', session_id: 'as-1', out_of_scope_count: 0, summary: '后端已完成' });
  f.events.push({ dispatch_id: 'dsp-b2', owner_session_id: 'session-batch', state: 'failed', event: 'failed', title: '单测复验', role: 'tester', stage_id: 'verify', session_id: 'as-2', out_of_scope_count: 2, error_category: 'quota_exceeded', summary: 'z'.repeat(400) });
  f.events.push({ dispatch_id: 'dsp-b3', owner_session_id: 'session-batch', state: 'paused', event: 'paused', title: '桌面走查', needs_input_reason: '桌面已暂停' });
  await until(() => followups.length === 1 && flushed.length === 1);
  const batch = followups[0], batchText = batch.content[0].text;
  assert.equal(batch.role, 'user');
  for (const value of [batch, batch.content, batch.content[0], batch.source]) assert.ok(Object.isFrozen(value));
  assert.deepEqual(batch.source, { kind: 'dist-agent', form: 'notice', summary: '任务状态更新 3 条' });
  for (const part of ['汇总 3 条', '不是用户输入', 'dispatch_id：dsp-b1', 'dispatch_id：dsp-b2', 'dispatch_id：dsp-b3',
    'title：后端实现', 'role / stage：implementer / implement', 'state：completed（event：completed）', 'agent_session_id：as-1', 'out_of_scope_count：0', '后端已完成',
    'role / stage：tester / verify', 'state：failed（event：failed）', 'agent_session_id：as-2', 'out_of_scope_count：2', 'error_category：quota_exceeded',
    'z'.repeat(240) + '…', 'state：paused（event：paused）', 'needs_input_reason：桌面已暂停']) assert.ok(batchText.includes(part), part);
  assert.ok(!batchText.includes('z'.repeat(241)));
  // 批量路径下的 delivered 去重：重复推送同一批事件不得二次投递。
  f.events.push({ dispatch_id: 'dsp-b1', owner_session_id: 'session-batch', state: 'completed', event: 'completed', stage_id: 'implement' });
  f.events.push({ dispatch_id: 'dsp-b2', owner_session_id: 'session-batch', state: 'failed', event: 'failed', stage_id: 'verify' });
  f.events.push({ dispatch_id: 'dsp-b3', owner_session_id: 'session-batch', state: 'paused', event: 'paused' });
  await new Promise(resolve => setTimeout(resolve, 450));
  assert.equal(followups.length, 1);
  // 仅 1 条未消费事件时仍保持单条 notice 格式。
  f.events.push({ dispatch_id: 'dsp-single', owner_session_id: 'session-batch', state: 'completed', event: 'completed', title: '单条任务' });
  await until(() => followups.length === 2 && flushed.length === 2);
  assert.equal(followups[1].source.summary, '任务 completed：单条任务');
  assert.ok(followups[1].content[0].text.includes('dispatch_id：dsp-single'));
  assert.ok(followups[1].content[0].text.includes('state：completed（event：completed）'));
  assert.ok(!followups[1].content[0].text.includes('汇总'));
  assert.deepEqual(warnings, []);
});

test('callback flush unblocks on dispose, supports fallback polling, and re-runs for mid-flush events', { concurrency: 4 }, async t => {
  await Promise.all([
    t.test('dispose while awaiting whenIdle does not hang', async t => {
      const f = await fixture(t), ctx = new Context(), followups = [];
      const agent = { session: { header: { id: 'session-hang' } }, status: 'running', whenIdle: () => new Promise(() => {}), followup: m => followups.push(m) };
      ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
      ctx.provide('systemPrompt', { context() {} });
      ctx.provide('agents', { get: id => id === 'session-hang' ? agent : undefined });
      t.after(() => ctx.fiber.dispose());
      await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
      await until(() => f.events.waiting.length === 1);
      f.events.push({ dispatch_id: 'dsp-hang', owner_session_id: 'session-hang', state: 'completed' });
      await new Promise(resolve => setTimeout(resolve, 380));
      await ctx.fiber.dispose();
      assert.equal(followups.length, 0);
    }),
    t.test('dispose during debounce cancels delivery cleanly', async t => {
      const f = await fixture(t), ctx = new Context(), followups = [];
      const agent = { session: { header: { id: 'session-deb' } }, status: 'idle', followup: m => followups.push(m) };
      ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
      ctx.provide('systemPrompt', { context() {} });
      ctx.provide('agents', { get: id => id === 'session-deb' ? agent : undefined });
      t.after(() => ctx.fiber.dispose());
      await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
      await until(() => f.events.waiting.length === 1);
      f.events.push({ dispatch_id: 'dsp-deb', owner_session_id: 'session-deb', state: 'completed' });
      await until(() => f.events.waiting.some(pending => pending.since === 1));
      await ctx.fiber.dispose();
      await new Promise(resolve => setTimeout(resolve, 400));
      assert.equal(followups.length, 0);
    }),
    t.test('running agent without whenIdle falls back to polling until idle', async t => {
      const f = await fixture(t), ctx = new Context(), followups = [];
      const agent = { session: { header: { id: 'session-poll' } }, status: 'running', followup: m => followups.push(m) };
      ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
      ctx.provide('systemPrompt', { context() {} });
      ctx.provide('agents', { get: id => id === 'session-poll' ? agent : undefined });
      t.after(() => ctx.fiber.dispose());
      await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
      await until(() => f.events.waiting.length === 1);
      f.events.push({ dispatch_id: 'dsp-poll', owner_session_id: 'session-poll', state: 'completed' });
      await new Promise(resolve => setTimeout(resolve, 420));
      assert.equal(followups.length, 0);
      agent.status = 'idle';
      await until(() => followups.length === 1);
      assert.ok(followups[0].content[0].text.includes('dispatch_id：dsp-poll'));
    }),
    t.test('event arriving during an active flush triggers a second flush without dropping', async t => {
      const f = await fixture(t), ctx = new Context(), followups = [];
      let releaseResolve, resolveCalls = 0;
      const agent = { session: { header: { id: 'session-rerun' } }, followup: m => followups.push(m) };
      ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
      ctx.provide('systemPrompt', { context() {} });
      ctx.provide('sessionController', {
        async resolveAgent() {
          resolveCalls++;
          if (resolveCalls === 1) await new Promise(resolve => { releaseResolve = resolve; });
          return { agent };
        },
      });
      t.after(() => ctx.fiber.dispose());
      await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
      await until(() => f.events.waiting.length === 1);
      f.events.push({ dispatch_id: 'dsp-r1', owner_session_id: 'session-rerun', state: 'completed' });
      await until(() => resolveCalls === 1);
      // 第一次 flush 正在 resolveAgent 期间到达第二条事件。
      f.events.push({ dispatch_id: 'dsp-r2', owner_session_id: 'session-rerun', state: 'completed' });
      await until(() => f.events.waiting.some(pending => pending.since === 2));
      releaseResolve();
      await until(() => followups.length === 2);
      assert.ok(followups[0].content[0].text.includes('dispatch_id：dsp-r1'));
      assert.ok(followups[1].content[0].text.includes('dispatch_id：dsp-r2'));
    }),
  ]);
});

test('event arriving while the session is idle is delivered once even if dist_wait starts after the debounce window', async t => {
  // 任务书的抑制场景是「dist_wait 已在途时事件到达」。另一种真实时序是：任务在会话空闲时完成，
  // 模型稍后才发起 dist_wait。去抖窗口内启动的等待会被识别为消费（零唤醒）；窗口之外回调已先投递，
  // 此时 dist_wait 拿到同一终态也不得造成第二次唤醒。本用例固化这一契约，防止退化。
  const f = await fixture(t), ctx = new Context(), tools = new Map(), warnings = collectWarnings(ctx);
  const followups = [], flushed = [];
  const agent = { session: { header: { id: 'session-late' } }, status: 'idle', followup: message => followups.push(message) };
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('agents', { get: id => id === 'session-late' ? agent : undefined });
  ctx.provide('sessions', { async flush(session) { flushed.push(session); return true; } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  await until(() => f.events.waiting.length === 1);
  const exec = { agent, signal: new AbortController().signal };
  // 去抖窗口内（事件后立即）发起 dist_wait：按已消费处理，零唤醒。
  f.events.push({ dispatch_id: 'dsp-late-in', owner_session_id: 'session-late', state: 'completed', event: 'completed', title: '窗口内查询' });
  f.state.tasks = [{ request: { dispatch_id: 'dsp-late-in', owner_session_id: 'session-late' }, state: 'completed' }];
  const inWindow = await tools.get('dist_wait').execute({ dispatch_id: 'dsp-late-in', timeout_sec: 5 }, exec);
  assert.equal(inWindow.state, 'completed');
  await new Promise(resolve => setTimeout(resolve, 500));
  assert.equal(followups.length, 0, '去抖窗口内发起的 dist_wait 应抑制冗余唤醒');
  // 去抖窗口外：会话空闲时事件到达，回调先行投递一次。
  f.events.push({ dispatch_id: 'dsp-late-out', owner_session_id: 'session-late', state: 'completed', event: 'completed', title: '窗口外查询' });
  await until(() => followups.length === 1 && flushed.length === 1);
  assert.ok(followups[0].content[0].text.includes('dispatch_id：dsp-late-out'));
  // 随后模型才查询同一任务：结果正常返回，且不再产生第二次唤醒。
  f.state.tasks = [{ request: { dispatch_id: 'dsp-late-out', owner_session_id: 'session-late' }, state: 'completed' }];
  const afterDelivery = await tools.get('dist_wait').execute({ dispatch_id: 'dsp-late-out', timeout_sec: 5 }, exec);
  assert.equal(afterDelivery.state, 'completed');
  assert.equal(afterDelivery.hint, undefined, '终态结果不带运行中 hint');
  f.events.push({ dispatch_id: 'dsp-late-out', owner_session_id: 'session-late', state: 'completed', event: 'completed', title: '窗口外查询' });
  await new Promise(resolve => setTimeout(resolve, 600));
  assert.equal(followups.length, 1, '已投递的事件不得因随后的 dist_wait 或重复推送而再次唤醒');
  assert.equal(flushed.length, 1);
  assert.deepEqual(warnings, []);
});

test('普通读取不挂载代码 MCP，显式挂载仅作用于当前项目', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map(), servers = new Set();
  f.state.projects = Object.fromEntries(['demo', 'demo-b'].map(id => [id, { id, primary_host: 'worker', anchor_path: '/projects/' + id, mcp_backend: 'serena' }]));
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('mcpManager', { register(name) { servers.add(name); return () => servers.delete(name); } });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const session = { header: { cwd: '/projects/demo', id: 'user-a' } };
  const exec = { agent: { session }, signal: new AbortController().signal };
  await tools.get('dist_list').execute({}, exec);
  assert.deepEqual(f.calls.at(-1).body, { project_id: 'demo', owner_session_id: 'user-a', source: 'demo', action: 'list' });
  assert.equal(servers.size, 0);
  const catalog = await tools.get('dist_catalog').execute({}, exec);
  assert.deepEqual(catalog.project, { project_id: 'demo' });
  assert.deepEqual(catalog, JSON.parse(JSON.stringify(catalog)), 'DSH 要求工具返回值可无损序列化');
  const message = (kind, text) => ctx.emit('session/event', session, { type: 'user/message', data: { source: { kind }, content: [{ type: 'text', text }] } });
  const refs = () => f.calls.filter(c => c.path === '/local/references');
  const search = () => tools.get('dist_search').execute({ project_id: 'demo-b', query: 'example' }, exec);
  for (const [kind, text] of [['user','不要读取 demo-b'], ['user','> 参考 demo-b'], ['user', '示例：参考 demo-b'], ['dist-agent','参考 demo-b'], ['skill-catalog','参考 demo-b']]) {
    message(kind, text);
    await search();
  }
  assert.equal(refs().length, 0);
  message('user', '请参考 demo-b 项目');
  await Promise.all([search(), search()]);
  await tools.get('dist_read').execute({ project_id: 'demo-b', path: 'file.txt' }, exec);
  assert.equal(refs().length, 0);
  await tools.get('dist_list').execute({ browse: true, project_rel_path: 'org' }, exec);
  assert.equal(f.calls.at(-1).body.action, 'browse');
  await tools.get('dist_git_status').execute({ project_id: 'demo-b' }, exec);
  assert.equal(f.calls.at(-1).body.action, 'git_status');
  const dispatch = (extra = {}) => tools.get('dist_dispatch').execute({ project_id: 'demo-b', payload: { prompt: 'test' }, ...extra }, exec);
  // 跨项目与未登记运维目录派单直接透传 project_id / project_rel_path / host_id 与归属信息，不再由正则拦截
  await dispatch({ host_id: 'worker-2' });
  assert.equal(f.calls.at(-1).path, '/local/dispatch');
  assert.deepEqual(f.calls.at(-1).body, {
    project_id: 'demo-b', host_id: 'worker-2', payload: { prompt: 'test' }, source: 'demo', owner_session_id: 'user-a',
  });
  await dispatch({ project_id: 'avatar-deploy', project_rel_path: 'taixu/avatar-deploy' });
  assert.equal(f.calls.at(-1).body.project_rel_path, 'taixu/avatar-deploy');
  assert.equal(f.calls.at(-1).body.source, 'demo');
  assert.equal(f.calls.at(-1).body.owner_session_id, 'user-a');
  assert.equal(refs().length, 0);
  assert.equal(servers.size, 0);
  await tools.get('dist_code_tools').execute({}, exec);
  await tools.get('dist_code_tools').execute({}, exec);
  assert.deepEqual([...servers], ['remote-demo']);
  // 计划合成只携带参考项目与口头覆盖，不登记任何参考授权；授权仍由派单时的 references 显式声明。
  await tools.get('dist_plan').execute({ action: 'create', project_id: 'demo', template: 'read', title: 't', prompt: 'test', references: ['demo-b'], verbal_overrides: { by_stage: { analyst: { preset: 'quick' } } } }, exec);
  assert.equal(refs().length, 0);
  const plan = f.calls.findLast(call => call.path === '/local/workflow/plan').body;
  assert.deepEqual(plan.references, ['demo-b']);
  assert.equal(plan.verbal_overrides.by_stage.analyst.preset, 'quick');
  // dist_workflow 只保留人工关口 / 分诊 / 关闭：审批与关闭各自落到专用路由，缺理由即拒绝。
  await tools.get('dist_workflow').execute({ action: 'approve', workflow_id: 'wf-1', decision: 'reject', stage_id: 'review' }, exec).catch(error => assert.match(error.message, /note/));
  await tools.get('dist_workflow').execute({ action: 'approve', workflow_id: 'wf-1', decision: 'approve', stage_id: 'accept', note: 'ok' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/approve');
  assert.equal(f.calls.at(-1).body.decision, 'approve');
  await tools.get('dist_workflow').execute({ action: 'close', workflow_id: 'wf-1' }, exec).catch(error => assert.match(error.message, /note/));
  await tools.get('dist_workflow').execute({ action: 'close', workflow_id: 'wf-1', note: 'cancelled' }, exec);
  assert.equal(f.calls.at(-1).path, '/local/workflow/close');
  assert.equal(f.calls.at(-1).body.note, 'cancelled');
  await assert.rejects(tools.get('dist_workflow').execute({ action: 'approve' }, exec), /workflow_id/);
  assert.deepEqual(JSON.parse(await ctx.get('distAgent').action('workflow/approve', '{}')), { ok: true });
});

test('DistAgentRemote.state 读取任务、活跃与历史工作流的主会话真实标题并兼容 session- 前缀', async t => {
  const f = await fixture(t), ctx = new Context();
  f.state.projects = { demo: { id: 'demo', anchor_path: '/projects/demo', primary_host: 'worker' } };
  f.state.tasks = [
    { request: { dispatch_id: 'd-1', owner_session_id: 'session-1111aaaa', project_id: 'demo' } },
  ];
  f.state.workflows = [
    { workflow_id: 'wf-live', owner_session_id: '2222bbbb', session_ids: ['session-3333cccc'], project_id: 'demo' },
  ];
  f.state.recent_workflows = [
    { workflow_id: 'wf-old', session_id: 'session-4444dddd', project_id: 'demo' },
    { workflow_id: 'wf-stat', owner_session_id: 'session-5555eeee', project_id: 'demo' },
    { workflow_id: 'wf-proj', owner_session_id: 'session-6666ffff', project_id: 'demo' },
  ];
  ctx.provide('tools', { register() { return () => {}; }, definitions() { return []; } });
  ctx.provide('systemPrompt', { context() {} });
  ctx.provide('workspaceRegistry', {
    list: () => [{
      id: 'ws-demo',
      path: '/projects/demo',
      getSessionHeaders: () => [
        // 工作区返回的 header.id 不带 session- 前缀
        { id: '1111aaaa', title: '修复会话标题读取', cwd: '/projects/demo' },
        // 带前缀，用 name 字段
        { id: 'session-2222bbbb', name: '重构工作流列表', cwd: '/projects/demo' },
        // 用 summary 字段
        { id: '3333cccc', summary: '接力排查日志', cwd: '/projects/demo' },
        // header 存在但 title 为空：仍须回退 sessionTitle / sessionProjectionCache
        { id: 'session-6666ffff', cwd: '/projects/demo' },
      ],
    }],
  });
  ctx.provide('sessionTitle', {
    get: session => session?.id === '4444dddd' ? { title: '来自 sessionTitle 的标题' } : undefined,
  });
  ctx.provide('sessionProjectionCache', {
    table: {
      get: id => id === 'session-6666ffff' ? { record: { rows: { title: { val: '来自投影缓存的标题' } } } } : undefined,
    },
  });
  ctx.provide('sessions', {
    get: id => id === '4444dddd' ? { id: '4444dddd', header: { id: '4444dddd' } } : undefined,
  });
  ctx.provide('sessionPersistence', {
    stat: async id => id === 'session-5555eeee' ? { header: { title: '持久化会话标题', cwd: '/projects/demo' } } : undefined,
  });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const state = JSON.parse(await ctx.get('distAgent').state('session_id=session-1111aaaa'));
  assert.equal(state.sessions['session-1111aaaa']?.title, '修复会话标题读取');
  assert.equal(state.sessions['session-1111aaaa']?.session_id, 'session-1111aaaa');
  assert.equal(state.sessions['2222bbbb']?.title, '重构工作流列表');
  assert.equal(state.sessions['session-3333cccc']?.title, '接力排查日志');
  assert.equal(state.sessions['session-4444dddd']?.title, '来自 sessionTitle 的标题');
  assert.equal(state.sessions['session-5555eeee']?.title, '持久化会话标题');
  assert.equal(state.sessions['session-6666ffff']?.title, '来自投影缓存的标题');
});

test('bridge retries transient outage, skips raw spawn for system service, and marks fallback launcher', async t => {
  const { EventEmitter } = await import('node:events');
  const spawnCalls = [];
  let serviceStarts = 0;
  const makeFakeSpawn = () => (cmd, args, opts) => {
    spawnCalls.push({ cmd, args, opts });
    const child = new EventEmitter();
    child.unref = () => {};
    process.nextTick(() => child.emit('spawn'));
    return child;
  };

  // 1. 瞬断重试内恢复 -> 不 spawn、不拉服务
  let hits = 0;
  const flakyServer = http.createServer((req, res) => {
    hits++;
    if (hits < 3) { res.statusCode = 503; res.end('{}'); return; }
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ ok: true }));
  });
  await new Promise(resolve => flakyServer.listen(0, '127.0.0.1', resolve));
  t.after(() => { flakyServer.closeAllConnections?.(); flakyServer.close(); });
  const flakyBridge = createBridge({
    controlApiUrl: `http://127.0.0.1:${flakyServer.address().port}`,
    healthRetryAttempts: 4,
    healthRetryDelayMs: 5,
    detectSystemService: async () => false,
    spawnProcess: makeFakeSpawn(),
  });
  await flakyBridge.ensure();
  assert.equal(hits, 3);
  assert.equal(spawnCalls.length, 0);

  // 2. 端口不可达且系统服务存在 -> 仅调用 startSystemService，不 spawn 裸进程
  const deadPortServer = http.createServer();
  await new Promise(resolve => deadPortServer.listen(0, '127.0.0.1', resolve));
  const deadPort = deadPortServer.address().port;
  await new Promise(resolve => deadPortServer.close(resolve));
  const svcBridge = createBridge({
    controlApiUrl: `http://127.0.0.1:${deadPort}`,
    healthRetryAttempts: 1,
    healthRetryDelayMs: 5,
    serviceWaitAttempts: 2,
    serviceWaitDelayMs: 5,
    detectSystemService: async () => true,
    startSystemService: async () => { serviceStarts++; return true; },
    spawnProcess: makeFakeSpawn(),
  });
  await assert.rejects(() => svcBridge.ensure(), /系统服务未就绪/);
  assert.equal(serviceStarts, 1);
  assert.equal(spawnCalls.length, 0);

  // 3. 无系统服务 -> 带 --managed-by plugin-fallback 拉起
  const tmpHome = await mkdtemp(join(tmpdir(), 'da-bridge-'));
  t.after(() => rm(tmpHome, { recursive: true, force: true }));
  let healthUp = false;
  const fallbackServer = http.createServer((req, res) => {
    if (!healthUp) { res.statusCode = 503; res.end('{}'); return; }
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ ok: true }));
  });
  await new Promise(resolve => fallbackServer.listen(0, '127.0.0.1', resolve));
  t.after(() => { fallbackServer.closeAllConnections?.(); fallbackServer.close(); });
  const fbBridge = createBridge({
    controlApiUrl: `http://127.0.0.1:${fallbackServer.address().port}`,
    home: tmpHome,
    healthRetryAttempts: 1,
    healthRetryDelayMs: 5,
    detectSystemService: async () => false,
    spawnProcess: (cmd, args, opts) => {
      healthUp = true;
      return makeFakeSpawn()(cmd, args, opts);
    },
  });
  process.env.INVOCATION_ID = 'fake-invocation';
  process.env.SYSTEMD_EXEC_PID = '99999';
  t.after(() => { delete process.env.INVOCATION_ID; delete process.env.SYSTEMD_EXEC_PID; });
  await fbBridge.ensure();
  assert.equal(spawnCalls.length, 1);
  assert.deepEqual(spawnCalls[0].args, ['control', '--home', tmpHome, '--managed-by', 'plugin-fallback']);
  assert.equal(spawnCalls[0].opts.env.INVOCATION_ID, undefined);
  assert.equal(spawnCalls[0].opts.env.SYSTEMD_EXEC_PID, undefined);
});

test('dist_status isolates current session from old terminal history while keeping active cross-session tasks', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map();
  Object.assign(f.state, {
    tasks: [
      { state: 'completed', request: { dispatch_id: 'dsp-mine', owner_session_id: 's-cur', project_id: 'demo' } },
      { state: 'cancelled', request: { dispatch_id: 'dsp-old-done', owner_session_id: 's-old', project_id: 'demo' } },
      { state: 'running', request: { dispatch_id: 'dsp-other-live', owner_session_id: 's-other', project_id: 'demo' } },
    ],
    workflows: [
      { workflow_id: 'wf-mine', session_id: 's-cur', status: 'plan_draft' },
      { workflow_id: 'wf-old-done', session_id: 's-old', status: 'completed' },
      { workflow_id: 'wf-other-live', session_id: 's-other', status: 'running' },
    ],
  });
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); } });
  ctx.provide('systemPrompt', { context() {} });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  const exec = { signal: new AbortController().signal, agent: { session: { header: { id: 's-cur', cwd: '/tmp/no-project' } } } };
  const scoped = await tools.get('dist_status').execute({ project_id: 'demo' }, exec);
  assert.deepEqual(scoped.tasks.map(x => x.request.dispatch_id), ['dsp-mine', 'dsp-other-live']);
  assert.deepEqual(scoped.workflows.map(x => x.workflow_id), ['wf-mine', 'wf-other-live']);
  // 显式 owner_session_id: null 返回全部。
  const all = await tools.get('dist_status').execute({ project_id: 'demo', owner_session_id: null }, exec);
  assert.deepEqual(all.tasks.map(x => x.request.dispatch_id), ['dsp-mine', 'dsp-old-done', 'dsp-other-live']);
  assert.deepEqual(all.workflows.map(x => x.workflow_id), ['wf-mine', 'wf-old-done', 'wf-other-live']);
});
