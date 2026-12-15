# `dist-agent` 详细设计文档（工程实施规范）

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
├── CHANGELOG.md                    # 独立维护的变更历史记录
├── AGENTS.md                       # 面向编码智能体的项目级开发纪律、红线与版本规范
├── Makefile                        # 三端 CGO_ENABLED=0 交叉编译与发布打包命令
├── go.mod
├── assets/
│   └── logo.svg                    # 科技蓝 AI Agent 矢量标识（适配亮/暗色与 16×16 托盘）
├── configs/
│   ├── agents.example.yaml         # 可选执行入口、资源、模型和角色
│   ├── workflows.example.yaml      # 可选自动调度与手动清单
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
│   │   ├── agents.go               # 角色与执行配置读取、选型校验
│   │   └── defaults.go             # 默认 agent_templates、mcp_upstreams、归档保留策略
│   ├── control/                    # 主控模式逻辑
│   │   ├── server.go               # WebSocket Server + 本地管理/插件 API + 发布包/同步包下载
│   │   ├── registry.go             # 纯内存 hosts / dispatches 管理 + control.yaml / projects.yaml 加载
│   │   ├── anchor.go               # 自动生成主控锚点（只读共享底座链接 + 可写 tmp/ + 多端 MCP 锚点）
│   │   ├── mcp_proxy.go            # 127.0.0.1:7701/local/mcp/code/{project_id} 本机免鉴权反代
│   │   ├── execution.go            # 入口选择、角色与资源快照、续接校验
│   │   ├── flow.go、scheduler.go   # 模板装配、决策、自动派单和对账
│   │   ├── reference.go            # 跨项目查询、会话收藏、写授权与派单校验
│   │   ├── workflow.go             # ~/.dist-agent/workflows/ 轻量流程分级（L1/L2/L3）台账
│   │   ├── cron.go                 # 标准 5 段 Cron 解析与差异定时同步调度（纯标准库，零新依赖）
│   │   └── sync_bundle.go          # 计算 global-sync / walkthrough-sync 哈希并打包 tar.gz
│   ├── worker/                     # 工作机模式逻辑（control 亦可同进程复用）
│   │   ├── client.go               # 出站 WebSocket 客户端 + 重连 + 自动对账
│   │   ├── runner.go               # 后台任务拉起（脱离进程树）、增量日志读取、runs/<id>.json 读写、archive 自动裁剪
│   │   ├── runtime_env.go          # 零污染运行时层组装（dsh --patch / 隔离 CODEX_HOME / agy --settings / Hook 隔离）
│   │   ├── git_freeze.go           # 临时索引 write-tree、私有 ref 管理、commit-tree、越界核对
│   │   ├── mcp_proxy.go            # stdio <-> Streamable HTTP 转发 + 工具白名单裁剪 + 只读/桌面暂停门控
│   │   ├── browse_code.go、reference.go  # 原生只读查询与任务专用参考 MCP
│   │   ├── model.go                # 模型与推理参数适配
│   │   ├── openspec_tool.go        # 受控规划 CLI 白名单工具（dist_openspec，固定参数数组，无 shell）
│   │   ├── sync_apply.go           # 拉取同步包至 ~/.dist-agent/synced/<bundle>/（不覆盖用户原生配置）
│   │   └── upgrade.go              # SHA-256 校验 + Unix 原子替换 / Windows .old 先清理再替换
│   └── tray/                       # 可选桌面托盘（mygo 封装）
│       ├── tray_desktop.go         # //go:build !headless  调用 egoist/mygo NewTray + Clipboard
│       └── tray_stub.go            # //go:build headless   空实现（Linux 无头二进制零 GUI 依赖）
└── plugins/
    └── dsh-dist-agent/             # 极薄 DSH 胶水插件（Host 注册 + Client UI）
        ├── package.json            # 声明 dsh.bundle.patch 与 client inject
        ├── cordis.patch.yml        # 注册桥接/工作区/MCP 工具与纯 Host 目录浏览器、cua_ignite 委派工具
        ├── presets/
        │   └── dist-cua-igniter.patch.yml  # 极简 CUA 点火子代理预设（order: 99）
        ├── src/
        │   ├── index.js            # Host 桥接、工具注册、dsh-mcp-manager 动态挂接、workspaceRegistry 绑定
        │   ├── client.js           # 侧边栏接线层（当前 / 总览 / 设置 三 Tab 的状态、轮询与 Remote 调用）与 directoryFlow 双 Tab 接管
        │   ├── formation.js        # 编队、时间线、任务详情、关联项目与确认
        │   ├── views.js            # 纯展示组件（主 Tab 栏、工作区上下文条、流程卡、任务卡、日志抽屉、总览分区、设置页）
        │   ├── modals.js           # 添加工作区向导（本地 | 跨机）、添加主机向导、资产预览与逐机升级预览弹窗
        │   ├── styles.js           # 基于 --dsw-alias-* 主题 Token 的响应式样式
        │   ├── utils.js            # Cron 校验/预览、范围自适应逻辑、版本指纹分类
        │   └── icons.js            # 轻量线性 SVG 图标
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
| **主控 `dist-agent control`** | `0.0.0.0:7700`（局域网） | `GET /v1/ws`（WebSocket 控制面）<br>`POST /v1/reference`（在途任务的只读参考）<br>`GET /v1/releases/{os}-{arch}`（升级二进制）<br>`GET /v1/sync/{bundle}.tar.gz`（全局配置包） | `Authorization: Bearer <auth_token>` |
| **主控 `dist-agent control`（仅本机）** | `127.0.0.1:7701` | `POST /local/dispatch`, `GET /local/state`, `GET /local/catalog`, `POST /local/code`, `POST /local/references`, `POST /local/workflow/approve`, `GET /local/wait`, `GET /local/events`, `GET /local/logs`, `POST /local/cancel`, `POST /local/mcp/readonly`, `POST /local/freeze`, `POST /local/verify`, `POST /local/commit`, `POST /local/diff`, `POST /local/git-status`, `POST /local/workflow`, `POST /local/projects`, `POST /local/browse`, `POST /local/workspace/attach`, `POST /local/workspace/refresh`, `POST /local/workspace/clean-tmp`, `POST /local/files/{list\|stat\|read\|read-bytes\|search}`, `GET /local/assets`, `POST /local/hosts`, `GET /local/host-onboarding`, `GET /local/releases/{platform}`, `POST /local/upgrade`, `POST /local/sync`, `POST /local/settings`, `POST /local/desktop/event`, `POST /local/cua/tools`, `POST /local/cua/call`, `ALL /local/mcp/code/{project_id}` | **免鉴权**（仅监听 `127.0.0.1`，供 `dsh-dist-agent` 与本机锚点/CLI 调用） |
| **工作机 `dist-agent worker`** | `0.0.0.0:7710`（局域网） | `POST/GET /mcp/code/{project_id}`（代码 MCP）<br>`POST/GET /mcp/cua`（桌面点火 MCP）<br>`POST/GET /mcp/global/{name}`（可选全局 MCP）<br>`GET /logs/{dispatch_id}`（日志/截图拉取） | `Authorization: Bearer <auth_token>` |
| **工作机 `worker` 本机专属路由** | 同 `7710` 端口（代码硬校验 `RemoteAddr` 必须为 `127.0.0.1` / `::1`） | `POST /local/reference/{dispatch}`（任务专用只读参考 MCP）<br>`POST /internal/hook`（桌面端 Hook 回调）<br>`POST /local/desktop/pause`, `POST /local/desktop/resume`（托盘控制） | **免鉴权**（仅校验环回地址，不引入 `hook.secret` 或 `X-Hook-Secret`） |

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

控制面使用 WebSocket **Ping/Pong**，参数统一由 `internal/protocol` 定义。双方每 15 秒发一次 Ping，单次等待上限 10 秒。

- Control 在注册时开始计时。连续 3 次探测失败，或从注册、最近有效 Pong 起满 45 秒仍无新 Pong，立即断开并标为 `unreachable`。`last_pong_at` 仅记录本连接的有效 Pong，`last_hello_at` 记录最近一次 `host.hello`，兼容字段 `last_seen` 记录两者最近的时间。周期性 hello 不延长 Pong 期限。
- Worker 收到业务帧或自身 Ping 对应的 Pong 时重置 45 秒读超时，超时取消读上下文并执行 `CloseNow()`。重连从 1 秒开始，每次在 0 至当前上限间均匀随机等待，上限逐次翻倍，最高 30 秒。连接稳定 60 秒后重置退避。

### 4.1 Worker → Control 上行消息

