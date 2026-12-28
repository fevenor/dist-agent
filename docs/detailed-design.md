# `dist-agent` 详细设计文档（工程实施规范）

> **这份文档讲什么**
> 这是《`dist-agent` 实现方案（概要设计）》配套的**工程实施规范**，把 `dist-agent`（纯 Go 核心程序）和 `dsh-dist-agent`（DSH 极薄胶水插件）的模块划分、接口路径、消息格式、YAML 配置文件写法、环境装配、计划合成、流程护航、轻量化侧边栏和端到端验收标准一次写清。
> 整套系统面向**通用多智能体协作**——不管是写软件、做深度调研、写长报告与演示稿、审校文档和表格、做数据分析、跨机运维，还是操作网页和桌面软件，都用这一套机制跑通。

---

## 1. 技术栈与仓库模块结构

### 1.1 技术栈锁定
- **核心二进制（`dist-agent`）**：Go 1.22+（构建 `mygo` 托盘时按锁定依赖版本选择工具链），全程保持 **`CGO_ENABLED=0`** 可交叉编译（Linux / macOS / Windows）。
  - HTTP 路由：标准库 `net/http`（方法 + 路径路由，不引入重型 Web 框架）
  - WebSocket：`github.com/coder/websocket`
  - 桌面托盘与剪贴板：`github.com/egoist/mygo`（通过 `//go:build !headless` 与无头构建隔离）
  - YAML 解析：`gopkg.in/yaml.v3`
  - 路径通配匹配：`github.com/bmatcuk/doublestar/v4`（用于 `allowed_write_paths` 越界核对）
- **DSH 插件（`dsh-dist-agent`）**：基于 DeepSeek Harness 的 Cordis 插件包（JavaScript/Node），只做极薄胶水层——负责拉起并保活 `control`、提供工作区双 Tab 选择器、隔离不同项目会话的可见范围、注册工具、渲染轻量侧边栏，以及挂接 `dist-cua-igniter` 点火小助手。

### 1.2 仓库目录结构

```text
dist-agent/
├── README.md                          # 项目说明、快速启动与构建命令
├── CHANGELOG.md                       # 变更历史记录
├── AGENTS.md                          # 面向编码智能体的项目规范与红线
├── Makefile                           # 三端 CGO_ENABLED=0 交叉编译与打包
├── go.mod
├── assets/
│   ├── logo.svg                       # 品牌矢量图标（亮/暗色适配）
│   └── logo.png                       # 打包用位图
├── configs/
│   ├── control.example.yaml           # 主控配置（端口、Token、外层 CUA 视觉模型、主机清单）
│   ├── worker.example.yaml            # 工作机极简 3 行必填配置
│   ├── projects.example.yaml          # 可选例外项目覆盖与单向只读参考
│   ├── agents.example.yaml            # 模型首选工具配对、默认模型预设、按需挂载 MCP、岗位角色
│   └── workflows.example.yaml         # 不绑模型的流程模板（l1-quick / l2-standard / l3-full）
├── docs/
│   ├── workflow.md                    # 多智能体协作工作流程（方法论）
│   ├── implementation.md              # 总体实现方案（概要设计）
│   ├── detailed-design.md             # 本文件（工程实施规范）
│   └── 跨主机多智能体协作部署与调用图.html
├── cmd/
│   └── dist-agent/
│       ├── main.go                    # 子命令: control | worker | upgrade | sync | version
│       ├── launch_*.go                # 平台启动入口（Windows 双击便携模式等）
│       └── setup_*.go                 # Windows 首次运行极简配置窗
├── internal/
│   ├── protocol/                      # control / worker 共用协议与状态推导
│   │   ├── messages.go                # ProtocolVersion = 1、信封、自动探测模型清单与派单/事件结构
│   │   └── state.go                   # 4 种主机状态 + 7 种任务状态 + DeriveTaskState 纯函数
│   ├── defaults/                      # 内置默认规则（随程序升级自动更新）
│   │   ├── defaults.go                # 默认 CLI 驱动模板、MCP 上游规则、归档保留上限
│   │   └── config.go                  # 5 份 YAML 配置解析与校验
│   ├── control/                       # 主控模式核心逻辑
│   │   ├── server.go                  # 0.0.0.0:7700 跨机控制面 + 127.0.0.1:7701 本机管理 API
│   │   ├── registry.go                # 纯内存主机表 / 在途任务表 / 自动探测模型缓存
│   │   ├── state.go                   # ~/.dist-agent/state.json 保存当前选中的默认预设
│   │   ├── planner.go                 # 计划表合成、三级覆盖、思考档位就近对齐、L1→L2/L3 动态升级
│   │   ├── scheduler.go               # 自动接力、多路检查收齐、冒烟初检、问题判断与换人接着干
│   │   ├── workflow.go                # ~/.dist-agent/workflows/ 轻量流程台账与结案清理
│   │   ├── events.go                  # 内存环形事件队列与长轮询唤醒
│   │   ├── reference.go               # 跨项目与未登记目录读写解析（遵循显式长期只读配置）
│   │   ├── anchor.go                  # 远端无业务文件只读锚点、control-local 本地直用与 tmp/ 清理
│   │   ├── mcp_proxy.go               # 127.0.0.1:7701/local/mcp/code/{project_id} 免鉴权反代
│   │   ├── cua.go                     # 转发 /mcp/cua 与桌面点火会话绑定
│   │   ├── sync_bundle.go             # global-sync / walkthrough-sync 打包与 SHA-256
│   │   └── cron.go                    # 标准 5 段 Cron 差异定时同步调度
│   ├── worker/                        # 工作机模式逻辑（control 本机亦同进程复用）
│   │   ├── client.go                  # 出站 WebSocket 客户端、退避重连与断线核对
│   │   ├── acp.go                     # 标准 ACP stdio 驱动：非交互权限治理、动态模式协商、模型/思考档位自动探测
│   │   ├── codex.go                   # Codex 专用驱动（exec --json / resume / app-server 探测）
│   │   ├── cua_desktop.go             # 桌面软件登记、防抢屏锁、Hook / .done 完成标记回收
│   │   ├── assembler.go               # 环境装配三原则（自带放行 / 按需屏蔽 / 同步注入与按需 MCP 临时挂载）
│   │   ├── runner.go                  # 脱离进程树托管（systemd-run / launchctl / detached）、日志轮转、archive 清理
│   │   ├── git_freeze.go              # 内容编号双兼容（Git 临时索引树哈希 + 普通目录 SHA-256 清单）与越界核对
│   │   ├── mcp_proxy.go               # stdio ↔ Streamable HTTP 网关、读写白名单、空闲回收
│   │   ├── browse_code.go             # 原生只读列目录、读文件、文本搜索
│   │   ├── reference.go               # 任务专用只读参考 MCP（/local/reference/{dispatch}）
│   │   ├── openspec_tool.go           # 受控规划 CLI 白名单工具（dist_openspec，无 shell）
│   │   ├── sync_apply.go              # 同步包原子解包至 ~/.dist-agent/synced/<bundle>/
│   │   └── upgrade.go                 # SHA-256 校验、排空等待与三端原子替换
│   └── tray/                          # 可选桌面托盘（mygo）
│       ├── tray_desktop.go            # //go:build !headless  托盘、人工接管开关、剪贴板、登录自启
│       └── tray_stub.go               # //go:build headless   空实现
└── plugins/
    └── dsh-dist-agent/                # 极薄 DSH 胶水插件
        ├── package.json
        ├── cordis.patch.yml           # 注册主会话工具、纯 Host 目录浏览器与 cua_ignite 委派工具
        ├── presets/
        │   └── dist-cua-igniter.patch.yml  # 精简 CUA 点火子代理预设（order: 99，固定视觉小模型）
        └── src/
            ├── index.js               # Host 桥接、跨机作用域隔离、事件回调唤醒、动态 MCP 挂载
            ├── bridge.js              # control 保活、防抢跑与 fallback 让位
            ├── cua.js                 # 绑定目标机 /mcp/cua 与桌面点火结果上报
            ├── client.js              # 轻量三 Tab（当前 / 总览 / 设置）+ 顶部默认模型预设下拉框
            ├── views.js               # 工作区条、每步模型/思考档位联动下拉、拍板卡、总览页、设置页（模型优先热配置）
            ├── modals.js              # 添加工作区双 Tab 向导、添加主机、刷新探测、资产与升级弹窗
            └── styles.js              # 遵循 --dsw-alias-* 主题 Token 的响应式样式
```

---

## 2. 版本号防抖与协议向后兼容红线

1. **`Version` 固定为 `"dev"`**：`cmd/dist-agent/main.go` 中 `Version` 必须固定为 `"dev"`，日常提交绝不递增版本号；只有人工发布正式 Tag 时才通过 `-ldflags "-X main.Version=vX.Y.Z"` 注入。
2. **`ProtocolVersion` 固定为整数 `1`**：`internal/protocol/messages.go` 中的 `ProtocolVersion` 固定为 `1`。新增可选 JSON 字段或消息类型时绝不递增协议号；所有解析端按宽容原则解析（忽略未知字段，缺失字段取零值或默认值）。
3. **版本不一致只软提醒、不断开连接**：工作机报到 `host.hello` 时携带 `daemon_version` 与 `protocol_version`。两边 `daemon_version` 不一致时，只在侧边栏对应主机行显示黄色提醒（提示可一键同步升级），**绝不断开 WebSocket 连接或拒收任务**；仅当 `protocol_version` 不兼容时才拒绝上线并给出明确报错。

---

## 3. 网络端口、内外鉴权与本机管理 API

### 3.1 端口与鉴权边界

| 节点 | 监听地址 | 路由 | 鉴权方式 |
|---|---|---|---|
| **主控 `control`（跨机局域网）** | `0.0.0.0:7700` | `GET /v1/ws`（控制面 WebSocket）<br>`POST /v1/reference`（在途任务跨项目只读参考）<br>`GET /v1/releases/{platform}`（升级包）<br>`GET /v1/sync/{bundle}.tar.gz`（同步包） | `Authorization: Bearer <auth_token>` |
| **主控 `control`（本机）** | `127.0.0.1:7701` | 本机管理 API 与 `/local/mcp/code/{project_id}` 反代 | **免鉴权**（仅监听环回地址） |
| **工作机 `worker`（跨机局域网）** | `0.0.0.0:7710` | `/mcp/code/{project_id}`、`/mcp/cua`、`/mcp/global/{name}`、`GET /logs/{dispatch_id}` | `Authorization: Bearer <auth_token>` |
| **工作机 `worker`（本机）** | 同 `7710`（硬校验 `RemoteAddr` 为 `127.0.0.1` / `::1`） | `/local/reference/{dispatch}`、`/internal/hook`、`/local/desktop/pause`、`/local/desktop/resume` | **免鉴权**（不加 `hook.secret`） |

