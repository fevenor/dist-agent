# 跨机协作（dsh-dist-agent）

DSH 的薄桥接插件：自动启动并保活本机 `dist-agent control`，提供十三个 `dist_*` 工具、会话标签页及右侧栏；`dist-cua-igniter` 为桌面点火专用预设。状态推导、调度、MCP 转发、同步和 Git 操作都由 Go 核心承担。

## 安装与构建

兼容基线为 DSH **0.2.3-alpha.2**，Node.js **24.9+**。先构建 Go 二进制并放入 PATH，再准备 `~/.dist-agent/control.yaml`。

```bash
cd plugins/dsh-dist-agent
npm install
npm run build
npm test
# 安装到所用 DSH profile；使用此目录的绝对路径。
dsh plugin --profile web add /absolute/path/to/dist-agent/plugins/dsh-dist-agent
```

浏览器插件通过 DSH 原生 `window.__ModuleLoader__` 载入，`build.mjs` 将客户端打包到 `dist/client.js`，React 复用宿主实例；Host 代码直接使用 ESM。`prepare` 会在本地安装时构建，发布/复制包需携带 `dist/`。`locale/en.json`、`locale/zh.json` 提供插件管理器与界面的名称和说明，`./icon` 导出项目 SVG，点火工具子路径也提供自己的中英文说明。正式控制进程保留运行；插件卸载不会中断在途任务。

主控仍使用 `standard` / `ptc`。Bundle 注册桥接、`cua_ignite`（`provider: spawn`、`maxDepth: 1`）和末位预设（`order: 99`）。预设只含 persona 和桌面桥接工具，不含终端或代码编辑工具。

## 工具与侧边栏

| 工具 | 用途 |
|---|---|
| `dist_hosts` | 主机状态、能力和版本软告警 |
| `dist_dispatch` | 派单，并自动记录主控会话 ID |
| `dist_status` | 按项目或主会话查询任务 |
| `dist_wait` | 阻塞等待任务终态或需人工介入 |
| `dist_cancel` | 请求取消；桌面任务等待确认实际停止 |
| `dist_mcp_readonly` | 项目审查只读开关 |
| `dist_freeze` | 定格待验 Git 树，不生成 commit |
| `dist_verify` | 复验基准与候选内容编号，漂移时拒绝进入审查 |
| `dist_diff` | 只读查看基准提交与候选树的差异 |
| `dist_commit` | 用户验收并授权后提交定格树 |
| `dist_logs` | 按需读取任务日志尾部 |
| `dist_workflow` | 记录 L1/L2/L3 流程、阶段推进与动态调级 |
| `dist_git_status` | 只读查询远端项目 Git 状态 |

入口与 `dsh-context` 一致：已有会话顶部选择「跨机协作」标签；或打开右侧边栏，在开始页/新标签页选择「跨机协作」。空白会话尚未显示顶部标签条时，可直接用右侧栏。移除旧的左侧导航底部面板。

两个入口共用同一视图，分三个主 Tab：「当前」聚焦当前会话（新会话自动回退所属工作区），展示工作区上下文条、流程进度卡、任务卡与日志抽屉；「总览」按 `工作区 → DSH 主会话 → 子会话 → 任务` 展示全局任务树，以及主机与升级、资产入口；「设置」维护 Cron、默认主工作机与默认代码 MCP 后端。同一子会话的多轮派单合并展示，在途分支默认展开。可查看最新日志、展开历次摘要与越界明细，或逐次复制编号、查看日志和取消任务。无一键提交按钮。界面通过 DSH Remote → Host HTTP 桥接读取本机 API，浏览器无需知道局域网 Token。

跨机协作能力只对已挂载的跨机工作区（`primary_host` 非空且非 `control-local`）开放：Host 关联会话 `header.cwd`，挂载后注册原生工作区与 on-demand 项目 MCP；只有这类会话会注入跨机协作提示词并可调用 `dist_*`、`cua_ignite` 与项目代码 MCP，其他本地目录的会话一律屏蔽并拦截。

后台或桌面任务进入终态、待输入或暂停时，Host 长轮询 `control` 的任务事件流，并自动唤醒当初派单的会话继续推进。预计 2 分钟内的短任务直接用 `dist_wait`；长任务派单后即可结束本轮回复，等待自动回调。

桌面任务 `dist_dispatch` 返回 `ignition_prompt`；将它和 `dispatch_id`、目标应用、会话要求交给 `cua_ignite`。点火子代理使用：

- `dist_cua_tools`：获取目标任务可用的 MCP 工具 schema。
- `dist_cua_call`：调用该任务对应的远端桌面/剪贴板工具；图像复用 DSH 原生 MCP 附件处理。
- `dist_cua_report`：确认生成开始后报告 `started`，失败报告 `failed` 并释放任务；明确停止桌面会话后才报告 `cancelled`。

`new_clean` 要求由点火代理核实；无法确认时报告失败，不能将普通新会话默认为无记忆会话。完成后的 Hook/标记由 Worker 收取，点火代理不持续等待。

## 开发验证

`npm test` 检查十三个工具注册、空参数过滤、真实 Cordis 服务、Typert 接口描述、动作路由、工作区/MCP 绑定、非跨机工作区的提示词与工具隔离、任务事件回调（去重、游标回退、退避与停用）、三 Tab 视图渲染及弹窗相关回归。`npm run check` 与 `npm run build` 分别验证语法和产物构建。真实 DSH 页面、模型任务、桌面点火与回调由实机验收确认。
