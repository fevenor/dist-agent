# `dist-agent` 详细设计文档（v1 实施规范）

> **文档定位**
> 本文档是 `implementation.md`（概要设计）的工程实施版，旨在让编码智能体或开发者**无需猜测、无偏差地直接实现整套 `dist-agent`（Go 核心）与 `dsh-dist-agent`（DSH 极薄胶水插件）**。
> 所有未在本文中声明的特性（如 SQLite、三层动态凭证、Docker、自动 Worktree 池、Hindsight 配置耦合等）均视为刻意排除，严禁擅自添加（排错红线见 `docs/implementation.md` 附录二）。

## 1. 仓库结构与技术栈锁定

### 1.1 技术栈
- **核心二进制 (`dist-agent`)**：Go 1.27.3+（当前锁定的 mygo v0.11.0 的最低工具链要求），编译环境严格要求 **`CGO_ENABLED=0`**（纯 Go 跨平台编译）。
  - HTTP 路由：标准库 `net/http`（利用 Go 1.22 方法+路径路由，不引入重型 Web 框架）
  - WebSocket：`github.com/coder/websocket`
  - 桌面托盘与剪贴板：`github.com/egoist/mygo`（在 `go.mod` 中钉死经过验证的稳定版本，如 `v0.11.0`）
  - YAML 解析：`gopkg.in/yaml.v3`
  - Glob 匹配：`github.com/bmatcuk/doublestar/v4`（用于 `allowed_write_paths` 越界核对）
- **DSH 插件 (`dsh-dist-agent`)**：基于 DeepSeek Harness（`@deepseek-ai/dsh`）的 Cordis 插件包（TypeScript/Node），仅保留极薄 HTTP/IPC 桥接层、侧边栏 UI 与 `cua-igniter` 预设，不含任何状态机、调度或协议解析核心逻辑。

### 1.2 仓库目录结构（单一 Go 仓库 + 文档 + 资源 + DSH 插件）

```text
dist-agent/
├── README.md                       # 项目总览、架构简介、快速启动与构建命令
├── AGENTS.md                       # 面向编码智能体的项目级开发纪律、红线与版本规范
├── Makefile                        # 三端 CGO_ENABLED=0 交叉编译与发布打包命令
├── go.mod
├── assets/
│   └── logo.svg                    # 科技蓝 AI Agent 矢量标识（适配亮/暗色与 16×16 托盘）
├── configs/
│   ├── control.example.yaml        # 主控全局配置示例（含固定主机列表与友好显示名）
│   ├── projects.example.yaml       # 可选项目覆盖配置示例（90% 项目无需配置）
│   └── worker.example.yaml         # 极简 3 行工作机配置示例
├── docs/
│   ├── workflow.md                 # 多智能体协作工作流程（工具无关方法论）
│   ├── implementation.md           # 实现方案（概要设计 + 附录正反向决策依据）
│   ├── detailed-design.md          # 本文件（工程实施规范）
│   └── 跨主机多智能体协作部署与调用图.html  # 交互式拓扑与调用关系图
├── cmd/
│   └── dist-agent/
│       └── main.go                 # 子命令入口: control | worker | upgrade | sync | version
├── internal/
│   ├── protocol/                   # 控制面 WebSocket 消息结构体与常量（control/worker 共用）
│   │   ├── messages.go             # ProtocolVersion = 1、信封与所有上/下行消息定义
│   │   └── state.go                # 7 种任务状态 + 4 种主机状态 + 确定性事实推导纯函数
│   ├── defaults/                   # 约定优于配置：内置默认规则（随程序升级自动更新）
│   │   └── defaults.go             # 默认 agent_templates、mcp_upstreams、归档保留策略
│   ├── control/                    # 主控模式逻辑
│   │   ├── server.go               # WebSocket Server + 本地管理/插件 API + 发布包/同步包下载
│   │   ├── registry.go             # 纯内存 hosts / dispatches 管理 + control.yaml / projects.yaml 加载
│   │   ├── anchor.go               # 自动生成主控锚点 .agents/mcp_config.json, .codex/config.toml, AGENTS.md
│   │   └── sync_bundle.go          # 计算 global-sync / walkthrough-sync 哈希并打包 tar.gz
│   ├── worker/                     # 工作机模式逻辑（control 亦可同进程复用）
│   │   ├── client.go               # 出站 WebSocket 客户端 + 重连 + 自动对账
│   │   ├── runner.go               # 后台任务拉起（脱离进程树）、runs/<id>.json 读写、archive 自动裁剪
│   │   ├── git_freeze.go           # 临时索引 write-tree、私有 ref 管理、commit-tree、越界核对
│   │   ├── mcp_gateway.go          # 单 HTTP 端口路由: /mcp/code/*, /mcp/cua, /mcp/global/*, /logs/*, /internal/hook
│   │   ├── mcp_proxy.go            # stdio <-> Streamable HTTP 转发 + 工具白名单裁剪 + 只读/桌面暂停门控
│   │   ├── sync_apply.go           # 拉取同步包 + merge 写入各工具全局配置目录
│   │   └── upgrade.go              # SHA-256 校验 + Unix 原子替换 / Windows .old 重命名替换
│   └── tray/                       # 可选桌面托盘（mygo 封装）
│       ├── tray_desktop.go         # //go:build !headless  调用 egoist/mygo NewTray + Clipboard
│       └── tray_stub.go            # //go:build headless   空实现（Linux 无头二进制零 GUI 依赖）
└── plugins/
    └── dsh-dist-agent/             # 极薄 DSH 胶水插件
        ├── package.json            # 声明 dsh.bundle.patch
        ├── cordis.patch.yml        # 注册工具、侧边栏面板与 cua_ignite 委派工具
        ├── presets/
        │   └── dist-cua-igniter.patch.yml  # 极简 CUA 点火子代理预设（order: 99）
        └── README.md
```

## 2. 版本号维护与兼容性红线（防止 AI 频繁递增版本号导致全网宕机）

针对编码智能体在开发期习惯频繁自增版本号的问题，制定以下强制工程规范：

1. **`daemon_version` 严禁在代码中硬编码或由 AI 递增**：
   - 源码中固定为常量/变量默认值 `var Version = "dev"`。
   - **只有人工打正式发布 Tag 时**，才由构建脚本通过 `-ldflags "-X main.Version=v0.1.0"` 注入；任何日常提交、修复或重构严禁修改代码里的版本号。