`dist-agent control` 启动时会在同一进程内自动注册内置本机工作机 `control-local`，不经过网络 WebSocket，并按需在本机 `127.0.0.1:7710` 提供 `/mcp/cua` 与 `/internal/hook`。

### 3.2 主控进程防冲突与自动让位
- `dist-agent control` 支持 `--managed-by` 参数（如 `systemd`、`launchd`、`plugin-fallback`）。
- 插件启动时若 `/local/health` 短重试不通，先检查本机是否装有系统托管服务（Linux `dist-agent-control.service` / macOS `com.dist-agent.control.plist`）：有托管服务就只触发一次拉起并等待，绝不抢跑裸进程；没有托管服务时才以 `--managed-by plugin-fallback` 启动兜底进程。
- 系统托管进程启动若遇端口占用，会请求 `/local/health`：确认是同一 `--home` 目录的 `plugin-fallback` 进程，就调用本机 `POST /local/shutdown` 请其优雅让位；不是同一个目录则返回 `403`。

### 3.3 `127.0.0.1:7701` 本机管理 API 清单

| 分类 | 接口 | 作用说明 |
|---|---|---|
| **健康与进程** | `GET /local/health`、`POST /local/shutdown` | 存活检查、托管身份核对与同目录兜底进程让位 |
| **模型清单与预设** | `GET /local/catalog` | 返回各主机自动探测到的工具/模型/思考档位矩阵（含桌面应用借用同家族 CLI 的模型）、`model_routing` 首选配对表、预设列表、当前 `active_preset`、流程模板、岗位定义摘要（隐去 `instructions` 原文）与脱敏后的 `mcps` 定义 |
| | `POST /local/preset/active` | 切换默认模型预设并写入 `~/.dist-agent/state.json` |
| | `POST /local/capabilities/refresh` | 通知在线工作机重新执行 `capabilities.probe`，刷新 ACP / Codex 模型与思考档位清单 |
| **计划合成与流程调度** | `POST /local/workflow/plan` | 按 `project_id`、`template`、原始目标、范围、`verbal_overrides`（口头要求，如“这次全用 GLM”）及可选 `escalate_from`（`L1 → L2/L3` 升级）合成 `ExecutionPlan` 草案 |
| | `POST /local/workflow/update-node` | 在确认计划表前或中途换人接着干前，单步修改某个阶段的 `model` / `reasoning_level` / `harness` / `host_id`（即时校验并自动对齐思考档位） |
| | `POST /local/workflow/start` | 锁定已确认的 `ExecutionPlan`，启动底座自动接力引擎 |
| | `POST /local/workflow/triage` | 主控判断问题后的五种处理动作：`auto_fix`（普通毛病内部修好不烦人）/ `dispute`（叫争议复核中立看证据）/ `ask_user`（需要你拍板或连修 2 轮熔断转 `waiting_user`）/ `takeover`（换新助手不搬旧聊天记录直接看现有成果接着干）/ `ready_to_deliver`（推至最终验收） |
| | `POST /local/workflow/approve` | 你在拍板卡上做的决定（批准 / 打回 / 暂停 / 跳过并写理由 / 结案验收） |
| | `POST /local/workflow/preview` | 只读无副作用预演模板 × 预设（支持内联草稿覆盖 `preset_override` / `model_routing` / `roles`），作为侧边栏预览的单一真相源 |
| | `POST /local/workflow/close` | 关闭并归档流程（阶段报告目录一并移入 `workflows/archive/<workflow_id>/artifacts/`），触发 `tmp/` 清理与 `workflows/archive/` 30 条 / 7 天裁剪 |
| | `GET /local/workflow/artifact?workflow_id=&stage_id=` | 只读读取阶段完整报告（活跃或已归档流程；严格校验标识并核对解析后真实路径仍在 `workflows/` 下，不存在返回 `404`，越界返回 `400`） |
| **单步派单与运行观察** | `POST /local/dispatch` | 单步派发命令行后台或桌面任务（统一使用 `harness` / `model` / `reasoning` 或按岗位 + 预设推导） |
| | `GET /local/state` | 分视图查询状态（`hosts` / `registry` / `summary` / `panel` / `detail&dispatch_id=...`）；主机列表统一只返回 `harnesses`（含可选 `runtime`/`resume`），流程台账统一使用 `template_label` / `reason` / `escalations`；面板视图附带 `workflow_templates`、`workflow_previews` 与可选字段 `recent_workflows`（最近 30 条且 7 天内的已结束流程，只读加载、裁剪提示词与计划快照，无记录时为空数组，不递增 `ProtocolVersion`） |
| | `GET /local/events` | 内存有界环形事件流（最近 200 条，长轮询唤醒主控插件，含 `needs_ignition`、`waiting_triage`、`waiting_user` 等事件） |
| | `GET /local/wait`、`GET /local/logs`、`POST /local/cancel`、`POST /local/extend` | 阻塞等待任务（上限 150s）、查看尾部日志（上限 1 MiB）、优雅取消与幂等延长超时 |
| **文件、参考与定格** | `POST /local/code`、`POST /local/mcp/readonly` | 原生列目录/读文件/搜文本（直接按合法 `project_id` 或 `project_rel_path` 访问）与审查期只读门控 |
| | `POST /local/git-status`、`POST /local/freeze`、`POST /local/verify`、`POST /local/diff`、`POST /local/commit` | 只读版本状态、内容编号定格（Git 树哈希 / 非 Git 文件夹清单指纹）、防漂移复验、差异查看与验收通过后正式提交 |
| **工作区与运维** | `POST /local/workspace/{attach\|refresh\|clean-tmp}`、`POST /local/hosts`、`GET /local/host-onboarding`、`POST /local/sync`、`POST /local/upgrade`、`GET /local/releases/{platform}`、`ALL /local/mcp/code/{project_id}` | 挂接远端只读锚点或本机 `control-local` 目录、主机接入引导、三路同步、直接统一升级与免鉴权代码/文件 MCP 反代 |

---

## 4. 控制面 WebSocket 协议、三类驱动与自动探测模型清单

### 4.1 统一消息信封与心跳保活
所有消息均为 UTF-8 JSON：`{"type": "...", "id": "msg_uuid", "ts": "RFC3339", "payload": {}}`。
- 双方每 15 秒发送一次 Ping，单次等 Pong 上限 10 秒；连续 3 次没回或满 45 秒没收到新 Pong 即判定 `unreachable`（定期补发的 `host.hello` 不延长 Pong 期限）。
- `worker` 断线后按 1 秒起随机抖动翻倍退避重连，上限 30 秒；稳定连接满 60 秒后退避时间重置。

### 4.2 `host.hello` 与 `HarnessCapability` / `ModelCapability` 结构

工作机上线与重连时，在 `host.hello` 的 `harnesses` 字段中上报本机可用工具以及自动探测到的模型和思考档位清单，结构对应协议中的 `HarnessCapability` 与 `ModelCapability`：

- **`HarnessCapability`**：`name`（工具标识，如 `zcode-cli` / `agy-cli` / `codebuddy` / `dsh` / `codex-cli` / `antigravity-app` / `chatgpt-desktop` / `zcode-desktop`）、`driver`（`acp` | `codex` | `cua-desktop`）、`surface`（`cli` | `desktop`）、`available`（本机是否安装可用）、`version`、`models`（`[]ModelCapability`）。
- **`ModelCapability`**：`id`（真实模型 ID）、`label`（下拉框显示名）、`provider`（可选来源标识）、`reasoning_levels`（支持的思考档位列表，如 `["low", "medium", "high"]`）、`default_reasoning`（默认思考档位）。

```json
{
  "protocol_version": 1,
  "host_id": "linux-main",
  "os": "linux",
  "arch": "amd64",
  "daemon_version": "dev",
  "binary_hash": "566b20ee",
  "instance_id": "proc_uuid",
  "sync_hash": "sha256:9f86d0...",
  "disk_free_gb": 142.5,
  "desktop_capable": false,
  "desktop_paused": false,
  "mcp_base_url": "http://192.168.1.20:7710",
  "mcp_endpoints": { "code": ["start-a"], "cua": false },
  "harnesses": [
    {
      "name": "zcode-cli",
      "driver": "acp",
      "surface": "cli",
      "available": true,
      "version": "1.2.0",
      "models": [
        { "id": "glm-5", "label": "GLM-5", "reasoning_levels": ["low", "medium", "high"], "default_reasoning": "high" }
      ]
    },
    {
      "name": "agy-cli",
      "driver": "acp",
      "surface": "cli",
      "available": true,
      "version": "0.9.4",
      "models": [
        { "id": "gemini-3-pro", "label": "Gemini 3 Pro", "reasoning_levels": ["low", "medium", "high"], "default_reasoning": "high" }
      ]
    },
    {
      "name": "codebuddy",
      "driver": "acp",
      "surface": "cli",
      "available": true,
      "version": "2.1.0",
      "models": [
        { "id": "deepseek-v4.1-flash", "label": "DeepSeek Flash", "reasoning_levels": ["low", "high", "max"], "default_reasoning": "high" }
      ]
    },
    {
      "name": "codex-cli",
      "driver": "codex",
      "surface": "cli",
      "available": true,
      "models": [
        { "id": "gpt-5.x", "label": "GPT-5.x", "reasoning_levels": ["low", "medium", "high", "xhigh"], "default_reasoning": "high" }
      ]
    }
  ],
  "active_runs": [
    {
      "dispatch_id": "dsp_20261226_001",
      "task_id": "tsk_report",
      "project_id": "start-a",
      "mode": "background",
      "session_id": "sess_abc",
      "facts": { "process_alive": true, "os_unit": "dist-agent-dsp_20261226_001.service", "exit_code": null, "last_hook": "", "result_ready": false }
    }
  ]
}
```
> 带有屏幕且 `cua_enabled` 的桌面工作机同时在 `harnesses` 中上报 `surface: "desktop"`、`driver: cua-desktop` 的内置桌面应用（`antigravity-app`、`chatgpt-desktop`、`zcode-desktop`）：工作机自动探测本机安装状态（Linux 看 PATH 可执行程序与 `/usr/share/applications/*.desktop` / `~/.local/share/applications/*.desktop`，macOS 看 `/Applications` 与 `~/Applications` 下的 `.app`，Windows 看 `%LOCALAPPDATA%\Programs` / `%ProgramFiles%` 安装目录与 MSIX 包族），只上报已安装且未被 `disabled_harnesses` 屏蔽的应用；`overrides.desktop_apps` 保留为纯可选例外覆盖。桌面应用自身不提供模型枚举接口，未显式配置 `models` 时在 CLI 探测完成后复用本机同家族 CLI 的探测结果（`antigravity-app ← agy-cli`、`chatgpt-desktop ← codex-cli`、`zcode-desktop ← zcode-cli`）；本机没有对应 CLI 时模型留空，由主控在读取能力池时自动从集群内任意在线主机的同家族 CLI 克隆填充（纯桌面机零手抄即可对齐最新探测结果，已上报 / 显式配置的 `models` 绝不覆盖）；目录、预览、计划合成与 `GET /local/state` 的 `hosts` 主机清单共用同一份借用后的能力池，面板主机卡与实际选型看到的一致。`host.hello` 一次完成上线报到、可用模型清单汇总、断线任务核对、版本软提醒检查和同步包差异对比。被 `worker.yaml` 的 `disabled_harnesses` 屏蔽、或未配置 `cmd` 的入口不探测、不上报；本机未安装的内置默认 CLI 模板亦直接跳过不上报（仅保留显式覆盖但命令缺失的入口），避免纯桌面机 / 走查机产生「未就绪」噪声。

