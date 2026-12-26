<p align="center"><img src="assets/logo.svg" alt="dist-agent logo" width="64" height="64" /></p>

# dist-agent

多主机、多智能体通用协作框架。面向写代码、深度调研、写报告、文档审校、数据处理、跨机运维、网页与桌面操作等各类任务（同时兼容 Git 仓库与普通非 Git 文件夹）。纯 Go 单二进制提供 `control` 主控和 `worker` 工作机模式；DSH 插件负责工具桥接、轻量侧边栏和桌面选模点火委派。

控制面采用工作机出站 WebSocket 并自动上报各工具真实可用模型与思考档位；工具面为工作机单 HTTP MCP 网关。后台任务由独立执行进程保存结果，桌面任务通过双层 CUA 选模点火并用本机 Hook 或完成标记回收。待验成果在 Git 仓库下用树哈希定格（验收前零提交），普通文件夹下用 `sha256:<hex>` 清单指纹定格。

## 文档

- [开发规范](AGENTS.md)
- [协作流程](docs/workflow.md)
- [概要设计与方案红线](docs/implementation.md)
- [详细设计、接口及验证边界](docs/detailed-design.md)
- [部署与调用图](docs/跨主机多智能体协作部署与调用图.html)
- [DSH 插件安装与开发](plugins/dsh-dist-agent/README.md)

## 构建和验证

构建需要 **Go 1.27.3+**（锁定的 mygo v0.11.0 要求），插件需要 **Node.js 24.9+**。所有 Go 构建保持 `CGO_ENABLED=0`。

```bash
go mod download
make test
make build-all
make integration
# Linux：额外验证 systemd 原生托管；仅创建临时测试单元。
DIST_AGENT_TEST_NATIVE=1 python3 tests/integration.py
```

`make build-all` 在 `dist/` 输出 Linux amd64 无头版和桌面版、macOS arm64 和 amd64 桌面版、Windows amd64 桌面版。`make test` 对 `cmd/...`、`internal/...` 运行 Go 测试与无头构建的 `go vet`。测试产物位于已忽略的 `tmp/`。Python 集成测试启动隔离实例并实际中断 Worker 和 Control。

## 启动

主控使用 [control.example.yaml](configs/control.example.yaml)，工作机使用 [worker.example.yaml](configs/worker.example.yaml)。将对应文件放入各自的 `~/.dist-agent/` 并去掉文件名中的 `.example`，设置相同局域网 Token。工作机只需 `host_id`、`control_ws_url`、`auth_token` 三项；项目根目录默认为 `~/projects`，例外项目可放在主控 `projects.yaml`。

```bash
# 主控；DSH 插件也能自动启动并保活。
dist-agent control
# Linux 工作机
dist-agent worker --headless
# macOS / Windows / Linux 桌面构建
dist-agent worker --tray
```

`--home` 或 `DIST_AGENT_HOME` 可指定隔离运行目录，`--config` 指定配置文件。常驻模板见 `configs/systemd/`、`configs/launchd/`、`configs/windows/`；安装为常驻服务前按实际路径调整。桌面机预先安装 `cua-driver` 并完成系统权限设置。

托盘提供“登录时自动启动”开关，切换只影响后续启动，当前任务继续运行。Windows 保持便携，程序维护当前用户 Startup 目录中的快捷方式；Mac 维护用户 LaunchAgent；Linux 复用现有 systemd 用户服务，没有对应服务时使用 XDG autostart。已有启动配置会保留，不在首次运行时自动开启。

Windows 便携版用 `make build-windows-tray` 构建，复用锁定的 mygo CLI 嵌入项目图标及中文文件信息；不生成安装器。无参数双击 `dist-agent.exe` 会读取同目录 `worker.yaml`，运行数据放同目录 `runtime/`。缺少配置时显示首次配置窗口，预填主机标识，填写主控地址与 Token 后保存并启动；取消不写文件，已有配置不覆盖。显式 CLI 子命令仍按原参数执行。图标源为 `assets/logo.svg`，`assets/logo.png` 是其供打包使用的 1024×1024 导出。

后台默认除 Codex 外均经 ACP stdio 运行：`zcode-cli` 使用 `z-cli acp`（不误调 `/usr/bin/zcode` 桌面程序）、Antigravity 使用 `agy acp --sandbox`、CodeBuddy 使用 `codebuddy --acp`、DSH 使用 `dsh --profile acp`。Codex 保留 `codex exec` JSON 协议与隔离 `CODEX_HOME`。工作机启动和刷新探测时自动从 ACP / `codex app-server` 获取可用模型与思考档位并缓存上报，无需在配置里按主机手抄穷举模型列表。

桌面软件（`antigravity-app`、`chatgpt-desktop`、`zcode-desktop`）采用双层 CUA 驱动：外层用 `control.yaml` 固定的高性价比视觉小模型 `cua_operator` 按 5 步规矩打开项目、开干净/无痕对话、在界面切换指定模型与思考档位、贴入任务发送并立刻退出；里层由桌面软件自己用自带浏览器和能力干完后经 `127.0.0.1:7710/internal/hook` 或 `.done` 回收。

主控本机 API 默认 `127.0.0.1:7701`；例如派发后台任务：

```bash
curl -sS http://127.0.0.1:7701/local/dispatch \
  -H 'Content-Type: application/json' \
  -d '{"project_id":"demo","agent_name":"codex-cli","mode":"background","payload":{"prompt":"只读检查项目并报告结果"},"vcs_and_scope":{"read_only":true},"reporting":{"require_changed_files":true,"require_tree_hash":true}}'
```