2. **`protocol_version` 为整数且只允许向后兼容演进**：
   - v1 固定为整数 `1`（非字符串 `"1.0"`）。
   - 新增可选 JSON 字段、新增事件类型时**绝不递增 `protocol_version`**（消费端遵循宽容解析：忽略未知字段，缺失字段取零值/默认值）。
   - 仅当存在不可逆破坏性变更且经人工明确批准时，才允许递增 `protocol_version`。
3. **版本不一致软告警，严禁硬断开导致系统宕机**：
   - `worker` 上线 `host.hello` 携带 `daemon_version` 与 `protocol_version`。
   - 若 `daemon_version` 与 `control` 不一致：**保持连接与正常派单**，仅在侧边栏该主机行展示黄色「版本不一致（可升级）」提示。
   - 仅当 `protocol_version` 主版本确实不兼容时，才拒绝注册并明确报错提示升级。

## 3. 网络、端口与鉴权规范

全系统严格收敛为 **“主控 1 局域网端口 + 工作机 1 局域网端口”**；**跨主机走简单静态 Token，本机环回（`127.0.0.1` / `::1`）免鉴权**：

| 节点 | 监听地址 | 暴露路径 | 鉴权方式 |
|---|---|---|---|
| **主控 `dist-agent control`** | `0.0.0.0:7700`（局域网） | `GET /v1/ws`（WebSocket 控制面）<br>`GET /v1/releases/{os}-{arch}`（升级二进制）<br>`GET /v1/sync/{bundle}.tar.gz`（全局配置包） | `Authorization: Bearer <auth_token>` |
| **主控 `dist-agent control`（仅本机）** | `127.0.0.1:7701` | `POST /local/dispatch`, `GET /local/state`, `POST /local/projects`, `POST /local/upgrade`, `POST /local/sync`, `POST /local/mcp/readonly`, `POST /local/cancel`, `POST /local/freeze`, `POST /local/verify`, `POST /local/commit`, `POST /local/desktop/event` | **免鉴权**（仅监听 `127.0.0.1`，供 `dsh-dist-agent` 与本机 CLI 调用） |
| **工作机 `dist-agent worker`** | `0.0.0.0:7710`（局域网） | `POST/GET /mcp/code/{project_id}`（代码 MCP）<br>`POST/GET /mcp/cua`（桌面点火 MCP）<br>`POST/GET /mcp/global/{name}`（可选全局 MCP）<br>`GET /logs/{dispatch_id}`（日志/截图拉取） | `Authorization: Bearer <auth_token>` |
| **工作机 `worker` 本机专属路由** | 同 `7710` 端口（代码硬校验 `RemoteAddr` 必须为 `127.0.0.1` / `::1`） | `POST /internal/hook`（桌面端 Hook 回调）<br>`POST /local/desktop/pause`, `POST /local/desktop/resume`（托盘控制） | **免鉴权**（仅校验环回地址，不引入 `hook.secret` 或 `X-Hook-Secret`） |

> **主控本机执行复用**：`dist-agent control` 启动时在同进程内初始化一个内置 `worker` 实例（`host_id: "control-local"`），直接在内存中注册到 `control` 主机表，不走网络 WebSocket，但同样可在 `127.0.0.1:7710` 暴露 `/mcp/cua` 和 `/internal/hook` 供主控本机桌面端使用。

## 4. 控制面 WebSocket 协议（精确 JSON 规范）

所有 WebSocket 帧均为 UTF-8 JSON，统一外层信封：

```json
{
  "type": "string",
  "id": "msg_uuid",
  "ts": "2026-12-05T08:00:00Z",
  "payload": {}
}
```

保活直接复用 WebSocket 协议层 **Ping/Pong**（每 15 秒发一次 Ping，连续 45 秒无 Pong 立即判定连接断开并将主机标为 `unreachable`）。

### 4.1 Worker → Control 上行消息

#### 1. `host.hello`（连接建立后的首条必发消息）
```json
{
  "protocol_version": 1,
  "host_id": "linux-main",
  "os": "linux",
  "arch": "amd64",
  "daemon_version": "dev",
  "sync_hash": "sha256:9f86d0...",
  "disk_free_gb": 142.5,
  "desktop_capable": false,
  "desktop_paused": false,
  "agents": ["codex-cli", "antigravity-cli", "dsh"],
  "mcp_base_url": "http://192.168.1.20:7710",
  "mcp_endpoints": {
    "code": ["start-a", "demo-b"],
    "cua": false,
    "global": ["web-search"]
  },
  "active_runs": [
    {
      "dispatch_id": "dsp_20261205_001",
      "task_id": "tsk_login",
      "project_id": "start-a",
      "mode": "background",
      "session_id": "sess_abc",
      "facts": {
        "process_alive": true,
        "os_unit": "dist-agent-dsp_20261205_001.service",
        "exit_code": null,
        "last_hook": null,
        "result_ready": false
      }
    }
  ]
}
```
> `active_runs` 实现还包含可选 `request`（原任务单）、`result`（最新结果）、`last_event`，以及主机级 `read_only`、`candidates`、`projects`。它们用于重建主会话归属、任务约束、待验内容和未确认结果；协议号仍为 `1`。

> **关键机制**：`host.hello` 自带 `active_runs`（读取自工作机 `~/.dist-agent/runs/*.json` 并实时探测进程存活状态）。`control` 收到后**一步完成上线注册、内存视图重建、断线对账、版本巡检和 `sync_hash` 比对**，无需单独的对账 REST 接口。

#### 2. `task.accepted` / `task.started` / `task.event`
- `task.accepted`：`{"dispatch_id": "...", "already_exists": false}`（幂等键已落盘，若重复收到同一 `dispatch_id` 则 `already_exists: true` 并附带当前 `facts`，不重复启动）。
- `task.started`：`{"dispatch_id": "...", "session_id": "...", "os_unit": "..."}`。
- `task.event`（覆盖 `needs_input` / `paused` / `completed` / `failed` / `cancelled`）：

