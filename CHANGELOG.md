# Changelog

所有对 `dist-agent` 的显著变更均记录在本文件中，格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)。
日常开发改动记入 `[Unreleased]`；仅人工发布正式 Tag 时归档为对应版本，严禁自行递增源码版本号。

## [Unreleased]

## [v1.5] - 2026-12-28

### CUA 点火提速、角色会话复用、桌面超时修复与回调去噪（插件 `1.5.0`）
- **CUA 剪贴板代理、工具 Schema 精简与点火隔离**：`dist_set_clipboard` / `dist_get_clipboard` 优先代理至上游 `cua-driver` 的 `clipboard_write` / `clipboard_read`（失败再回退 `mygo.Clipboard`），解决 Linux Wayland 下 `mygo.Clipboard.Write` 静默失效；`dist_cua_tools` 自动压缩冗长 JSON schema（避免溢写导致盲猜）并附带 `permission_mode` / `workspace_mode`；`tool-cua-ignite` 默认 `agentOptions.reasoningEffort: "low"`，`src/cua.js` 隔离无关工具（仅放行三个 CUA 桥接工具），`dist-cua-igniter` 规程明确 Wayland 空壳/0 窗口直调 `launch_app`、ZCode 选「完全访问」与严格 15–20 秒短检。
- **角色会话自动复用与增量复审**：`WorkflowStage` 新增 `last_session_id` / `last_session_key`；`resetStagesFrom` 保留之（仅 `takeover` 清空），使同阶段返工（`standard`）与同工作流复审（`independent_ro` 首审保持 `new_clean`，后续复审续接原审查者会话，`zero_spoiler` 绝不续接）在主机/工具/模型未变时自动 `resume`；直接派单 `dist_dispatch` 对 `standard` 角色省略 `session_mode` 时自动复用同主会话/项目/角色/主机/工具/模型的已完成会话（`dist_status` 返回 `role_sessions`）；恢复已完成会话允许更新 `baseline_commit` / `candidate_tree_hash`；提示词明确走查非阻断改进项先交原 `designer` 评估、单台桌面机离线时直接自动回落本机或其他在线桌面机。
- **桌面超时时钟重置、迟到回调归档与冗余/陈旧回调抑制**：桌面 `Hook(event: "started")` 重置 `StartedAt` 与 `DeadlineAt`，超时以 `firstTime(StartedAt, CreatedAt)` 起算；超时后迟到的 `completed` 等回调正文自动追加归档至 `output.log` 供 `dist_logs` 读取；Worker 启动恢复时安静归档已过期桌面单；`ApproveWorkflow`（`approve` / `skip`）与 `ready_to_deliver` 补齐 `DecisionOwner` 免回弹判定；抑制续接旧 `waiting_input` 派单的内部收尾 `cancelled` 与重连后陈旧桌面超时失败回调。
- **插件升至 `1.5.0`**：随 `v1.5` 正式发布归档本轮全部优化（源码 `Version` 仍固定 `"dev"`，由发布构建 `-ldflags` 注入 `v1.5`；`ProtocolVersion` 保持 `1`）。

### 桌面走查自动选机、CUA 无交互权限点火、流式日志与并发写保护
- **修复桌面走查自动选机与免建项目目录**：`dispatchLocked` 保留未显式指定的 `TargetHost`，交由 `resolveExecution` 按运行面与隔离策略自动选在线桌面机（`zero_spoiler` 优先 `walkthrough` 机，离线回落 `control-local`）；`zero_spoiler` 桌面走查跳过 `~/projects/<rel_path>` 强校验与 Git `baseline_commit`/`candidate_tree_hash` 校验，返回 `workspace_mode: "app_default"` 与 `permission_mode: "autonomous"`，直接用桌面工具自身的无项目/默认工作区入口。
- **升级 CUA 点火规程至 6 步**：强制发送前切到无交互完全访问/自主模式并回读确认，发送后做 15–30 秒首步防弹窗短检再报 `started` 退出。
- **ACP 实时流式日志、退出码对齐与 `Verdict()` 大小写兼容**：`outputLog` 改造成并发安全并支持 `Sync()`；ACP 运行中实时把工具调用摘要、权限决策与增量正文（严禁思维链）写入 `output.log`；解析结果后对齐退出码（`needs_input → 42`，`failed → 1`），`Verdict()` 匹配忽略大小写。
- **候选树保护、并发写拦截与桌面误报消除**：`reject` / `auto_fix` 仅在回退起点包含写或定格阶段时清空 `f.Candidate`（纯重跑只读审查保留候选树）；`dispatchLocked` 拦截同 `(host_id, project_id)` 并发可写后台任务（只读仍允许并发）；`checkNoProgress` 跳过 `mode == "desktop"` 任务。
- **精简白话汇报规范与插件 `1.4.3`**：`WORKFLOW_PROMPT`、`anchorRules` 与 `orchestratorSkill` 新增精简白话汇报要求；清理测试夹具残留 `agent_name`，插件版本升至 `1.4.3`。

