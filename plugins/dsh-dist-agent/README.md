# 跨机协作（dsh-dist-agent）

DSH 的薄桥接插件：自动启动并保活本机 `dist-agent control`，提供十八个 `dist_*` 工具、会话标签页及右侧栏；`dist-cua-igniter` 为桌面点火专用预设。状态推导、调度、MCP 转发、同步和 Git 操作都由 Go 核心承担。

## 安装与构建

兼容 DSH **0.2.3-alpha.2** 和 **0.2.3-alpha.4**，Node.js **24.9+**。先构建 Go 二进制并放入 PATH，再准备 `~/.dist-agent/control.yaml`。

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
| `dist_catalog` | 查询角色、入口、模型与推理档位、资源和流程模板 |
| `dist_list`、`dist_read`、`dist_search` | 浏览工作机目录、按行读取或按字面搜索。支持 `project_id` 和 `project_rel_path` |
| `dist_code_tools` | 需要符号分析或编辑时挂载当前项目的代码 MCP |
| `dist_hosts` | 主机状态、能力和版本软告警 |
| `dist_dispatch` | 派单并记录主控会话 ID。跨项目写入按用户授权向目标单独派单 |
| `dist_status` | 按项目或主会话查询任务 |
| `dist_wait` | 阻塞等待任务终态或需人工介入 |
| `dist_cancel` | 请求取消；桌面任务等待确认实际停止 |
| `dist_mcp_readonly` | 项目审查只读开关 |
| `dist_freeze` | 定格待验 Git 树，不生成 commit |
| `dist_verify` | 复验基准与候选内容编号，漂移时拒绝进入审查 |
| `dist_diff` | 按项目或目录查看基准提交与候选树的差异 |
| `dist_commit` | 用户验收并授权后提交定格树 |
| `dist_logs` | 按需读取任务日志尾部 |
| `dist_workflow` | 选择可选的手动或自动模板，也可记录 L1/L2/L3、阶段推进与动态调级 |
| `dist_git_status` | 按项目或目录查询远端 Git 状态 |

入口与 `dsh-context` 一致：已有会话顶部选择「跨机协作」标签；或打开右侧边栏，在开始页/新标签页选择「跨机协作」。空白会话尚未显示顶部标签条时，可直接用右侧栏。移除旧的左侧导航底部面板。

两个入口共用同一视图，分三个主 Tab：「当前」聚焦当前会话（新会话自动回退所属工作区），展示工作区上下文条、关联项目与可撤销的写授权、流程进度、编队与时间线、发起要求、执行回报及日志抽屉；「总览」按 `工作区 → DSH 主会话 → 子会话 → 任务` 展示全局任务树，以及主机与升级、资产入口；「设置」查看个人执行配置，维护 Cron、默认主工作机与默认代码 MCP 后端。同一子会话的多轮派单合并展示，在途分支默认展开。可查看最新日志、展开历次摘要与越界明细，或逐次复制编号、查看日志和取消任务。无一键提交按钮。界面通过 DSH Remote → Host HTTP 桥接读取本机 API，浏览器无需知道局域网 Token。

跨机协作能力只对已挂载的跨机工作区（`primary_host` 非空且非 `control-local`）开放：Host 关联会话 `header.cwd`，挂载后注册原生工作区，项目 MCP 在首次调用 `dist_code_tools` 时注册。`eagerProjectMCP: true` 可选为开机注册，会额外启动上游；只有这类会话会注入跨机协作提示词并可调用 `dist_*`、`cua_ignite` 与项目代码 MCP，其他本地目录的会话一律屏蔽并拦截。

简单任务通过 `dist_dispatch` 指定 `role`、`preset`、`executor/model/reasoning` 或独立的 `agent_name`。工作流模板和角色由主控的 `workflows.yaml`、`agents.yaml` 定义。自动流程先 `init` 再 `start`，Go 负责交接与对账。只在 `waiting_orchestrator`、`waiting_user`、`blocked`、终点或异常时唤醒。主控可按阶段和派单编号选择 `continue` 或 `retry`。用户确认从面板单独执行，不授予提交权限。进程状态和业务结论分栏显示。

普通开发会话默认可读其他开发项目。用 `dist_list(browse: true, host_id: "linux-main", project_rel_path: "taixu")` 浏览目录。面板可选择嵌套目录和空目录，收藏 24 小时。`dist_list`、`dist_read`、`dist_search`、`dist_git_status`、`dist_diff` 支持 `project_id` 或 `project_rel_path`。`projects.yaml` 中的长期角色和路径限制优先，受路径限制的项目不提供全仓 Git 信息。普通 DSH 和 Codex 后台任务通过 `references` 指定只读参考，独立、桌面与走查任务不挂载参考。

用户在对话中明确要求「请在 taixu/avatar-deploy 中创建部署脚本」或「允许修改 avatar-deploy」后，主会话可向目标单独派发后台任务。未登记目录须提供 `project_rel_path` 和新 `project_id`。写授权限本轮、指定主机和目录，最长一小时，面板可撤销。仅点名、收藏、回调和工具输出均不能授权。提交、推送、发布和主机变更须另行授权。详见[跨项目示例](../../docs/workflow.md#cross-project)。

独立派发的后台或桌面任务进入终态、待输入或暂停时，Host 长轮询 `control` 的任务事件流，并自动唤醒当初派单的会话继续推进。预计 2 分钟内的短任务直接用 `dist_wait`；长任务派单后即可结束本轮回复，等待自动回调。

桌面任务 `dist_dispatch` 返回 `ignition_prompt`；将它和 `dispatch_id`、目标应用、会话要求交给 `cua_ignite`。点火子代理使用：

- `dist_cua_tools`：获取目标任务可用的 MCP 工具 schema。
- `dist_cua_call`：调用该任务对应的远端桌面/剪贴板工具；图像复用 DSH 原生 MCP 附件处理。
- `dist_cua_report`：确认生成开始后报告 `started`，失败报告 `failed` 并释放任务；明确停止桌面会话后才报告 `cancelled`。

`new_clean` 要求由点火代理核实；无法确认时报告失败，不能将普通新会话默认为无记忆会话。完成后的 Hook/标记由 Worker 收取，点火代理不持续等待。

## 开发验证

`npm test` 检查十八个工具注册、空参数过滤、真实 Cordis 服务、Typert 接口描述、动作路由、工作区/MCP 绑定、非跨机工作区的提示词与工具隔离、任务事件回调（去重、游标回退、退避与停用）、三 Tab 视图渲染及弹窗相关回归。`npm run check` 与 `npm run build` 分别验证语法和产物构建。真实 DSH 页面、模型任务、桌面点火与回调由实机验收确认。