```json
{
  "dispatch_id": "dsp_20261205_001",
  "event": "completed",
  "session_id": "sess_abc",
  "summary": "后端登录限流实现完毕，单测全部通过",
  "structured_result": {},
  "changed_files": ["backend/auth/ratelimit.go", "tests/auth_test.go"],
  "new_tree_hash": "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
  "evidence_paths": ["logs/test-report.txt"],
  "log_url": "http://192.168.1.20:7710/logs/dsp_20261205_001",
  "error_category": null,
  "needs_input_reason": null,
  "screenshot_url": null,
  "facts": {
    "process_alive": false,
    "exit_code": 0,
    "last_hook": null,
    "result_ready": true
  }
}
```

**`error_category` 强制枚举**（仅 `event == "failed"` 时非空）：
`quota_exceeded` | `tool_error` | `network_error` | `runtime_crash` | `business_or_test_failed`

### 4.2 Control → Worker 下行消息

#### 1. `task.dispatch`（统一任务信封，仅 2 种执行模式）
```json
{
  "dispatch_id": "dsp_20261205_001",
  "task_id": "tsk_login",
  "host_id": "linux-main",
  "owner_session_id": "main_session_abc",
  "phase": "implement",
  "role": "implementer",
  "project_id": "start-a",
  "project_rel_path": "start-a",

  "mode": "background",
  "agent_name": "codex-cli",
  "session_mode": "resume",
  "session_id": "sess_abc",
  "timeout_sec": 3600,

  "vcs_and_scope": {
    "baseline_commit": "a1b2c3d4",
    "candidate_tree_hash": null,
    "allowed_write_paths": ["backend/**", "tests/**"],
    "read_only": false
  },

  "payload": {
    "prompt": "按批准的详细设计完成登录限流并跑通单测...",
    "attachments": ["docs/design/login-v2.md"],
    "completion_mode": "process_exit"
  },

  "reporting": {
    "require_changed_files": true,
    "require_tree_hash": true
  }
}
```
- `mode == "background"`：`worker` 按内置默认（或 `overrides` 覆盖的）`agent_templates[agent_name]` 以分离进程拉起执行。
- `mode == "desktop"`：`worker` 仅落盘 `runs/<dispatch_id>.json`、锁定桌面（校验未处于人工暂停状态）并等待本机 Hook 回调（或 `file_sentinel` 落盘）；实际的“粘贴 Prompt + 点发送”动作由主控 DSH 的 `cua_ignite` 子智能体经 `/mcp/cua` 完成。

#### 2. 控制与运维指令
- `task.cancel`：`{"dispatch_id": "..."}`。后台任务由独立执行进程终止子进程树后回报 `cancelled`；已退出的等待输入任务直接取消。桌面任务先回报 `needs_input` 并保留桌面锁，明确确认应用已停止后通过 `cancelled` Hook/桌面事件收尾。
- `task.ack_done`：`{"dispatch_id": "..."}`（`control` 确认收妥终态结果后下发，`worker` 随即把 `runs/<dispatch_id>.json` 移入归档并触发自动清理）
- `mcp.set_readonly`：`{"project_id": "start-a", "read_only": true}`（审查期一键在 MCP 网关层屏蔽写工具）
- `sync.trigger`：`{"bundle": "dev", "sync_hash": "...", "bundle_url": "http://<control>:7700/v1/sync/dev.tar.gz"}`（`bundle` 取值 `dev` 或 `walkthrough`）
- `upgrade.trigger`：`{"version": "v0.2.0", "download_url": "http://<control>:7700/v1/releases/linux-amd64", "sha256": "..."}`

控制命令复用同一信封 `id` 关联应答 `command.result`：`{"data": <JSON结果>}` 或 `{"error": "明确错误"}`。超时/断联不自动重派。

补齐的同通道操作：`project.configure`（项目相对路径与 MCP 上游），`task.freeze` / `task.verify` / `task.commit`（字段为 `project_id`、`task_id`、`baseline_commit`、`candidate_tree_hash`，提交另带 `message`），`task.desktop_event`（点火结果）。它们由本机管理 API 发起，不开放反向派活。主机状态变化与周期性事实快照复用 `host.hello`。

## 5. 状态机与确定性事实推导算法

### 5.1 4 种主机状态（纯内存）
- `offline` → 收到 `host.hello` → `online`
- `online` ↔ 存在 `state == running` 的在途任务 → `busy`
- `online` / `busy` → WebSocket 断开或 45s 无 Pong → `unreachable`（**硬规则**：立即将该主机上所有 `running` 任务置为 `unknown`，绝不标记为 `failed`）
- `unreachable` → 重连收到新 `host.hello` → 按 `active_runs` 逐条执行 `DeriveTaskState()` 还原任务状态，主机恢复 `online` / `busy`

### 5.2 7 种任务状态与确定性推导函数

```go
// 与 internal/protocol/state.go 一致；结果材料存在不等于执行成功。
func DeriveTaskState(hostState HostState, f RunFacts, lastEvent string) TaskState {
	if hostState == HostUnreachable && !isTerminal(lastEvent) {
		return StateUnknown
	}
	if lastEvent == "cancelled" {
		return StateCancelled
	}
	// 明确终态优先于暂停；结果文件存在不代表成功。
	if lastEvent == "failed" || f.LastHook == "failed" || (f.ExitCode != nil && *f.ExitCode != 0 && *f.ExitCode != ExitCodeNeedsInput) {
		return StateFailed
	}
	if lastEvent == "completed" || f.LastHook == "completed" || (f.ExitCode != nil && *f.ExitCode == 0) {
		return StateCompleted
	}
	if f.PausedByHuman || lastEvent == "paused" {
		return StatePaused
	}
	if f.LastHook == "needs_input" || (f.ExitCode != nil && *f.ExitCode == ExitCodeNeedsInput) || lastEvent == "needs_input" {
		return StateWaitingInput
	}
	if f.ProcessAlive || (f.Mode == "desktop" && !f.ResultReady && f.LastHook == "") {
		return StateRunning
	}
	return StateUnknown
}
```
- **约定退出码**：自定义 CLI 进程遇需人工拍板/授权时，可约定以退出码 `42`（或输出结构化 `needs_input` 结果）退出；常用工具由其 JSON 输出适配，不假定第三方工具原生支持 `42`。`worker` 捕获后上报 `needs_input` 并保留 `session_id`，用户回复后 `control` 下发新 `dispatch_id`（`session_mode: "resume"` + 原 `session_id`）续跑。

