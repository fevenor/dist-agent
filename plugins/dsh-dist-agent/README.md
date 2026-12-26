# 跨机协作（dsh-dist-agent）

DSH 的薄桥接插件：自动启动并保活本机 `dist-agent control`，提供十九个 `dist_*` 工具、轻量三 Tab 侧边栏（`当前` / `总览` / `设置`）和桌面选模点火委派；`dist-cua-igniter` 为桌面点火专用预设。状态推导、计划合成、流程调度、模型探测、MCP 转发、同步和定格操作都由 Go 核心承担。

## 安装与构建

兼容 DSH **0.2.3-alpha.2**、**0.2.3-alpha.4** 和 **0.3.0-rc.3**，Node.js **24.9+**。先构建 Go 二进制并放入 PATH，再准备 `~/.dist-agent/control.yaml`。

```bash
cd plugins/dsh-dist-agent
npm install
npm run build
npm test
# 安装到所用 DSH profile；使用此目录的绝对路径。
dsh plugin --profile web add /absolute/path/to/dist-agent/plugins/dsh-dist-agent
```

浏览器插件通过 DSH 原生 `window.__ModuleLoader__` 载入，`build.mjs` 将客户端打包到 `dist/client.js`，React 复用宿主实例；Host 代码直接使用 ESM。`prepare` 会在本地安装时构建，发布/复制包需携带 `dist/`。`locale/en.json`、`locale/zh.json` 提供插件管理器与界面的名称和说明，`./icon` 导出项目 SVG，点火工具子路径也提供自己的中英文说明。正式控制进程保留运行；插件卸载不会中断在途任务。

主控继续使用 DSH 原生对话能力（如 `standard` / `ptc`），不新建或 fork 主控 Preset。Bundle 注册桥接、`cua_ignite`（`provider: spawn`、`maxDepth: 1`）和末位点火预设（`order: 99`）。预设只含外层 5 步选模点火指令与桌面桥接工具，不含终端或代码编辑工具。

## 协作工具

| 工具 | 用途 |
|---|---|
| `dist_catalog` | 查询主机自动探测的模型与思考档位、`model_routing` 配对、预设、角色和流程模板 |
| `dist_plan` | 开干前合成计划草案（`create`）、从 L1 升级到 L2/L3（`escalate`）、单步微调模型/档位/工具/主机（`update_node`）及确认开跑（`start`） |
| `dist_workflow` | 流程推进与异常处置（`triage` 支持 `auto_fix` / `dispute` / `ask_user` / `ready_to_deliver` / `takeover`；保留 `init`/`start`/`continue`/`retry`/`advance`/`reclassify`/`close`） |
| `dist_hosts` | 查看主机在线状态、自动探测到的可用工具与版本软告警 |
| `dist_dispatch` | 单步派单并记录主控会话 ID；支持写代码、调研、写报告、审校、数据处理、跨机运维和桌面任务 |
| `dist_status` | 按项目或主会话查询任务、流程、待验内容编号和主机摘要 |
| `dist_wait` | 阻塞等待短任务终态或需人工介入（长耗时任务派单后可直接结束本轮等待自动回调） |
| `dist_cancel` | 请求取消；桌面任务等待确认实际停止 |
| `dist_logs` | 按需读取任务日志尾部 |
| `dist_list`、`dist_read`、`dist_search` | 浏览工作机目录、按行读取或按字面搜索，支持 `project_id` 和 `project_rel_path`（含普通非 Git 文件夹） |
| `dist_code_tools` | 仅需符号分析或编辑时按需挂载当前项目的代码 MCP |
| `dist_git_status` | 只读查询远端项目 Git 状态（禁止派一次性代理跑 `git status`） |
| `dist_mcp_readonly` | 项目审查只读开关 |
| `dist_freeze`、`dist_verify`、`dist_diff`、`dist_commit` | 定格待验内容编号（Git 树哈希或非 Git 目录清单指纹）、防漂移复验、查看差异，仅在用户明确验收并授权后正式提交 |

## 轻量侧边栏

不常改的拓扑、密钥和模板全部留在 YAML 文件里，侧边栏不做重型四层编辑台（没有原始 YAML 文本框），只保留高频使用的四大块：