### `bwrap` 内核只读沙箱与长任务活跃续期 / 超时原地续接
- **Linux 优先 `bwrap` 只读沙箱**（新增 `internal/worker/sandbox_bwrap.go`，`ACPRunMeta` 新增可选 `sandbox` 字段）：daemon 启动后异步探测一次 `bwrap` 并永久缓存（可用时上报 `bwrap_ro` 能力）。对无自带 OS 级沙箱的 ACP 工具（`codebuddy`、`zcode-cli`、自定义 ACP）的只读任务启用「根只读 + 最小可写白名单 + 末尾强制 `--ro-bind <projectDir>`」并隔离缓存环境变量，允许 `for` 循环、`python3` 探针、`uv` 检查等任意只读脚本，同时在工具与高危层继续拦截写工具与危险命令；`bwrap` 不可用时自动回退至 `acp_shell.go` 静态白名单，绝不裸跑。
- **活跃任务自动温和续期**：`runNoProgressWatch` 每 30 秒检查临近截止（剩余 ≤ 2 分钟）且近期仍有真实进展的后台任务，自动复用 `task.extend` 顺延 +1800s（最多 2 次，如 3600s 平滑延至 7200s）；停滞无进展任务不续期。
- **超时同阶段原地续接原会话**：将 `termination_reason == "timeout"` 从 `SmokeCheck` 返修逻辑拆出独立处理（ACP 超时退出路径跳过 `session/close` 以保留会话），满足非独立 CLI + 留有 `session_id` + 入口支持续接且未超上限（默认 1 次）时自动以 `session_mode="resume"` 与精简提示原地承接原会话；不支持续接或达上限时直接进入 `waiting_triage`。

### 重构 ACP 只读权限判定（跨全 ACP 工具生效）
- **引号感知 Shell 解析与完整只读白名单**（新增 `internal/worker/acp_shell.go`）：替代原禁管道/分号/`||` 的粗粒度子串黑名单，解决 `reviewer` 执行 `cd <project> && git status --short && echo "---" && git log --oneline -5 && echo "---" && git rev-parse HEAD` 等只读命令被误拒的问题。支持单/双引号、转义、`#` 注释、管道 `|`/`&&`/`||`/`;`/换行分段与无害重定向（`2>&1`、`2>/dev/null`、`>/dev/null`、`&>/dev/null`、只读 `< file`）；跨段维护虚拟 `cwd` 校验 `cd` 与 `git -C` 不越出项目目录；前置 env 仅放行无害展示/本地化键；递归解包 `command`/`time`/`timeout`/`xargs`；覆盖完整只读 `git` 子命令（仍严禁 `-c`/`--output`/`--ext-diff`/写子命令）、只读文件与文本工具（严拦 `tail -f`、`sort -o`、`yq -i`、`find -exec/-delete`、`sed -i`/`-f`/`w`/`e`/`r` 及 `awk` 写/执行）、只读静态检查（`openspec`、`ruff check`/`format --check`、`go vet`/`list`/`doc`/`env`）与纯版本查询。
- **跨工具元数据提取、只读工具补全与高危精准拦截**：`extractACPToolName` 统一兼容 `_meta` 多种工具名字段；`isSafeReadOnlyTool` 新增 `think` 类别、跨 harness/MCP 只读工具名及只读 `dist_openspec` action；可写阶段补放行 `other`/`delete`/`move`（排除高危命令）；`isDangerousWriteCommand` 改用解析器按真实命令与参数判定，避免误杀 `rg "git push"` 等只读检索；同步更新只读任务提示语与 `docs/detailed-design.md`。