## 6. 约定优于配置：极简配置文件与零 SQLite 存储规范

全系统遵循**「约定优于配置」**：默认规则内置于二进制 `internal/defaults/defaults.go` 中，更新程序即自动更新默认规则；人工配置文件只写必须项与例外覆盖。

### 6.1 主控全局配置 `~/.dist-agent/control.yaml`（管理固定主机与显示名）
网络中可用的工作机相对固定，属于全局统一配置（不按项目重复填写），并在此统一维护 UI 友好显示名 `display_name` 与同步分组 `sync_bundle`（取代原 `worker.yaml` 中的 `profile`，主机角色完全由用户派活时灵活指定）：

```yaml
projects_root: "~/projects"
control_listen: "0.0.0.0:7700"
local_api: "127.0.0.1:7701"
auth_token: "replace-with-strong-lan-token"
default_primary_host: "linux-main"     # 未在 projects.yaml 覆盖的项目默认归属此主工作机
default_mcp_backend: "serena"          # serena | desktop-commander | none

# 全局固定主机元数据（供侧边栏友好展示与同步隔离；未登记的主机上线时默认以 host_id 展示并归为 dev 同步组）
hosts:
  control-local:
    display_name: "主控本机"
  linux-main:
    display_name: "Linux 主开发机"
    sync_bundle: "dev"                 # dev（默认）| walkthrough（严格零剧透隔离）
  win-dev:
    display_name: "Windows 开发机"
    sync_bundle: "dev"
  mac-walk:
    display_name: "macOS 走查机"
    sync_bundle: "walkthrough"
```

### 6.2 可选项目覆盖配置 `~/.dist-agent/projects.yaml`（默认可不存在）
90% 的项目无需在此登记：默认按项目目录名（如 `start-a`）推导 `rel_path: start-a`、`primary_host: control.yaml.default_primary_host`、`mcp_backend: control.yaml.default_mcp_backend`。仅当特定项目需要覆盖默认值时，才在 `projects.yaml` 中添加条目（严禁耦合 `hindsight_bank` 等外部记忆系统字段）：

```yaml
# 仅填写需要覆盖默认约定的例外项目
projects:
  - id: demo-b
    rel_path: apps/demo-b
    primary_host: win-dev
    mcp_backend: desktop-commander
```

### 6.3 主控锚点目录自动生成模板（`internal/control/anchor.go`）
当主控为某项目初始化锚点或收到其 `primary_host` 的 `host.hello` 后，自动在主控 `~/projects/<rel_path>` 下写入以下 3 个文件（绝不放源码与 `.git/`）：

1. **`.agents/mcp_config.json`**（供 `Antigravity App / CLI` 自动加载）：
```json
{
  "mcpServers": {
    "remote-project": {
      "url": "http://192.168.1.20:7710/mcp/code/start-a",
      "headers": {
        "Authorization": "Bearer <auth_token>"
      }
    }
  }
}
```
2. **`.codex/config.toml`**（供 `Codex CLI / ChatGPT Desktop` 自动加载）：
```toml
[mcp_servers.remote_project]
url = "http://192.168.1.20:7710/mcp/code/start-a"
bearer_token_env_var = "DIST_AGENT_TOKEN"
```
3. **`AGENTS.md`**（防止模型下意识查本地空目录）：
```markdown
# 远端项目锚点提示
本目录为主控配置锚点，不包含业务源码。
所有读取代码、搜索符号、查看 Git 状态以及写入少量设计文档的操作，请直接调用已配置的 `remote-project` MCP 工具完成，不要对本地空目录执行文件查找。
```

### 6.4 极简工作机配置 `~/.dist-agent/worker.yaml`（仅 3 行必填）
不再要求手工维护几十行 `agent_templates` 与 `mcp_upstreams`，也不再存在 `profile` 字段：

```yaml
# 必填仅以下 3 行，其余全部使用内置默认规则（升级二进制自动更新）
host_id: "linux-main"
control_ws_url: "ws://192.168.1.10:7700/v1/ws"
auth_token: "replace-with-strong-lan-token"

# 以下全部为可选覆盖项（按需才写）
# http_listen: "0.0.0.0:7710"
# projects_root: "~/projects"
# cua_enabled: false             # 桌面机自动探测或显式设为 true
# overrides:
#   agent_templates:
#     my-custom-cli:
#       cmd: ["my-cli", "--cwd", "{{project_dir}}", "--prompt-file", "{{prompt_file}}"]
#   mcp_upstreams:
#     serena:
#       idle_timeout_min: 60
```

**内置默认规则（`internal/defaults/defaults.go`）**：
- `agent_templates` 默认内置 `codex-cli`、`antigravity-cli`、`dsh` 的标准启动与对应续接模板（当前基线：`codex exec --json` / `codex exec resume`、`agy --print --output-format stream-json` / `--conversation`、`dsh headless --json` / `--session-id`；Codex/DSH 提示词由标准输入传入）；启动时自动通过 `exec.LookPath` 探测本机已安装项并上报至 `host.hello.agents`。
- `mcp_upstreams` 默认内置：
  - `serena`：`["serena", "start-mcp-server", "--project", "{{project_dir}}", "--agent-interface", "tools", "--open-web-dashboard", "false"]`，空闲 30 分钟回收，默认 `deny_tools: ["execute_shell_command", "write_memory", "read_memory", "delete_memory", "edit_memory", "rename_memory", "onboarding", "switch_modes", "activate_project"]`，默认 `write_tools: ["replace_symbol_body", "insert_after_symbol", "insert_before_symbol", "replace_content", "create_text_file", "rename_symbol", "delete_lines", "replace_lines", "insert_at_line"]`。
  - `desktop-commander`：`["npx", "-y", "@wonderwhy-er/desktop-commander"]`，空闲 30 分钟回收，默认 `deny_tools: ["start_process", "interact_with_process", "kill_process", "list_processes", "execute_command"]`，默认 `write_tools: ["write_file", "edit_block", "create_directory", "move_file"]`。
  - `cua`：`["cua-driver", "mcp"]`（桌面模式 `--tray` 下若探测到 `cua-driver` 默认启用）。

