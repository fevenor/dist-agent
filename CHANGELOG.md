# Changelog

所有对 `dist-agent` 的显著变更均记录在本文件中，格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)。
日常开发改动记入 `[Unreleased]`；仅人工发布正式 Tag 时归档为对应版本，严禁自行递增源码版本号。

## [Unreleased]

### 跨项目协作与执行核验
- 普通开发工作区可按项目 ID 或工作机相对目录直接查阅代码及 Git 信息。关联面板可浏览嵌套和空目录、收藏项目并撤销对话写授权。刷新时重读项目配置并保留发现项。
- 支持用户在对话中明确授权向其他开发项目单独派发后台写任务，限定来源会话、目标主机和目录。保留长期只读策略与独立、走查隔离。
- 后台写任务默认核对 Git 全量与本轮增量，失败、超时也收集证据。新增可选 `evidence_error` 报告核验缺口，普通非 Git 任务保留执行结果。
- 自动流程预检限定主工作机，按角色结果继承定格并要求取证。修复非法测试统计误判通过、人工确认和断联漏通知、等待输入时误结案。
- 续接继承基准、候选树与取证要求并检查并发。通过可选 `resume_from` 标明等待输入的旧单，工作机受理续单后收尾旧单。
- 插件适配 DSH 0.2.3-alpha.2 和 0.2.3-alpha.4。补齐 Intel Mac 和 Linux amd64 桌面构建，`make test` 限定 `cmd` 和 `internal`。

### 角色与协作流程
- 支持可选 `agents.yaml` 与 `workflows.yaml`。按工作机、harness 及模型能力选择执行入口，逐单记录模型、推理强度、Skills、MCP 和隔离配置，续接时核对原始快照。
- Go 调度器支持自动交接、定格、独立审查、统筹决策、用户确认及集中返工。区分进程状态和业务结论，遇到测试统计冲突、范围越界或证据不足时暂停。
- 新增原生目录、按行读取与文本搜索，后台任务按需加载只读参考工具。DSH 默认按需挂载项目 MCP。
- 代码 MCP 延迟启动，默认最多保留两个上游，Serena 和 Desktop Commander 默认空闲三分钟后回收。周期性工作机快照省去归档读取，状态接口支持摘要与单笔详情。
- DSH 当前页增加编队、时间线、发起要求、执行回报和证据查看。面板可管理临时参考和确认流程阶段，设置页展示个人执行配置。
- 修复未配置可选项目字段时 DSH 拒收角色目录、面板刷新后重复显示只读参考，以及执行时序缺失起止时间的问题。

### 可靠性与侧边栏
- Control 区分 Pong 和 hello 时间，按连续失败次数与 45 秒期限判定失联。Worker 读超时后主动断开并随机退避重连。
- Worker 隔离损坏的任务记录。异常 `.done` 连续 3 次解析失败或编号不匹配时报告工具错误并保留原文件。补齐上游网关与连接超时分类。
- 后台任务取消或超时先请求正常退出。桌面 Hook 追加日志，`output.log` 达到 64 MiB 时保留一份轮转备份，增量读取支持跨文件续行。
- 升级期间双方拒绝新单。校验通过后等待后台任务，最多 10 分钟。Unix 独立程序保留 `.prev`，macOS 应用包重签失败时回滚。CLI 与 DSH 升级请求支持长时间排水。
- 按主机、实例与项目内容跳过重复配置，Worker 跳过无变化的策略写入，Control 复用日志 HTTP 客户端。
- DSH 当前页合并子会话派单，总览按工作区、主会话、子会话和任务展示，在途分支默认展开。优化会话短编号、流程步骤、错误翻译、摘要预览及底部留白。

