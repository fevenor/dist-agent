# Changelog

所有对 `dist-agent` 的显著变更均记录在本文件中，格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)。
日常开发改动记入 `[Unreleased]`；仅人工发布正式 Tag 时归档为对应版本，严禁自行递增源码版本号。

## [Unreleased]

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
