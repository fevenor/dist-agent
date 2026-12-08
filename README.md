<p align="center"><img src="assets/logo.svg" alt="dist-agent logo" width="64" height="64" /></p>

# dist-agent

多主机、多智能体协作框架。纯 Go 单二进制提供 `control` 主控和 `worker` 工作机模式；DSH 插件负责工具桥接、侧边栏和桌面点火委派。

控制面采用工作机出站 WebSocket；工具面为工作机单 HTTP MCP 网关。后台任务由独立执行进程保存结果，桌面任务通过 Hook 或本地完成标记回收。Git 待验代码以树哈希定格，验收前不生成提交。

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

`dist/` 输出 Linux amd64 无头版、macOS arm64 桌面版和 Windows amd64 桌面版。测试产物位于已忽略的 `tmp/`。Go 测试覆盖协议、任务恢复事实、桌面回调、MCP 过滤、归档、同步和 Git 定格；Python 集成测试启动隔离实例并实际中断 Worker/Control。

## 启动

将 [配置示例](configs/) 复制到各机 `~/.dist-agent/`，设置相同局域网 Token。工作机只需 `host_id`、`control_ws_url`、`auth_token` 三项；项目根目录默认为 `~/projects`，例外项目可放在主控 `projects.yaml`。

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

后台默认入口为 `codex exec`、`agy --input-format stream-json`、`dsh --profile headless`，提示词走 stdin；启动模板位于 `internal/defaults/defaults.go`。Codex 使用隔离 `CODEX_HOME` 复用本机登录与会话，DSH 使用运行时补丁。当前 `agy --settings` 不支持全局 Hook 隔离或 MCP 注入，对相应 `new_clean` / `walkthrough` 与同步 MCP/Skills 请求明确拒绝。DSH headless 需配置可用的模型与凭据；找到命令不等于模型任务可用。

主控本机 API 默认 `127.0.0.1:7701`；例如派发后台任务：

```bash
curl -sS http://127.0.0.1:7701/local/dispatch \
  -H 'Content-Type: application/json' \
  -d '{"project_id":"demo","agent_name":"codex-cli","mode":"background","payload":{"prompt":"只读检查项目并报告结果"},"vcs_and_scope":{"read_only":true},"reporting":{"require_changed_files":true,"require_tree_hash":true}}'
```

## 同步和升级

`global-sync/` 放开发机通用规则、Skills 和 `global-mcp.yaml`，`walkthrough-sync/` 只放语言偏好 `AGENTS.md`。同步仅原子替换 `synced/<bundle>/`，不修改用户原生配置；启动任务时按次装配。主控的 `sync_cron` 默认每天 9 点、21 点检查哈希，仅对存在差异的在线主机同步；显式空串关闭定时检查。

```bash
dist-agent sync --all
dist-agent upgrade --host linux-main --version v0.1.0
```

升级前由发布者把对应二进制放入主控 `~/.dist-agent/releases/`，文件名为 `linux-amd64`、`darwin-arm64`、`windows-amd64.exe`，并可用 `releases/version` 指定发布版本。源码版本始终为 `dev`。Unix 升级依赖 systemd/launchd 或 DSH 插件保活拉起新版；Windows 在旧监听器退出后启动新版。

## 当前验证范围

当前实现包含控制面、后台执行、MCP 网关、Git 定格、同步升级、锚点与流程台账、桌面回调和 DSH Host。自动化验证覆盖：

- Go 单元/集成测试、`go vet` 与三端零 CGO 构建。
- 分离进程在 Worker/Control 重启后继续运行、幂等派单、结果归档、冻结复验与取消。
- 只读锚点、目录元数据边界、SSE 反代、流程调级与清理、运行时装配、OpenSpec 门控以及 Host 工作区/MCP 绑定。

部署与实机历史记录见 [CHANGELOG.md](CHANGELOG.md)。本轮后端及 Host 尚需 Review 和目标环境验收。
真实模型开发闭环、完整桌面点火与 Hook、部分异常路径和下次登录自启仍需在实际任务中验收。局部测试不等于完整 v1 验收，清单见详细设计第 13 节。

仓库只保留通用配置示例。真实主机配置、访问凭据、部署备份和含凭据的便携包应保存在忽略目录或用户配置目录，勿提交至版本库。