### 4.3 三类执行驱动与模型探测规范

1. **标准 ACP 驱动（CLI 主力通用通道，`internal/worker/acp.go`）**
   - **内置默认工具与命令**：
     - `zcode-cli`：默认命令 **`z-cli acp`**。**严禁默认调用裸 `zcode`**（实测 Linux 上 `/usr/bin/zcode` 为 Electron 桌面 GUI，不是命令行 ACP 入口）。
     - `agy-cli`：`agy acp --sandbox`
     - `codebuddy`：`codebuddy --acp`
     - `dsh`：`dsh --profile acp`
     - 以后有新的 ACP 工具，在 `worker.yaml` 的 `overrides.agent_templates` 加一行命令即可直接用，无需改 Go 代码。
   - **自动探测支持的模型与思考档位**：工作机启动或在收到 `capabilities.probe` 时，在后台异步协程发起短生命周期 ACP stdio 会话：`initialize` → `session/new` → 逐模型调用 `session/set_config_option` 读取各自真实的 `thought_level` / `reasoning` 列表与 `default_reasoning`（**不再把默认模型的档位广播给全工具**；切入后不再暴露推理选项的固定推理模型如 `gemini-pro-orchestrator-neon` 记为空列表，运行时跳过档位下发直接执行）→ 立刻关闭探测会话并缓存，绝不阻塞 WebSocket 心跳。
   - **会话执行与结束判定**：互斥写入，单帧上限 4 MiB，stderr 独立排空并脱敏，工具调用摘要与增量正文（严禁思维链）实时流式写入并发安全的 `output.log` 并随周期刷盘。按 `model → reasoning/thought_level → mode(read-only / workspace-write)` 顺序下发并校验回读值；`session/prompt` 仅在收到 `end_turn` 时算正常结束（截断、拒答、缺失或未知停止原因一律判失败；`stopReason: "cancelled"` 仅在真实存在 `.cancel` 人工取消信号时才记 `cancelled` / `"用户取消任务"`，服务端自行中止一律记 `failed` / `tool_error` 并附最后活动与 `_meta` 错误说明）；解析最终结果后将退出码与 `event` 对齐（`needs_input → 42`，`failed → 1`）以免状态推导误判，`Verdict()` 匹配时忽略大小写；取消或超时发单次 `session/cancel` 并宽限 30 秒，未确认进程退出前保持 `unknown + termination_pending`。
   - **非交互权限治理（`acpSessionState.permission`）**：派单全程无人值守，`session/request_permission` 一律由驱动按阶段权限策略即时应答，绝不把授权请求转成 `waiting_input` 空等：
     - **会话与状态边界**：仅当前会话（`sessionId` 一致）且未处于取消、已拒绝或回放状态的请求才会被评估，其余一律回 `cancelled`。
     - **`toolCallId` 元数据关联**：部分工具（如 CodeBuddy 的 `Bash`）在授权请求里省略 `kind` / `title` / `rawInput`。驱动缓存 `session/update` 中 `tool_call` / `tool_call_update` 的元数据（按 `codebuddy.ai/toolName`、`toolName`、`tool_name`、`name` 依次提取真实工具名），授权时按 `toolCallId` 合并，才能识别真实工具类别与命令原文（`codebuddy` / `agy` / `z-cli` / `dsh` 均走同一条关联路径）。
     - **只读阶段双层防护（Linux 优先 `bwrap` + 回退静态白名单）**：
       - **异步探测与缓存**：每个工作机 daemon 启动后在后台异步执行一次 `bwrap --ro-bind / / --dev /dev --proc /proc -- true` 探测并永久缓存结果（可用时 `host.hello.capabilities` 上报 `bwrap_ro`），绝不阻塞握手，也不在每次派单时重复探活。
       - **外层 `bwrap` 内核只读沙箱（`internal/worker/sandbox_bwrap.go`）**：仅对自身缺少 OS 级只读沙箱的 ACP 工具（`codebuddy`、`zcode-cli` 与自定义 ACP；`codex-cli`、`dsh`、`agy-cli` 沿用各自原生沙箱）启用。采用「根只读 + 最小可写白名单（`/tmp`、`/var/tmp`、本次派单隔离目录及目标工具自身状态/缓存目录）+ **末尾强制 `--ro-bind <projectDir>`**」并注入 `PYTHONDONTWRITEBYTECODE=1` / 隔离缓存目录。`bwrap` 生效时 ACP 权限层仍拒绝 `edit`/`write`/`delete`/`move`、显式写工具名（含非只读 `dist_openspec`）与高危命令，其余只读命令与脚本（含 `for`/`if`/`while`、`python3` 探针、`uv` 检查等）直接 `allow_once`，项目写入由内核直接返回 `EROFS`；实际生效隔离模式写入可选字段 `ACPRunMeta.sandbox`（`bwrap` / `whitelist-fallback` / `native`）。
       - **回退静态白名单（`internal/worker/acp_shell.go`）**：非 Linux 或 `bwrap` 不可用时绝不退化为无隔离裸跑，自动回退至只读工具表与引号感知 POSIX 子集解析器（支持单/双引号、转义、`#` 注释、管道 `|`、`&&`、`||`、`;` 与换行分段，放行 `2>&1`、`1>&2`、`2>/dev/null`、`>/dev/null`、`1>/dev/null`、`&>/dev/null` 与 `< <file>`，严拒命令替换、进程替换、子 shell、代码块、裸后台 `&`、heredoc、输出写重定向与未闭合引号；跨段校验 `cd` / `git -C` 不越出项目目录，前置 env 仅允许无害展示/本地化键，递归解包 `command`/`time`/`timeout`/`xargs`，覆盖 `git` 只读子命令、只读文件/文本/系统查询工具、只读静态检查与纯版本查询）。
     - **可写阶段高危拦截**：`edit` / `write` / `execute` / `other` / `delete` / `move` 等写入与执行请求按阶段策略放行，并经同一解析器逐段检查实际命令与参数（解析失败回退保守子串匹配），精准拦截 `sudo`/`su`/`doas`/`shutdown`/`reboot`/`mkfs`/`fdisk`/`parted`、`git commit`/`push`、`rm` 递归强制删根或家目录、`dd if=`、`chmod -R 777 /` 等高危命令，避免误杀 `rg "git push"` 等只读检索（验收前的正式提交只能由人在拍板卡授权）。
     - **只回 `allow_once`**：放行时只选 `allow_once`。`allow_always` 是会话级持久授权，工具随后对同类调用不再询问，会绕过上述逐次白名单与高危核对，因此仅提供 `allow_always` 的请求一律回 `cancelled`（实测 CodeBuddy、z-cli 提供放行选项时必带 `allow_once`）。
     - **`reject_once` 优先于 `cancelled`**：`cancelled` 会让整单立即以 `needs_input` 收尾，是 CodeBuddy 只读任务卡在等待输入的根因。非白名单请求优先回 `reject_once`，让模型自行改用合规方式（如改调只读工具），累计拒绝超过 3 次仍无合规路径时才回 `cancelled` 并以 `needs_input` 收尾。
   - **跨 Harness 模式适配（`resolveACPMode`）**：各工具 `mode` 配置项的取值互不相同，硬编码单一字符串会直接失败。驱动按 `session/new` 返回的真实 `configOptions` 动态协商：只读任务依次尝试 `plan` → `read-only` / `readonly` → `dontAsk`；可写任务按工具族择优（`agy`：`accept-edits` → `auto` → `default`；`z-cli` / `zcode-cli`：`build` → `edit` → `guarded`；`codebuddy`：`acceptEdits` → `auto` → `dontAsk`；其它 ACP 工具：`auto` → `accept-edits` → `acceptEdits` → `build` → `edit` → `default`）；显式指定的模式在候选内时优先采用；`dsh` 运行时不经此协商设置 `mode`（沿用其 ACP 权限补丁）。

2. **Codex 专用驱动（`internal/worker/codex.go`）**
   - **自动探测模型与思考档位**：启动用完即关的 `codex app-server`，调用 `model/list` 提取 `id`、`isDefault` 和 `supportedReasoningEfforts` 缓存上报。
   - **会话执行**：`codex exec --json --cd {{project_dir}} --sandbox workspace-write -`（只读岗位用 `--sandbox read-only`；续接用 `codex exec resume --json {{session_id}} -`），通过 `-c model=...` 与 `-c model_reasoning_effort=...` 精确指定模型与思考档位。

