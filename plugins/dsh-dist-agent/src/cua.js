import { defineTool } from '@deepseek-ai/dsh-tools';
import { createMcpToolDefinition } from '@deepseek-ai/dsh-mcp-client';
import { createBridge } from './bridge.js';
export const name = 'dist-agent-cua';
export const inject = ['tools'];
export async function apply(ctx, config = {}) {
  const bridge = ctx.get?.("distAgent")?.bridge ?? createBridge({ ...config, autoStartControl: false });
  ctx.tools.register(defineTool({
    name: 'dist_cua_tools', description: '取得 dispatch_id 对应目标机的桌面与剪贴板工具及参数。',
    parameters: { dispatch_id: { type: 'string', required: true } },
    output: { schema: { type: "json" }, render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }] },
    isConcurrencySafe: () => true,
    async execute(args, exec) {
      const result = await bridge.request('/local/cua/tools', args, exec.signal);
      if (result.error) throw new Error(JSON.stringify(result.error));
      return result.result;
    },
  }));
  ctx.tools.register(defineTool({
    name: 'dist_cua_report', description: '点火后立即报告 started；点火失败报告 failed，释放桌面锁。仅在界面确认已经停止后报告 cancelled。',
    parameters: { dispatch_id: { type: 'string', required: true }, event: { type: 'string', enum: ['started', 'failed', 'cancelled'], required: true }, summary: { type: 'string', required: true }, session_id: { type: 'string' } },
    output: { schema: { type: 'json' }, render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }] },
    async execute(args, exec) { return bridge.request('/local/desktop/event', { ...args, error_category: args.event === 'failed' ? 'tool_error' : undefined }, exec.signal); },
  }));
  ctx.tools.register(createMcpToolDefinition(ctx, {
    name: 'dist_cua_call', rawName: 'dist_cua_call', description: '调用目标桌面工具。先 dist_cua_tools 读取参数；图像按 DSH 原生附件机制返回。仅用于点火，禁止持续代替目标应用操作。',
    inputSchema: { type: 'object', properties: { dispatch_id: { type: 'string' }, name: { type: 'string' }, arguments: { type: 'object', additionalProperties: true } }, required: ['dispatch_id', 'name', 'arguments'] },
    async call(args, exec) {
      const result = await bridge.request('/local/cua/call', args, exec.signal);
      if (result.error) throw new Error(JSON.stringify(result.error));
      return result.result;
    },
  }));
}