## 预设、角色、工作流与轻量界面

不常改的拓扑、密钥和模板写在 `~/.dist-agent/` 的 YAML 文件中；天天变的切默认模型预设、改某一步模型和思考档位、拍板验收和换模型接手，直接在 DSH 轻量侧边栏点选完成。

| 文件 | 用法 |
|---|---|
| [agents.yaml](configs/agents.example.yaml) | 定义 `model_routing`（模型家族到 CLI/桌面首选工具的配对）、`presets`（默认模型阵容预设）、`heavy_mcps`（按需临时挂载的重型 MCP）和 `roles`（岗位类型、权限与环境装配包）。具体可用模型由工作机自动探测报上来。 |
| [workflows.yaml](configs/workflows.example.yaml) | 定义不绑死具体模型的流程模板（如 `l1-quick`、`l2-standard`、`l3-full`），支持阶段级 `smoke_check`、`parallel_group`、`human_gate` 与 2 轮熔断。 |
| [projects.yaml](configs/projects.example.yaml) | 可选例外项目覆盖，标注 `primary_host`、代码 MCP 后端和长期只读参考范围。 |
| `orchestrator.local.md` | 向跨机工作区的 DSH 主会话补充个人统筹规则。 |

在 DSH 已挂载的跨机工作区，主控先自主定级：小事直接 `dist_dispatch`；复杂任务开干前调 `dist_plan(action: "create")` 合成计划表给用户确认（L1 也可随时 `escalate` 升到 L2/L3）。确认开跑后由底座按计划自动交接推进；普通毛病 `dist_workflow(action: "triage", triage_action: "auto_fix")` 内部修好不烦人，连修 2 轮不过熔断或遇到取舍/越界才找人拍板；额度耗尽或发挥失常时，可在侧边栏换模型并通过 `takeover` 直接看现有目录改动接着干，不搬运旧聊天记录。

## 跨项目查阅和写入

在已挂载的普通开发工作区，主会话可直接查阅工作机 `projects_root` 内的其他项目，无需提前配置。用 `dist_list` 的 `browse: true` 浏览目录。查询时，已登记的项目用 `project_id`，未登记的目录用 `project_rel_path`。`path` 表示项目内路径。面板「关联项目」支持浏览嵌套目录和空目录、收藏 24 小时及撤销写授权。

用户明确点名授权（如「请在 taixu/avatar-deploy 中创建部署脚本」）后，主会话可向目标项目单独派发后台任务。写授权限本轮和指定主机目录，最长一小时，不含提交、推送、发布或主机变更。长期只读策略、独立检查与零剧透盲测隔离继续生效。详见[跨项目示例](docs/workflow.md#cross-project)。

后台任务按需用 `references` 显式选择只读资料。需要符号检索或编辑时，用 `dist_code_tools` 挂载当前项目的代码 MCP。Worker 默认最多同时保留 2 个代码 MCP 上游，Serena 和 Desktop Commander 空闲超过 3 分钟后由 30 秒一次的扫描回收。

## 同步和升级

`global-sync/` 放通用规则、Skills（如 `clear-expression`）和重型 MCP 元数据，`walkthrough-sync/` 只放语言偏好 `AGENTS.md`。同步仅原子替换 `synced/<bundle>/`，不修改用户原生配置；启动任务时按次装配（工具自带默认能用 + 防剧透按需屏蔽 + 个人 Skill 注入与重型 MCP 用完即撤）。主控的 `sync_cron` 默认每天 9 点、21 点检查哈希，仅对存在差异的在线主机同步；显式空串关闭定时检查。

```bash
dist-agent sync --all
dist-agent upgrade --host linux-main --version v0.1.0
```

升级前由发布者把对应二进制放入主控 `~/.dist-agent/releases/`，文件名为 `linux-amd64`、`darwin-arm64`、`darwin-amd64`、`windows-amd64.exe`，并可用 `releases/version` 指定发布版本。Linux 发布槽按目标环境选择无头版或桌面版。源码版本始终为 `dev`。Unix 升级依赖 systemd/launchd 或 DSH 插件保活拉起新版，Windows 在旧监听器退出后启动新版。

## 当前验证范围

自动化检查覆盖以下范围。

- Go 单元/集成测试、`go vet` 与三端零 CGO 构建。
- 分离进程在 Worker/Control 重启后继续运行、幂等派单、结果归档（`runs/archive/` 与 `workflows/archive/` 均 ≤30 条且 ≤7 天）、冻结复验与取消。
- 只读锚点、跨项目参考、SSE 反代、MCP 进程回收、流程交接与恢复、业务结论拦截、运行时装配、OpenSpec 门控以及 Host 工作区/MCP 绑定。
- DSH 插件 `npm run check && npm run build && npm test`（19 个工具、轻量三 Tab UI、预设下拉、分组模型 / 思考档位联动下拉、设置页热配置保存、拍板 / 接手 / 关闭流程交互与回调链路）。

部署与实机历史记录见 [CHANGELOG.md](CHANGELOG.md)。真实模型、浏览器、桌面点火与 Hook、登录自启等需在目标环境单独检查，验收清单见[详细设计第 10 节](docs/detailed-design.md#10-端到端验收测试清单)。

仓库只保留通用配置示例。真实主机配置、访问凭据、部署备份和含凭据的便携包应保存在忽略目录或用户配置目录，勿提交至版本库。