### 6.5 工作机在途临时文件与 `runs/archive/` 自动清理规范
- 每次收到 `task.dispatch` 时，**先原子写入 `~/.dist-agent/runs/<dispatch_id>.json`（先写 `.tmp` 再 `os.Rename`），再拉起进程**。
- 独立执行进程采用同二进制内部 `_run --home ... --id ...` 入口；Linux 优先 `systemd-run --user`、macOS 使用 `launchctl submit`、Windows 使用分离进程。执行进程负责日志、退出码与终态文件，Worker 只观察和转发。无可用 Linux 用户服务时使用新会话分离进程。
- 同一任务以独占 claim 防重复启动；只有尚未创建 claim 的已接受任务可在恢复时启动。已认领但缺少存活进程和终态证据时保留 `unknown`，不重放。归档保留期内也检查 `dispatch_id`，清理后的旧 ID 不应再次使用。
- 收到 `control` 的 `task.ack_done` 后，将该文件移入 `~/.dist-agent/runs/archive/`，并**立即同步执行归档清理**（严禁永久保留）：
  - **数量上限**：最多保留最近 **30** 条归档文件（按修改时间倒序，超出即删）。
  - **时间上限**：超过 **7 天** 的归档文件一律删除。
  - 启动 `worker` 时也顺手执行一次清理检查，防止异常退出残留堆积。

## 7. `dsh-dist-agent` 插件详细设计（对齐 DeepSeek Harness 真实机制）

基于 DeepSeek Harness（`deepseek-ai/deepseek-harness`）的 Cordis 插件与子代理架构，`dsh-dist-agent` 保持极薄（约 5% 代码量），具体落位如下：

### 7.1 主控统筹会话：不新建独立 Agent Preset
- DSH 的 `@deepseek-ai/dsh-agent-preset` 不支持 `extends` 继承，且浏览器端 UI 不能放在 preset 内部。因此**主控统筹会话不 fork 独立预设**，用户继续使用自己习惯的 `standard` 或 `ptc` 预设即可。
- `dsh-dist-agent` 在 profile bundle 层（`cordis.patch.yml`）直接完成三件事：
  1. 启动/保活本机 `dist-agent control`（监听 `127.0.0.1:7701`）；
  2. 注册面向主代理的跨主机调度工具：`dist_hosts`、`dist_dispatch`、`dist_status`、`dist_cancel`、`dist_mcp_readonly`、`dist_freeze`、`dist_commit`；
  3. 挂载侧边栏面板 UI，并通过 `AGENTS.md` / Skill 注入统筹协作纪律。

### 7.2 CUA 点火子代理（`cua-igniter`）：精简 Preset + 独立委派工具
- `cua-igniter` 需要调用视觉模型看截图并操作 `/mcp/cua`，采用 DSH 原生进程内子代理路径：
  1. 在 `presets/dist-cua-igniter.patch.yml` 中声明精简 `@deepseek-ai/dsh-agent-preset`（`id: dist-cua-igniter`，`order: 99` 排在选择器末尾，仅挂载 `@deepseek-ai/dsh-persona`、目标 `/mcp/cua` 与剪贴板工具，不含代码编辑与终端工具）；
  2. 在 `cordis.patch.yml` 中挂载 `@deepseek-ai/dsh-tool-subagent`（`provider: spawn`，`toolName: cua_ignite`，`agentPreset: dist-cua-igniter`，`maxDepth: 1`）。
- 已知约束：DSH 当前未提供「隐藏预设」字段，`dist-cua-igniter` 会在新建对话选择器末尾可见，在 `description` 中注明「由 `dsh-dist-agent` 自动调用（桌面点火专用）」。

### 7.3 右侧栏与会话标签页 UI（任务/主会话维度 vs. 全局维度）

2026-12-07 用户明确：入口参考 `dsh-context`，放在右侧栏及会话顶部标签页，不占左侧导航底部。Client 注册 `conversation.view` 与 `sidebarRightTabs`，正文/标题分别使用 `sidebar.right.pane.tab` / `.title`；会话身份由宿主 slot 的 `sessionId` 提供。同一视图适配两种位置，右侧标签隐藏时停止轮询。

面板左上角展示 `assets/logo.svg` 与连接状态，使用宿主主题 token 和 locale，严格拆分为上下两区：

1. **上区：当前项目 / 当前主会话维度**
   - **在途任务卡片列表**：展示归属当前会话/项目的 `dispatch_id`、目标主机（`display_name`）、执行模式（`background` / `desktop`）、实时状态徽章（7 种状态）、越界告警红标（`out_of_scope_warning`）及快捷「查看日志 / 取消」按钮。
   - **项目审查只读开关（`mcp.set_readonly`）**：一键切换当前项目在 MCP 网关层的写工具门控（用于独立技术审查期，防止任何助手误写代码）。
   - **待验定格状态条**：只读展示当前项目的 `candidate_tree_hash`（内容编号短哈希）与 `baseline_commit`；复验与验收提交动作由统筹对话按流程纪律确认后调用 `dist_freeze` / `dist_commit` 完成，不在侧边栏放置易误触的一键提交按钮。
2. **下区：全局维度（跨会话共享）**
   - **主机状态总览**：列出所有已注册主机（`display_name` + `host_id`）、在线/忙碌/失联/离线状态、剩余磁盘、`desktop_paused` 人工接管状态，以及版本不一致软告警徽章。
   - **全局运维快捷动作**：「触发全局规则同步（`POST /local/sync`）」、「检查/触发统一升级（`POST /local/upgrade`）」。

## 8. MCP 网关转发器详细规则（`internal/worker/mcp_proxy.go`）

`worker` 的 HTTP 服务器直接承载 **Streamable HTTP MCP**，内部将请求转发给本地 `stdio` 上游子进程，必须严格遵守以下 5 条实现规则：