3. **双层 CUA 桌面驱动（`internal/worker/cua_desktop.go` + `dist-cua-igniter`）**
   - **适用工具**：`antigravity-app`、`chatgpt-desktop`、`zcode-desktop`。它们和命令行工具平起平坐参与工作流选模，都能在每一步按需指定模型和思考档位。
   - **外层“手脚”（`dist-cua-igniter`）**：通过 `tool-cua-ignite` 以低推理档位（`agentOptions.reasoningEffort: "low"`，不硬编码模型）运行，隔离无关工具（仅开放 `dist_cua_tools` / `dist_cua_call` / `dist_cua_report`），通过目标机 `/mcp/cua?dispatch_id=...`（`dist_cua_tools` 自动压缩冗余 schema 并附带 `permission_mode` / `workspace_mode`）做 6 步快活：
     1. 激活目标桌面软件；若 `list_windows` 返回 0 个窗口或 Wayland 下仅返回空壳框架（≤15 元素且无截图），立即调用 `launch_app({name})` 通过 D-Bus 唤起完整窗口（绝不借用浏览器/终端绕路）；`app_default` / `zero_spoiler` 或无项目目录的走查直接使用软件自身的无项目会话或默认工作区（不强求新建项目或绑定目录），严禁干扰已有会话与定时任务；
     2. 新开干净对话（支持无痕/临时对话优先无痕；不支持则在零历史新会话启动；无法确认隔离直接报 `failed` 退出）；
     3. **切换无交互权限模式（必做）**：将本会话权限/审批模式切为 `autonomous`（无交互完全访问/自主模式，如 ZCode 须选「完全访问」并确认风险框、Antigravity 自动批准；Wayland 下 AT-SPI 菜单点不动时改用桌面坐标点击）并回读确认；找不到或切不到直接报 `failed` 退出，严禁停留在「变更前确认」发送导致卡死；
     4. **在桌面软件界面里点选切换成派单指定的 `model` 与 `reasoning_level`**（找不到目标模型或档位如实报 `failed` 退出，绝不拿默认模型凑合冒充）；
     5. 调用 `dist_set_clipboard(prompt)`（Worker 网关优先代理至上游 `cua-driver` `clipboard_write` / `clipboard_read`，失败再回退 `mygo.Clipboard`）写入任务指令（含 `dispatch_id`、本机 Hook 回调地址或 `.done` 完成标记文件路径与要求），聚焦输入框粘贴并发送；
     6. **首步防卡死短检（严格 15–20 秒）**：确认桌面软件已经开始响应且未弹出权限确认、登录或报错弹窗后，回报 `started`（Worker 以 `started` 时刻重置桌面超时起点与 `deadline_at`；超时后迟到的 `completed` 回调正文仍追加归档至 `output.log` 供 `dist_logs` 读取）并**立刻退出释放**，绝不傻等整轮轮询。
   - **桌面走查免建项目目录与无误报**：直接派发桌面/走查角色未显式传 `host_id` 时保留空值交路由自动选在线桌面机（`zero_spoiler` 优先 `walkthrough` 机，离线自动回落 `control-local`）；`zero_spoiler` 桌面走查免除 `~/projects/<rel_path>` 目录强校验并跳过 `baseline_commit` / `candidate_tree_hash` Git 校验；桌面 `hook` 任务跳过 `no_progress` 提醒。
   - **里层“大脑”（桌面软件自己）**：按照切好的模型和思考档位，优先使用**桌面软件自带的浏览器和电脑操作能力**完成任务；做完后回调本机免鉴权 `POST http://127.0.0.1:7710/internal/hook`（不支持主动调 HTTP 的软件按 `completion_mode: "file_sentinel"` 写 `~/.dist-agent/runs/<dispatch_id>.done` 文件回收）。
   - **托盘人工避让与防抢屏**：工作机托盘开启「暂停 CUA / 人工接管」后，`/mcp/cua` 立即返回 JSON-RPC 错误 `-32002: PAUSED_BY_HUMAN`；桌面防抢屏锁确保同一台桌面电脑同一时刻只跑一个桌面任务。

### 4.4 `task.dispatch` 与 `task.event` 核心字段

```json
{
  "dispatch_id": "dsp_20261226_001",
  "task_id": "tsk_report",
  "workflow_id": "wf_20261226_01",
  "stage_id": "execute",
  "title": "整理调研报告并校对数据",
  "host_id": "linux-main",
  "owner_session_id": "main_sess_abc",
  "project_id": "start-a",
  "project_rel_path": "start-a",
  "mode": "background",
  "role": "implementer",
  "execution": {
    "harness": "zcode-cli",
    "driver": "acp",
    "surface": "cli",
    "runtime": "acp",
    "transport": "acp",
    "preset": "balanced-mix",
    "model": "glm",
    "model_id": "glm-5.4",
    "reasoning": "high",
    "isolation": "standard",
    "loadout": {
      "persona": "implementer",
      "inject_skills": [],
      "enable_mcps": [],
      "mcp_specs": {},
      "block_native": [],
      "isolation": "standard"
    }
  },
  "session_mode": "new",
  "timeout_sec": 3600,
  "vcs_and_scope": {
    "baseline_commit": "a1b2c3d4",
    "candidate_tree_hash": null,
    "allowed_write_paths": ["docs/**", "data/**"],
    "read_only": false
  },
  "payload": {
    "prompt": "...",
    "completion_mode": "process_exit"
  }
}
```
> 桌面软件派单（`mode: "desktop"`）使用完全相同的 `execution`（指定里层桌面工具的 `harness`/`model_id`/`reasoning`）与 `loadout` 结构；`session_mode` 仅取 `new` / `new_clean` / `resume`。流程派发时，连续两个 `standard` 隔离的 CLI 阶段若落在同一主机 / 工具 / 模型、前序阶段 `done` 且留有会话编号、本阶段为首次派单且目标入口声明支持续接，底座自动改为 `resume` 复用上一会话（`independent_ro` / `zero_spoiler`、跨机、换模、重试、返工与冷接手一律新开会话）。

`task.event` 上行回报包含：`dispatch_id`、`event`（`accepted` / `started` / `needs_input` / `paused` / `completed` / `failed` / `cancelled`）、`session_id`、`summary`（UTF-8 安全截断至 16 KiB）、`structured_result`（含 `verdict` 与可选 `tests: {total, passed, failed}`）、`changed_files`（基准全量改动）、`task_changed_files` 与 `task_changed_files_known`（本单增量改动）、`new_tree_hash`（Git 树哈希或非 Git 目录 `sha256:<hex>` 清单指纹）、`evidence_paths`、`evidence_error`、`log_url`、`error_category`（失败时强制归类为 `quota_exceeded` | `tool_error` | `network_error` | `runtime_crash` | `business_or_test_failed`）、`facts`。

---

## 5. 配置文件 YAML 规范与极简存储

配置文件放很久才改一次的拓扑、密钥、默认配对和模板；天天变的切预设、改单步模型都留给侧边栏下拉框。

### 5.1 `worker.yaml`（工作机，仅 3 行必填）
```yaml
host_id: "linux-main"
control_ws_url: "ws://192.168.1.10:7700/v1/ws"
auth_token: "replace-with-strong-lan-token"

# 以下全部可选
# http_listen: "0.0.0.0:7710"
# projects_root: "~/projects"
# max_code_processes: 2
# cua_enabled: false
# disabled_harnesses: ["dsh"]       # 屏蔽本机不用的工具（按规范化名匹配，z-cli 与 zcode-cli 视为同一入口）：不探测、不上报、不派单
# overrides:
#   agent_templates:
#     my-acp-cli:
#       driver: acp
#       cmd: ["my-cli", "acp"]
#   desktop_apps:                  # 纯可选例外覆盖：内置桌面应用默认自动探测安装状态并复用同家族 CLI 的模型，通常无需配置
#     zcode-desktop:
#       display_name: "ZCode Desktop"
#       models:
#         - id: "glm-5"
#           label: "GLM-5"
#           reasoning_levels: ["low", "medium", "high"]
```
> 主控内置的 `control-local` 工作机与远端 `worker` 走完全一致的桌面应用探测与模型复用逻辑；它可选读取 `~/.dist-agent/control-local/worker.yaml`，但只取 `cua_enabled` / `disabled_harnesses` / `overrides` / `max_code_processes` 四项，`host_id`、`auth_token`、`http_listen`（固定 `127.0.0.1:7710`）与 `projects_root` 一律由主控强制指定，文件不存在时沿用零配置默认值。

### 5.2 `control.yaml`（主控全局配置）
```yaml
projects_root: "~/projects"
control_listen: "0.0.0.0:7700"
local_api: "127.0.0.1:7701"
auth_token: "replace-with-strong-lan-token"
default_primary_host: "linux-main"
default_mcp_backend: "serena"         # serena | desktop-commander | none
no_progress_min: 10
sync_cron: "0 9,21 * * *"             # 每天 2 次差异定时同步；空串关闭

# 外层 CUA 点火小助手固定使用的高性价比视觉小模型，与里层桌面软件本身选用的模型互不干扰
cua_operator:
  model: "vision-fast"
  provider: "example-provider"
  max_steps: 12

hosts:
  control-local:
    display_name: "主控本机"
  linux-main:
    display_name: "Linux 主工作机"
    sync_bundle: "dev"
  win-dev:
    display_name: "Windows 工作机"
    sync_bundle: "dev"
  mac-walk:
    display_name: "macOS 桌面体验机"
    sync_bundle: "walkthrough"
```

### 5.3 `projects.yaml`（可选例外项目覆盖）
```yaml
projects:
  - id: demo-b
    rel_path: apps/demo-b
    primary_host: win-dev
    mcp_backend: desktop-commander
    references:
      - project: shared-spec
        access: read
        paths: ["docs/**"]
        roles: ["orchestrator", "analyst", "planner"]
```
大多数按默认约定（放在 `default_primary_host` 的 `~/projects/<id>`，或者在主控本机 `control-local` 上直接运行）的项目都不用在这里登记；`project_id` 须匹配 `^[A-Za-z0-9][A-Za-z0-9_-]{0,24}$`。禁止在配置中耦合 `hindsight_bank` 等外部记忆字段。

### 5.4 `agents.yaml`（模型首选工具配对、默认模型预设、按需挂载 MCP 与岗位角色）
> 各工具到底有哪些可用模型和思考档位，全部由工作机自动探测报上来，不用在配置文件里按主机手抄穷举。`agents.yaml` 只管四件事：**① 哪个模型家族默认配哪个工具；② 几套常用的默认模型预设；③ 按需挂载的 MCP 定义；④ 各岗位角色的纪律、权限边界与装备。**顶层仅支持 `model_routing` / `presets` / `mcps` / `roles` 四个键。

