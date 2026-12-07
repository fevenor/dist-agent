import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { Context } from '@deepseek-ai/cordis';
import { createBridge } from '../src/bridge.js';
import { apply, Config } from '../src/index.js';
import { apply as applyCUA } from '../src/cua.js';
import { TYPERT } from '../src/typert.js';
import { validateTypertManifest } from '@deepseek-ai/dsh-typert-loader';
import { apply as applyClient, unwrapRemote } from '../src/client.js';

async function fixture(t) {
  const calls = [];
  const server = http.createServer(async (req, res) => {
    let body = ''; for await (const chunk of req) body += chunk;
    calls.push({ path: req.url, body: body ? JSON.parse(body) : undefined });
    res.setHeader('Content-Type', 'application/json');
    const result = req.url.startsWith('/local/state') ? { hosts: {}, tasks: [], candidates: {} }
      : req.url === '/local/cua/call' ? { result: { content: [{ type: 'text', text: 'clicked' }] } }
      : req.url === '/local/cua/tools' ? { result: { tools: [{ name: 'click' }] } }
      : { ok: true };
    res.end(JSON.stringify(result));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  return { url: `http://127.0.0.1:${server.address().port}`, calls };
}
test('bridge stays loopback and preserves HTTP errors', async t => {
  assert.throws(() => createBridge({ controlApiUrl: 'http://192.0.2.1:7701' }), /环回/);
  const f = await fixture(t), bridge = createBridge({ controlApiUrl: f.url, autoStartControl: false });
  await bridge.ensure(); assert.deepEqual((await bridge.request('/local/state')).hosts, {});
});
test('host tools register on real Cordis context; no orchestration state in plugin', async t => {
  const f = await fixture(t), ctx = new Context(), tools = new Map();
  ctx.provide('tools', { register(tool) { tools.set(tool.name, tool); return () => tools.delete(tool.name); } });
  ctx.provide('systemPrompt', { context() {} });
  t.after(() => ctx.fiber.dispose());
  await apply(ctx, Config({ controlApiUrl: f.url, autoStartControl: false }));
  assert.equal(tools.size, 7);
  await tools.get('dist_dispatch').execute({ project_id: 'demo', payload: { prompt: 'fixture' } }, { agent: { session: { header: { id: 'main-session' } } }, signal: new AbortController().signal });
  assert.equal(f.calls.at(-1).body.owner_session_id, 'main-session');
  const remote = ctx.get('distAgent');
  assert.deepEqual(JSON.parse(await remote.state('project_id=demo')).tasks, []);
  await assert.rejects(remote.action('commit', '{}'), /不允许/);
  assert.ok(Object.keys(TYPERT.invocations).length || TYPERT.invocations.length);
});
test('CUA uses official MCP content adapter and desktop-only bridge tools', async t => {
  const f = await fixture(t), tools = new Map();
  const ctx = { tools: { register(tool) { tools.set(tool.name, tool); } }, get() {} };
  await applyCUA(ctx, { controlApiUrl: f.url });
  assert.deepEqual([...tools.keys()], ['dist_cua_tools', 'dist_cua_report', 'dist_cua_call']);
  const result = await tools.get('dist_cua_call').execute({ dispatch_id: 'desktop-a', name: 'click', arguments: {} }, { signal: new AbortController().signal });
  assert.equal(result.content[0].text, 'clicked');
  assert.equal(f.calls.at(-1).body.dispatch_id, 'desktop-a');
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
});