### 逐模型推理档位探测、CodeBuddy ACP 稳定化与会话隔离（插件 `1.4.2`）
- **逐模型精准探测思考档位 & 支持 Gemini Orchestrator**：`ACPModelOption` 新增可选 `default_reasoning`；`probeCLIHarness` 在短生命周期探测会话里逐模型调用 `session/set_config_option` 读取各自真实 `thought_level` / `reasoning` 与默认值（不再把会话默认模型的档位广播给全工具），固定推理策略模型（如 `gemini-pro-orchestrator-neon` / `gemini-pro-orchestrator`）留空。运行时选定无 `thought_level` 的模型时跳过档位下发继续执行；`planner.go` 同步清零 `st.Reasoning` 并写柔和说明；插件 `reasoningOptionsForTarget` / `SlotRow` / `WorkflowCard` 严格按所选具体模型展示档位，固定推理模型自动清空并禁用下拉显示「模型固定（无需选择）」。
- **修复 CodeBuddy ACP 只读误杀与假「用户取消」**：`isSafeReadOnlyShellCommand` 支持 `&&` 连接的纯只读子命令链（严格禁止管道、重定向、`;`、`||`、裸 `&`、反引号、`$(` 与换行）与 `git -C <安全路径> / --no-pager / --no-optional-locks` 只读子命令及 `sed -n`（仍拒 `git -c` 与路径穿越），并提示只读任务优先用原生读工具。ACP 收到 `stopReason: "cancelled"` 时严格区分：仅真实存在 `.cancel` 信号才上报 `cancelled` / `"用户取消任务"`，服务端自行中止一律上报 `failed`（`tool_error`）并带出最后活动与 `_meta["codebuddy.ai/errorMessage"]`。
- **新旧会话严格隔离、降级红线与去回声回调**：`resolveScope` 对存在 `sessionId` 的会话不再回退到 `workspace` 范围（避免新会话展示旧会话遗留编队，全工作区历史统一走「总览」Tab）；`dist_status` 未显式指定 `dispatch_id` / `owner_session_id` 时默认仅返回本会话任务/流程外加跨会话仍在途的活跃项。`anchor.go`、`index.js`（`WORKFLOW_PROMPT` 与回调提示）明确未配置降级规则时严禁未经用户确认擅自跨模型族 `takeover` 或改写后续阶段；`TriageWorkflow(ask_user)` 由同一 `DecisionOwner` 触发时不再向自己回弹重复 `waiting_user` 通知。
- **插件小版本递增**：`plugins/dsh-dist-agent/package.json` 升至 `1.4.2` 以确保热安装刷新后端模块（`cmd/dist-agent` `Version` 仍固定 `"dev"`，`ProtocolVersion` 仍固定 `1`）。

### 协议与接口彻底去历史残留（随全集群二进制升级同步生效）
- **派单与心跳协议去双轨**（`ProtocolVersion` 保持 `1`，`Version` 保持 `"dev"`）：
  - `HostHello` 删除 `Entries`、`Agents`、`Draining` 字段，仅上报统一的 `Harnesses []HarnessCapability`（新增可选字段 `Runtime`、`Resume`）；Worker `Capabilities` 移除 `entries_reload`。
  - `TaskDispatch` 删除 `AgentName` 与 `Phase` 字段，新增 `ResolvedHarness()` 统一读取 `Execution.Harness` / `Selection.Harness`；`TaskTransitionEvent` 移除 `Phase`（统一用 `StageID`）。
  - 删除 `protocol.Entry`、`protocol.EntryProbeRequest`、`protocol.EntryProbeResult` 与 Worker `ReloadEntries` / `entryInfo` / `entry.probe` / `entries.reload`；探测收敛为包内 `probeCLIHarness`。