```yaml
# 1. 模型家族 → 当前首选工具载体配对（哪天出更好的工具改一行即可全局生效）
#    只按模型族配置：同一族的具体模型都走这里的 CLI / 桌面端；个别岗位确实要换工具时，在下方预设槽位里写 harness 覆盖。
model_routing:
  gpt:
    cli: codex-cli
    desktop: chatgpt-desktop
  gemini:
    cli: agy-cli
    desktop: antigravity-app
  glm:
    cli: zcode-cli
    desktop: zcode-desktop
  deepseek:
    cli: codebuddy

# 2. 默认模型预设（按 5 类通用岗位类型配置：plan / interactive / execute / review / walkthrough）
#    每个槽位写明族内具体 model 与思考档位；
#    思考档位该模型不支持时引擎会就近对齐并在计划卡里说明。model 取自工作机探测到的真实模型 ID（不区分大小写，可省略账号前缀）。
#    可选 harness：只给这个岗位换工具（如让执行岗改走 dsh）；不写则按上面 model_routing 的家族路由。
#    同时兼容别名 design(=plan)、ui_interactive(=interactive)、implement(=execute)；只写 model_family 不写 model 时族内型号取该工具探测到的默认 / 首个型号（建议写明具体型号）。
presets:
  balanced-mix:
    label: "日常混编（Gemini 出方案 + GLM 动手做 + DeepSeek 审查）"
    slots:
      plan:        { model_family: gemini, model: gemini-helium, reasoning: high }
      interactive: { model_family: gemini, model: gemini-helium, reasoning: high }
      execute:     { model_family: glm, model: glm-5.4, reasoning: high }
      review:      { model_family: deepseek, model: deepseek-v4.1-flash, reasoning: max }
      walkthrough: { model_family: gpt, model: gpt-6.3-astra, reasoning: medium }

  gpt-prime:
    label: "GPT 满血期（全岗位主力）"
    default: { model_family: gpt, model: gpt-6.3-astra, reasoning: xhigh }

  gemini-all:
    label: "全 Gemini（额度充裕）"
    default: { model_family: gemini, model: gemini-helium, reasoning: high }

# 3. 按需挂载的 MCP 定义（平时不启动；仅在角色显式声明 enable_mcps 时随派单在会话内临时挂载，用完即撤）
#    transport 支持 stdio（必须给 cmd）/ streamable-http 与 sse（必须给 url）；env 与 headers 的取值在面板与日志里一律脱敏
mcps:
  playwright:
    transport: stdio
    cmd: ["npx", "-y", "@playwright/mcp@latest"]
  db-inspector:
    transport: stdio
    cmd: ["mcp-db-inspector"]

# 4. 岗位角色定义（只描述岗位类型、权限边界、偏好主机与环境装备包，不写死具体模型）
#    preferred_host：岗位偏好主机（在线且具备目标运行面所需工具/模型时优先使用，否则告警并回退自动选机）
#    allowed_write_paths：受限写入白名单（项目内相对路径或 glob）；非只读角色留空不限制，read_only 角色自动忽略
roles:
  analyst:
    label: "需求分析者"
    archetype: plan
    surface: cli
    read_only: true
    timeout_sec: 1200
    persona: "analyst"

  designer:
    label: "方案设计者"
    archetype: plan
    surface: cli
    read_only: false                # 受限可写：允许撰写完整设计文档与提案，禁止改动业务源码
    allowed_write_paths: ["docs/**", "openspec/**", "tmp/**"]
    timeout_sec: 1800
    persona: "designer"

  ui_designer:
    label: "界面与交互者"
    archetype: interactive
    surface: desktop
    timeout_sec: 2400
    persona: "ui-designer"

  implementer:
    label: "执行者"
    archetype: execute
    surface: cli
    timeout_sec: 3600
    persona: "implementer"

  reviewer:
    label: "独立检查者"
    archetype: review
    surface: cli
    read_only: true
    isolation: independent_ro     # 全新只读独立对话，允许看完整方案和改动差异
    timeout_sec: 1800
    persona: "reviewer"

  walkthrough_verifier:
    label: "独立试用 / 读者盲测者"
    archetype: walkthrough
    surface: desktop
    read_only: true
    isolation: zero_spoiler       # 全新零剧透盲测对话，屏蔽内部草稿/源码/外部记忆
    block_native: ["repo-context", "memory"]
    timeout_sec: 1800
    persona: "walkthrough"
```

### 5.5 `workflows.yaml`（不绑模型的流程模板）
```yaml
workflows:
  l1-quick:
    label: "L1 轻量直通"
    max_fix_rounds: 1
    stages:
      - id: execute
        label: "执行与局部核对"
        role: implementer

  l2-standard:
    label: "L2 标准协作"
    max_fix_rounds: 2
    stages:
      - id: analyze
        label: "拆解要求"
        role: analyst
      - id: design
        label: "出方案"
        role: designer
      - id: execute
        label: "动手执行与自查"
        role: implementer
        freeze_tree: true
        smoke_check: true
      - id: review
        label: "独立检查"
        role: reviewer
      - id: accept
        label: "最终验收"
        human_gate: accept

  l3-full:
    label: "L3 深度复杂协作"
    max_fix_rounds: 2
    stages:
      - id: analyze
        label: "需求与边界"
        role: analyst
      - id: outline
        label: "概要方向"
        role: designer
        human_gate: direction
      - id: ui_design
        label: "界面或版式原型"
        role: ui_designer
        optional_when: ui_changed
        human_gate: ui_confirm
      - id: detail_design
        label: "详细方案"
        role: designer
        human_gate: freeze_approve
      - id: execute
        label: "核心样板与分段执行"
        role: implementer
        freeze_tree: true
        smoke_check: true
      - id: review
        label: "独立检查"
        role: reviewer
        parallel_group: verify
      - id: walkthrough
        label: "独立试用 / 读者盲测"
        role: walkthrough_verifier
        parallel_group: verify
      - id: accept
        label: "最终验收"
        human_gate: accept
```

### 5.6 零 SQLite 极简存储与自动清理
- **主控 `control`**：在线主机表、在途任务表、自动探测模型缓存和最近 200 条事件流全都放在内存里（重启后靠各工作机重连 `host.hello` 自动恢复）；`~/.dist-agent/state.json` 只记 `active_preset` 等轻量偏好；流程台账存于 `~/.dist-agent/workflows/`（结案后移入 `workflows/archive/`）。
- **工作机 `worker`**：派单先原子落盘 `~/.dist-agent/runs/<dispatch_id>.json`（防重和断线核对），再通过内部 `_run` 脱离进程树拉起（Linux `systemd-run --user`、macOS `launchctl submit`、Windows 分离进程）；`output.log` 满 64 MiB 轮转为单份 `output.log.1`；结案后移入 `runs/archive/`。
- **阶段完整报告**：阶段收齐执行事实时，主控把非空 `summary` 完整写入 `~/.dist-agent/workflows/<workflow_id>/artifacts/<stage_id>-report.md`（目录 `0700`、文件 `0600`，写入前校验标识防路径穿越），阶段记录 `artifact_path` 与 `session_id`；流程归档时 `artifacts/` 目录一并移入 `workflows/archive/<workflow_id>/`，与归档台账同受 30 条 / 7 天裁剪（被裁剪流程的报告目录一并删除，不留孤儿目录）。
- **强制自动清理**：工作机的 `runs/archive/` 与主控的 `workflows/archive/`（含其中的阶段报告目录）都在每次结案和启动时自动清理，**最多保留 30 条且最长不超过 7 天**，不留垃圾堆积。

---

## 6. 环境装配三原则与全局零污染同步（`internal/worker/assembler.go`）

### 6.1 三路同步（绝不碰工作机原生用户目录）
- 主控维护 `~/.dist-agent/global-sync/`（发给 `dev` 组：个人通用 Skill 如 `clear-expression`、角色人设模板、按需 MCP 元数据）和 `~/.dist-agent/walkthrough-sync/`（发给 `walkthrough` 组：只放极简中文语言偏好 `AGENTS.md`，绝不放内部项目信息）。
- 同步方式：主控主动推 `/local/sync` + 上线时对比 `host.hello.sync_hash` 差异自动拉取 + `sync_cron` 定时检查差异。
- 工作机校验 `SHA-256` 后只解包到 `~/.dist-agent/synced/<bundle>/`，**绝不覆盖**本机原有的 `~/.codex`、`~/.gemini`、`~/.dsh`、`~/.agents` 或业务项目目录。

### 6.2 环境装配三原则

1. **工具自带默认能用**：保留每个工具原本的登录态、自带 Skills 和轻量工具，日常不乱关。
2. **防剧透按需屏蔽**：做独立检查（`independent_ro`）时锁定只读；做独立试用/盲测（`zero_spoiler`）时，按工具能力把会透底的内部草稿、项目上下文、参考工具和外部记忆屏蔽掉（例如 AGY CLI 传入 `--include-default-customizations=false`、Codex 隔离 `CODEX_HOME`、桌面端强制开无痕/临时新对话）。如果某个工具不支持要求的严格隔离，**老实报错拒绝派单**，绝不假装已经隔离。
3. **个人全局 Skill 集中分发注入 + 按需 MCP 用完就撤**：把主控同步下来的个人全局 Skill 和角色人设按次注进这次对话；`mcps` 里定义的服务平时不启动，只在角色声明了 `enable_mcps` 的那一步会话期间按随派单下发的 `mcp_specs` 临时拉起挂载（stdio 本地进程或 streamable-http / sse 远程服务），任务一结束立刻释放。

| 装配原则 | 标准 ACP 驱动（AGY / ZCode / CodeBuddy / DSH） | Codex 专用驱动 | 双层 CUA 桌面驱动 |
|---|---|---|---|
| **① 工具自带默认能用** | 继承工具原生 Skills 与轻量常驻 MCP | 继承工作机原生登录态（`auth.json`）与原生轻量工具 | 保留桌面软件自带浏览器与原生界面能力 |
| **② 防剧透按需屏蔽** | `independent_ro` 锁只读模式；`zero_spoiler` 禁止挂项目上下文与参考工具，AGY 传入 `--include-default-customizations=false` 并注入隔离规则（不支持的组合直接报错拒绝） | 隔离 `CODEX_HOME=runtime/runs/<id>/codex/`（软链 `auth.json` 与 `sessions/`）；`zero_spoiler` 禁用项目信任、外部记忆与 Hook | `zero_spoiler` 由外层强制开无痕/临时新对话，不贴入源码或内部讨论，并要求屏蔽外部记忆 |
| **③ 全局 Skill 注入与按需 MCP 临时挂载** | 通过 `session/new` 注入人设和托管全局 `SKILL.md`；仅对声明 `enable_mcps` 的任务在 `session/new.mcpServers` 临时挂载对应 MCP（规格来自派单的 `mcp_specs`），会话结束立刻撤掉（DSH ACP 经 `--patch` 动态注入） | 在隔离 `CODEX_HOME` 下按次生成 `AGENTS.md`、`skills/` 软链与含按需 `mcps` 的 `config.toml`，进程结束即释放 | 通过点火提示词带上角色人设与精简中文规范 |

---

## 7. 计划合成、流程护航引擎与三层配合

### 7.1 计划合成、三级覆盖、思考档位智能对齐与动态升级（`internal/control/planner.go`）
给定 `(project_id, template, prompt, verbal_overrides, escalate_from)`：
1. 读取项目 `primary_host` 和 `workflows.yaml[template]` 的阶段列表（未触发 `optional_when` 的可选阶段自动跳过并写明理由）；
2. 提取每个阶段所属的岗位类型 `archetype`（兼容别名归一：`design → plan`、`ui_interactive → interactive`、`implement → execute`）以及运行形态 `surface`（`cli` | `desktop`）；
3. 按**三级覆盖顺序**决定每一步用谁：
   - ① **`active_preset`**：先看当前默认模型预设（匹配 `slots[archetype]`，没有则取 `default`）；
   - ② **口头要求 `verbal_overrides`**：再叠加上你刚才嘴上提的要求（比如“这次全用 GLM”或“检查那步换 DeepSeek”）；
   - ③ **单步下拉微调 `node_overrides`**：最后尊重你在侧边栏计划卡片里点下拉框改过的单步选择；