1. **顶部「默认模型预设」下拉栏**：显示连接状态、刷新按钮，以及一键切换当前默认模型预设（调用 `POST /local/preset/active`）；预设下拉独占一行、弹性占满宽度（单行省略、悬浮看全名）。
2. **`当前` Tab**：
   - 工作区上下文条（项目名、主工作机、审查只读开关、待验内容编号短指纹、清空 `tmp/` 与资产弹窗入口）及关联只读参考；
   - **工作流模板与当前阵容（`TemplateLineupSection`）**：把 `l1-quick` / `l2-standard` / `l3-full` 套用当前生效的默认模型预设，逐阶段紧凑展示「阶段名 · 岗位 · 具体模型 · 思考档位 · 工具载体」与人工关卡 / 定格 / 冒烟 / 并行 / 可选 / 最大自修轮次标记；可切换 L1 / L2 / L3，切顶部预设下拉后立即刷新；没有活跃流程时默认展开，有活跃流程时默认折叠成一句「L1 / L2 / L3 · 当前预设：…」（只显示预设短名、完整名称悬浮可见）。解析与主控 planner 同口径（`previewWorkflowStages`），工具不可用、没有该模型或桌面端缺载体时给出警示，未写具体模型时给出软提醒；
   - **最近工作流**：当前项目的已归档流程（`recent_workflows`）默认折叠，展开可见标题、模板、终态、时间、各阶段状态芯片与结论摘要——流程归档后不再「蒸发」；
   - **计划表与实时进度卡（`WorkflowCard`）**：展示流程级别、`L1 → L2` 升级标记、熔断徽章与告警提示；在 `plan_draft`、`waiting_user`、`waiting_triage`、`blocked` 或支持换模型接手时，每一步直接内嵌「模型」下拉框与「思考档位」联动下拉框（模型下拉按 `<optgroup label="主机 · 工具">` 分组、首选主机的分组排在最前，选项来自 `state.harnesses` 自动探测池，切换模型自动就近对齐有效思考档位并调用 `/local/workflow/update-node`，可展开微调工具/主机）；
   - **拍板决策卡（`WorkflowDecision`）**：在 `plan_draft` 时一键「确认计划开跑」；在 `waiting_user` / `waiting_triage` / `blocked` 时展示摘要与熔断原因，一键「批准放行 / 确认验收」、「打回修改」或「换模型接着干」（调用 `triage(takeover)`）；另有「关闭流程」辅助按钮（两步确认后归档，不代表验收通过）；
   - 保留代理编队、执行时序（跨度超过 24 小时默认只看近 24 小时，可切换全部历史）、派单详情（含延长超时）与日志抽屉。
3. **`设置` Tab（`SettingsView`，模型优先、全下拉免手敲）**：草稿独立于轮询状态，切 Tab 不丢、刷新不冲掉未保存改动。
   - **模型排班预设**：选择 / 新建 / 删除预设、改显示名称，用两张带单选标记与说明的卡片切换「按 5 类岗位混编」与「全局主力」（内置预设与用户配置按 ID 合并、删除后会被默认值补回，因此不可删除只可改写）；预设下拉独占一行，新建 / 删除按钮在次行。每个岗位是一张两行紧凑卡片：首行岗位名 + 按当前草稿解析出的载体标签（工具不可用 / 没有该模型 / 桌面端缺载体时转黄）+「覆盖工具」开关（默认收起，仅当槽位已显式指定 `harness` 时展开）；次行「具体模型」下拉按模型族 `<optgroup>` 分组、列出探测池去重后的型号并标注顶配 / 快速档，选中即同步写入 `model_family` + `model` 并按新型号的档位就近对齐思考档位；右侧「思考档位」严格联动该型号；旧配置只写家族时保留「未指定具体模型（暂沿用家族默认）」选中项并提示；面板宽度不足 400px 时「具体模型」与「思考档位」折为单列堆叠；
   - **套用到工作流预览**：预设卡底部用正在编辑的草稿（预设 + 家族路由）实时解析 L1 / L2 / L3 各阶段的岗位、具体模型、思考档位与工具，改任一项立即变化；
   - **模型载体路由**：三列家族路由表（模型族 / CLI 首选 / 桌面端首选；极窄面板下家族名独占一行），候选只列实际探测到该家族模型的工具，当前值不在候选里时标注「未探测到」；少数特殊岗位需换工具时在上方岗位卡片点开「覆盖工具」；
   - **岗位角色装备与隔离**：7 个角色默认折叠成紧凑摘要行（角色名 · ID · 岗位类型 · 隔离级别 · 只读 · 注入 X / 屏蔽 Y，窄栏下自动折行），点开后是「只读运行」开关 + 三张带说明的 `isolation` 单选卡片（常规 / 独立只读 / 零剧透）+ 三个下拉多选（`inject_skills` / `enable_heavy_mcps` / `block_native`，没有可选项时禁用并说明如何补充），`zero_spoiler` 自动清空并锁定前两项；
   - 前三项经 `GET /local/config/agents` 读取、`POST /local/config/save` 带 `base_revision` 保存（`409` / `422` 保留草稿并提示重新加载）；
   - **基础运行与维护**：定时差异同步 Cron（实时校验并预览下次检查）、默认主工作机、默认代码 MCP、无进展提醒、控制面接口只读展示与 `保存设置`（`POST /local/settings`），以及 `刷新锚点` / `立即同步` / `重新探测模型`。