- **流程台账与默认模板收口**：
  - `Workflow` 删除静态 `Mode` 与旧 `Level` / `LevelReason` / `LevelHistory` / `LevelChange`，改为 `TemplateLabel`、`Reason` 与 `Escalations []EscalationRecord`；调度与状态判定统一按现行自动流程执行。
  - `DefaultAgentTemplates()` 移除 `antigravity-cli` / `z-cli` 别名双键，仅保留 5 个标准 CLI 入口（`codex-cli`、`agy-cli`、`zcode-cli`、`codebuddy`、`dsh`）；`CanonicalHarnessName`、`ACPMode` 与 `NormalizeArchetype` 同步去掉旧名映射。
- **删除已无调用的旧本地 HTTP 接口**：移除 `POST /local/entries/probe`、`POST /local/entries/reload`、`POST /local/config/preview`、`POST /local/projects`、`POST /local/references`（保留 `projects.yaml` 中 `references` 只读校验与 `browseCode` 链路）及 `/local/state` 里的 `entry_probes` / `reference_grants` / `write_grants`。
- **DSH 插件同步清理**：`dist_hosts` / `dist_status` 统一改用 `harnesses` 精简视图；`index.js`、`formation.js`、`views.js`、`utils.js` 与 `locale/{zh,en}.json` 移除 `agent_name`、`phase`、`config/preview`、`host.agents`/`host.entries`、`wf.mode`/`level*`、`specificModelLegacy` 及旧别名映射，`WorkflowCard` 升级历史改读 `escalations` 与 `reason`。

### 配置模型收口与 V1 遗留清理
- **单一正交配置模型**：删除 `harnesses` / `executors` 旧版 V1 配置结构、`LoadAgentsReport` / `HasLegacyAgentsKeys` 回退与 `PlanVersion` 分流，`internal/defaults/agents.go` 只保留 `AgentsConfig` / `RoleConfig`；控制面调度、路由、配置 API 与流程建账全部收敛为单一现行实现（去掉 `V2` 后缀与 `PlanVersion` 分流，`routeLocked` / `reconcileFlow` / `sendStage` 内的 V1 分支与仅 V1 使用的死字段、死类型一并删除）。核心不变量测试（派单防重、断线对账、只读门控、防漂移、并发收敛）全部迁移到现行模型下继续覆盖。
- **清理幽灵 Skill 默认引用**：内置角色不再默认注入 `clear-expression`，避免本地未同步该技能时出现无效引用。
- **协议瘦身**：移除 `Execution.Assets` / `Executor` / `TemplateHash` / `IsolationSource`、`ACPRunMeta.IsolationSource` 与 `HostHello.SyncItemDigests` 等废字段，`Selection` 直接携带 `harness`；保持 `ProtocolVersion = 1`、`Version = "dev"`。

### 桌面应用自动探测与集群模型池复用
- **Worker 自动探测内置桌面应用**（`internal/worker/desktop_detect.go`）：带屏幕的工作机按平台特征（Linux 的 PATH 可执行程序与 `.desktop` 启动器、macOS 的 `.app`、Windows 的 `%LOCALAPPDATA%\Programs` / `%ProgramFiles%` 安装目录与 MSIX 包族）自动探测 `antigravity-app` / `chatgpt-desktop` / `zcode-desktop`，仅上报已安装且未被 `disabled_harnesses` 屏蔽的应用；`overrides.desktop_apps` 降级为纯可选例外覆盖。
- **模型清单自动复用**：未显式配置 `models` 的桌面应用在 CLI 探测完成后复用本机同家族 CLI 的模型与思考档位（`antigravity-app ← agy-cli`、`chatgpt-desktop ← codex-cli`、`zcode-desktop ← zcode-cli`）；本机无对应 CLI 时由主控从集群内任意在线主机的同家族 CLI 克隆填充，已上报 / 显式配置的 `models` 绝不覆盖——纯桌面机零手抄即可对齐最新探测结果；目录、预览、计划合成与面板主机清单（`GET /local/state` 的 `hosts`）共用同一份借用后的能力池。
- **`control-local` 可选读取本地 `worker.yaml`**（`~/.dist-agent/control-local/worker.yaml`）：只取 `cua_enabled` / `disabled_harnesses` / `overrides` / `max_code_processes` 四项，身份、鉴权、监听地址（`127.0.0.1:7710`）与项目根目录由主控强制指定；与远端 `worker` 走完全一致的探测与复用逻辑。