4. 若某步没直接指定具体工具 `harness`，先按 `agents.yaml.model_routing[family][surface]` 取家族默认载体，家族没有路由时取能力池里第一个提供该模型的工具；载体来自路由而该工具没有这个模型（或不可用）时，自动改用能力池里确实提供该模型的其它工具，显式指定的工具（岗位槽位 `harness` 覆盖 / 口头要求 / 单步微调）不替换。载体配对只按模型族配置，不按具体模型细分；同一模型在不同工具下的 ID 可能带账号前缀或大小写不同，按「URL 解码 + 去前缀 + 小写」归一化比对（`defaults.CanonicalModelKey`），ID 对不上再按展示名兜底；
5. 阶段执行主机按**「单步显式覆写 > 岗位 `preferred_host` > 自动策略」**解析：显式指定的 `host_id`（请求、`update-node` 或冷接手）永远优先；岗位配置了 `preferred_host` 且该主机在线、具备目标运行面所需的工具/模型时直接使用，否则在阶段上写明告警（离线 / 缺少能力）并列出满足目标的候选主机后回退自动策略；自动策略按运行面选机——`cli` 阶段优先项目 `primary_host`（找不到目标工具/模型再按稳定顺序跨在线主机查找），`desktop` 且 `zero_spoiler` 的阶段优先 `sync_bundle == walkthrough` 的在线桌面主机（如 macOS 盲测机），其余桌面阶段优先主控本机 `control-local`、其次非 walkthrough 的在线桌面主机、最后才回退到盲测机。预览（`POST /local/workflow/preview`）与计划合成共用同一套解析；
6. 到目标工作机上报的 `harnesses` 实时能力池里核对模型和思考档位（桌面应用模型清单为空时已先借用集群内同家族 CLI 的探测结果）：
   - **思考档位智能就近对齐**：如果预设或口头指定了某个档位（如 `xhigh`），但目标模型只支持 `["low", "medium", "high"]` 或 `["low", "high", "max"]`，引擎按档位高低序列自动向最接近的可用档位对齐（如 `xhigh → high`），并在计划卡里标出对齐说明，不会因为档位名差一格就报错卡死；
   - **口头全选某模型但某个桌面步没有对应桌面工具**：同样不卡死，在生成的计划表草案里标出提示并列出本步可用候选，方便你确认前一键点选切换。
7. **动态升级（`escalate_from`）**：主控判断当前 `L1` 任务比预想复杂、需要升到 `L2` 或 `L3` 时，把原任务的基准内容编号、已动文件路径和前面查清的事实摘要直接带入新流程，原 `L1` 标记为 `escalated` 并链接到新 `workflow_id`。

### 7.2 运行时三层配合与状态流转（`internal/control/scheduler.go`）

干活时由**底座程序自动接力 + 主控总管判断处理 + 4 类真正需要你拍板的关口**三层配合：

```text
plan_draft  ──(你点头确认计划表，或 L1 小事直接开跑)──►  running
  running:
    ├─ 底座自动按序派发 auto 阶段（上一步正常完成且 verdict=pass，毫秒级自动派下一步）
    ├─ 写阶段完成且 freeze_tree=true ─► 自动定格内容编号（Git 树哈希或普通目录文件清单指纹）并查越界
    ├─ smoke_check=true ─► 冒烟初检没过 ─► 直接内部打回 execute 自修（不惊动总管和人）
    ├─ 遇到桌面步骤（surface=desktop）─► 锁住该机桌面并生成点火指令 ─► 发出 needs_ignition 事件
    │     └─► 唤醒主控会话调用 cua_ignite（外层视觉小模型选模点火后立刻退出，等 Hook / .done 回收）
    ├─ 命中 parallel_group ─► 同时派发组内全部检查任务 ─► 等全部子路都跑完收齐再一起看
    │     ├─ 全部 pass ─► 若下一步是 accept 验收关口，直接推入 waiting_user(accept)
    │     └─ 任一没过 ─► 置为 waiting_triage，一次性发事件叫醒主控总管
    ├─ 命中 human_gate (direction / ui_confirm / freeze_approve / accept) ─► waiting_user（亮出拍板卡）
    ├─ 遇到 error_category == quota_exceeded 且没有自动备用 ─► waiting_user(quota_exhausted)
    └─ 主控总管先看看是什么问题，调用 POST /local/workflow/triage：
          ├─ auto_fix（没破边界的普通毛病 且 fix_round < max_fix_rounds）─► fix_round++ ─► 集中改完重新定格与复查
          ├─ dispute ─► 派争议复核角色中立核对双方证据，结论回流 waiting_triage
          ├─ ask_user（需要人做取舍 / 超出边界 / 识别出连续理解偏差或架构漂移等能力错配 / fix_round >= 2 触发硬熔断）─► waiting_user
          ├─ takeover（额度用完、模型变笨或用户拍板中途换人，换新助手接着干）─► 见 7.3
          └─ ready_to_deliver ─► waiting_user(accept)
  waiting_user ──(你点验收通过)──► completed（自动归档并清理 tmp/，Git 项目按授权才正式提交）
```

**阶段报告与交接**：阶段收齐执行事实时把完整 `summary` 落盘为阶段报告并在阶段上记录 `artifact_path`（见 5.6）；下游常规阶段的派单提示词携带上游交接摘要（单阶段最多 8 KiB、总计最多 24 KiB，UTF-8 安全截断），并对上游的改动文件与完整报告附上路径提示，引导下游直接读取全文；`zero_spoiler` 绝不注入上游交接，`independent_ro` 保持全新独立只读对话、同样不带上游摘要与参考项目。**会话复用**：① 连续两个 `standard` 隔离的 CLI 阶段满足同主机 / 工具 / 模型、前序 `done` 且留有会话编号、本阶段首次派单且目标入口声明支持续接时自动 `resume`；② 同阶段 `auto_fix` / `reject` 返工时保留 `last_session_id` / `last_session_key`（`takeover` 显式清空），主机/工具/模型未变时自动续接原阶段会话——`independent_ro` 审查阶段首审保持 `new_clean` 与实现隔离，后续复审续接本流程上一轮审查者会话做增量复核（`zero_spoiler` 绝不续接）；③ 直接派单 `dist_dispatch` 对 `standard` 角色省略 `session_mode` 时自动复用同主会话/项目/角色/主机/工具/模型的已完成会话（`dist_status` 返回 `role_sessions` 摘要），显式传 `session_mode: "new"` 可新开无关会话；恢复已完成会话允许更新 `baseline_commit` / `candidate_tree_hash`。**回调去噪**：同一 `DecisionOwner` 自行 `approve` / `skip` / `ready_to_deliver` 不回弹重复通知；续接旧 `waiting_input` 派单的内部收尾 `cancelled` 与重连后陈旧桌面超时失败不再触发自动唤醒；启动恢复时已过期的桌面任务直接安静归档。**活跃任务自动续期与超时原地续接**：`runNoProgressWatch` 每 30 秒检查临近截止（剩余 ≤ 2 分钟）且近期仍有真实进展的后台任务，复用 `task.extend` 自动顺延 `+1800s`（最多 2 次）；若仍触达硬上限且 `termination_reason == "timeout"`，与 `smoke_check` 返修解耦处理（ACP 超时路径跳过 `session/close`），对非独立 CLI、留有 `session_id` 且入口支持续接的阶段自动以 `session_mode="resume"` 与精简续接提示原地承接原会话（默认 1 次），不可续接或达上限时直接进入 `waiting_triage`。**原派单未核对禁止重派**：工作机失联或超时后没有执行事实的派单只标记 `unknown` 并唤醒对账；结论为 `unknown` 且终态尚未写回台账时，`auto_fix` / `takeover` / 打回返工一律拒绝重派，终态写回后（即使任务记录已被裁剪）才允许换人接手。

**结论硬核对**：自动阶段必须同时满足 `completed`、摘要非空、`structured_result.verdict == "pass"`、无越界改动且内容编号没漂移；如果带有 `tests` 统计，必须 `failed == 0` 且（同时报了 `passed` 和 `total` 时）`passed == total`。任何一项对不上，底座一律拦下并交给 `waiting_triage`。独立审查除核对功能与测试外，须兼顾最小必要与分层边界检查（避免过度工程或跨层重复），涉及 UI 时须配合实机核验；主控若识别出能力错配或连续理解偏差，不必等满 2 轮熔断，应主动向用户汇报并交由用户决定是否中途 `takeover` 换人。

### 7.3 中途换人直接看现有成果接着干（`takeover`）
如果某个步骤做到一半额度耗尽，或者觉得这个模型越改越糊涂，**不做跨工具搬运旧聊天记录**：
1. 在侧边栏下拉框或通过 `POST /local/workflow/update-node` 给这一步换上新的 `(model, reasoning_level, harness, host_id)`；
2. 触发 `POST /local/workflow/triage`（`action: "takeover"`, `reset_mode: "continue_from_diff" | "reset_to_stage_base"`）；
3. 底座新开一个干净对话（`session_mode: "new"`）派发：
   - **只读岗位（拆解、方案、检查、盲测）**：拿着原始要求直接重跑一遍；
   - **写入岗位（执行）**：选 `continue_from_diff` 时，底座自动抓取当前目录相对本步开始前快照的改动清单和摘要（Git 用 `git status` + `git diff --stat`，普通目录用文件变更清单），连同原始目标和锁定方案交给新助手接着干；选 `reset_to_stage_base` 时，确认没并发冲突后回退到这一步开始前的快照重头干净地做。

---

## 8. 状态推导、双兼容内容编号、锚点/本机模式、代码 MCP 与统一升级

### 8.1 4 种主机状态 + 7 种任务状态推导
- **主机状态**：`offline` / `online` / `busy` / `unreachable`。一旦主机失联，立刻把上面所有 `running` 任务标记为 `unknown`（绝不直接当成 `failed`），等重连后对照 `host.hello.active_runs` 逐条用 `DeriveTaskState()` 还原真实状态。
- **任务状态优先级**：`unreachable && !terminal → unknown`；`cancelled → cancelled`；`failed / exit≠0,42 → failed`；`completed / exit=0 → completed`；`paused → paused`；`needs_input / exit=42 → waiting_input`；`accepted / alive / desktop waiting → running`；其余 `unknown`。

### 8.2 内容编号双兼容（Git 仓库 + 普通非 Git 文件夹，`internal/worker/git_freeze.go`）
为了同时支持写软件工程和调研报告、文档、表格、数据整理等非 Git 文件夹，内容定格兼容两套办法：

1. **Git 仓库模式**：
   - **定格**：把当前 Git index 拷到临时文件（没有就从空树起），用 `GIT_INDEX_FILE="$TMP_IDX" git add -A` 接 `git write-tree` 算出 `TREE_HASH`，写入 `refs/dist-agent/candidates/<id>` 防止被回收。验收前**绝不偷偷做 Git commit**。
   - **防漂移**：复验前重算 `CURRENT_HASH`，和预期的 `expected_tree_hash` 不一致立即拦下报错。
   - **越界核对**：`git diff --no-renames --name-only -z` 算出相对基准的全量改动和本单增量改动，用 `doublestar.Match` 对照 `allowed_write_paths`；只读任务动了文件或越界修改会打上 `out_of_scope_warning`。
   - **正式提交**：用户确认验收并明确授权提交后，核对分支与基准 `HEAD`，通过 `git commit-tree` 生成正式提交并原子更新分支引用，清理候选 ref。
