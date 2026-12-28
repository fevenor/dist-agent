import { defineTool } from '@deepseek-ai/dsh-tools';
import { createMcpToolDefinition } from '@deepseek-ai/dsh-mcp-client';
import { createBridge } from './bridge.js';
export const name = 'dist-agent-cua';
export const inject = ['tools'];
const ALLOWED_CUA_TOOLS = new Set(['dist_cua_tools', 'dist_cua_report', 'dist_cua_call']);
export async function apply(ctx, config = {}) {
  const bridge = ctx.get?.("distAgent")?.bridge ?? createBridge({ ...config, autoStartControl: false });
  ctx.tools.register(defineTool({
    name: 'dist_cua_tools', description: '取得 dispatch_id 对应目标机的精简桌面、剪贴板工具（含 dist_set_clipboard / clipboard_write）及派单指定的目标模型与思考档位参数。',
    parameters: { dispatch_id: { type: 'string', required: true } },
    output: { schema: { type: "json" }, render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }] },
    isConcurrencySafe: () => true,
    async execute(args, exec) {
      const result = await bridge.request('/local/cua/tools', args, exec.signal);
      if (result.error) throw new Error(JSON.stringify(result.error));
      if (result.task_target) {
        return { ...(result.result && typeof result.result === 'object' ? result.result : { tools: result.result }), task_target: result.task_target };
      }
      return result.result;
    },
  }));
  ctx.tools.register(defineTool({
    name: 'dist_cua_report', description: '按 6 步选模与权限点火规程切换好权限模式、目标模型与思考档位并确认开始干活后立即报告 started 并退出；找不到指定模型/档位、切不到无交互权限模式或不能确认 new_clean/zero_spoiler 时必须老实报告 failed（严禁默认模型冒充）。仅明确无 Hook 回调（如纯聊天桌面应用）且确认收到最终回复时可报告 completed；确认已停止后报 cancelled。',
    parameters: { dispatch_id: { type: 'string', required: true }, event: { type: 'string', enum: ['started', 'completed', 'failed', 'cancelled'], required: true }, summary: { type: 'string', required: true }, session_id: { type: 'string' } },
    output: { schema: { type: "json" }, render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }] },
    async execute(args, exec) { return bridge.request('/local/desktop/event', { ...args, error_category: args.event === 'failed' ? 'tool_error' : undefined }, exec.signal); },
  }));
  ctx.tools.register(createMcpToolDefinition(ctx, {
    name: 'dist_cua_call', rawName: 'dist_cua_call', description: '调用目标桌面工具完成 6 步选模与权限点火（唤起窗口、开干净/无痕对话、切无交互权限、在模型与思考档位选择器切好指定模型与档位、dist_set_clipboard / clipboard_write 粘贴发送）。先 dist_cua_tools 读取精简参数；图像按 DSH 原生附件机制返回。短检无弹窗后立即退出，禁止代替目标应用持续操作或傻等轮询。',
    inputSchema: { type: 'object', properties: { dispatch_id: { type: 'string' }, name: { type: 'string' }, arguments: { type: 'object', additionalProperties: true } }, required: ['dispatch_id', 'name', 'arguments'] },
    async call(args, exec) {
      const result = await bridge.request('/local/cua/call', args, exec.signal);
      if (result.error) throw new Error(JSON.stringify(result.error));
      return result.result;
    },
  }));
  // 隔离无关工具（如 browser_*、terminal_*、office_* 与其他 dist_*），避免点火器误用浏览器或终端绕路排障。
  if (typeof ctx.tools?.restrict === 'function' && typeof ctx.tools?.definitions === 'function') {
    let disposeRestrict;
    let lastKey = '';
    const refresh = () => {
      try {
        const deny = (ctx.tools.definitions() ?? [])
          .map(t => t?.name)
          .filter(n => n && !ALLOWED_CUA_TOOLS.has(n));
        const key = JSON.stringify(deny.sort());
        if (key === lastKey) return;
        const next = deny.length ? ctx.tools.restrict({ deny }) : undefined;
        disposeRestrict?.();
        disposeRestrict = next;
        lastKey = key;
      } catch {}
    };
    const disposeGuard = typeof ctx.tools.guard === 'function'
      ? ctx.tools.guard(exec => (ALLOWED_CUA_TOOLS.has(exec?.name) ? undefined : 'dist-cua-igniter 仅允许调用 dist_cua_tools / dist_cua_call / dist_cua_report'))
      : undefined;
    refresh();
    const off = ctx.on?.('tools/change', refresh);
    ctx.effect?.(() => () => {
      try { off?.(); } catch {}
      try { disposeRestrict?.(); } catch {}
      try { disposeGuard?.(); } catch {}
    });
  }
}