### 新增
- AgentTemplate 增加可选 runtime 家族声明；自定义入口按声明、内置名或可执行文件基名继承只读、隔离及 stdin 策略，支持 cmd: [] 屏蔽入口；Codex 隔离配置保留并展开 model_catalog_json 路径。
- DSH Host 支持热读取本机 orchestrator.local.md 统筹补充，正文限制 16 KiB 并安全截断 UTF-8；个性化内容留在运行目录，仓库仅提供通用插槽。
- **主控本地免鉴权代码 MCP 代理**：`control`（`127.0.0.1:7701`）新增 `ALL /local/mcp/code/{project_id}` 透明反代，消除各本地客户端 Token 与 IP 漂移问题；主控锚点统一指向本机回环代理并生成 Antigravity 插件目录（`.agents/plugins/dist-agent-remote/`）、Codex 配置（`.codex/config.toml`）与通用 `.mcp.json`。
- **跨机工作区接入与只读映射**：DSH 接管 `directoryFlow` 槽位实现左栏「本地目录 ｜ 跨机工作区」双 Tab 选择器；`control` 新增 `fs.browse`、`project.meta_pull`、`/local/browse`、`/local/workspace/attach|refresh|clean-tmp`，Host 联动 `ctx.workspaceRegistry` 与 `ctx.mcpManager` 动态注册并按会话 `cwd` 限制可见项目 MCP。
- **集中只读锚点与可写 `tmp/`**：引入 `~/.dist-agent/anchor-shared/` 集中只读底座与软链接挂载，保留本机项目独有 Skill 扩展位与 `AGENTS.local.md` 远端能力索引；映射目录仅 `tmp/`（`0700`）可写，并按 3 条确定性规则（无并发任务全清、并行按 `tmp/<workflow_id>/` 精准清、孤儿超 24h 自动清）自动清理。
- **受控规划 CLI 白名单（`dist_openspec`）**：当工作机项目目录包含 `openspec/` 时，`/mcp/code/{project_id}` 注入固定参数数组 `dist_openspec` 工具（绝不经过 shell），区分只读查询与受只读门控拦截的写命令 `new change`，支持主控直接担任 OpenSpec 方案设计者。
- **`worker` 零污染运行时加载与 Cron 差异定时同步**：同步包仅解包到 `~/.dist-agent/synced/<bundle>/`，后台拉起 Agent 时按次组装隔离环境（`dsh --patch` / 隔离 `CODEX_HOME` / `agy --settings`）并对支持的入口在 `new_clean` 与 `walkthrough` 任务中屏蔽外部全局 Hook；`control` 支持纯标准库 5 段 Cron（默认 `"0 9,21 * * *"`），仅存在哈希差异时触发同步。
- **轻量流程分级与主机二进制指纹**：新增 `~/.dist-agent/workflows/` 轻量 `L1/L2/L3` 流程台账与 `dist_workflow` 工具（支持多轮动态调级）；`host.hello` 补充可选 `binary_hash` 与 `build_time`，`/local/state` 暴露 `release` 各平台就绪状态。
- **DSH 侧边栏三 Tab 界面**：基于 `--dsw-alias-*` 主题 Token 重绘为 `当前`（聚焦当前会话，新会话自动回退所属工作区）/ `总览`（`工作区 → 会话 → 任务` 树、主机与升级、资产）/ `设置`；渲染拆分为纯展示层 `views.js` 与接线层 `client.js`，范围切换收口为主 Tab。任务卡显示派单标题、会话复用标签（新建 / 续接 #短哈希 / 独立 #短哈希）与关联流程，「总览」角标只反映告警（失联 > 可升级 > 运行中），资产弹窗支持按 Tab 直达，「添加主机」向导提供各平台安装包下载入口与安装命令只读预览。
- **非跨机工作区严格隔离**：跨机协作提示词与 `orchestrator.local.md` 补充只在已挂载跨机项目（`primary_host` 非空且非 `control-local`）的会话作用域注入；其他会话屏蔽并拦截 `dist_*`、`cua_ignite` 与 `mcp__remote-*`。控制面对 `dist_workflow(init)`、`/local/freeze|verify|commit|diff`、`/local/git-status` 校验已登记的跨机项目，纯本地工作区不再建出游离流程。
- **任务完成自动回调**：`control` 新增 `GET /local/events` 长轮询事件流（最近 200 条的有界队列；仅实时变更产生事件，`hello` 历史回填不产生，失联重连后仅对已跟踪且回填后状态变化的任务补发；按 `(dispatch_id, state)` 去重；启动同步水位不重放历史）。插件后台监听并经 `agent.followup` 自动唤醒派单会话再 `flush`，统筹提示词与内置技能区分 2 分钟内的短任务（`dist_wait`）与长任务（派单后收尾、等待回调），不再用相同参数循环 `dist_wait`。
- **`dist_git_status` 只读工具**：Worker 新增 `git.status` 命令，`control` 新增 `POST /local/git-status`，返回远端项目 `HEAD`、分支、脏文件、未跟踪文件与最近提交（不刷新索引），替代为查询 Git 状态而派发的一次性代理。
- 派单支持可选 `title`；流程台账新增 `session_ids` 记录跨会话接力（`reclassify` 可更新流程标题），`advance` 到进行中/待确认阶段时直接设为 `current_stage`。