0. **MCP 会话**：实现初始化、`notifications/initialized`、`Mcp-Session-Id`、JSON POST、GET SSE 通知和 DELETE 关闭；上游 stdio 请求通过独立 ID 映射复用。仅声明工具能力，不假装提供未实现的 resources/prompts。上游退出后旧会话返回重新初始化提示，未完成调用不静默重试。
1. **按需拉起与空闲回收**：首个命中 `/mcp/code/{project_id}` 的请求触发拉起对应项目的上游 MCP 子进程（工作目录锁定在 `~/projects/<rel_path>`）；记录 `last_active_at`，超过 `idle_timeout_min` 无请求且没有在途调用时关闭上游并回收会话。
2. **`tools/list` 过滤**：代码 MCP 仅放行内置/覆盖配置明确列出的 `read_tools` 与 `write_tools`，始终剔除 `deny_tools`；只读时仅放行 `read_tools`，新增未知工具不会自动获得写权限。
3. **`tools/call` 门控**：
   - 若调用的工具未被上述清单允许，或当前 `read_only == true` 且不属于 `read_tools`，直接返回标准 JSON-RPC 错误（`code: -32001, message: "tool blocked by dist-agent gateway policy"`），绝不转发给上游。
   - 针对 `/mcp/cua?dispatch_id=<id>`：MCP 初始化绑定桌面任务；额外检查**本机桌面互斥锁**与 **`desktop_paused`（托盘人工接管开关）**；若 `desktop_paused == true`，立即返回 `code: -32002, message: "PAUSED_BY_HUMAN"`。
4. **严禁静默重试 & 原样透传错误码**：任何上游 MCP 调用失败均原样透传 JSON-RPC 错误码和 `data`，绝不在代理层自动重试。
5. **`/mcp/cua` 附加剪贴板工具**：在 `/mcp/cua` 端点中，由 `worker` 本地直接注入两个虚拟 MCP 工具（不转发给 `cua-driver`），直接调用 `mygo` 的 `Clipboard` 实现：
   - `dist_set_clipboard(text: string)`：将长 Prompt 写入目标机系统剪贴板
   - `dist_get_clipboard() -> string`：读取目标机剪贴板内容（用于无 Hook 场景回收回复）

## 9. 桌面端 CUA 点火 + Hook 回调闭环

### 9.1 桌面端标准执行时序
1. 主控 `control` 向目标桌面机 `worker` 下发 `task.dispatch`（`mode: "desktop"`）。`worker` 落盘 `runs/<dispatch_id>.json` 并加桌面锁，回复 `task.accepted`。
2. 主控 DSH 统筹代理调用 `cua_ignite` 工具，拉起极简 `dist-cua-igniter` 子智能体（连接目标机 `http://<worker-ip>:7710/mcp/cua`）。
3. `cua-igniter` 只做 4 步（约 5–15 秒）：
   - 打开/激活目标桌面应用（`Antigravity App` / `ChatGPT Desktop`）并切到指定项目（若 `session_mode == "new_clean"`，强制确认进入无记忆/临时对话，否则报错退出）；
   - 调用 `dist_set_clipboard(prompt)` 写入任务说明；
   - 经 `cua-driver` UI 树聚焦输入框，执行 `Cmd/Ctrl + V` 并发送；
   - 确认界面已进入生成状态后，调用 `dist_cua_report(event: started)`，**立即汇报“已点火”并结束子智能体释放上下文**；点火失败报告 `failed`，Worker 释放该任务。
4. 桌面应用使用**自身内置浏览器与计算机操作能力**独立完成任务。
5. `ignition_prompt` 显式携带 `dispatch_id`、Hook URL 和完成标记路径；不假定已运行的桌面进程会继承新环境变量。桌面端完成或遇阻时触发本机 **Hook 脚本**（本机 `127.0.0.1` 免鉴权；以下 `$DIST_DISPATCH_ID` 应由任务上下文绑定，例如配置在 `~/.gemini/config/hooks.json` 的极简 `curl` 命令）：

```bash
curl -s -X POST "http://127.0.0.1:7710/internal/hook" \
  -H "Content-Type: application/json" \
  -d "{\"dispatch_id\":\"$DIST_DISPATCH_ID\",\"event\":\"completed\",\"summary\":\"...\",\"result_file\":\"/path/to/result.md\"}"
```

6. `worker` 校验 `RemoteAddr` 为环回地址和任务编号，更新 `runs/<dispatch_id>.json`，立即推送 `task.event`；仅终态释放桌面锁，`needs_input` / `paused` 保留锁。同终态重复回调幂等，冲突/迟到回调拒绝。
7. **无 Hook 桌面端兜底**：若 `payload.completion_mode == "file_sentinel"`，点火 Prompt 末尾自动附加指令要求桌面端完成后将同样的结果 JSON 写入 `~/.dist-agent/runs/<dispatch_id>.done`，由 `worker` 用极低开销的 `os.Stat` 轮询（每 3 秒查一次本地文件，零模型 Token 消耗）感知完成并回推。

## 10. 内容编号定格与越界文件核对（`internal/worker/git_freeze.go`）

严格满足“验收前零 commit”的 Go 封装逻辑（全部在 `project_dir` 下执行）：

1. **生成待验内容编号（Freeze）**：
   ```bash
   TMP_IDX=$(mktemp)
   INDEX_PATH=$(git rev-parse --git-path index)
   if test -f "$INDEX_PATH"; then
     cp "$INDEX_PATH" "$TMP_IDX"
   else
     rm -f "$TMP_IDX"
     GIT_INDEX_FILE="$TMP_IDX" git read-tree --empty
   fi
   GIT_INDEX_FILE="$TMP_IDX" git add -A
   TREE_HASH=$(GIT_INDEX_FILE="$TMP_IDX" git write-tree)
   rm -f "$TMP_IDX"
   git update-ref "refs/dist-agent/candidates/${TASK_ID}" "$TREE_HASH"
   ```
2. **复验防漂移校验（Verify）**：用同样临时索引逻辑重算 `CURRENT_HASH`，若 `CURRENT_HASH != expected_candidate_tree_hash`，直接拒绝进入审查/验收并告警。
3. **审查差异（Diff）**：`git diff "${BASELINE_COMMIT}" "${TREE_HASH}"`。
4. **验收通过正式提交（Commit on Accept）**：
   ```bash
   NEW_COMMIT=$(git commit-tree "$TREE_HASH" -p "$BASELINE_COMMIT" -m "$COMMIT_MSG")
   # 实现还校验冻结时记录的分支、基准 HEAD 和候选树
   BRANCH=$(git symbolic-ref HEAD)
   git update-ref "$BRANCH" "$NEW_COMMIT" "$BASELINE_COMMIT"
   git reset --mixed HEAD
   git update-ref -d "refs/dist-agent/candidates/${TASK_ID}"
   ```