### 岗位 `preferred_host`、通用 MCP 与角色写入白名单
- **执行主机偏好归属岗位层**：角色新增可选 `preferred_host`，阶段主机按「单步显式覆写 > 岗位 `preferred_host` > 自动策略」解析；偏好主机离线或缺能力时写明告警与候选主机后回退，不静默吞掉原因。桌面阶段自动策略按隔离纪律排序：`zero_spoiler` 优先 `walkthrough` 同步组的在线桌面机，其余桌面阶段优先 `control-local`、其次非 `walkthrough` 在线桌面机。预览与计划合成共用同一套解析。
- **MCP 维护通用化**：`heavy_mcps` / `enable_heavy_mcps` / `heavy_mcp_specs` 统一更名为 `mcps` / `enable_mcps` / `mcp_specs`，`MCPSpec` 支持 `stdio` / `streamable-http` / `sse` 三种传输及可选 `env` / `headers`（面板与日志一律脱敏）；Worker 以 `loadMCPDefs` 按派单 `Loadout.MCPSpecs` 临时挂载、用完即撤，`zero_spoiler` 禁止挂载。
- **角色受限写入白名单**：角色新增可选 `allowed_write_paths`（项目内相对路径或 glob），非只读角色留空表示不限制，`read_only` 角色自动忽略；内置 `designer` 改为 `read_only: false` + `["docs/**", "openspec/**", "tmp/**"]`，允许撰写完整设计文档与提案但禁止改动业务源码；`reviewer` 保持只读 + `independent_ro`。

### 阶段报告落盘、会话续接与流程守卫
- **阶段完整报告自动落盘**：阶段收齐执行事实时把完整 `summary` 写入 `~/.dist-agent/workflows/<workflow_id>/artifacts/<stage_id>-report.md`（目录 `0700` / 文件 `0600`）并记录 `artifact_path` 与 `session_id`；流程归档时连带移动 `artifacts/`，超限（30 条 / 7 天）清理时一并删除，孤儿目录同步回收。新增环回免鉴权只读接口 `GET /local/workflow/artifact?workflow_id&stage_id`（不存在 `404`，目录穿越与越界软链接一律拒绝）。
- **放宽交接摘要截断**：上游交接单阶段上限 `2600 → 8192` 字节，总上限 `12 KiB → 24 KiB`；上游存在 `artifact_path` 或改动文档时在交接中附上路径提示，引导下游直接读取全文（`zero_spoiler` 绝不注入上游交接）。
- **连续 `standard` CLI 阶段自动续接**：同主机 / 工具 / 模型、前序 `done` 且留有会话编号、本阶段首次派单且目标入口声明支持续接时，底座自动改为 `resume` 复用上一会话；`independent_ro` / `zero_spoiler`、跨机、换工具、换模型、重试、返工与冷接手一律新开会话；目标入口未声明支持续接时不续接。
- **恢复 V1 关键守卫**：原派单状态未核对（`unknown` 且无终态事件）时禁止重派；`auto_fix` / `takeover` 与关闭流程按开放状态校验；计划合成要求项目已登记并交叉核对模板引用的岗位角色；显式指定的未知主机直接拒绝。