2. **普通非 Git 文件夹模式（调研、写作、文档/表格目录等）**：
   - **定格**：扫描目标目录下所有有效普通文件（自动排除 `.git/` 和 `tmp/` 目录），按相对路径字典序计算每份文件的 SHA-256 与元信息，再汇总算出整份清单指纹 `sha256:<hex>` 作为内容编号。
   - **防漂移与越界核对**：复验前重新扫描对比指纹是否变化，并同样按相对路径变更清单结合 `doublestar.Match` 核对是否超出 `allowed_write_paths` 或违反 `read_only`；验收结案直接保存内容指纹与实测证据，不强迫用户建 Git 仓库。

### 8.3 远端只读锚点、主控本机 `control-local` 项目与代码 MCP 网关
- **远端跨机项目**：主控在本地 `~/projects/<rel_path>` 下只建一个无业务文件的轻量只读锚点（目录权限 `0555`、托管软链/说明文件 `0444`，仅 `tmp/` 为 `0700` 可写，用来挂会话和放临时文件；无活跃并发任务结案时自动清空 `tmp/`）。
- **主控本机 `control-local` 项目**：当工作目录就在主控自己这台电脑上（`primary_host == "control-local"`）时，**绝不把本机真实目录改成只读权限**，直接以真实目录挂载并调用内置本机 `control-local` 工作机跑完多模型协作流程（同样支持 Git 树哈希或普通目录指纹定格、防漂移和模型切换）。内置工作机与远端 `worker` 共用同一套桌面应用自动探测与模型复用逻辑，并可选读取 `~/.dist-agent/control-local/worker.yaml` 的 `cua_enabled` / `disabled_harnesses` / `overrides` / `max_code_processes`（身份、鉴权、监听地址与项目根目录由主控强制指定）。
- **工作机代码/文件 MCP 网关（`/mcp/code/{project_id}`）**：支持 `Streamable HTTP`，握手探活时不提前拉起 MCP 进程；默认每台工作机最多同时挂 2 个代码上游，闲置 3 分钟自动回收省内存；按 `read_tools` / `write_tools` / `deny_tools` 严格过滤，当阶段锁为 `read_only == true` 时调用写工具直接返回 `-32001`；原样透传上游错误码，不静默重试；目录里有 `openspec/` 时自动提供无 shell 的 `dist_openspec` 白名单工具。

### 8.4 三端 `mygo` 托盘与直接统一升级
- 托盘（`!headless`）基于 `assets/logo.svg` 显示 4 色状态角标（绿在线 / 蓝运行 / 黄暂停 / 红失联），提供「暂停 CUA / 人工接管」、「登录时自动启动」（维护各系统原生自启项：Linux systemd/XDG、macOS LaunchAgent、Windows Startup 快捷方式）、「打开日志目录」、「退出」。
- 统一升级：主控下发 `upgrade.trigger` 后，工作机加并发防重入锁 `upgrading`（不再置 `draining`、不再阻塞等待在途任务）→ 下载升级包校验 `SHA-256` 并核对候选程序版本号 → 原子替换重启（Unix 保留 `.prev` 备份 / macOS app 重签 / Windows `.old` 重命名后拉起新进程）。
- macOS 发布包必须预签名：app 内二进制每次重签（`codesign --force --deep --sign -`，标识 `com.dist-agent.worker`）对同一构建是确定性、幂等的，但「未签名 → 签名」会改变字节。发布者须先把构建产物放入 app 包（`Contents/MacOS/dist-agent`，并核对 `Resources/AppIcon.icns`、`plutil -lint`、`codesign --verify --deep --strict`）完成重签，再取出包内已签名二进制作为 `darwin-amd64` / `darwin-arm64` 发布包。否则工作机升级重签后 `binary_hash` 与发布包不一致，主控会把已是最新版的主机误判为「可升级」。

---

## 9. `dsh-dist-agent` 极薄插件与轻量侧边栏规范

### 9.1 胶水插件职责
- 主控聊天继续用 DSH 原生能力，不单独复制或魔改一套主控预设；插件仅额外附带 `presets/dist-cua-igniter.patch.yml`（`order: 99`，绑定 `control.yaml` 指定的固定高性价比视觉小模型 + `/mcp/cua` + 剪贴板工具）。
- 通过纯 Host 目录浏览器接管 `directoryFlow` 槽位，提供「本地目录｜跨机工作区」双 Tab 向导（选本机目录可按需要选择作为主控本机 `control-local` 项目协作或纯本地打开）。
- 严格区分会话作用域：只有当前 `cwd` 位于已挂接的协作项目（远端锚点或已登记的 `control-local` 项目）时，才注入协作提示词并开放 `dist_*` / `cua_ignite` / `mcp__remote-*`。
- 后台长轮询 `GET /local/events`（300ms 去抖），只在遇到 `needs_ignition`、`waiting_triage`、`waiting_user`、`unknown` 或 `finished` 时唤醒原主控会话；普通顺着走的 `auto` 阶段交接绝不打断或唤醒主控会话。
- 注册主会话工具：`dist_catalog`、`dist_hosts`、`dist_plan`、`dist_workflow`（仅 `approve` / `triage` / `close` 三个动作：转达人工关口决定、异常分诊与提前结案；阶段推进全部由底座自动完成）、`dist_dispatch`、`dist_wait`、`dist_status`、`dist_logs`、`dist_cancel`、`dist_list`、`dist_read`、`dist_search`、`dist_code_tools`、`dist_git_status`、`dist_freeze`、`dist_verify`、`dist_diff`、`dist_commit`、`cua_ignite`。

### 9.2 轻量侧边栏 UI
不常改的配置全留在 YAML 里，侧边栏不做重型四层 YAML 编辑工作台（没有原始 YAML 文本框，也不提供执行入口 / 工作流模板的图形编辑），只留每天顺手要用到的四个区域，按 `当前` / `总览` / `设置` 三个主 Tab 切换：

1. **顶部「默认模型预设」下拉框**（常驻）：品牌 Logo、连接状态圆点与刷新按钮在首行；预设下拉独占次行、弹性占满可用宽度（单行省略、悬浮看完整名称），一键切换当前默认模型阵容（调用 `POST /local/preset/active`，在 `日常混编` / `GPT 满血期` / `全 Gemini` 等预设间秒切），保存/切换后立即供新计划与 `设置` 页工作流预览使用。
2. **`当前` 页**（默认聚焦当前对话所属项目）：
   - **工作区上下文条**：项目名、主工作机（远端主机或 `control-local`）、只读开关、当前待验内容编号短指纹与一键清空 `tmp/`（已移除过重的「关联项目」菜单与基于正则的临时写授权拦截，跨项目或未登记运维目录直接按对话自然语言授权透传给主控）；
   - **当前会话工作流状态**：有活跃工作流时直接展示对应的 `WorkflowCard` + `WorkflowDecision`（模板/等级、状态、当前阶段进度与操作）；无活跃工作流时仅显示一行紧凑状态条（「当前会话未启用工作流」+「查看默认阵容」跳转 `设置` 页），不再在 `当前` 页并排展示 `L1 / L2 / L3` 模板切换 Tab；
   - **本会话 / 本工作区历史工作流**：`当前` 页严格按当前 scope 隔离历史工作流（`session` 范围仅展示属于本会话的流程，绝不混入同目录其他旧会话），仅在有记录时显示且默认折叠，不再使用「归档」术语；
   - **计划表与实时进度卡**：显示当前流程级别（如 `L2 标准协作` 或 `L1 → L2` 升级标志）；列出所有步骤，**每一步内嵌「模型」下拉框 + 「思考档位」联动下拉框**（选项全来自工作机自动探测到的真实清单，模型下拉按 `<optgroup label="主机 · 工具">` 分组、首选主机的分组排在最前，选中模型自动带出首选工具，也可展开微调工具与执行主机）；在开干前或中途换人时直接点选修改，不用手敲任何模型 ID；对齐提示仅在确有内容且未在流程级 / 阶段级告警中出现时展示一行，同一报错不重复渲染；
   - **拍板卡**：只在真正需要你拍板的 4 类时刻高亮弹出（确认计划表 / L3 亲眼看界面或样稿 / 遇到卡死熔断或取舍 / 最终验收），提供一键批准、打回、暂停或换模型接着干，并附「关闭流程」辅助按钮（两步确认后归档流程，不代表验收通过）；等待原因与阶段结果相同时只展示一次；
   - **执行时序**：按子会话分轨道的真实起止时间。总跨度超过 24 小时时默认只展示最近 24 小时（聚焦某个子会话时改用其自身跨度），可一键切换「展开全部历史」；跨天时起止时间带 `MM/DD`；模型 ID 解码 `%3A` 等转义并去掉账号前缀后再展示。
   - **运行细节与证据抽屉**：展示各步状态、检查结论 `verdict`、改动文件清单与越界提示、延长超时与完整日志查看；阶段已有完整报告（`artifact_path`）时，阶段行与最近工作流条目提供「查看完整报告」按钮，点击调用 `GET /local/workflow/artifact` 并复用日志抽屉展示全文（归档后仍可读，随归档清理后提示不存在）。