5. **零成本越界文件核对**：任务结束时对 `baseline_commit` 与本次树运行 `git diff --no-renames --name-only -z`，得到完整变更路径列表 `changed_files`（包含新文件、删除和改名前后路径）；`control` 使用 `doublestar.Match` 逐条匹配 `allowed_write_paths`，若存在任何未匹配路径，将该任务单的 `out_of_scope_warning` 置为 `true` 并把越界文件列表标红展示给统筹与用户。

## 11. 全局配置自动同步与轻量统一升级

### 11.1 全局配置自动同步
- **主控目录结构**：
  - `~/.dist-agent/global-sync/`（供 `sync_bundle: dev` 主机）：包含 `AGENTS.md`、`skills/**`、`global-mcp.yaml`（只写环境变量占位符或局域网 `/mcp/global/...` URL，严禁明文 API Key）。
  - `~/.dist-agent/walkthrough-sync/`（供 `sync_bundle: walkthrough` 走查机）：仅含极简 `AGENTS.md`（如“请始终使用中文回复”），绝不含开发规范与内部 Skills。
- **同步流转**：`control` 启动或收到 `/local/sync` 时对两个目录分别计算 `sha256` 总哈希并打包 `tar.gz`。`worker` 上线 `host.hello` 携带本地 `sync_hash`，`control` 按 `control.yaml` 中该主机的 `sync_bundle` 比对哈希，不一致或收到 `sync.trigger` 时立即拉取压缩包解压至 `~/.dist-agent/synced/`：
  - 以 `~/.agents/AGENTS.md` 为规则主入口，保留已有入口软链接；无链接的工具规则文件只添加托管区块，保留原内容。Skills 按文件合并，不覆盖不同内容的非托管 Skill；
  - 将 `global-mcp.yaml` 的 `mcpServers` 映射以 **`merge` 模式**合并进 Codex TOML、Antigravity JSON 和 DSH MCP client patch（仅新增/更新同名键，保留本机特有 MCP，绝不触碰 `~/projects/` 下的任何文件）。

同步包下载核对 SHA-256，拒绝路径穿越、链接和非约定文件；写入前备份全部受影响文件。同步后发生本机改动时返回冲突并保留现场。走查账户已有非托管规则时拒绝自动改写。

### 11.2 轻量统一升级（`internal/worker/upgrade.go`）
1. 主控本地打包三端二进制至 `~/.dist-agent/releases/`（`linux-amd64`、`darwin-arm64`、`windows-amd64.exe`）并生成 `SHA-256`。
2. 用户执行 `dist-agent upgrade --all`（或 `--host <id>`），`control` 下发 `upgrade.trigger`。
3. `worker` 标记 `draining = true`，拒接新单；所有后台任务已由独立执行进程托管，桌面任务通过落盘事实恢复。
4. 下载新版二进制至同目录临时文件 `dist-agent.new`，校验 `SHA-256` 匹配，并运行候选二进制 `version` 核对版本/协议：
   - **Linux / macOS**：`os.Chmod(0755)` → `os.Rename("dist-agent.new", exePath)` → 关闭监听器并退出（由 `systemd` / `launchd` 或 DSH 插件保活拉起新版）。
   - **Windows**：`os.Rename(exePath, exePath+".old")` → `os.Rename("dist-agent.new", exePath)` → 关闭旧监听器 → 拉起新进程 `exec.Command(exePath, os.Args[1:]...).Start()` → 退出；新版启动时若发现 `exePath+".old"` 自动删除。
5. 新版上线后发 `host.hello` 自动完成对账；`cua-driver` 独立维护，不参与此升级流程。

## 12. 桌面托盘与三端常驻模板

### 12.1 `egoist/mygo` 托盘规格（`internal/tray/tray_desktop.go`）
- **品牌图标**：基于 `assets/logo.svg` 导出各尺寸托盘图标，叠加状态角标：绿色（空闲在线）/ 蓝色（执行中）/ 黄色（人工接管已暂停）/ 红色（与 `control` 断联）。
- **macOS 专属配置**：设置 `mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)`，仅在顶部菜单栏显示，不占 Dock 图标。
- **右键菜单（5 项）**：
  1. 状态只读行（如 `状态：运行中 (start-a)`）
  2. `暂停 CUA / 人工接管`（切换勾选，调用本机 `/local/desktop/pause` 或 `/resume`）
  3. `登录时自动启动`（勾选开关，读取系统实际启动项；修改失败回读并提示）
  4. `打开日志目录`
  5. `退出 dist-agent`

### 12.2 三端常驻启动配置
- **Linux 无头主工作机（`~/.config/systemd/user/dist-agent.service`）**：
  ```ini
  [Unit]
  Description=dist-agent worker
  After=network-online.target

  [Service]
  ExecStart=%h/.local/bin/dist-agent worker --headless --config %h/.dist-agent/worker.yaml
  Restart=always
  RestartSec=3

  [Install]
  WantedBy=default.target
  ```
  *(需执行 `loginctl enable-linger $USER` 确保无图形登录时也常驻。)*
