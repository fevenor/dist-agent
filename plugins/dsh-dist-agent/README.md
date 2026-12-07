# 跨机协作（dsh-dist-agent）

DSH 的薄桥接插件：自动启动并保活本机 `dist-agent control`，提供七个 `dist_*` 工具、会话标签页及右侧栏；`dist-cua-igniter` 为桌面点火专用预设。状态推导、调度、MCP 转发、同步和 Git 操作都由 Go 核心承担。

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
| `dist_cancel` | 请求取消；桌面任务等待确认实际停止 |
| `dist_mcp_readonly` | 项目审查只读开关 |
| `dist_freeze` | 定格待验 Git 树，不生成 commit |
| `dist_commit` | 用户验收并授权后提交定格树 |

入口与 `dsh-context` 一致：已有会话顶部选择「跨机协作」标签；或打开右侧边栏，在开始页/新标签页选择「跨机协作」。空白会话尚未显示顶部标签条时，可直接用右侧栏。移除旧的左侧导航底部面板。

两个入口共用同一视图：上区按当前主会话与项目展示任务、日志、越界标记和内容编号；下区显示全局主机、同步和升级。无一键提交按钮。界面通过 DSH Remote → Host HTTP 桥接读取本机 API，浏览器无需知道局域网 Token。

桌面任务 `dist_dispatch` 返回 `ignition_prompt`；将它和 `dispatch_id`、目标应用、会话要求交给 `cua_ignite`。点火子代理使用：

- `dist_cua_tools`：获取目标任务可用的 MCP 工具 schema。
- `dist_cua_call`：调用该任务对应的远端桌面/剪贴板工具；图像复用 DSH 原生 MCP 附件处理。
- `dist_cua_report`：确认生成开始后报告 `started`，失败报告 `failed` 并释放任务；明确停止桌面会话后才报告 `cancelled`。

`new_clean` 要求由点火代理核实；无法确认时报告失败，不能将普通新会话默认为无记忆会话。完成后的 Hook/标记由 Worker 收取，点火代理不持续等待。

## 开发验证

`npm test` 检查工具注册、真实 Cordis 服务、Typert 接口描述、MCP 内容桥接、侧边栏注册和 RemoteResult 解包。2026-12-06 已在隔离 DSH 实例加载，并用内置浏览器确认真实侧边栏“已连接”和 `control-local` 实时状态。真实视觉模型的点火和目标桌面客户端回调仍待实机验收。


界面与元数据补验：通过 Plugin Manager 安装后确认 `application: applied` 且无警告；内置浏览器检查右侧入口、会话标签、刷新、中文名称、SVG 图标和浅色/深色主题。七项插件测试通过，源码版本维持 0.1.0。