3. **`设置` 页**（轻量热配置：模型优先、全下拉免手敲；草稿独立于轮询状态，切 Tab 不丢、刷新不冲掉未保存改动）：
   - **模型排班预设（`presets`）**：选择 / 新建 / 删除预设、编辑显示名称，用两张带单选标记与说明的卡片切换「按 5 类岗位混编」与「全局主力」（本地草稿缓存两套模式配置，来回切换不丢失原配置）；预设下拉独占一行（单行省略、悬浮看全名），新建 / 删除按钮在次行。每个岗位是一张两行紧凑卡片 `.da-slot-card`：首行是岗位名、按主控预览解析出的载体标签（`主机 · 工具` 或家族路由；异常时转黄并在 `title` 给出原因）与「覆盖工具」开关（默认收起，仅当槽位已显式指定 `harness` 时展开工具下拉）；次行两个下拉——「具体模型」按模型族 `<optgroup>` 分组，列出探测池去重后的具体型号（无主观档位猜测标签；展示名统一去 URL 转义、账号前缀与 `: ` 套餐前缀），选中即同步写入 `model_family` + `model`（`canonicalModelKey` 归一化）并就近对齐思考档位；「思考档位」严格联动该型号（型号未探测到时回退通用档位表并提示）。旧配置只写 `model_family` 时保留「未指定具体模型（暂沿用家族默认）」选中项并提示建议选定具体模型；极窄面板（宽度不足 400px）下两个主控件折为单列堆叠；
   - **套用到工作流预览**：预设卡底部通过防抖调用 `POST /local/workflow/preview`（主控单一真相源）实时展示正在编辑的草稿套用到 L1 / L2 / L3 各阶段的落地主机、工具、具体模型、思考档位与告警；
   - **模型载体路由（`model_routing`）**：三列家族路由表（模型族 / CLI 首选 / 桌面端首选；极窄面板下家族名独占一行、两个下拉并排），候选只列实际探测到该家族模型的工具（当前值不在候选里时保留并标注「未探测到」），每个家族至少保留其一；不按具体模型细分载体——少数特殊岗位需换工具时，在上方排班预设中点开「覆盖工具」；
   - **岗位角色装备与隔离（`roles`）**：角色卡默认折叠成紧凑摘要行（角色名 · ID · 岗位类型 · 运行面 · 隔离级别 · 只读 · 偏好主机 · 注入 X / 挂载 Y / 屏蔽 Z / 可写 N 项，窄栏下自动折行），点开后才是完整装备编辑；「只读运行」是可编辑开关（任务只放行读取与只读命令，不能改文件）；`isolation` 用三张带说明的单选卡片（`standard` 常规 / `independent_ro` 独立只读 / `zero_spoiler` 零剧透），切到 `independent_ro` 时按名称约定自动开启只读运行，零剧透的告警条放在角色正文直接子级占满整行；「偏好主机」下拉首项为「自动」、其余为当前已知主机（配置里已写但当前未登记的主机仍保留为选项并在摘要里提示）；「受限写入白名单」仅在非只读角色上可编辑（逗号 / 换行分隔的项目内相对 glob，留空不限制，改回只读自动隐藏）；`inject_skills`、`enable_mcps`、`block_native` 全部为下拉多选（收起时显示已选清单，点开为带勾选框的列表，点外部或按 Esc 收起；打开时按实际可见空间决定向下或向上展开并限制高度，不被宿主悬浮输入条遮挡；切到 `zero_spoiler` 或保存中时立即收起），无需手填，没有可选项时下拉禁用并说明如何补充——可注入 Skill 取自 dev 同步包文件清单、按需 MCP 取自下方 `mcps` 卡片的定义、屏蔽项为 Worker 识别的六个固定键，配置里已有但不在候选里的值标「未找到」（选项来源为空却仍勾着残留值时，收起态摘要直接标明 `xxx（未找到）` 并继续展示补充说明）；切到 `zero_spoiler` 时自动清空并锁定注入技能与按需 MCP；
   - **按需挂载 MCP（`mcps`）**：轻量维护卡片列出已定义服务（名称、传输方式、启动命令或 URL、是否含环境变量 / 请求头），支持新增、编辑、删除；传输方式为下拉（`stdio` 填启动命令与参数，`streamable-http` / `sse` 填 URL），环境变量与请求头按 `KEY=VALUE` 每行一条简洁编辑，随 `agents.yaml` 草稿一并经 `POST /local/config/save` 热保存（名称非法、重名、缺命令 / URL 在写入草稿前拦截）；
   - **基础运行与维护（`control.yaml`）**：定时差异同步 Cron（实时校验并预览下次检查时间）、默认主工作机、默认代码 MCP、无进展提醒分钟数、控制面接口只读展示，以及 `刷新锚点` / `立即同步` / `重新探测模型` 快捷维护按钮；
   - 前四个分区（排班预设、载体路由、岗位角色、按需 MCP）同属 `agents.yaml`，经 `GET /local/config/agents` 读取合并结果与 `revision`，`POST /local/config/save` 带 `base_revision` 与 `data` 保存（内置预设与用户配置按 ID 合并、删除后会被默认值补回，故内置预设不可删除只可改写；`409` 冲突与 `422` 校验失败时保留草稿并提示重新加载）；基础设置经 `POST /local/settings` 热更新。
4. **`总览` 页**（看全局状态）：
   - **统一 4 层态势树（工作区默认折叠）**：合并原有的工作流卡片区与任务树为单一层级树——`工作区`（仅存在活跃/待确认工作流或任务时默认展开，闲置工作区默认折叠为单行摘要，右上角支持「展开全部 / 折叠全部」）→ `主会话`（接入 `sessionTitle` 与 `sessionProjectionCache` 读取真实会话标题，无主会话归入「直接触发」）→ `工作流`（覆盖活跃与已结束工作流，无任务工作流同样挂在此处，不再使用「归档」叫法）/ `直接派单` → `子代理执行记录 / 派单任务`（清晰引导线与图标区分）；
   - 各台工作机健康卡片（含版本号不一致黄色提醒、剩余磁盘、桌面暂停状态、单机同步与逐机升级勾选弹窗，已移除「等待任务结束后升级」延时排空徽标）；`control-local` 与主控同进程，永远显示「已是最新」且不计入可升级。**每台主机已自动探测的工具与模型清单一览**以紧凑折叠行呈现：收起时只显示工具名、运行面、模型数量与预览型号，展开后才显示按展示名去重的模型标签（完整 ID 与思考档位放在 `title` 里）；预览型号优先挑 `model_routing` 里把该工具设为家族载体的那个家族的型号，其次工具自己的默认型号；未就绪的工具（未安装或没探测到模型）合并成一行灰字摘要，不再各占一行；并附带「重新探测模型」按钮；
   - 「添加主机」接入向导与同步包只读预览弹窗。

侧边栏底部统一预留 `96px` 内边距（各宽度一致，已满足窄面板不低于 `88px` 的要求；`.da-panel` 自身是容器查询的容器、查不了自己），避免滚到底部时按钮与下拉框被宿主右下角悬浮条（如 `dsh-sysmon`）遮挡。容器查询量的是 `.da-panel` 的内容盒宽度，比面板宽度少左右内边距 `28px`；岗位卡片折单列、路由表家族名独占一行的断点按此换算为内容盒 `371px`（即面板不足 400px），约 420px 的窄侧栏下仍是两列岗位卡片与三列路由表。

---

## 10. 端到端验收测试清单

1. **派单防重、后台脱离运行与归档自动清理**：重复派发同一个 `dispatch_id` 只会起 1 个进程；60 秒后台任务跑一半时重启 `worker`，控制面先标 `unknown`，重连后自动恢复成 `completed`；工作机 `runs/archive/` 与主控 `workflows/archive/` 都严格只留 ≤30 条且 ≤7 天。
2. **CLI 区分、自动探测模型清单与选模生效**：验证 `zcode-cli` 默认拉起 `z-cli acp`（不误调 `/usr/bin/zcode` 桌面程序）；向至少两个 ACP 工具（如 `zcode-cli` / `codebuddy` / `agy-cli`）和 `codex-cli` 做探测，确认 `host.hello.harnesses` 上报真实模型和思考档位并填进侧边栏联动下拉框；按选定模型与思考档位派单并确认实际生效与 `end_turn` 正常结束；`worker.yaml` 的 `disabled_harnesses` 命中的入口不探测、不上报。
   **ACP 非交互权限治理**：对 `codebuddy` 派发只读任务（如列出顶层文件并读取 `AGENTS.md` 首行），验证 `Bash(ls)` 等安全只读命令经 `toolCallId` 元数据关联后被自动放行，不再停在 `waiting_input`，直接返回 `completed` 且 `verdict=pass`；非白名单命令收到 `reject_once` 后回合继续，累计超过 3 次才以 `needs_input` 收尾；仅提供 `allow_always` 的请求一律 `cancelled`；各工具按 `session/new` 返回的真实 `mode` 选项完成只读 / 可写模式协商。
3. **计划合成、三级覆盖与思考档位智能对齐**：同一 `l2-standard` 模板分别套用 `balanced-mix`、`gpt-prime` 预设生成计划表；叠加上口头要求（如“这次全用 GLM”）和侧边栏单步下拉微调，验证最终计划表与派单一致；测试预设档位不在目标模型列表时能智能就近对齐并给出说明。
4. **远端项目 + 本机 `control-local` 项目双模式协作**：验证远端项目在主控端建 `0555` 无业务文件只读锚点，而 `control-local` 项目绝不改本机真实目录只读权限且照样完整跑通多模型协作流程。
5. **动态升级、冒烟初检、多路收齐、内部消化与 2 轮熔断**：验证 `L1` 经 `escalate_from` 升级为 `L2/L3`；顺着走的阶段自动交接不唤醒主控；`smoke_check` 不过直接内部打回自修；`parallel_group` 等两路检查全部收齐再唤醒主控；`triage(auto_fix)` 内部修好普通毛病不打扰人；连修 2 轮不过强制硬熔断转 `waiting_user`。
6. **中途换人接着干（`takeover`）**：模拟实施阶段遇到 `quota_exceeded`，在侧边栏下拉换一个可用模型并触发 `takeover(continue_from_diff)`，验证新助手不搬旧聊天记录、直接拿着目标和磁盘改动摘要顺利接手做完。
7. **环境装配三原则与双层 CUA 桌面点火**：验证工具自带能力正常保留、个人全局 `clear-expression` Skill 分发注入但不污染工作机原生目录或业务目录、`mcps` 仅在声明 `enable_mcps` 的步骤期间临时挂载并在结束时释放、`zero_spoiler` 节点隔离内部资料与外部记忆（AGY 传 `--include-default-customizations=false`）；桌面阶段发出 `needs_ignition` 唤醒主控调用 `cua_ignite`，外层 `cua_operator` 在桌面 UI 切好目标模型与思考档位（找不到老实报错）、贴入指令发送后立刻退出，里层桌面软件用自带浏览器干完后通过 `127.0.0.1:7710/internal/hook` 或 `.done` 回收；托盘点暂停后 `/mcp/cua` 立即返回 `PAUSED_BY_HUMAN`。
8. **内容编号双兼容、代码 MCP 门控、软告警与直接升级**：验证 Git 仓库用临时索引算树哈希（验收前零 commit、防漂移、越界提示、`commit-tree` 正式提交）与普通非 Git 文件夹用 `sha256:<hex>` 清单指纹（排除 `.git/` 与 `tmp/`）双双通过；只读锁定期间代码 MCP 写工具返回 `-32001`；`daemon_version` 不一致仅黄色提醒不断连，四端统一升级成功。
9. **轻量侧边栏三 Tab**：`当前` / `总览` / `设置` 可切换；`当前` 页无「关联项目」菜单、无 `L1/L2/L3` 模板切换 Tab，明确展示当前会话工作流状态并严格隔离本会话历史工作流；`总览` 页为工作区默认折叠的统一 `工作区 → 主会话（真实标题）→ 工作流 / 直接派单 → 子任务` 4 层树，支持一键展开/折叠全部，主机卡无 `draining` 延时升级提示，未安装内置 CLI 不再上报「未就绪」噪声；`设置` 页模型下拉及说明无 `顶配档`/`快速档` 字样，模式来回切换不丢失配置，`套用到工作流预览` 通过 `POST /local/workflow/preview` 实时刷新并把桌面阶段自动路由到在线桌面主机；`GET /local/state?view=panel` 返回 `workflow_templates`、`workflow_previews` 与 `recent_workflows`（≤30 条且 ≤7 天、不含提示词），`GET /local/catalog` 零错误。