- **Linux 桌面机**：托盘开关优先对已有 `dist-agent-control.service` / `dist-agent.service` 执行用户级 `enable/disable`（不带 `--now`）；不存在对应单元时维护 `$XDG_CONFIG_HOME/autostart/dist-agent-{mode}.desktop`。保留既有服务配置，不重复创建启动项。启用 linger 的用户服务可能在登录前随用户管理器启动，开关仍只管理其启用状态。
- **macOS 桌面机**：托盘开关维护 `~/Library/LaunchAgents/com.dist-agent.{mode}.plist`，使用 `launchctl enable/disable`，保留现有参数；不存在时创建 `KeepAlive: true`、`RunAtLoad: true` 的用户 LaunchAgent。切换不执行 `bootout/bootstrap/kickstart`。读取 `print-disabled` 的布尔值或 `enabled/disabled` 文本，并考虑 plist 的 `Disabled` 默认值。`cua-driver` 采用官方签名的 Standalone `CuaDriver.app`，另行授予辅助功能与录屏权限。
- **Windows 工作机**：仍为便携程序。托盘开关通过系统 PowerShell / WScript.Shell 在当前用户 Startup 目录（通常为 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\`）创建/删除 `dist-agent-{mode}.lnk`；目标为当前二进制，保留绝对路径的 `--home/--config` 与工作目录，不写 Run 注册表、不装服务或计划任务。用户可通过 `shell:startup` 自主维护；若在任务管理器另行禁用了该启动项，仍须在那里恢复。

三端都不在首次运行时擅自开启自启；开关只影响后续自动启动，不停止当前程序或任务。同名非本程序启动项返回错误并保留；移动 Windows 便携目录前先取消自启并退出，移动后重新开启。

## 13. 完整版 v1 端到端验收测试清单

实施完成后，必须逐项跑通以下 **6 组实机验收** 才算 v1 交付：

1. **派单、幂等与归档清理验收**：连续两次向 `linux-main` 发送同一 `dispatch_id`，确认只拉起 1 个进程，第二次返回 `already_exists: true`；验证 `runs/archive/` 超过 30 条或 7 天自动裁剪。
2. **断线与重启对账验收**：派发一个耗时 60 秒的分离式后台任务，中途执行 `systemctl --user restart dist-agent`，确认任务在工作机持续跑完、`control` 短暂标为 `unknown`、重连后自动恢复为 `completed` 并回收日志。
3. **MCP 网关与锚点验收**：主控 `Codex CLI` 与 `Antigravity App` 打开锚点目录 `~/projects/start-a`，成功通过 `/mcp/code/start-a` 检索远端代码；尝试调用被禁的 shell 工具被网关拦截；`control` 下发 `mcp.set_readonly=true` 后，写文档工具立刻被拦截。
4. **CUA 点火 + 免鉴权本机 Hook 回收 + 托盘避让验收**：主控 `cua_ignite` 子智能体经 `/mcp/cua` 成功向桌面端粘贴发送任务并立即释放；桌面端执行完毕触发 `127.0.0.1:7710/internal/hook` 回调，`control` 实时收到 `completed`；在工作机托盘点击“人工接管/暂停”后，再次调 `/mcp/cua` 立即收到 `PAUSED_BY_HUMAN`。
5. **内容编号与越界核对验收**：代码修改后执行冻结，确认 `git log` 无新增 commit；悄悄修改一个文件后触发复验，确认被树哈希漂移检查拦截；改动 `allowed_write_paths` 之外的文件触发 `out_of_scope_warning: true`；最终验收后通过 `commit-tree` 生成正式提交并清理私有 ref。
6. **全局同步、版本软告警与统一升级验收**：修改主控 `global-sync/AGENTS.md` 并触发同步，确认开发机全局配置自动更新、走查机未收到开发规范；模拟 `worker` 版本号不一致确认不断连且侧边栏正常软告警；从 `control` 触发全网升级，确认 Linux/macOS/Windows 三端均无报错替换重启。


## 14. 实施与验证记录

首版实现保持 `Version = "dev"`、`ProtocolVersion = 1`、零 CGO 和四个直接 Go 依赖。以下记录只汇总可复用结果；真实主机路径、账号、地址、凭据及原始部署证据不纳入仓库。

- `make test`、`go vet`、`make build-all`：协议事实推导、任务恢复、归档、目录边界、MCP 策略、Git 定格/漂移、同步冲突和跨平台编译通过。
- `tests/integration.py`：隔离 Worker/Control 真实进程、重复派单、断线对账、分离任务、结果归档、定格/复验和取消验证；`DIST_AGENT_TEST_NATIVE=1` 额外验证 Linux 用户服务。
- 实机补验：真实 Serena MCP 检索和只读过滤、Linux/Windows 原子升级、DSH 插件热加载、右侧栏/会话标签/中英元数据与主题检查。
- Linux/macOS 登录自启开关已验证关闭/开启不改变现有任务进程；Windows Startup 快捷方式真实往返通过。PowerShell 查询仅解析标准输出，进度信息不混入 JSON。三端下次登录自动拉起仍待验收。
- macOS 已验证官方 CuaDriver.app 的签名、辅助功能和录屏授权，以及实际截图/托盘点击。官方签名身份稳定时授权通常保留；本地 ad-hoc 构建更新可能需重新确认系统本地网络授权。静态权限检查不代替实际捕获与输入验收。
- 原生 GNOME Wayland 需要可用的 WinRects 和相应 portal 能力；扩展 ACTIVE 不等于具体应用的捕获/输入已验收。
- Windows 便携版：无参数双击 EXE 使用同目录配置和 runtime；缺少配置时显示原生引导，Token 遮蔽，取消不写入，独占创建保护既有配置。中文/空格路径、参数保持、保存/取消、原生控件、图标及文件元数据已验证。完整首次接入与实际桌面点火仍需用户环境验证。

仍待完整验收：真实模型任务及续接、桌面客户端无记忆会话、视觉点火与 Hook 全链路、跨平台异常恢复、完整同步与独立用户走查。实际部署前后须备份，并按第 13 节记录已测和未测项。

## 15. Windows 便携分发与首次配置

- `make build-windows-tray` 复用锁定的 mygo 构建 CLI，嵌入项目图标、中文产品信息与 manifest；不生成安装器。`assets/logo.png` 为 SVG 的打包导出。
- 直接双击 `dist-agent.exe` 启动。缺少 `worker.yaml` 时填写主控地址、Token 和预填的主机标识，保存后继续启动；`start-tray.cmd` 仅作可选兼容入口。
- 裸 IP/域名默认补端口 7700 与 `/v1/ws`；完整 ws/wss、http/https 地址保留明确的协议与端口。已有错误配置须由用户修正，不自动覆盖。
- 自启只维护当前用户 Startup 快捷方式；移动便携目录前关闭自启并退出，移动后重新开启。不通过安装服务、Run 注册表或计划任务实现自启。

权限参考：CUA Driver v0.47.19 官方 macOS 指南的 Keep permissions、Install and approve permissions 章节；Apple TN3179 的 Build-time considerations 章节。应用身份不同的权限结论不能互相套用。