### 修复
- Worker 上报进程生命周期 instance_id，使同版本快速重启仍能触发项目 MCP 重连；派单 accepted 立即进入 running，旧回执不覆盖更新的执行事实。
- 新增单共享广播通道驱动的 /local/wait 与 dist_wait（默认 120 秒、最多 150 秒），超时尽力附加 4 KiB 日志；模型查询支持精确 dispatch_id 并移除原始长提示词，终态视图按 30 条/7 天裁剪。
- CUA 回收工具支持确认最终回复后的 completed，桌面 Hook 摘要统一受 16 KiB 限制；缺失可选日志与走查同步包提供明确提示，代理对象/数组 summary 可兼容解析。
- MCP 空闲回收保留 HTTP 会话，原会话在上游退出后按需重建，初始化预算延长至 90 秒；失败进程及时清理，SSE 随会话删除、淘汰或网关关闭结束。
- DSH Host 根据主机重连和构建指纹变化刷新已注册代码 MCP；Control CUA 客户端仅对既有会话的明确 HTTP 404 自动重新初始化并重试一次。
- 完善 11 个 dist_* 工具的字段说明、枚举及必填约束；dist_status 仅返回运行摘要，dist_logs 默认读取尾部 32 KiB，Control 日志默认取最新尾部 1 MiB，并返回截断与总字节信息。
- 扩展 OpenSpec 只读参数白名单及 new change 的 --schema/--json，保持路径校验和审查只读门控；后台任务摘要限制为 UTF-8 安全的 16 KiB，完整输出保留在日志中。
- 统筹提示与 Skill 明确简单只读查询优先使用代码 MCP，按状态和尾部日志判断后台进展，避免用 wait_agent 充当 sleep 循环或过早取消任务。
- 修复 DSH resume 选项拆开 `--session-id` 与参数值的问题；同步规则改为原文提示词前缀，避免 persona 严格模板插值。
- 远端挂载项目标识限制为 25 字符及 MCP 安全字符；Host 隔离单项目 MCP 注册失败，并对未映射本地会话屏蔽远端代码工具。
- 发布包指纹按大小/修改时间缓存并流式计算；全量升级跳过 `control-local`，显式选择返回可读提示。
- 锚点采用实际 `local_api` 并规范化共享底座软链接路径；刷新局部失败增加聚合错误；Worker 上线或重连补齐仅在主控登记的项目。
- 补齐可执行文件修改时间对应的 `build_time`，修正主控配置示例注释归属。
- DSH 插件补齐 `dist_verify`、`dist_logs`、`dist_diff`、`dist_workflow` 工具并过滤 `dist_status` 空参数。
- 修复 `allowed_write_paths` 为空时误报全量越界、域名/mDNS 连接时同步与升级下载被拦截、`Dispatch` 失败残留幽灵 `unknown` 任务、Windows 升级 `.old` 残留卡死、后台 CLI 模板参数顺序与非交互审批策略缺陷，以及日志增量解析。
- 越界判定按单次派单增量计算：Worker 在派单启动时记录工作树快照 `pre_tree_hash`，结束时上报 `task_changed_files` / `task_changed_files_known`，`control` 优先据此判定 `out_of_scope_files`（旧版 Worker 回退全量 `changed_files`），消除开工前未跟踪文件与前序轮次合法改动被误报为越界。
- 修复流程 `current_stage` 被遗留的 `waiting_user` 阶段掩盖的问题：进行中阶段优先于待确认阶段。
- 修复跨会话接力推进流程时「当前」视图匹配不到流程的问题（`wf.session_id` 停留在首建会话）。
- Worker 项目目录不存在时返回「主机 X 不存在项目目录 ~/projects/...」的可读错误，不再暴露底层 `lstat` 报错；任务末尾 JSON 约定改为至少包含 `event` 与 `summary`，允许携带 `verdict` 等任务自定义字段。
- 修复侧边栏 `client.js` 残留已删除的 Scope 切换状态导致的运行时 `ReferenceError`，并补齐 `current_session` 新增字段的插件测试断言。
- 修复移除项目下拉后「当前会话」范围下工作区上下文条（审查只读开关、待验定格条、清空 `tmp/`、资产入口）随会话产生派单而消失的问题；总览会话短标识不再因固定的 `session-` 前缀而全部相同。