4. **`总览` Tab**：
   - **跨项目工作流（`OverviewWorkflowsSection`）**：全部项目的活跃 / 草案 / 待拍板流程置顶（项目、标题、模板或等级、状态、当前阶段与进度芯片），其下是默认折叠的「近期归档流程」；没有活跃流程时给出空态说明与可用模板摘要；
   - 按 `工作区 → 主会话 → 子会话 → 任务` 折叠的任务树；
   - 主机健康卡片；各主机已自动探测的工具与模型池以紧凑折叠行呈现（收起只显示工具名、运行面、模型数与预览型号——预览型号优先挑 `model_routing` 里把该工具设为家族载体的那个家族的型号；展开看按展示名去重的模型标签，完整 ID 与档位在 `title` 中），未就绪的工具合并成一行灰字摘要；以及「重新探测模型」按钮（调用 `POST /local/capabilities/refresh`）；
   - 规则同步、逐机升级弹窗与共享资产预览。

## 作用域隔离、回调与双层 CUA 选模点火

Host 侧 `bridge.js` 默认开启 `autoStartControl`，探测失败时会短重试并在存在 `systemd` / `launchd` 系统服务时等待托管拉起，绝不抢跑脱离管控的裸进程；仅无系统服务时以 `--managed-by plugin-fallback` 兜底启动。

跨机协作工具与大白话通用协作提示词只在当前 `cwd` 属于已挂载跨机项目（`primary_host` 非空且非 `control-local`）的会话作用域内开放；未映射目录和本地目录一律屏蔽 `dist_*`、`cua_ignite` 与 `mcp__remote-*`。

Host 长轮询 `/local/events` 并去重、300ms 去抖后按需唤醒原主控会话；普通 `auto` 阶段顺畅交接不打扰主控，仅在遇到 `needs_ignition`、`waiting_triage`、`waiting_user`、`unknown` 或终态时回调唤醒。

桌面任务由主控调用 `cua_ignite` 委派给 `dist-cua-igniter` 外层小模型执行 **5 步选模点火**：1) 打开/激活桌面软件并切到项目；2) 新开干净/无痕对话（`new_clean` / `zero_spoiler` 确认不了就报 `failed`）；3) 在软件界面模型与思考档位选择器中切换成派单指定的模型与档位（找不到老实报 `failed`，严禁偷偷用默认模型冒充）；4) 用 `dist_set_clipboard` 贴入指令发送；5) 确认开始干活后报 `dist_cua_report(event: started)` 并立刻退出，绝不傻等轮询。

## 开发验证

```bash
cd plugins/dsh-dist-agent
npm run check
npm run build
npm test
```

`npm test` 覆盖十九个工具注册与字段校验、`dist_plan` / `dist_workflow(triage)` 调用、Remote 动作透传、双层 CUA 5 步选模描述、非跨机工作区隔离、事件回调去抖合并、顶部预设下拉、三 Tab 结构、`WorkflowCard` 分组模型下拉 + 思考档位联动、拍板 / 接手 / 关闭流程交互、执行时序 24 小时窗口、`OverviewHostsSection` 紧凑模型池与去重、`SettingsView` 四个分区的联动与保存回调（含 `base_revision` 冲突保留草稿、读取失败重试）。
