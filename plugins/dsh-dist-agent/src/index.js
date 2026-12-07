import { defineTool } from '@deepseek-ai/dsh-tools';
import { Remote, TypertRemoteService } from '@deepseek-ai/dsh-typert-protocol';
import schema from '@deepseek-ai/schemastery';
import { createBridge } from './bridge.js';

export const name = 'dist-agent';
export const inject = ['tools', 'systemPrompt'];
export const Config = schema.object({
  controlApiUrl: schema.string().default('http://127.0.0.1:7701'),
  autoStartControl: schema.boolean().default(true), binaryPath: schema.string().default('dist-agent'), home: schema.string(),
});
const initializers = [];
class DistAgentRemote extends TypertRemoteService {
  constructor(ctx, bridge) {
    super(ctx, 'distAgent'); this.bridge = bridge;
    for (const initialize of initializers) initialize.call(this);
  }
  async state(query) { await this.bridge.ensure(); return JSON.stringify(await this.bridge.request('/local/state' + (query ? `?${query}` : ''))); }
  async action(name, body) {
    if (!['cancel', 'mcp/readonly', 'sync', 'upgrade'].includes(name)) throw new Error('此侧边栏动作不允许');
    await this.bridge.ensure(); return JSON.stringify(await this.bridge.request(`/local/${name}`, JSON.parse(body)));
  }
  async logs(dispatchId) { return JSON.stringify(await this.bridge.request(`/local/logs?dispatch_id=${encodeURIComponent(dispatchId)}`)); }
}
for (const name of ['state', 'action', 'logs']) Remote(DistAgentRemote.prototype[name], {
  kind: 'method', name, static: false, private: false, addInitializer: fn => initializers.push(fn),
});
const object = properties => ({ type: 'object', properties, additionalProperties: true });
const text = { type: 'string' };
const fields = {
  dispatch_id: text, task_id: text, project_id: text, host_id: text, agent_name: text,
  mode: { type: 'string', enum: ['background', 'desktop'] },
  session_mode: { type: 'string', enum: ['new', 'new_clean', 'resume'] }, session_id: text,
  phase: text, role: text, timeout_sec: { type: 'integer' },
  vcs_and_scope: object({ baseline_commit: text, candidate_tree_hash: text, allowed_write_paths: { type: 'array', items: text }, read_only: { type: 'boolean' } }),
  payload: object({ prompt: text, attachments: { type: 'array', items: text }, completion_mode: text }),
  reporting: object({ require_changed_files: { type: 'boolean' }, require_tree_hash: { type: 'boolean' } }),
};
export async function apply(ctx, config) {
  const bridge = createBridge(config);
  await bridge.ensure();
  new DistAgentRemote(ctx, bridge);
  const register = (name, description, parameters, execute) => ctx.tools.register(defineTool({
    name, description, parameters: parameters.properties, output: { schema: { type: "json" }, render: (_args, result) => [{ type: 'text', text: JSON.stringify(result) }] },
    isConcurrencySafe: () => ['dist_hosts', 'dist_status'].includes(name), execute,
  }));
  register('dist_hosts', '查看主机实时能力、状态和版本告警。', object({}), async (_args, exec) => (await bridge.request('/local/state', undefined, exec.signal)).hosts);
  register('dist_status', '查询任务；断线后先查询原任务再决定续接，禁止盲目重派。', object({ project_id: text, owner_session_id: text }), async (args, exec) => bridge.request('/local/state?' + new URLSearchParams(args), undefined, exec.signal));
  register('dist_dispatch', '派发任务。桌面任务接受后，用返回的 ignition_prompt 和 dispatch_id 委派 cua_ignite；确认启动后子代理立即结束。', object(fields), async (args, exec) => bridge.request('/local/dispatch', { ...args, owner_session_id: exec.agent?.session?.header?.id ?? '' }, exec.signal));
  for (const [name, route, description, properties] of [
    ['dist_cancel', 'cancel', '取消指定任务；桌面应用是否实际停止须另行核对。', { dispatch_id: text }],
    ['dist_mcp_readonly', 'mcp/readonly', '切换项目 MCP 审查只读模式。', { host_id: text, project_id: text, read_only: { type: 'boolean' } }],
    ['dist_freeze', 'freeze', '定格待验代码，不产生提交。', { host_id: text, project_id: text, task_id: text, baseline_commit: text }],
    ['dist_commit', 'commit', '仅在用户已明确验收并授权提交后调用。按定格树生成正式提交。', { host_id: text, project_id: text, task_id: text, baseline_commit: text, candidate_tree_hash: text, message: text }],
  ]) register(name, description, object(properties), async (args, exec) => bridge.request('/local/' + route, args, exec.signal));
  ctx.systemPrompt.context({ name: 'dist-agent-workflow', order: 90, text: () => '跨主机任务使用 dist_* 工具。主控不保存业务源码副本。先确定范围与执行工具；断联先对账。桌面点火使用 cua_ignite 并显式提供 dispatch_id、ignition_prompt、目标应用和 new_clean 要求；确认开始后结束点火子代理。审查前冻结内容编号并停止写入，独立走查不得提供内部答案。用户验收并授权前不得 dist_commit。' });
  ctx.effect(() => {
    const interval = setInterval(() => { void bridge.ensure().catch(error => ctx.logger.warn(error.message)); }, 15000);
    interval.unref?.();
    return () => clearInterval(interval);
  });
}