### DSH 插件 `1.4.1`（兼容 `0.3.0-rc.1` ~ `0.4.0-rc.1`）
- **版本与兼容范围**：`package.json` 版本 `1.4.1`，`engines.dsh` 与 `@deepseek-ai/dsh-tools` / `dsh-mcp-client` / `dsh-typert-protocol` 对等依赖统一为 `>=0.3.0-rc.1 <0.5.0-0`。
- **修复零剧透告警条布局**：`RolesSection` 中告警条移出 `.da-kv-row` 成为 `.da-role-body` 的直接子级以占满整行，并把拼写错误的 `da-kv-row-stack` 修正为 `da-kv-row-stacked`。
- **`MultiSelect` 缺失项展示**：选项全部缺失时收起态摘要标明 `xxx（未找到）` 并继续展示 `emptyHint`，不再误导用户以为该 Skill 实际可用。
- **通用 MCP 维护卡片**：`设置` 页新增「按需挂载 MCP（`mcps`）」卡片，支持新增 / 编辑 / 删除定义（传输下拉、命令或 URL、环境变量与请求头），随 `agents.yaml` 草稿一并热保存；角色卡片的 `enable_heavy_mcps` 改为 `enable_mcps`，文案去掉「重型」。
- **角色偏好主机与受限写入白名单**：角色卡片新增「偏好主机」下拉（首项「自动」，其余为当前已知主机）与 `allowed_write_paths` 编辑（仅非只读时可编辑），摘要行同步展示。
- **阶段报告查看入口**：阶段存在 `artifact_path` 时渲染「查看完整报告」按钮，经 `workflow/artifact` 桥接动作在日志抽屉内展示全文；`dist_workflow` 动作精简为 `approve` / `triage` / `close`。

### 文档与示例配置
- `docs/detailed-design.md`、`docs/implementation.md`、`docs/workflow.md` 与插件 `README.md` 按最新真实状态同步（桌面探测与借用、`preferred_host` 解析顺序、`mcps` 与角色白名单、阶段报告与续接、三 Tab 设置页新增卡片）；`configs/agents.example.yaml` 改用 `mcps` / `enable_mcps` 并补充 `preferred_host` 与 `designer` 受限写入示例，`configs/control.example.yaml` 说明 `control-local` 可选 `worker.yaml`，`configs/worker.example.yaml` 注明桌面应用默认自动探测。

## [v1.4] - 2026-12-27

### 架构与文档重构
- **面向通用多智能体协作重写权威文档**：以第一性原理重写 `docs/workflow.md`、`docs/implementation.md`、`docs/detailed-design.md` 与 `docs/跨主机多智能体协作部署与调用图.html`（及 `AGENTS.md` / `README.md`），覆盖写代码、深度调研、写报告、审校、数据处理、跨机运维与网页/桌面操作，兼容 Git 仓库与普通非 Git 文件夹。
- **正交配置与双层执行模型**：`agents.yaml` 收敛为「家族级 `model_routing` 配对 + 岗位精确到具体 `model` 与思考档位的 `presets` + `heavy_mcps` + `roles`（支持 `standard` / `independent_ro` / `zero_spoiler`）」；工作流模板与预设彻底解耦，由主控按 `active_preset < verbal_overrides < node_overrides` 三级叠加合成 `ExecutionPlan` 并支持 `L1 → L2/L3` 动态升级、冒烟初检、多路收齐、2 轮硬熔断与冷接手（`takeover`）。
- **主控识别能力错配与反画蛇添足原则**：在 `WORKFLOW_PROMPT`、`docs/implementation.md` 与 `docs/detailed-design.md` 明确——区分普通实现小毛病（`auto_fix` 内部消化）与连续理解偏差、架构漂移、过度工程等能力错配（不等满 2 轮，直接交由用户拍板是否中途 `takeover` 换模型）；独立审查兼顾最小必要、分层红线与界面实机核验。

