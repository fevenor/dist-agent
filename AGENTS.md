# AGENTS.md — `dist-agent` 编码智能体开发规范

在本仓库进行任何设计、编码、重构或测试前，请先完整阅读以下两份权威文档：
1. `docs/detailed-design.md`（工程实施规范，所有模块、协议、接口与验收标准以此为准）
2. `docs/implementation.md` 附录一与附录二（正向决策依据与**明确排除的方案红线**）

## 强约束与红线（不可违背）

1. **技术栈与零 CGO**：
   - Go 1.22+，全程保持 `CGO_ENABLED=0` 可交叉编译（Linux/macOS/Windows）。
   - 仅使用标准库 `net/http`、`github.com/coder/websocket`、`github.com/egoist/mygo`（通过 `//go:build !headless` 隔离）、`gopkg.in/yaml.v3`、`github.com/bmatcuk/doublestar/v4`。
   - **严禁引入** SQLite、重型 Web 框架、Docker 容器层或额外外部数据库。
2. **版本号防抖红线**：
   - `cmd/dist-agent/main.go` 中的 `Version` 必须固定为 `"dev"`，**严禁在日常提交中递增版本号**（仅人工发布 Tag 时由 `-ldflags` 注入）。
   - `internal/protocol/messages.go` 中的 `ProtocolVersion` 固定为整数 `1`；新增可选字段绝不递增协议号，解析端须向后兼容忽略未知字段。
   - `daemon_version` 不一致时仅在侧边栏软告警，**严禁断开 WebSocket 连接**。
3. **内外鉴权边界**：
   - 跨主机局域网接口统一使用静态 `Authorization: Bearer <auth_token>`。
   - 本机环回接口（`127.0.0.1:7701`、`/internal/hook`、`/local/desktop/*`）**免鉴权**（仅校验 `RemoteAddr` 为环回地址），严禁引入 `hook.secret` 或三层动态凭证。
4. **约定优于配置、通用协作与解耦**：
   - 面向写代码、深度调研、写报告、审校、数据处理、跨机运维、网页/桌面操作等通用多智能体协作（兼容 Git 仓库与普通非 Git 文件夹）。
   - 常用 `agent_templates`、`mcp_upstreams` 与默认规则维护在 `internal/defaults/defaults.go`，保持 `worker.yaml` 仅 3 行必填、无 `profile` 字段、`projects.yaml` 可选；实测 `/usr/bin/zcode` 为 Electron 桌面程序，`zcode-cli` 默认命令必须用 `z-cli acp`，严禁默认调用裸 `zcode`。
   - 严禁在代码或配置中耦合 Hindsight 等外部记忆系统。
   - `~/.dist-agent/runs/archive/` 与 `~/.dist-agent/workflows/archive/` 必须执行自动清理（最多保留 30 条且不超过 7 天），严禁永久堆积。
5. **DSH 插件边界（`plugins/dsh-dist-agent`）**：
   - 保持极薄胶水层与轻量侧边栏（顶部默认模型预设下拉 + `当前` / `总览` / `设置` 三 Tab；`设置` 只做模型优先、全下拉免手敲的热配置——排班预设、模型载体路由、角色装备与隔离、基础运行项，不做重型四层原始 YAML 编辑台），核心状态机与调度全部留在 Go 二进制中。
   - **不要**为主控统筹会话新建或 fork DSH Agent Preset；仅保留 `dist-cua-igniter` 精简预设（`order: 99`，5 步选模点火后立刻退出）配 `@deepseek-ai/dsh-tool-subagent`（`provider: spawn`, `toolName: cua_ignite`）。
6. **命名规范**：
   - 主控模式统一称 `control`（不再使用 `hub`），示例与项目标识统一使用 `kebab-case`（如 `start-a`、`demo-b`）。
   - 默认使用中文回复与中文文档注释（代码标识符使用英文）。
7. **文档与变更日志规范**：
   - `docs/` 下所有设计及规范文档**始终按当前最新版本的真实状态呈现**，不保留日期流水账、演进对比、阶段验证记录或历史版本说明。
   - 变更历史与发布记录统一独立维护在仓库根目录 `CHANGELOG.md`（日常改动记入 `[Unreleased]`，仅人工发布正式 Tag 时归档对应版本号，严守第 2 条版本号防抖红线）。