- **自动回调消除已消费任务的冗余唤醒与连环唤醒**：`dist_wait` 返回、`dist_status` 读到终态、`dist_cancel` 取消成功均登记消费确认，对应事件不再唤醒；事件按会话缓冲、300 毫秒去抖，并在该会话有在途 `dist_wait` 或 agent 仍在运行时等待本轮结束后再判定；同一会话多条未消费事件合并为一条批量通知，只唤醒一次。
- `dist_wait` 在任务仍运行时于返回中附带停手 `hint`，并把 `timeout_sec` 说明改为引导长耗时任务直接结束本轮、等待自动回调，避免相同参数循环调用触发宿主防死循环提醒。
- 统筹提示词与内置技能补充三条纪律：检索样本须先 `list_dir(".")` 且 `find_file` 显式传 `skip_ignored_files: false`（含 Git 忽略目录），不得臆断文件不在工作机或向用户索要；沙箱禁端口时派单运行只读离线脚本获取结构化输出，不要求用户抄录界面信息；严禁经 `dist_dispatch` + `dist_logs` 以 `git archive | base64` 向主控搬运业务源码或在主控搭建运行副本。
- 修复 `429 Too Many Requests` 被归为 `business_or_test_failed`：补充 `too many requests` 与 `使用上限`，`429` 在与限流或 HTTP 语义词共现时归为 `quota_exceeded`（避免行号、提交哈希或断言数值中的 `429` 误判）。
- 修复 `dsh` 家族派单全部失败（`unknown option '--patch'`）：运行期 `--patch` 是 `dsh` 外层启动器的选项，必须插在第一个应用参数之前；此前被插到 `--json` 之后，启动器已开始透传、内层应用拒绝。新增 `dshLauncherOptions` 按启动器规则插入（位于模板级 `--patch` 之后、`--json` / `--permission-mode` / `--session-id` / `-` 之前），`codex` / `agy` 等入口保持原插入位置；同时更正了一条把错误位置写成期望值的旧断言。
### 已知限制
- 当前 Antigravity CLI 的 `--settings` 拒绝 `hooks`、MCP 和自定义配置根；`agy` 使用 JSONL stdin 与 `conversation_id`，普通任务可加载规则前缀与有效权限设置，无法保证隔离或注入同步 MCP/Skills 的请求明确报错。此项需要支持相应能力的 CLI 后才能完成全量运行时验收。
- DSH headless 需在目标机具备可用的模型路由与凭据；参数、stdin 和 JSONL 结构可独立验证，缺少凭据不会被视为任务成功。
- 集成测试在固定端口被已有服务占用时自动使用独立 Linux 网络命名空间，不停止宿主服务。
- 任务完成自动回调依赖 DSH Web profile 提供的 `sessionController`；其他运行环境只记录一次告警、不唤醒会话。事件仅在 control 内存中保留最近 200 条，control 重启后序号从头开始（插件启动与重启后均先同步水位，不重放历史）。
- 同一工作树上并行派单时，增量越界判定按时间窗口归属，无法区分并发任务各自的改动；插件侧 HTTP 超时须大于 `/local/events` 的 25 秒长轮询。

---

## [0.1.0-dev] - 2026-12-07

### 首版实现与隔离/实机验证（历史基线记录）
- 完成纯 Go 双模式单二进制（`control` / `worker`）、零 CGO、4 个直接依赖（`coder/websocket`、`egoist/mygo`、`yaml.v3`、`doublestar/v4`）与 `dsh-dist-agent` 极薄插件首版实现（提交 `5d503b8`），固定 `Version = "dev"` 与 `ProtocolVersion = 1`。
- `make test`、`go vet`、`make build-all` 通过：协议事实推导、任务恢复、归档裁剪（最多 30 条 / 7 天）、目录边界、MCP 白名单策略、Git 临时索引定格与漂移校验、同步冲突检测及跨平台编译。
- `tests/integration.py` 通过：隔离 Worker/Control 真实进程、重复派单幂等、断线重连对账、分离式后台任务存活、结果归档、定格/复验与取消、`needs_input` 退出码 `42` 续接；`DIST_AGENT_TEST_NATIVE=1` 额外验证 Linux 用户服务。
- 实机补验：真实 Serena MCP 检索与只读过滤、Linux/Windows 原子升级、DSH 插件热加载、右侧栏/会话标签/中英元数据与主题检查；Linux/macOS 登录自启开关及 Windows Startup 快捷方式往返通过；macOS 官方 `CuaDriver.app` 签名、辅助功能与录屏授权及截图/托盘点击验证通过。
- Windows 便携版：无参数双击 EXE 支持同目录配置启动与缺省配置原生引导界面，Token 遮蔽、独占创建保护与路径保持通过验证。
- 已知待收尾实机项：三端下次登录自启拉起、真实模型长上下文续接、桌面端无记忆会话视觉点火与 Hook 全链路、独立用户零剧透走查实跑。