### ACP 统一驱动、跨主机路由与预览单一真相源
- **默认 Harness 统一走 ACP stdio（`internal/worker/acp.go`）**：DSH、Antigravity、`z-cli`（严格区分 `/usr/bin/zcode` 桌面程序与 `z-cli acp` CLI）及 CodeBuddy 均经 ACP 运行并自动探测真实模型与思考档位；Codex 保留专用驱动与 `app-server model/list` 探测。
- **非交互权限治理与动态模式协商**：`session/request_permission` 通过 `toolCallId` 元数据关联（兼容 CodeBuddy 等省略 `kind`/`title` 的工具）即时应答——只读放行安全白名单，高危命令拦截，放行仅回 `allow_once`（仅提供 `allow_always` 一律 `cancelled`），非白名单优先 `reject_once`（累计超过 3 次才 `needs_input`）；`resolveACPMode` 按 `session/new` 返回的真实选项动态协商只读/可写模式。
- **工作机入口降噪**：支持 `worker.yaml` 的 `disabled_harnesses`；`buildInitialHarnessesWithKeys` 跳过本机未安装的内置默认 CLI 模板（仅保留已安装入口与显式覆盖但缺失的入口），消除纯桌面机/走查机上的「未就绪」噪声。
- **跨主机阶段路由与 `POST /local/workflow/preview`**：`planner.go` 区分显式钉死主机与默认回退主机，桌面阶段（`surface == "desktop"`）自动跨在线主机匹配可用桌面机（如项目在 `worker` 时自动落到 `macos`），CLI 阶段在默认主机缺失时按在线能力池匹配；新增只读无副作用 `POST /local/workflow/preview`，`GET /local/state?view=panel` 附带可选字段 `workflow_previews` 与 `recent_workflows`（≤30 条且 ≤7 天、裁剪提示词；保持 `ProtocolVersion = 1`、`Version = "dev"`）。
- **四类时钟与配置热加载**：支持 `started_at`/`deadline_at`/`deadline_revision`/`last_progress_at`/`timeout_source`、幂等 `task.extend`、`no_progress_min` 单次提醒、严格 YAML 校验与 `POST /local/config/{preview,save}`（`409` / `422` / 原子写入）。

### 轻量三 Tab 侧边栏与大减法收口
- **极薄三 Tab（`当前` / `总览` / `设置`）**：顶部常驻默认模型预设下拉（独占一行、弹性全宽、单行省略）；删除前端约 270 行重复解析逻辑与主观猜测的 `modelTier`（`顶配档` / `快速档`）标签及说明；统一 `formatModelLabel` 去除 URL 转义、`/` 前缀与 `: ` 套餐前缀（如 `GLM-5.4`）并按规范大小写去重。
- **`当前` Tab**：移除混淆视听的 `L1/L2/L3` 模板切换 Tab；有活跃流程时直显 `WorkflowCard` + `WorkflowDecision`（内嵌按「主机 · 工具」分组的联动模型/思考档位下拉、两步确认关闭流程、24 小时时序窗口），无活跃流程时显示紧凑状态条（「当前会话未启用工作流」+「查看默认阵容」跳转 `设置`）；历史工作流严格按当前 scope 隔离（`session` 范围仅展示本会话流程），不再使用「归档」术语。
- **`总览` Tab**：合并工作流与任务树为单一 4 层树——`工作区`（仅存在活跃工作流或非终态任务时默认展开，闲置默认折叠并支持「展开全部 / 折叠全部」）→ `主会话`（接入 DSH `sessionTitle` 与 `sessionProjectionCache` 读取真实标题）→ `工作流`（含无任务工作流）/ `直接派单` → `子代理与任务`；主机卡以紧凑折叠行展示探测模型池（优先路由匹配家族型号），合并剩余未就绪项；修复半屏（~514px）下标题折成 3 行的问题。
- **`设置` Tab**：窄栏友好的双行岗位卡片（`<optgroup>` 分组选具体模型 + 联动思考档位，`覆盖工具` 默认收起；缓存模式切换草稿，在 `按 5 类岗位混编` 与 `全局主力` 间来回切换不丢配置），预设卡底部防抖调用 `POST /local/workflow/preview` 实时预览；三列家族级 `model_routing` 表；默认折叠的角色装备卡片（只读开关 / 隔离单选卡片 / 下拉多选）；基础运行与维护项；侧边栏底部统一预留 `96px` 避开宿主悬浮条。