#### 1. `host.hello`（连接建立后的首条必发消息）
```json
{
  "protocol_version": 1,
  "host_id": "linux-main",
  "os": "linux",
  "arch": "amd64",
  "daemon_version": "dev",
  "binary_hash": "566b20ee",
  "instance_id": "process-example-id",
  "build_time": "2026-12-07T15:48:00+08:00",
  "sync_hash": "sha256:9f86d0...",
  "disk_free_gb": 142.5,
  "desktop_capable": false,
  "desktop_paused": false,
  "draining": false,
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
> `active_runs` 实现还包含可选 `request`（原任务单）、`result`（最新结果）、`last_event`，以及主机级 `read_only`、`candidates`、`projects`、`binary_hash`（当前可执行文件 SHA-256 前 8 位）、`build_time`（可执行文件修改时间，UTC RFC3339）、可选 `instance_id`（Worker 实例创建时生成，生命周期内不变，重启更换）。它们用于重建主会话归属、任务约束、待验内容、未确认结果与构建指纹识别；协议号仍为 `1`。

> 工作机用 `entries` 上报可执行模板的 `runtime`、`resume` 和 `template_hash`，不传启动命令。`active_code_processes` 是网关管理的代码 MCP 上游数量，零值可省略。建立连接或重连时以 `recent_runs` 回填近期归档，省去任务原文。周期性快照仅对账在途记录，不扫描归档。
>
> 可选 `draining` 标识升级排水，缺省为 false。Control 在登记新任务前检查目标主机状态，Worker 在本机再次检查，排水期间均拒绝新派单。

> **关键机制**：`host.hello` 自带 `active_runs`（读取自工作机 `~/.dist-agent/runs/*.json` 并实时探测进程存活状态）。`control` 收到后**一步完成上线注册、内存视图重建、断线对账、版本巡检和 `sync_hash` 比对**，无需单独的对账 REST 接口。

#### 2. `task.accepted` / `task.started` / `task.event`
- `task.accepted`：`{"dispatch_id": "...", "already_exists": false, "event": "accepted", "facts": {...}}`（幂等键已落盘，若重复收到同一 `dispatch_id` 则 `already_exists: true` 并附带当前 `event/facts`，不重复启动；同步执行器启动失败时应答携带 `failed` 和结果事实）。
- `task.started`：`{"dispatch_id": "...", "session_id": "...", "os_unit": "..."}`。
- `task.event`（覆盖 `needs_input` / `paused` / `completed` / `failed` / `cancelled`）：

```json
{
  "dispatch_id": "dsp_20261205_001",
  "event": "completed",
  "session_id": "sess_abc",
  "summary": "后端登录限流实现完毕，单测全部通过",
  "structured_result": {"verdict": "pass", "tests": {"total": 3, "passed": 3, "failed": 0}},
  "changed_files": ["backend/auth/ratelimit.go", "tests/auth_test.go"],
  "task_changed_files": ["tests/auth_test.go"],
  "task_changed_files_known": true,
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

后台任务失败且执行代理未给出分类时，`worker` 按输出文本归类：含配额、限流语义（`quota`、`rate limit`、`too many requests`、`使用上限`）归为 `quota_exceeded`；`429` 仅在与限流或 HTTP 语义词（`too many` / `requests` / `rate` / `limit` / `quota` / `上限` / `http`）共现时才归为 `quota_exceeded`，避免行号、提交哈希或断言数值中的 `429` 被误判；连接、网络、超时、ECONNRESET、ECONNREFUSED、`dsh: server:` 或带 HTTP、网关、上游及 API 错误语义的 502、503、504、522 归为 `network_error`，权限或工具错误归为 `tool_error`，其余归为 `business_or_test_failed`。

`changed_files` 表示基准提交到 `new_tree_hash` 的全量改动。`task_changed_files` 是本派单相对启动时工作树 `pre_tree_hash` 的增量改动。仅在 `task_changed_files_known` 为真时，空数组或省略的增量清单才表示本轮零改动。可选 `evidence_error` 记录无法核验的原因，协议号仍为 `1`。

### 4.2 Control → Worker 下行消息

#### 1. `task.dispatch`（统一任务信封，仅 2 种执行模式）
```json
{
  "dispatch_id": "dsp_20261205_001",
  "task_id": "tsk_login",
  "title": "登录限流实现",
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
- 后台派单可用 `role` 和可选 `executor`、`preset` 或 `model`、`reasoning` 选择已配置入口。Control 解析后填充 `agent_name` 与 `execution` 快照。自动阶段携带 `workflow_id`、`stage_id`、`require_verdict: true`。可选 `references` 是所选只读项目 ID 数组，`reference_policies` 由 Control 生成。
- `mode == "background"`：`worker` 按内置默认（或 `overrides` 覆盖的）`agent_templates[agent_name]` 以分离进程拉起执行。
- `mode == "desktop"`：`worker` 仅落盘 `runs/<dispatch_id>.json`、锁定桌面（校验未处于人工暂停状态）并等待本机 Hook 回调（或 `file_sentinel` 落盘）；实际的“粘贴 Prompt + 点发送”动作由主控 DSH 的 `cua_ignite` 子智能体经 `/mcp/cua` 完成。

#### 2. 控制与运维指令
- `task.cancel`：`{"dispatch_id": "..."}`。后台任务由独立执行进程终止子进程树后回报 `cancelled`；已退出的等待输入任务直接取消。桌面任务先回报 `needs_input` 并保留桌面锁，明确确认应用已停止后通过 `cancelled` Hook/桌面事件收尾。
- `task.ack_done`：`{"dispatch_id": "..."}`（`control` 确认收妥终态结果后下发，`worker` 随即把 `runs/<dispatch_id>.json` 移入归档并触发自动清理）
- `mcp.set_readonly`：`{"project_id": "start-a", "read_only": true}`（审查期一键在 MCP 网关层屏蔽写工具）
- `sync.trigger`：`{"bundle": "dev", "sync_hash": "...", "bundle_url": "/v1/sync/dev.tar.gz?hash=..."}`（`bundle` 取值 `dev` 或 `walkthrough`；`worker` 下载时以自身 `control_ws_url` 派生 HTTP/HTTPS 基址并兼容绝对 URL 解析路径，确保跨域名/mDNS/多网卡不误拦截）
- `upgrade.trigger`：`{"version": "v0.2.0", "download_url": "/v1/releases/linux-amd64", "sha256": "..."}`（同样由 `worker` 基于 `control_ws_url` 拼接基址，兼容绝对 URL）

控制命令复用同一信封 `id` 关联应答 `command.result`：`{"data": <JSON结果>}` 或 `{"error": "明确错误"}`。超时/断联不自动重派。

补齐的同通道操作：`project.configure`（项目相对路径与 MCP 上游）、`project.meta_pull`（仅拉取远端项目的 `AGENTS.md` 与 `.agents/skills/` / `.dsh/skills/` 只读元数据及 OpenSpec 等工作流存在性探测，绝不拉取业务源码或 `.git`）、`fs.browse`（在 `worker.projects_root` 内只读列目录并探测 Git/AGENTS/Skills/推荐后端）、`fs.project_{list,stat,read,read_bytes,search}`（已登记跨机项目的只读工作区文件透传）、`git.status`（只读返回远端项目 `HEAD`、分支、脏文件、未跟踪文件与最近提交，不刷新索引）、`task.diff`（计算 `baseline_commit` 与 `candidate_tree_hash` 差异文本，供主控只读审查）、`task.freeze` / `task.verify` / `task.commit`（字段为 `project_id`、`task_id`、`baseline_commit`、`candidate_tree_hash`，提交另带 `message`）、`task.desktop_event`（点火结果）。它们由本机管理 API 发起，不开放反向派活。主机状态变化与周期性事实快照复用 `host.hello`。

## 5. 状态机与确定性事实推导算法

### 5.1 4 种主机状态（纯内存）
- `offline` → 收到 `host.hello` → `online`
- `online` ↔ 存在 `state == running` 的在途任务 → `busy`
- `online` / `busy` → WebSocket 断开、连续 3 次 Ping 失败或 45s 无 Pong → `unreachable`（**硬规则**：立即将该主机上所有 `running` 任务置为 `unknown`，绝不标记为 `failed`）
- `unreachable` → 重连收到新 `host.hello` → 按 `active_runs` 逐条执行 `DeriveTaskState()` 还原任务状态，主机恢复 `online` / `busy`

已接受但尚未上报启动的任务通过 `accepted` 推导为 `running`。Control 在派单成功应答后立即更新任务与主机状态；接受回执不得覆盖较新的 started、待输入、暂停或终态事实。Control 的终态任务视图最多保留 30 条、最长 7 天，按更新时间淘汰旧终态，同时间按 dispatch_id 排序；非终态和未知任务不参与裁剪。任务的实时状态迁移同步写入 Control 的任务事件流（`GET /local/events`，见 7.1）：仅实时变更产生事件，`host.hello` 历史回填不产生事件，失联重连时仅对 Control 已跟踪且回填后状态发生变化、进入终态/待输入/暂停的任务补发。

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
	if (!f.ResultReady && lastEvent == "accepted") || f.ProcessAlive || (f.Mode == "desktop" && !f.ResultReady && f.LastHook == "") {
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
sync_cron: "0 9,21 * * *"              # 兜底差异定时同步（标准 5 段 Cron；空串表示关闭，每天 1-2 次）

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
90% 的项目无需在此登记：默认按项目目录名（如 `start-a`）推导 `rel_path: start-a`、`primary_host: control.yaml.default_primary_host`、`mcp_backend: control.yaml.default_mcp_backend`。仅当特定项目需要覆盖默认值时，才在 `projects.yaml` 中添加条目（严禁耦合 `hindsight_bank` 等外部记忆系统字段）。通过远端工作区挂载接口登记的 `project_id` 须匹配 `^[A-Za-z0-9][A-Za-z0-9_-]{0,24}$`，最多 25 字符，为 `remote-` MCP 前缀预留 7 字符；Host 对历史非法或注册失败的条目逐项告警并继续处理其余项目：

```yaml
# 仅填写需要覆盖默认约定的例外项目
projects:
  - id: demo-b
    rel_path: apps/demo-b
    primary_host: win-dev
    mcp_backend: desktop-commander
```

项目可指定默认 `workflow` 和单向 `references`。每项参考用 `project` 标识已登记的其他跨机项目，`access` 仅允许 `read`，可用 `paths` 相对路径 glob 和 `roles` 角色 ID 列表缩小范围。主会话使用 `orchestrator` 角色。`/local/workspace/refresh` 重新读取磁盘配置，更新或移除由该文件管理的条目，保留其他自动发现项。解析失败时保留当前映射并报告错误。完整配置见 [projects.example.yaml](../configs/projects.example.yaml)。

### 6.3 主控锚点目录自动生成模板（`internal/control/anchor.go`）
当主控为某项目初始化锚点或收到其 `primary_host` 的 `host.hello`（以及执行 `/local/workspace/attach` / `/local/workspace/refresh`）时，合并主控登记与 Worker 上报的归属项目，按项目 ID 去重排序，自动在主控 `~/projects/<rel_path>` 下维护轻量锚点（绝不放业务源码与 `.git/`），实现**“插件/daemon 集中只读同步 + 项目本机扩展共存 + 隔离 `tmp/` 自动清”**：

1. **集中只读共享底座（`~/.dist-agent/anchor-shared/`）**：
   - 存放集中维护的锚点基础 `AGENTS.md` 及托管的只读协作 Skills（如 `dist-orchestrator`、`dist-workflow`），文件权限设 `0444`。主控启动或插件/软件更新时自动刷新共享底座及全部已挂载锚点。
2. **映射目录权限与隔离可写 `tmp/`**：
   - 映射目录本身设 `0555`、所有托管配置与链接文件设 `0444`，防止工具或模型在空锚点目录误建源码文件；
   - 唯独 `~/projects/<rel_path>/tmp/` 设 `0700` 可写，用于暂存当前任务过程文件（建议按 `tmp/<workflow_id>/` 隔离）。
   - **`tmp/` 自动清理 3 条确定性规则**：① 每当某项任务/流程结案或关闭时，检查该工作区是否还有其他活跃进行中任务，**若无则全量清空整个 `tmp/`**；② 若存在并行任务，仅精准清理已结束任务的 `tmp/<workflow_id>/` 子目录（待最后一个任务结束触发规则 ① 全清）；③ `control` 启动与 Cron 巡检时对无活跃任务关联、修改时间超 24 小时的孤儿临时项自动清理，且面板提供一键「清空 `tmp/`」。
3. **规则与 Skills 挂载（保留本机扩展位）**：
   - **`AGENTS.md`**：软链接（`symlink`）指向 `~/.dist-agent/anchor-shared/AGENTS.md`（若平台不支持软链则落只读副本并随底座同步更新）。
   - **`AGENTS.local.md`**：记录 3 行项目身份（`project_id` / `primary_host` / `远端相对路径`）、远端仓库只读能力索引（如检测到 `openspec/` 与 `.agents/skills/openspec-*` 时，提示“提案与文档由主控经 `dist_openspec` + 代码 MCP 完成，实施/测试/归档命令须经 `dist_dispatch` 派发至工作机执行，禁止在主控本地执行 CLI”），以及底部保留「本机补充」区（不被自动刷新覆盖）。
   - **`.agents/skills/`**：保持为普通目录，仅将托管的 `dist-*` Skill 作为子目录软链接挂入；允许用户在该目录下放置本机该项目独有 Skill（托管刷新绝不触碰非托管子目录）。**不把依赖远端 CLI 的项目级 Skill（如 `openspec-*`）镜像为主控本地可执行 Skill**，避免模型误在主控空目录跑本地命令。
4. **多端 MCP 锚点（统一经本机免鉴权反代，不落盘局域网明文 Token）**：
   - 所有本地 Agent 配置全部指向 `http://<local_api>/local/mcp/code/<project_id>`（`local_api` 默认 `127.0.0.1:7701`，使用实际配置端口）（由 `control` 透明转发至目标工作机 `/mcp/code/<project_id>` 并附加局域网 Bearer Token，彻底免去 Codex 的 `DIST_AGENT_TOKEN` 环境变量依赖，工作机换 IP 亦无需改写锚点）：
   - **DSH**：默认在 `dist_code_tools` 首次调用时由 `dsh-dist-agent` Host 通过 `ctx.mcpManager.register('remote-' + project_id, ...)` 运行时动态挂接（`toolLoading: 'on-demand'`），无需写盘或改 `cordis.patch.yml`；
   - **Antigravity**：写入 `.agents/plugins/dist-agent-remote/plugin.json` 与 `mcp_config.json`（由 Antigravity 插件发现机制自动加载）；
   - **Codex CLI / ChatGPT Desktop**：写入 `.codex/config.toml`（仅含 `[mcp_servers.remote_project]\nurl = "http://127.0.0.1:7701/local/mcp/code/<project_id>"\n`）；
   - **通用兼容**：写入根目录 `.mcp.json`（兼容 Claude Code / Cursor 等读取 `.mcp.json` 的客户端）。

Control 每次收到 `host.hello` 时按主机和项目核对配置内容的 SHA-256。项目配置仅在 `project.configure` 应答成功后缓存，配置变化或 Worker 更换 `instance_id` 时重新下发。缺少实例编号的旧 Worker 重连时也重新下发。Worker 补齐项目默认值后比较配置，内容一致时跳过 `policy.json` 写入。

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
# max_code_processes: 2           # 代码 MCP 上游数量上限
# cua_enabled: false             # 桌面机自动探测或显式设为 true
# overrides:
#   agent_templates:
#     my-custom-cli:
#       cmd: ["my-cli", "--cwd", "{{project_dir}}", "--prompt-file", "{{prompt_file}}"]
#   mcp_upstreams:
#     serena:
#       idle_timeout_min: 3
```

`overrides.agent_templates` 可使用自定义入口别名。可选 `runtime` 字段优先指定 `codex` / `dsh` / `agy` 引擎家族，或 `custom` 保留完全自定义行为；未指定时先按内置入口名，再按 `cmd[0]` 基名识别（忽略大小写与 `.exe`）。别名继承对应只读参数、隔离运行时与 stdin 编码策略；配置 `cmd: []` 可隐藏未配置入口，能力上报不列出且派单明确拒绝。具体模型路由只配置在主机运行文件中，不进入仓库默认值。

**内置默认规则（`internal/defaults/defaults.go`）**：
- `agent_templates` 默认内置 `codex-cli`、`antigravity-cli`、`dsh` 的标准启动与对应续接模板，确保全部非交互模式及参数顺序正确：
  - `codex-cli`：`codex exec --json --cd {{project_dir}} --sandbox workspace-write -` / 续跑 `codex exec resume --json {{session_id}} -`（只读模式下 `-c sandbox_mode="read-only"` 置於位置参数 `{{session_id}} -` 之前）；
  - `dsh`：`dsh --profile headless --json --approval-policy never -` / 续跑与只读参数（`--session-id {{session_id}}`、`--permission-mode read-only`）均置于 `-` 之前（`stdin` 传入提示词）；
  - `antigravity-cli`：`agy --input-format stream-json --output-format stream-json --mode accept-edits`（只读 `--mode plan`），stdin 每行发送 `{"event":"user","message":{"content":"提示词"}}`；读取 `conversation_id` 与 `result.status/response/denied_actions`。`--print` 需要提示词值，不使用 `--print=-` 传长文本；
  - 启动时自动通过 `exec.LookPath` 探测本机已安装项并上报至 `host.hello.agents`。
- `mcp_upstreams` 默认内置：
  - `serena`：`["serena", "start-mcp-server", "--project", "{{project_dir}}", "--agent-interface", "tools", "--open-web-dashboard", "false"]`，空闲 3 分钟回收，默认 `deny_tools: ["execute_shell_command", "write_memory", "read_memory", "delete_memory", "edit_memory", "rename_memory", "onboarding", "switch_modes", "activate_project"]`，默认 `write_tools: ["dist_openspec", "replace_symbol_body", "insert_after_symbol", "insert_before_symbol", "replace_content", "create_text_file", "rename_symbol", "delete_lines", "replace_lines", "insert_at_line"]`。
  - `desktop-commander`：`["npx", "-y", "@wonderwhy-er/desktop-commander"]`，空闲 3 分钟回收，默认 `deny_tools: ["start_process", "interact_with_process", "kill_process", "list_processes", "execute_command"]`，默认 `write_tools: ["dist_openspec", "write_file", "edit_block", "create_directory", "move_file"]`。
  - `cua`：`["cua-driver", "mcp"]`（桌面模式 `--tray` 下若探测到 `cua-driver` 默认启用）。

### 6.5 工作机在途临时文件与 `runs/archive/` 自动清理规范
- 每次收到 `task.dispatch` 时，**先原子写入 `~/.dist-agent/runs/<dispatch_id>.json`（先写 `.tmp` 再 `os.Rename`），再拉起进程**。后台写任务默认核验 Git。显式要求 `reporting.require_tree_hash` 或 `require_changed_files` 的任务也会取证。创建记录时采集工作树 `pre_tree_hash`，未指定基准时尝试记录 `pre_head`，后台启动前可补拍。启动快照缺失时不能把已有文件归为本轮改动。
- 独立执行进程采用同二进制内部 `_run --home ... --id ...` 入口；Linux 优先 `systemd-run --user`、macOS 使用 `launchctl submit`、Windows 使用分离进程。执行进程负责日志、退出码与终态文件，Worker 只观察和转发。无可用 Linux 用户服务时使用新会话分离进程。
- 扫描在途文件时，解析失败的记录移入 `runs/quarantine/<原文件名>.<纳秒时间戳>`，隔离目录按 `0700` 创建。记录警告后继续加载其他任务，目录读取或隔离操作本身的 I/O 错误向上返回。
- 后台取消与超时均先请求正常退出。Unix 向进程组发送 `SIGTERM`，最多等待 5 秒，仍有进程时发送 `SIGKILL`。Windows 先执行 `taskkill /T /PID`，最多等待 2 秒，仍存活则加 `/F`。提前退出无需等满宽限期。
- 后台标准输出、标准错误及桌面 Hook 摘要均追加到各自任务的 `output.log`（创建权限 `0600`）。后续 Hook 以换行、事件和 UTC 时间分隔。达到 64 MiB 时覆盖上一份 `output.log.1` 并另开当前文件，只保留一份轮转备份。增量读取按文件身份和长度识别轮转或截断，轮转时接续上一文件的尾行。
- 同一任务以独占 claim 防重复启动；只有尚未创建 claim 的已接受任务可在恢复时启动。已认领但缺少存活进程和终态证据时保留 `unknown`，不重放。归档保留期内也检查 `dispatch_id`，清理后的旧 ID 不应再次使用。
- 收到 `control` 的 `task.ack_done` 后，将该文件移入 `~/.dist-agent/runs/archive/`，并**立即同步执行归档清理**（严禁永久保留）：
  - **数量上限**：最多保留最近 **30** 条归档文件（按修改时间倒序，超出即删）。
  - **时间上限**：超过 **7 天** 的归档文件一律删除。
  - 启动 `worker` 时也顺手执行一次清理检查，防止异常退出残留堆积。

- 独立执行进程在读 `output.log` 提取 `session_id` 时采用增量 `offset` 读取（严禁运行期每秒从头重读 8MB）；最终持久化的 `TaskEvent.summary` 限 16 KiB（含截断标记），按 UTF-8 字符边界截断，任务输出按上述日志上限保留。要求代理末尾 JSON 的 summary 为字符串；runner 用最小 `unmarshalHook` 兼容 result.json 和末尾 JSON 中的对象/数组 summary，将其紧凑序列化为单行文本，保留 event 等字段，对外 Hook 结构不变；主控 `workflows/` 轻量 JSON 台账记录模板、分级或调级历史与阶段状态，结案归档受同一「最多 30 条 + 最长 7 天」裁剪策略约束。

### 6.6 手动流程台账 `~/.dist-agent/workflows/`
- `dist_workflow(init)` 只接受已登记的跨机项目，未登记或 `primary_host == "control-local"` 时拒绝并列出可用项目，避免纯本地工作区建出游离流程；`advance` / `reclassify` / `close` 不受此限。
- 每条流程记录 `session_id`（首建会话）与 `session_ids`（参与过流程的全部会话，按首次出现顺序去重）；其他会话 `advance` / `reclassify` 时自动追加，使跨会话接力的工作在「当前」视图仍能匹配到该流程。`reclassify` 传入非空 `title` 时更新流程目标名称。
- `current_stage` 的选择：`advance` 到 `in_progress` / `waiting_user` 的阶段直接成为当前阶段；其余情况依次回退到第一个 `in_progress`、`waiting_user`、`pending` 阶段，避免遗留的待确认阶段掩盖进行中的阶段。
- 结案归档与 `runs/archive/` 同周期裁剪（最多 30 条、最长 7 天），不引入数据库。

### 6.7 执行配置与快照

[agents.yaml](../configs/agents.example.yaml) 和 [workflows.yaml](../configs/workflows.example.yaml) 位于 Control 数据目录。文件可省略，读取时校验字段名且只允许一个 YAML 文档。`GET /local/catalog` 返回 `agents` 和 `workflows`。角色说明 `instructions` 不进入目录接口。查询目录按需重读文件，模型可用性还需结合 `dist_hosts` 和实际调用判断。

| 配置段 | 作用与约束 |
|---|---|
| `harnesses` | 定义工具族 `runtime`、工作机模板名 `agent` 与资源默认值。内置 `dsh`、`codex`、`agy` 分别对应 `dsh`、`codex-cli`、`antigravity-cli`。自定义工具族用 `custom` 并明确模板。 |
| `executors` | 按主机与工具命名，如 `linux-main-dsh`。每个入口绑定 `host` 与 `harness`，在 `models` 中按别名登记真实 `id`、可选 `provider`、`agent`、支持的 `reasoning` 列表。可用 `concurrency` 限制该入口的非终态派单数，0 表示不限。 |
| `presets` | 以用途命名常用选择，包含模型别名、可选档位和可选入口。使用预设时不再同时传模型或档位。 |
| `roles` | 通过 `preset` 或 `model` 选择模型，可指定 `executor` 或有序候选列表 `prefer`，另设标签、`instructions`、`read_only`、`isolation: clean` 及资源覆盖。角色说明最多 8192 字节。 |

1. Control 合并角色与派单选择。显式指定模型或预设时替换角色的模型选择。工作机模板名按模型、入口、工具族的顺序取第一个非空值。DSH 用 provider 装配模型，或在模型项上用 `agent` 绑定已配置模型的固定模板。自定义与固定 DSH 模板最多声明一种推理档位。一般入口只有一个档位时可省略，多个档位须明确选择。
2. 指定入口时只检查该入口，否则在 `prefer` 中按序选首个兼容项，未声明偏好时有多个可用入口会报告歧义。匹配条件包括模型、档位、目标主机、在线状态、模板工具族、并发与资源隔离要求。未声明的组合不可用。已配置角色不能通过 `agent_name` 绕开资源选择。桌面点火不接受 CLI 选型。
3. 后台派单记录入口、模板哈希、模型与档位、角色说明、隔离和资源快照。Worker 拉起前检查模板与同步资源哈希。后台 `resume` 需携带原 `session_id`，按项目、模式与会话查找最近可核对的记录。保持原角色、入口、只读与隔离约束、已有写入范围、基准提交、候选树和取证要求，并显式传入相同的参考项目。续接时检查入口并发上限，等待输入原单可将名额转给新单。Control 通过可选 `resume_from` 指定原派单，Worker 核对项目、会话、入口和等待状态，在新单成功受理后将已退出的原单标为 `cancelled` 并注明续接编号，按终态正常归档。历史缺失、模板变化或状态不明时拒绝直接续接。

### 6.8 自动调度与人工确认

工作流可选。单次任务直接使用 `dist_dispatch`。台账由 `POST /local/workflow` 管理。建账 `init` 要求已登记的远端 `project_id`、`title`、`reason`。显式 `template` 选择个人模板，未指定模板与级别时使用项目的 `workflow`。仅传 `level` 使用手工 L1/L2/L3 台账，只有内置分级支持 `reclassify`。

个人模板有 1–32 个 ID 唯一的阶段。`mode` 默认 `manual`，可通过 `advance` 记录进展。`automatic` 顺序执行，第一阶段必须有角色。后续可插入无角色的确认阶段，沿用前一派单的编号、摘要和结论。`decision` 默认为 `orchestrator`，另有 `auto` 和 `user` 两种选择。参见[四阶段例子](workflow.md#l2-example)。

- **建账与启动**。自动流程要求 `input.prompt`（最多 32 KiB），可带 `references`、`timeout_sec`、按角色的 `overrides` 和 `vcs_and_scope`。有写入时必须提供 `baseline_commit`，建议限定 `allowed_write_paths`。阶段表和执行配置哈希随台账保存。用 `start` 和首个 `stage_id` 启动，先检查未完成阶段的入口、主机归属、写入基准及参考授权。预检与实际派单均先限定项目主工作机，再匹配后台入口。`agents.yaml` 内容改变后需核对并新建流程。
- **交接与定格**。阶段分别新建会话，使用原始目标、阶段要求及有界上游摘要。`independent: true` 强制只读和 `new_clean`，不携带上游结论与参考项目。`freeze: true` 在派发前以流程 ID 定格候选树，并要求该阶段只读。角色选定后，后续只读阶段继承已有候选树并要求 Git 取证，即使流程输入没有基准提交。Worker 接单时复核基准与候选树。
- **业务判断**。自动阶段要求 `completed`、非空摘要、`structured_result.verdict == "pass"` 及符合要求的 Git 证据。越界、树漂移、测试统计冲突、请求用户决策、范围变化或缺失结论会阻塞。可识别的其他结论有 `fail`、`changes_required`、`needs_input`、`blocked`、`inconclusive`。`tests` 可省略，提供时须为对象。`passed`、`total` 和 `failed` 如出现须为非负安全整数。若报告失败数则应为零，同时给出通过数和总数时须相等。统筹仍需检查任务要求的测试证据。
- **决策与回调**。通过 `auto` 的阶段由 Go 推进，进入下一派单队列时不唤醒 DSH。待统筹判断、等待用户、异常、未知或到达终点时产生决策通知。失联时立即通知 `unknown`，等待原编号对账。人工推进到下一确认阶段或终点也会通知。`waiting_orchestrator` 可由统筹 `continue`。`waiting_user` 由用户从面板单独确认（`POST /local/workflow/approve`），模型工具无此动作。决定须核对 `workflow_id`、`stage_id`、`dispatch_id` 并写明 `note`。
- **恢复与返工**。启动和状态变化触发对账。`queued` 等待可用主机，发出前先持久化 `dispatching` 和派单编号，`running` 或回执不明时核对原编号，禁止自动重放。结果确定后可在阻塞或决策阶段 `retry`，用 `retry_from` 指向已经过的角色阶段，清除该阶段及之后的结论和流程候选记录，重新校验后执行。`close` 仅归档，提前关闭自动流程须记录原因并先处理在途派单，包括等待输入的旧单。确认和结案均不提交 Git。

### 6.9 原生读取与跨项目派单

- `POST /local/code` 接受来源项目 `source`、会话 `owner_session_id`、目标 `project_id` 或 `project_rel_path`、可选 `host_id`、`action`、`path` 及查询参数。`browse` 浏览工作机 `projects_root` 及子目录。项目查询通过 `fs.code` 或 `fs.code_path` 执行，`path` 相对项目根。`git_status` 和 `diff` 提供 Git 只读信息，`diff` 还要传基准提交与候选树。`list` 默认 200 项，`read` 默认 160 行且至多 32 KiB，二者的 `limit` 至多 500。`search` 按原文搜索，默认 40 处、最多 100 处。搜索受时间、文件与字节预算限制，结果中 `truncated` 或 `incomplete` 表示未覆盖全部范围。
- 普通开发工作区默认可读其他开发机项目，无需事先收藏或挂载。目录必须位于 `projects_root` 内，已登记目录按原项目身份解析。跨项目文件参考屏蔽隐藏路径、符号链接和越界路径。6.2 的长期策略优先，角色限制适用于主会话和后台派单，存在路径限制时不提供全仓 Git 信息。走查机不参与跨项目查询和派单。
- `POST /local/references` 绑定来源项目、主会话与目标项目。`action: add` 配合 `scope: session` 收藏 24 小时，`remove` 移除收藏和相关写授权，`revoke` 仅撤销写授权。未登记目录关联时提供 `project_rel_path` 和未占用的 `project_id`，Control 向工作机核实目录后建立映射。收藏与写授权保存在内存，Control 重启失效。
- DSH Host 只从当轮真实用户消息提取明确的写入目标，回调、示例和工具输出不能授权。首次向目标派单前通过 `action: write`、`scope: turn` 绑定主机和相对目录，Host 限本轮且最长一小时，Control 按一小时有效期、会话和目录核验。长期只读策略禁止通过此途径改写目标。跨项目 `dist_dispatch` 携带 `source_project`，按目标单独派发普通后台任务。撤销会阻止后续派单，停止在途任务仍需取消。写授权不含 Git 提交、推送、发布或主机变更。参见[用法示例](workflow.md#cross-project)。
- 后台派单用 `references` 显式选取。仅普通 DSH、Codex 后台入口可挂载任务专用 `dist-reference` MCP，仅提供 `reference` 的列目录、读文件与搜索能力。Worker 通过已鉴权的 `POST /v1/reference` 请求 Control，逐次核实原派单处于运行中、目标绑定、角色权限和策略指纹。取消收藏不会改变读取范围。独立、桌面与走查任务不挂载参考。
- `GET /local/state` 支持 `view=hosts`（主机）、`registry`（映射与主机）、`summary`（任务与流程摘要）、`panel`（面板）和 `detail&dispatch_id=...`（单笔详情）。列表摘要去掉任务原文、角色说明及大块证据，摘要最多 900 字节。详情按需从原工作机读取归档任务原文并核对编号。主机条目不重复嵌套任务。

## 7. `dsh-dist-agent` 插件详细设计（对齐 DeepSeek Harness 真实机制）

基于 DeepSeek Harness（`0.2.3-alpha.2` 和 `0.2.3-alpha.4`）的 Cordis 插件与子代理架构，`dsh-dist-agent` 保持极薄胶水层（核心调度与控制状态机留在 Go 二进制中），具体落位如下：

### 7.1 主控统筹会话、工作区接管与运行时 MCP
- DSH 的 `@deepseek-ai/dsh-agent-preset` 不支持 `extends` 继承，且浏览器端 UI 不能放在 preset 内部。因此**主控统筹会话不 fork 独立预设**，用户继续使用自己习惯的 `standard` 或 `ptc` 预设即可。
- `dsh-dist-agent` 在 profile bundle 层（`cordis.patch.yml`）完成四件事：
  1. 启动/保活本机 `dist-agent control`（监听 `127.0.0.1:7701`）；
  2. 注册十八个主会话工具。选型与调度用 `dist_catalog`、`dist_hosts`、`dist_dispatch`、`dist_workflow`。只读检索用 `dist_list`、`dist_read`、`dist_search`，按需挂载用 `dist_code_tools`。跟踪与控制用 `dist_wait`、`dist_status`、`dist_logs`、`dist_cancel`、`dist_mcp_readonly`。版本核对用 `dist_git_status`、`dist_freeze`、`dist_verify`、`dist_diff`、`dist_commit`。模型查询按当前工作区筛选，`dist_status` 可传 `dispatch_id` 精确定位，省去派单提示原文。
  3. 首次调用 `dist_code_tools` 时挂载基于 `ctx.mcpManager` 的按项目动态代码 MCP（`remote-<project_id>`，指向 `http://127.0.0.1:7701/local/mcp/code/<project_id>`，`toolLoading: 'on-demand'`）。可选 `eagerProjectMCP: true` 会提前注册，在宿主枚举工具时产生上游开销。在 `agent/created` 时按会话 `cwd` 触发 `ctx.tools.restrict()`，确保每个跨机工作区会话仅暴露其归属项目的远端代码 MCP；未映射本地目录或缺少 `cwd` 的会话隐藏并拒绝全部远端代码工具。Host 在主机由非在线恢复在线/忙碌或在线构建指纹或 `instance_id` 变化时，重启对应已注册的 MCP 连接；新注册或已移除的条目不重复重启；
  4. 禁用 `dsh-host-directory-picker-auto`、插入纯 Host `@deepseek-ai/dsh-host-directory-picker-browse`，在 Client 端接管 `directoryFlow` 三个槽位（`sidebar.workspaces.directoryFlow`、`conversation.hero.workspace.directoryFlow`、`workspace.picker.directoryFlow`），使左侧工作区 `headerActions` 原生 **`+`** 按钮直接弹出 **「本地目录 ｜ 跨机工作区」双 Tab 选择器**；选定跨机项目后调用 `POST /local/workspace/attach` 生成只读本地锚点，并由 Host 调用 `ctx.workspaceRegistry.create(anchorDir, title)` 注册为 DSH 标准工作区。

**跨机工作区隔离**：只有会话 `cwd` 落在已挂载跨机项目锚点内（项目已登记，且 `primary_host` 存在并非 `control-local`）的会话才获得跨机协作能力；纯本地目录、未映射目录、缺少 `cwd` 的会话以及由主控本机执行的项目一律按普通会话处理。隔离由三处共同保证：

- **提示词按会话注入**：`dist-agent-workflow` 上下文只在 `agent/created`（以及工具列表变化、项目映射刷新）时，为跨机项目会话经 `agent.ctx` 注册到该 agent 的作用域；工作区归属变为非跨机时立即注销。非跨机会话收不到跨机协作提示与本机统筹补充。
- **工具可见性与执行拦截**：非跨机会话的 `tools.restrict()` deny 列表包含全部 `dist_*`、`cua_ignite` 与 `mcp__remote-*`；执行期 `tools.guard` 无条件拦截 `dist_*` 与 `cua_ignite`，返回「dist_* 与跨机协作工具仅在已挂载的跨机工作区内可用」。`restrict` 只接受已登记的全局工具名，懒注册的 `cua_ignite` 在 `tools/change` 后补入 deny，在此之前由 guard 兜底。
- **控制面校验**：`POST /local/workflow`（`init`）、`/local/freeze`、`/local/verify`、`/local/commit`、`/local/diff` 与 `/local/git-status` 只接受已登记的跨机项目，未登记或 `primary_host == "control-local"` 时明确拒绝，纯本地项目无法建出游离流程，也不会对本地代码定格或提交。跨项目和按相对目录发起的 `dist_git_status`、`dist_diff` 走 `/local/code`，按 6.9 校验。

DSH Host 的 `dist-agent-workflow` 每次同步装配提示词时热读取可选 `<dist-agent-home>/orchestrator.local.md`；数据目录按插件 `home`、`DIST_AGENT_HOME`、默认 `~/.dist-agent` 的优先级定位。不存在、空白或读取失败时忽略；非空内容附加为本机统筹补充，正文最多 16 KiB，按 UTF-8 字符边界截断并注明。文件仅存本机，不入仓；编辑后下一轮生效，无需重启或重新打包。

查看目录、文件或搜索原文优先使用 `dist_list`、`dist_read`、`dist_search`。简单问答不直接派发后台 CLI。查找项目内样本、数据或产物文件（含 `data/`、`tmp/` 等 Git 忽略目录）时，先用 `dist_list` 核对顶层目录。使用代码 MCP 时用 `list_dir(".")`，调用 `find_file` 必须显式传 `skip_ignored_files: false`（Serena 的 `find_file` 默认 `false`，而 `search_for_pattern` 默认 `true`，显式传值避免歧义）；未在项目根含忽略目录检索前，不得臆断文件不在工作机，也不得向用户索要文件。需核对运行时输出或页面表现时，不得要求用户手工抄录界面详细信息或替代页面核对：工作机入口支持监听端口时优先在工作机起临时服务跑浏览器自检，或临时暴露局域网预览端口由主控 `browser_*` 直连实测并在验后 `dist_cancel` 回收；仅当当前入口实际受沙箱限制无法监听端口时，才退回工作机只读离线脚本或定向测试获取完整结构化输出。严禁通过 `dist_dispatch` + `dist_logs`（如 `git archive | base64` 分块）向主控搬运业务源码归档，也不在主控临时目录搭建业务源码运行副本；需要运行代码就在工作机上派单运行。开工前查询远端 `HEAD`、分支、脏文件、未跟踪文件与最近提交一律使用只读工具 `dist_git_status`（`POST /local/git-status`），严禁为此派发一次性 CLI 代理。派单填写简明中文 `title`；派发到非 `primary_host` 之前先确认该主机存在目标项目目录。等待后台或桌面任务优先用 `dist_wait`：预计 2 分钟内完成的短任务最多调用 1–2 次；超过 2 分钟的长耗时任务在单次派单或自动流程启动成功后，可直接告知用户「已派发在途」并结束本轮回复，由任务事件回调自动唤醒续接，禁止用相同参数连续循环调用 `dist_wait`（会触发宿主防死循环提醒）。严禁用 `bash: sleep` 或 `wait_agent` 当 sleep 循环，未确认卡死前不提前取消。

- **阻塞等待**：`GET /local/wait?dispatch_id=...&timeout_sec=...` 与并发安全工具 `dist_wait` 默认等待 120 秒，上限 150 秒；非整数超时报 400，非正数使用默认。仅在任务 running 时通过 Control 的单一 `waitCh` 广播通道等待，任务结束、失联、暂停或需输入立即返回状态及 task；客户端取消结束请求。总计时器不因广播重置，仍运行的超时返回 `timed_out: true`，并尽力附加最多 4096 字节 output.log 尾部；日志失败不阻断状态返回。面板按需读取单笔原文。模型工具 `dist_wait` 在任务仍为 `running` 时于返回中附带 `hint`，提示长耗时任务直接结束本轮、等待自动回调，勿用相同参数循环调用；终态与待输入、暂停结果不带 `hint`，其 `timeout_sec` 说明同样引导长任务收尾等待回调。

- **任务事件回调（自动唤醒）**。自动阶段按 6.8 产生决策事件，包含 `decision`、`stage_id`、`verdict` 等可选字段。其余任务由 Control 用内存有界环形队列（最近 200 条）记录任务状态迁移事件：仅在实时运行变更（`host.hello` 历史回填不产生事件）且任务进入 `completed` / `failed` / `cancelled` / `waiting_input` / `paused` 时追加，同一 `(dispatch_id, state)` 只产生一次；事件字段为 `seq`、`dispatch_id`、`owner_session_id`、`project_id`、`workflow_id`、`title`、`phase`、`role`、`state`、`event`、截断到 2 KiB 的 `summary`、`new_tree_hash`、`session_id`、`needs_input_reason`、`error_category`、`out_of_scope_count` 与 `updated_at`。`GET /local/events` 不带 `since`（或 `since=-1`）时立即返回 `{ latest_seq, events: [] }`，供插件启动时同步水位，避免重放历史任务；带 `since` 时长轮询，直到出现 `seq > since` 的事件、`timeout_sec`（默认 25 秒，上限 30 秒）到期或请求取消，`since` 超前于最新序号（如 control 重启后序号回退）时立即返回。插件在后台循环长轮询：启动先同步水位，失败按 2 秒起倍增、上限 15 秒退避，不阻塞插件启动。拉到的事件先按 `owner_session_id` 缓冲（普通事件按 `dispatch_id` 保留最新，决策事件按派单、状态、阶段和决定分别保留），经 300 毫秒去抖收拢同一时刻到达的一批终态；若该会话有在途的 `dist_wait`，或存活 agent 处于运行态，则等本轮结束（`agent.whenIdle()`，与插件停用信号竞态，不设硬截断；无 `whenIdle` 时每 500 毫秒复查、最长 60 秒）再判定，以免模型已在当前轮内消费该任务结果后又被多唤醒一轮。判定依据是消费确认：`dist_wait` 返回、`dist_status` 读到本会话任务进入回调态、`dist_cancel` 取消成功，都会登记 `会话:派单:状态`（取消登记通配 `会话:派单:*`），已消费的普通事件跳过，决策事件保留，按 `(dispatch_id, state, stage_id, decision)` 去重。剩余 1 条时投递单条通知，2 条及以上合并为一条批量通知（逐项列出 `dispatch_id`、`title`、`role/phase`、`state`、`agent_session_id`、`out_of_scope_count` 与截断摘要），同一会话只唤醒一次；随后经 `sessionController.resolveAgent` 取得或激活原统筹会话的 agent，用 `agent.followup()` 投递一条 user 角色的自动通知（`source.kind` 为 `dist-agent`、`form` 为 `notice`，正文声明并非用户输入，列出事件事实并提示先 `dist_status` 核对、按需 `dist_logs`，再决定 `resume` / `dist_freeze` / 继续推进 `dist_workflow`），随后 `sessions.flush()` 持久化。agent 空闲时立即开新一轮，运行中则在回合边界接续；会话已删除或无权恢复时仅记录告警，不影响其他事件与插件功能。

- **日志查询**：Worker `GET /logs/{dispatch_id}` 可选 `tail_bytes`，正整数最多 1 MiB，省略或非正数仍完整读取；取尾部时跳过被窗口切开的 UTF-8 前导续字节，并返回 `X-Log-Total-Bytes` / `X-Log-Truncated`。Control 复用共享 HTTP 客户端（15 秒超时，每台主机最多 8 条空闲连接）。`GET /local/logs` 默认及最大取尾部 1 MiB，返回 `text/truncated/total_bytes`；模型工具 `dist_logs` 默认 32 KiB，可显式调整至上限。面板通过 `view=panel` 获取摘要，选择任务后通过 `view=detail` 获取原文和证据。常规结论可先看 task event.summary；runner.log 只在回退启动器路径有相应输出时可用，result.json 只由显式写入结果文件的任务生成，缺失返回对应的友好说明，不应盲查。

### 7.2 CUA 点火子代理（`cua-igniter`）：精简 Preset + 独立委派工具
- `cua-igniter` 需要调用视觉模型看截图并操作 `/mcp/cua`，采用 DSH 原生进程内子代理路径：
  1. 在 `presets/dist-cua-igniter.patch.yml` 中声明精简 `@deepseek-ai/dsh-agent-preset`（`id: dist-cua-igniter`，`order: 99` 排在选择器末尾，仅挂载 `@deepseek-ai/dsh-persona`、目标 `/mcp/cua` 与剪贴板工具，不含代码编辑与终端工具）；
  2. 在 `cordis.patch.yml` 中挂载 `@deepseek-ai/dsh-tool-subagent`（`provider: spawn`，`toolName: cua_ignite`，`agentPreset: dist-cua-igniter`，`maxDepth: 1`）。
- 已知约束：DSH 当前未提供「隐藏预设」字段，`dist-cua-igniter` 会在新建对话选择器末尾可见，在 `description` 中注明「由 `dsh-dist-agent` 自动调用（桌面点火专用）」。

### 7.3 右侧栏与会话标签页 UI（当前 / 总览 / 设置）

面板入口放在右侧栏及会话顶部标签页，不占左侧导航底部。Client 注册 `conversation.view` 与 `sidebarRightTabs`，正文/标题分别使用 `sidebar.right.pane.tab` / `.title`；会话身份由宿主 slot 的 `sessionId` 提供。同一视图适配两种位置，右侧标签隐藏时停止轮询。

面板左上角展示 `assets/logo.svg` 与连接状态，严格采用宿主 `--dsw-alias-*` 语义色与表面层级 Token 及 locale。组件按职责划分。`views.js` 提供流程、任务、总览和设置等基础视图，`formation.js` 负责当前页的编队、时间线、任务详情、关联项目和确认操作，`client.js` 负责状态、轮询、Remote 调用、弹窗与日志抽屉。宽度达 740px 时编队和时间线并排，任务列表与详情分栏。窄栏使用单列。滚动容器底部留出 56px，避开宿主浮条。范围切换收口为顶部三个主 Tab，不再提供手动 Scope 切换或项目下拉：

1. **`当前`（聚焦当前会话；新会话自动回退当前工作区）**：
    - **智能默认范围**：当前会话已有流程或派单记录时展示「当前会话」范围；新会话尚无活动且能按会话 `cwd` 定位所属跨机工作区时，自动展示该工作区的任务、流程与项目上下文并给出自动回退提示横幅，待本会话产生首个流程/派单后回到会话范围。流程归属同时匹配首发会话 `session_id`、归属会话 `owner_session_id` 与接力会话列表 `session_ids`；任务始终按派单时的 `request.owner_session_id` 过滤。
    - **Tab 角标**：仅在有运行中任务（「运行中 N」）或含待确认阶段的流程（「待确认 N」，运行中优先）时点亮。
    - **工作区上下文条**（会话范围与工作区范围下均展示当前会话所属的工作区，不随会话产生派单而消失；全局视角不展示）：归属项目、主工作机显示名、家目录相对路径（`~/projects/<rel_path>`）、**项目审查只读开关（`mcp.set_readonly`）**、**待验定格条**（`baseline_commit` 与 `tree_hash` 短哈希 + 复制）、一键清空 `tmp/`，以及统一的 `Skills (N)` / `MCP (N)` / `AGENTS (N)` 资产入口（点击直接打开资产弹窗的对应 Tab）。不展示 OpenSpec 数量、MCP 后端名等零散标签。
    - **流程进度卡**：任务级别胶囊（`L1 / L2 / L3`）、多轮动态调级记录（如 `L1 → L2` 及理由）、与 `workflow.md` 对齐的阶段进度条；卡片聚焦 `current_stage`（进行中阶段优先于待确认阶段），提示条显示阶段名称、完成进度和全部环节开关。步骤按钮显示序号与本地化短标签，高亮选中阶段。说明全文只在选中阶段详情或全部环节列表中出现一次。
    - **编队与时间线**。按工作区、主会话和子会话分组，子会话优先取 `event.session_id`，其次取 `request.session_id`，无编号任务各自独立。节点标明角色、入口、模型、推理强度与派单次数。时间线按实际任务起点与最后更新时间显示，运行中任务延伸至当前时间。
    - **任务详情**。点击节点或时间条选择相应派单，可按角色、入口、标题、编号或摘要搜索。发起要求和执行回报分开展示，任务状态与业务结论分别标示。可展开结构化结果、树哈希、实际改动和证据路径，查看日志、复制编号或取消在途任务。
    - **关联与确认**。显示项目固定策略及本会话收藏。可浏览开发工作机的嵌套目录和空目录、收藏项目、撤销写授权。自动流程展示需决定的阶段和对应派单，用户在待确认阶段填写理由后才能确认。
2. **`总览`（全局视角，跨会话共享）**：
    - **任务树**：按 `工作区 → DSH 主会话 → 子会话 → 任务` 四级展示。主会话和子会话以状态点、标题、计数和最近活动时间单行汇总，仅在途分支默认展开。会话编号去除 `session-`，完整 UUID 取首尾各 4 位，悬停显示全文。无标题时仅显示一次「会话 + 短编号」，子卡省略父会话信息；Tab 角标只反映告警，按 失联主机 > 可升级主机 > 运行中任务 的优先级取其一（如「1 失联」），不展示静态主机数量。
    - **主机与升级**：顶部发布概览展示主控 `version + #binary_hash` 与各平台发布包就绪度；每台主机卡片显式展示 `daemon_version + #binary_hash`、版本状态徽章（最新 / 可升级 / 缺发布包 / 版本不一致软告警）、磁盘、`agents` 列表、`desktop_paused` 及单机同步/升级入口；「统一升级…」打开**逐机版本对比与勾选确认弹窗**（取代原生 `confirm`）。「添加主机」向导填写 `host_id`、显示名与同步分组，按所选平台（`linux-amd64` / `darwin-arm64` / `darwin-amd64` / `windows-amd64.exe`）提供安装命令（脱敏 / 含 Token）、`worker.yaml` 预览与安装包直接下载链接（经 DSH 宿主鉴权路由 `/api/dist-agent/releases/<platform>`，发布包未就绪时给出提示）。
    - **资产**：主控集中只读共享底座（`AGENTS.md`、托管 `dist-*` Skills、各端 MCP 挂载健康度）与下发至工作机的 `dev` / `walkthrough` 同步包状态的统一入口，可跳转到 `Skills` / `MCP` / `AGENTS` 只读预览弹窗。
3. **`设置`（基础配置与全局维护）**。查看个人执行配置与模板，维护 Cron 定时同步（快捷预设 `0 9,21 * * *` / `0 9 * * *` / 关闭 + 自定义 5 段 Cron 实时校验与下次检查时间预览）、默认主工作机与默认代码 MCP 后端（经 `/local/settings` 持久化至 `control.yaml`）、刷新全部映射、全量同步与清理无活跃任务的 `tmp/`。跨机工作区的添加与单项目管理收口在左侧工作区列表原生 `+`（见 7.1），设置 Tab 不再重复维护工作区大列表。

## 8. MCP 网关转发器详细规则（`internal/worker/mcp_proxy.go`）

`worker` 的 HTTP 服务器直接承载 **Streamable HTTP MCP**，内部将请求转发给本地 `stdio` 上游子进程，必须严格遵守以下实现规则：

0. **MCP 会话**。支持初始化、`notifications/initialized`、`Mcp-Session-Id`、JSON POST、GET SSE 和 DELETE 关闭。代码端点由网关完成握手，`ping`、被拒绝的调用和本地虚拟工具调用均不启动代码上游。首次 `tools/list` 或放行的上游 `tools/call` 才启动对应进程。初始化预算 90 秒，同一端点共享初始化与上游，失败立即停止并移除，不重放已发出的调用。会话数上限 1024，超过 24 小时无活动时回收，SSE 与保活刷新会话。DELETE、淘汰或关闭时结束相应 SSE。
1. **上游数量与空闲回收**。`worker.yaml` 中 `max_code_processes` 省略或为 0 时使用 2。达到上限时先释放最久未使用且没有调用或租用的代码上游，全忙时报告错误。仅统计 `code/` 端点，不包含其他 MCP、独立执行的 CLI 任务或上游自己的子进程。每 30 秒检查一次，Serena 与 Desktop Commander 默认空闲超过 3 分钟且无在途调用或租用时释放，CUA 默认 30 分钟。释放进程后保留 HTTP 会话，下次访问上游时按需恢复。可用 `GET /local/state?view=hosts` 核对 `active_code_processes`。
2. **`tools/list` 过滤**：代码 MCP 仅放行内置/覆盖配置明确列出的 `read_tools` 与 `write_tools`，始终剔除 `deny_tools`；只读时仅放行 `read_tools`，新增未知工具不会自动获得写权限。
3. **`tools/call` 门控**：
   - 若调用的工具未被上述清单允许，或当前 `read_only == true` 且不属于 `read_tools`，直接返回标准 JSON-RPC 错误（`code: -32001, message: "tool blocked by dist-agent gateway policy"`），绝不转发给上游。
   - 针对 `/mcp/cua?dispatch_id=<id>`：MCP 初始化绑定桌面任务；额外检查**本机桌面互斥锁**与 **`desktop_paused`（托盘人工接管开关）**；若 `desktop_paused == true`，立即返回 `code: -32002, message: "PAUSED_BY_HUMAN"`。
4. **严禁静默重试 & 原样透传错误码**：已发送的上游 MCP 调用失败原样透传 JSON-RPC 错误码和 `data`，不在代理层自动重试。仅 Control 的 CUA `RemoteMCP` 在已有会话明确收到 HTTP 404 时，清除会话并重新 `initialize` / `notifications/initialized` 后重试当前 RPC 一次；网络错误、HTTP 5xx、RPC 业务错误和第二次 404 均直接返回。
5. **`/mcp/cua` 附加剪贴板工具**：在 `/mcp/cua` 端点中，由 `worker` 本地直接注入两个虚拟 MCP 工具（不转发给 `cua-driver`），直接调用 `mygo` 的 `Clipboard` 实现：
   - `dist_set_clipboard(text: string)`：将长 Prompt 写入目标机系统剪贴板
   - `dist_get_clipboard() -> string`：读取目标机剪贴板内容（用于无 Hook 场景回收回复）
6. **受控规划 CLI 虚拟工具白名单（禁止开放任意 Shell）**：
   - 当项目目录存在 `openspec/` 时，`/mcp/code/{project_id}` 额外注入虚拟工具 `dist_openspec`（纳入 `ReadTools` / `WriteTools` 权限体系），使主控 Agent 可直接担任 OpenSpec 方案设计者撰写并校验提案/设计/任务文档；
   - 底层仅通过固定参数数组 `exec.Command("openspec", ...)` 调用受控子命令（绝不经过 `/bin/sh` 解释，工作目录锁定在 `project_dir`）：
     - **只读子命令**（在 `read_only == true` 时仍放行）：`context`、`schemas`、`list`、`show`、`status`、`instructions`、`validate`。允许 `--json/--strict/--specs/--changes/--all/--archived`，以及带值的 `--change/--schema/--type`；`--sort` 仅 `recent/name`，`--report` 仅 `full/findings`；
     - **写子命令**（受 `read_only == true` 门控拦截返回 `-32001`）：`new change <kebab-name>`，之后仅可追加 `--schema <kebab-name>` 与 `--json`；
     - 其他子命令（如 `archive`）或含路径穿越的参数直接拒绝；代码实施与 `openspec apply/archive` 仍经 `dist_dispatch` 派发至 `worker` 本地执行。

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

6. 对于不能自行回调的纯聊天桌面应用，回收方只有明确确认最终回复后才可用 `dist_cua_report(event: completed)` 正式收尾并释放桌面锁；started 仍在点火后立即报告。`worker` 校验 `RemoteAddr` 为环回地址和任务编号，更新 `runs/<dispatch_id>.json`，立即推送 `task.event`；仅终态释放桌面锁，`needs_input` / `paused` 保留锁。Hook 摘要与后台摘要统一限制 16 KiB，按 UTF-8 安全截断，原文追加到有大小上限的 output.log。同终态重复回调幂等，冲突/迟到回调拒绝。
7. **无 Hook 桌面端兜底**：若 `payload.completion_mode == "file_sentinel"`，点火 Prompt 末尾自动附加指令要求桌面端完成后将同样的结果 JSON 写入 `~/.dist-agent/runs/<dispatch_id>.done`，由 `worker` 通过本地文件轮询（每 3 秒查一次本地文件，零模型 Token 消耗）感知完成并回推。空文件沿用完成语义。非空文件连续 3 次解析失败或编号不匹配时，按 `failed / tool_error` 回调，在摘要中写明路径与原因，归档后保留异常 `.done` 文件供排查。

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
5. **核验改动范围**。后台写单在进程结束后，即使失败或超时，也尝试计算树哈希，并用 `git diff --no-renames --name-only -z` 获取全量和单次增量路径，包括新文件、删除和改名前后路径。`control` 优先使用已知增量，旧版 Worker 缺少增量字段时兼容全量改动。用 `doublestar.Match` 匹配 `allowed_write_paths`，空列表默认不限写入范围。只读任务有改动或文件不匹配允许范围时设置 `out_of_scope_warning` 并列出路径。
6. **核验缺口**。普通后台写任务在非 Git 目录也可执行，无法核验时保留进程结果并报告 `evidence_error`。启动时目录为空且任务中初始化了 Git，可用该仓库格式的空树作为增量起点。未产生首次提交时，缺少基准提交与可用的本轮增量分别记录。显式要求 Git 取证的后台任务核验失败时报告 `failed / tool_error`。

## 11. 全局配置同步与零污染运行时加载、轻量统一升级

### 11.1 `worker` 零污染运行时加载与 3 路同步机制
- **主控同步源目录结构**：
  - `~/.dist-agent/global-sync/`（供 `sync_bundle: dev` 主机）：包含 `AGENTS.md`、`skills/**`、`global-mcp.yaml`（只写环境变量占位符或局域网 `/mcp/global/...` URL，严禁明文 API Key）。
  - `~/.dist-agent/walkthrough-sync/`（供 `sync_bundle: walkthrough` 走查机）：仅含极简 `AGENTS.md`（如“请始终使用中文回复”），绝不含开发规范与内部 Skills。
- **3 种同步触发方式结合**：
  1. **主控主动推送**：面板或 CLI 调用 `/local/sync` 时下发 `sync.trigger`；
  2. **`worker` 上线拉取**：`host.hello` 携带本地 `sync_hash`，不一致时立刻触发拉取；
  3. **Cron 差异定时同步**：`control` 按 `control.yaml.sync_cron`（默认 `"0 9,21 * * *"`，每天 2 次）重新计算源包哈希，**仅当与在线主机上报的 `sync_hash` 存在差异时**下发同步，无差异零开销。
- **资源选择**。配置角色或模型路由时，`skills`、`mcp`、`project_skills` 默认来自 harness。角色逐项覆盖，空列表 `[]` 明确关闭该项。技能 ID 对应 `global-sync/skills/<id>/SKILL.md`，MCP 名称对应 `global-sync/global-mcp.yaml` 的 `mcpServers` 键。缺失所选资源时报错。`project_skills` 默认关闭，DSH 用于控制项目技能目录，Codex 用于控制项目可信设置。直接用 `agent_name` 的普通任务按工具原有同步包规则装配。`clean` 不加载开发资源，`agy` 与 `custom` 路由不支持同步资源选择或独立隔离。
- **`worker` 落盘与按次零污染注入（不污染工作机原生用户配置）**：
  - 同步包下载核对 SHA-256，拒绝路径穿越、链接和非约定文件，**仅解包写入 `~/.dist-agent/synced/<bundle>/`**，不覆盖工作机用户原有的 `~/.agents`、`~/.codex`、`~/.gemini`、`~/.dsh` 全局配置，消灭配置冲突与走查剧透风险。
  - 执行后台任务拉起子进程时，由 `internal/worker/runtime_env.go` 根据主机 `sync_bundle`（`dev` vs `walkthrough`）与 `session_mode`（`new` vs `new_clean`）按次组装运行时隔离环境：
    - **`dsh`**：动态生成 `~/.dist-agent/runtime/runs/<dispatch_id>/dsh-patch.yml`，通过 `--patch` 配置 `skill-filesystem.customSkillDirs`、全局 `dsh-mcp-client`；`--patch` 是 `dsh` 外层启动器自己的选项（可重复），启动器从第一个应用参数（`--json`、`--permission-mode`、`--approval-policy`、`--add-dir`、`--session-id`、`-` 等）起原样透传其后全部参数，因此运行期 `--patch` 必须插在该位置之前，排在模板自带的启动器参数（`--profile`、`--from-default-profile`、模板级 `--patch`）之后；放在应用参数之后会被内层应用以 `unknown option '--patch'` 拒绝。`worker` 对 `dsh` 家族入口按此规则插入（`codex` / `agy` 等仍把运行期选项插在 stdin 标记或会话位置参数之前）；`--permission-mode read-only` 属于应用参数，只读任务由模板原地替换其值，不受插入位置影响；同步 `AGENTS.md` 经 `PromptPrefix` 原文加入任务提示词，不作为 persona 模板解析，避免 `{{...}}` 文档示例触发严格插值；`walkthrough` / `new_clean` 根据实际配置树禁用外部插件、MCP 与全局指令/Skill 发现；
    - **`codex-cli`**：准备隔离 `CODEX_HOME=~/.dist-agent/runtime/runs/<dispatch_id>/codex/`，软链接复用工作机原生 `auth.json` 与 `sessions/`（保留登录态与 `resume`），按分组合成独立 `config.toml`、`AGENTS.md` 与 `skills/`，保留原生 `model_catalog_json` 并将其中 `~/` 路径展开为用户目录下的绝对路径（`walkthrough` / `new_clean` 禁用记忆和 Hook、项目指令与自动 Skill 目录提示，不信任项目级配置；仅注入走查组语言偏好）；
    - **`antigravity-cli`**：通过 `--settings <runtime.json>` 注入有效的 `agentMode` / `permissions` 设置，规则作为当前提示词前缀传入。当前 CLI 的 `--settings` 不支持 `hooks`、MCP 或自定义配置根；遇到 `new_clean` / `walkthrough` 或同步包包含需注入的 MCP/Skills 时明确拒绝派单，不能声称已隔离。需要这些能力的任务使用支持隔离的入口，Antigravity 的完整零污染装配仍受 CLI 能力限制；
    - **`desktop` 模式**：桌面 GUI 为提前打开的常驻进程，无法在派单时替换进程环境变量，由 `ignition_prompt` 显式注入任务约束与 `new_clean` 要求，不自动改写桌面客户端全局配置文件。

### 11.2 轻量统一升级（`internal/worker/upgrade.go`）
1. 主控本地打包三端二进制至 `~/.dist-agent/releases/`（`linux-amd64`、`darwin-arm64`、`darwin-amd64`、`windows-amd64.exe`）并生成 `SHA-256`，`/local/state` 暴露 `release` 各平台就绪状态与 `binary_hash`。
2. 用户执行 `dist-agent upgrade --all`（或 `--host <id>`）或通过面板升级预览弹窗勾选主机后，`control` 下发 `upgrade.trigger`；全量远端升级跳过 `control-local`，显式指定它时提示随主控进程升级，不调用其远端下载接口。工作机基于自身 `control_ws_url` 派生下载地址（兼容域名/mDNS）。
3. Worker 进入排水并立即发送 `host.hello`。Control 与 Worker 均拒绝新单。下载、校验、排水或替换失败时，Worker 解除排水并上报。Control 对每台主机的升级调用分别限时 14 分钟。
4. 下载新版二进制至同目录临时文件 `dist-agent.new`，校验 `SHA-256` 匹配，并运行候选二进制 `version` 核对版本及协议。校验通过后每秒检查一次在途记录，等待全部非终态后台任务结束，最长 10 分钟。超时中止升级并返回剩余任务数。桌面任务由文件恢复，不阻塞排水。排水完成后再次上报任务快照，再按平台替换。
   - **Linux / macOS 独立程序**：先原子写入 `exePath + ".prev"` 备份，再用 `os.Rename` 替换，退出后由服务管理器或 DSH 插件拉起。
   - **macOS 应用包**：替换前在内存保存原程序，替换后对应用包重签。签名失败时恢复原程序并重新签名，包内不留 `.prev`。
   - **Windows**：先尝试 `os.Remove(exePath+".old")` 清理残留（仍被占锁再明确报错）→ `os.Rename(exePath, exePath+".old")` → `os.Rename("dist-agent.new", exePath)` → 关闭旧监听器 → 拉起新进程 `exec.Command(exePath, os.Args[1:]...).Start()` → 退出；新版启动时若发现 `exePath+".old"` 自动删除。
5. 新版上线后发 `host.hello`（携带新 `binary_hash`）自动完成对账；`cua-driver` 独立维护，不参与此升级流程。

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
6. **全局同步、版本软告警与统一升级验收**：修改主控 `global-sync/AGENTS.md` 并触发同步，确认开发机仅更新 `synced/dev/` 并由运行时加载、原生全局配置保持原样，走查机未收到开发规范；模拟 `worker` 版本号不一致确认不断连且侧边栏正常软告警；从 `control` 触发全网升级，确认 Linux/macOS/Windows 三端均无报错替换重启。


在上述基础上，自动工作流与资源配置还需完成以下检查。

- 以专用项目跑通四阶段模板，核对各角色的入口、模型、推理强度、只读标记、派单次数、决策回调、独立上下文和定格结果。测试缺失结论、统计冲突与越界时不能自动推进，用户确认与授权提交分别处理。
- 分别检查同一模型绑定多个工具时的偏好和歧义、仅单入口可用的模型、角色覆盖资源与不支持的组合。检查未登记目录的默认读取、长期范围限制、当轮写授权、撤销与过期，确认跨项目写单回收实际变更，非 Git 目录明确记录缺失证据。
- 记录工作机空闲、原生检索、显式枚举代码 MCP 和回收后的上游数、实际进程数与内存。核对 DSH 真实面板中角色、任务、要求和回报的联动。

## 14. Windows 便携分发与首次配置

- `make build-windows-tray` 复用锁定的 mygo 构建 CLI，嵌入项目图标、中文产品信息与 manifest；不生成安装器。`assets/logo.png` 为 SVG 的打包导出。
- 直接双击 `dist-agent.exe` 启动。缺少 `worker.yaml` 时填写主控地址、Token 和预填的主机标识，保存后继续启动；`start-tray.cmd` 仅作可选兼容入口。
- 裸 IP/域名默认补端口 7700 与 `/v1/ws`；完整 ws/wss、http/https 地址保留明确的协议与端口。已有错误配置须由用户修正，不自动覆盖。
- 自启只维护当前用户 Startup 快捷方式；移动便携目录前关闭自启并退出，移动后重新开启。不通过安装服务、Run 注册表或计划任务实现自启。

权限参考：CUA Driver v0.47.19 官方 macOS 指南的 Keep permissions、Install and approve permissions 章节；Apple TN3179 的 Build-time considerations 章节。应用身份不同的权限结论不能互相套用。