### 拆除过度防御、可靠性与跨端修复
- **简化跨项目与未登记目录访问**：移除侧边栏「关联项目」菜单与 `index.js` 中基于中文正则猜写授权的 `writeTargets` / `authorizeTarget`；后端 `dispatchLocked` 支持未登记运维目录（传入 `project_id` + 合法 `project_rel_path`）直接派单与只读查阅，保留路径安全与 `projects.yaml` 显式长期只读策略。
- **简化升级与修复 macOS 图标**：Worker 升级将 `draining` 替换为纯并发防重入 `upgrading`，移除阻塞的 `waitBackground` 等待与「等待任务结束后升级」徽标；新增纯 Go 图标嵌入与 `EnsureDarwinAppIcon` 修复 macOS `.app` 缺失图标，明确发布 `darwin-*` 前先在 app 包副本内预签名以对齐 `binary_hash`；完善 `control` 托管自恢复（`--managed-by` / `POST /local/shutdown`）与 DSH `0.3.0-rc.3` 兼容。
- **双层 CUA 5 步选模点火**：更新 `presets/dist-cua-igniter.patch.yml`（`order: 99`）与 `src/cua.js`，确保外层小模型严格按目标模型与思考档位切换后退出，找不到如实报错。
- **四端部署与实机验证**：`control-local`（`bb661986`）、`worker`（`a86c33fa`）、`macos`（预签名 `86124758`）与 `win-pc`（`windows-amd64` 托盘版 `b313123f`，未触发 CUA）四机均在线、零可升级、`/local/catalog` 零错误；`control-local` / `macos` / `win-pc` 均已消除未安装内置 CLI 噪声。CodeBuddy 只读 ACP 权限治理实机跑通（`completed` + `verdict=pass`）；内置浏览器完成 436px / 514px / 971px 三尺寸验收。

### 已知限制
- 当前 Antigravity CLI 的 `--settings` 拒绝 `hooks`、MCP 和自定义配置根；无法保证隔离或注入同步 MCP/Skills 的请求会明确报错。
- 任务完成自动回调依赖 DSH Web profile 提供的 `sessionController`；事件仅在 control 内存中保留最近 200 条。
- 同一工作树并行派单时，增量越界判定按时间窗口归属，无法区分并发任务各自改动；`darwin-arm64` 发布包为未签名构建且无对应主机实机验证；CodeBuddy 在 `end_turn` 后不随 stdin EOF 退出，驱动按 3 秒清理宽限后终止进程树并记录 `cleanup_warning` 兜底。

---

## [0.1.0-dev] - 2026-12-07

### 首版实现与隔离/实机验证（历史基线记录）
- 完成纯 Go 双模式单二进制（`control` / `worker`）、零 CGO、4 个直接依赖（`coder/websocket`、`egoist/mygo`、`yaml.v3`、`doublestar/v4`）与 `dsh-dist-agent` 极薄插件首版实现（提交 `5d503b8`），固定 `Version = "dev"` 与 `ProtocolVersion = 1`。
- `make test`、`go vet`、`make build-all` 通过：协议事实推导、任务恢复、归档裁剪（最多 30 条 / 7 天）、目录边界、MCP 白名单策略、Git 临时索引定格与漂移校验、同步冲突检测及跨平台编译。
- `tests/integration.py` 通过：隔离 Worker/Control 真实进程、重复派单幂等、断线重连对账、分离式后台任务存活、结果归档、定格/复验与取消、`needs_input` 退出码 `42` 续接；`DIST_AGENT_TEST_NATIVE=1` 额外验证 Linux 用户服务。
- 实机补验：真实 Serena MCP 检索与只读过滤、Linux/Windows 原子升级、DSH 插件热加载、右侧栏/会话标签/中英元数据与主题检查；Linux/macOS 登录自启开关及 Windows Startup 快捷方式往返通过；macOS 官方 `CuaDriver.app` 签名、辅助功能与录屏授权及截图/托盘点击验证通过。
- Windows 便携版：无参数双击 EXE 支持同目录配置启动与缺省配置原生引导界面，Token 遮蔽、独占创建保护与路径保持通过验证。
- 已知待收尾实机项：三端下次登录自启拉起、真实模型长上下文续接、桌面端无记忆会话视觉点火与 Hook 全链路、独立用户零剧透走查实跑。
