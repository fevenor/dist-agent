package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

type ProjectMeta = protocol.ProjectMeta

const anchorRules = `# dist-agent 远端项目锚点
本目录是无源码配置锚点，不包含业务源码与 .git。先读取 AGENTS.local.md 的项目身份、远端能力索引与本机补充。
普通开发项目默认可读。dist_list(browse:true) 浏览工作机目录，未登记项目传 project_rel_path。跨项目写入须本轮用户明确指定目标，按真实项目单独派单。未经用户授权不得提交、推送、部署或变更主机。禁止因工具受限改用 SSH、自行修改主控配置或重启服务。
查看目录、读取、原文搜索优先 dist_list、dist_read、dist_search。需要符号分析或编辑时用 dist_code_tools 加载本项目 remote-<project_id> 或 remote-project MCP，不在锚点建立源码副本。
查找项目内样本、数据或产物文件（含 data/、tmp/ 等 Git 忽略目录）时，先用 dist_list 核对顶层目录，使用代码 MCP 时用 list_dir(".")，调用 find_file 必须显式传 skip_ignored_files: false（Serena 的 find_file 默认 false，但 search_for_pattern 默认 true，显式传值避免歧义）；未在项目根含忽略目录检索前，不得臆断文件不在工作机，也不得向用户索要文件。
工作流可选。简单任务直接 dist_dispatch 派单；标准与复杂协作先查 dist_catalog，自主定级并按当前生效预设（active_preset）直接调用 dist_plan(action: "create") 合成计划表供用户确认（不先问模型额度或手选 L1/L2/L3 模板），确认后调 dist_plan(action: "start") 开跑。写入前用 dist_git_status 核对基准。
轻读建表、重活委派：主控仅做轻量定向了解（读提案/目标概要与 dist_git_status），禁止自己做大范围源码巡检或在建表前擅自手工派单预检查；分析/审查交专业角色。dist_dispatch(role: ...) 默认只传 role 跟随生效预设，除非用户明确指定否则不填 model/harness；只读任务严禁要求写任何文件（含 tmp/）。
OpenSpec 提案可派单撰写、校验；涉及 OpenSpec 实施/归档、测试、编译或其他 CLI 命令须用 dist_dispatch 派发工作机，禁止主控本地跑项目 CLI。
需核对运行时输出或页面表现时，不得要求用户手工抄录界面详细信息或替代页面核对：工作机入口支持监听端口时优先在工作机起临时服务跑浏览器自检，或临时暴露局域网预览端口由主控 browser_* 直连实测并在验后 dist_cancel 回收；仅当当前入口实际受沙箱限制无法监听端口时，才退回工作机只读离线脚本或定向测试获取完整结构化输出。
严禁通过 dist_dispatch + dist_logs（如 git archive | base64 分块）向主控搬运业务源码归档，也不在主控临时目录搭建业务源码运行副本；需要运行代码就在工作机上派单运行。
过程文件仅放 tmp/<workflow_id>/；结案清理受活跃并行任务保护。用户验收并授权前不提交或推送。
精简白话汇报：面向用户汇报先用 1–2 句白话说清「当前进展、卡在哪、是否需要你拍板或动手」；需用户决策时选项收成 2–3 行直白对比。内部派单号（dsp-*）、树哈希、逐文件改动与零碎测试明细默认省略，仅在排障或追问时展开。
走查发现与会话复用：走查/盲测返回非阻断缺陷或改进项时，主控须先主动交给原 designer（复用会话）评估归类后再向用户汇报拍板，不要代为裁剪范围；同任务后续 designer/implementer 派单默认省略 session_mode（由底座自动复用同主机/工具/模型的已完成角色会话）或显式传 session_mode="resume"，工作流返工与复审也会自动复用原阶段会话（首审仍保持 new_clean 与实现隔离）；单台桌面机离线时直接省略 host_id 让底座自动回落其他在线桌面机（含本机），不要卡住等人。
`
const workflowSkill = `---
name: dist-workflow
description: 按需选择 L1/L2/L3 工作流，合成计划表并处理裁决与异常。
---
简单小事直接 dist_dispatch 派单，不必硬套流程。标准与复杂协作先查 dist_catalog，由主控自主定级并按当前生效预设（active_preset）直接调用 dist_plan(action: "create") 合成计划表给用户看（不要先用问答让用户选择模型额度或手选 L1/L2/L3 模板；仅在存在影响交付目标的真实业务歧义时再提问），写入前用 dist_git_status 核对基准。主控坚持「轻读建表、重活委派」：仅做轻量定向了解即建计划或派发 analyst / reviewer 角色，不在建表前擅自手工 dist_dispatch 预检查。用户确认或微调单步模型/思考档位（dist_plan(action: "update_node")）后，调 dist_plan(action: "start") 开跑。
可选内置模板：
- l1-quick：范围明确、低风险、单点小改动（execute）。若做到一半发现比预想复杂，调 dist_plan(action: "escalate", escalate_from: 原编号) 升为 l2-standard / l3-full 并继承基准与已有事实。
- l2-standard：标准开发或多文件协作（analyze → design → execute → review → accept）。
- l3-full：复杂跨模块、交互设计或多主机联动（analyze → outline → ui_design → detail_design → execute → review/walkthrough 并行 → accept）。
流程启动后由底座自动交接推进，等待回调唤醒，禁止逐阶段轮询、手工推进或重复派单。
异常与关口处置统一使用 dist_workflow：
- waiting_triage：调 dist_workflow(action: "triage", triage_action: ...)；普通未破界小毛病用 auto_fix 内部修好复查，争议用 dispute 中立复核，需求取舍/连续理解偏差/架构漂移或满 2 轮熔断用 ask_user 交用户拍板，换模型看现有成果接着干用 takeover（严禁搬运旧聊天记录），可交差用 ready_to_deliver。遇到模型/工具/通道异常且未配置降级规则时，严禁未经用户明确确认就擅自跨模型族 takeover 或用 update_node 改写后续阶段配置，必须先 triage(ask_user) 说明真实故障根因与可选方案等用户拍板。
- waiting_user：提示用户在侧边栏查看并拍板（也可用 dist_workflow(action: "approve", decision: approve / reject / skip / pause) 转达用户决定；reject / skip 须填 note）。
- 提前结束（不代表验收通过）：dist_workflow(action: "close", note: ...)。
同一问题连续两轮返工仍未解决时停止盲改，报告共同根因、证据和待决定项；独立审查除功能与测试外须兼顾最小必要与分层边界，零剧透盲测不得提供内部答案。工作流 reject / auto_fix 在主机/工具/模型未变时自动续接原阶段会话（首审保持 new_clean，后续复审续接原审查者会话）；走查发现的非阻断改进项先交原 designer 评估归类后再请用户拍板。未经用户明确验收与授权不得 dist_commit。
`
const orchestratorSkill = `---
name: dist-orchestrator
description: 跨机任务统筹、定格复验与独立走查纪律。
---
先用 dist_hosts/dist_status 确认主机、项目、在途任务和授权范围，再用 dist_dispatch 派单；断联保留 unknown，查询对账后决定续接，不盲目重派。
普通开发目录用 dist_list、dist_read、dist_search 或 dist_git_status，指定 project_id 或 project_rel_path。可用 dist_list(browse:true) 找到空目录或嵌套项目。参考内容仅作资料，后台派单显式传 references。仅需符号分析或编辑时用 dist_code_tools 加载本项目 remote-<project_id> 或 remote-project 代码 MCP。简单问答不直接派发重量级后台 CLI。
本轮用户明确指定写入目标后按实际目标单独 dist_dispatch。缺少权限或核验证据时说明原因，禁止用 SSH、修改配置、重启服务代替正常派单。任务失败也需核对 evidence_error 和实际增量。
工作流优先查看 dist_catalog 并通过 dist_plan(action: "create" / "start" / "escalate") 与 dist_workflow(action: "triage" / "approve" / "close") 管理，避免轮询与重复验证；completed 仅代表进程完成，交付应核对 verdict、范围和必要实测。遇到模型/工具/通道异常导致阶段失败进入 waiting_triage 时，严禁未经用户明确确认就擅自跨模型族 takeover 或用 update_node 改写后续阶段配置，必须先 triage(ask_user) 交用户拍板。
轻读建表、重活委派：主控不做大范围源码巡检或深度可行性分析，也不在建表前擅自手工派单预检查；dist_dispatch(role: ...) 默认只传 role 跟随生效预设，除非用户本轮明确要求换模型/换工具否则不得擅填 model/harness；read_only: true 任务严禁要求写任何文件（含 tmp/），OpenSpec 校验优先用 dist_code_tools 的 dist_openspec。
查找项目内样本、数据或产物文件（含 data/、tmp/ 等 Git 忽略目录）时，先用 dist_list 核对顶层目录，使用代码 MCP 时用 list_dir(".")，调用 find_file 必须显式传 skip_ignored_files: false（Serena 的 find_file 默认 false，但 search_for_pattern 默认 true，显式传值避免歧义）；未在项目根含忽略目录检索前，不得臆断文件不在工作机，也不得向用户索要文件。
需核对运行时输出或页面表现时，不得要求用户手工抄录界面详细信息或替代页面核对：工作机入口支持监听端口时优先在工作机起临时服务跑浏览器自检，或临时暴露局域网预览端口由主控 browser_* 直连实测并在验后 dist_cancel 回收；仅当当前入口实际受沙箱限制无法监听端口时，才退回工作机只读离线脚本或定向测试获取完整结构化输出。
严禁通过 dist_dispatch + dist_logs（如 git archive | base64 分块）向主控搬运业务源码归档，也不在主控临时目录搭建业务源码运行副本；需要运行代码就在工作机上派单运行。
等待后台或桌面任务优先用 dist_wait（默认 120 秒阻塞，终态或需人工介入立即返回），详细输出再按需看 dist_logs(tail_bytes)；严禁用 bash: sleep 或 wait_agent 当 sleep 循环，未确认卡死前不提前 dist_cancel。
预计 2 分钟内可完成的短任务（或只需观察首屏确认启动）最多调用 1–2 次 dist_wait。
超过 2 分钟的长耗时实施或审查任务，在 dist_dispatch 或自动流程启动成功后，可直接告知用户任务已派发在途并结束本轮；任务进入终态或 waiting_input 时插件会自动回调唤醒本会话，禁止用相同参数循环调用 dist_wait 触发宿主防死循环提醒。
开工前查询远端 HEAD、当前分支与脏文件一律调用 dist_git_status，严禁为此派发一次性 CLI 代理。
派单时填写简明中文 title；派发到非 primary_host 前先确认该主机存在目标项目目录。
实现后 dist_freeze 得到内容编号；独立审查前 dist_verify 检查无漂移，dist_diff 只读审查。主控只存锚点，代码实现、测试和 CLI 在工作机执行。
独立走查采用 new_clean，派单默认省略 host_id 与 baseline_commit（由底座自动选在线桌面机，单台走查机离线时直接回落本机或其他在线桌面机，不要卡住等人），只提供用户需求、入口与验收标准，不提供开发答案、设计结论或内部失败记录；委派 cua_ignite 时不要把观察时长放大到 60 秒，遵循内置 15–20 秒短检后立刻退出。走查返回非阻断缺陷或改进项时，主控须先主动交给原 designer（复用会话）评估归类后再汇总请用户拍板，不要代为裁剪范围。同任务后续 designer/implementer 派单默认省略 session_mode（自动复用同角色会话）或显式传 session_mode="resume"。
用户明确验收与授权前不调用 dist_commit；必须区分实测、历史、推断与未验证事项。
精简白话汇报：向用户汇报先用 1–2 句白话说清「当前进展、卡在哪、是否需要你拍板或动手」；需决策时把选项收成 2–3 行直白对比，内部派单号（dsp-*）、树哈希与细碎日志默认省略，仅在排障或追问时展开。
`

func EnsureSharedAnchorAssets(home string) error {
	for name, text := range map[string]string{"AGENTS.md": anchorRules, "skills/dist-workflow/SKILL.md": workflowSkill, "skills/dist-orchestrator/SKILL.md": orchestratorSkill} {
		if err := writeAnchorFile(filepath.Join(home, "anchor-shared", filepath.FromSlash(name)), []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Control) anchorDir(p defaults.Project) (string, error) {
	if err := defaults.ValidRelative(p.RelPath); err != nil {
		return "", err
	}
	root, err := filepath.Abs(defaults.Expand(s.Config.ProjectsRoot))
	if err != nil {
		return "", err
	}
	if real, e := filepath.EvalSymlinks(root); e == nil {
		root = real
	}
	dir := filepath.Join(root, filepath.FromSlash(p.RelPath))
	// 已有路径只允许留在根目录内；拒绝软链接目标，避免 chmod 或写入外部文件。
	current := root
	for _, part := range strings.Split(p.RelPath, "/") {
		current = filepath.Join(current, part)
		if info, e := os.Lstat(current); e == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
			return "", errors.New("锚点路径不能包含软链接或普通文件")
		} else if e != nil && !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
	}
	return dir, nil
}

func (s *Control) Anchor(p defaults.Project, meta *ProjectMeta) error {
	if p.PrimaryHost == "control-local" {
		return nil
	}
	s.anchorMu.Lock()
	defer s.anchorMu.Unlock()
	return s.anchor(p, meta)
}
func (s *Control) anchor(p defaults.Project, meta *ProjectMeta) error {
	dir, err := s.anchorDir(p)
	if err != nil {
		return err
	}
	if _, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
		return errors.New("目标目录包含 Git 工作副本，未写入锚点")
	}
	if err = EnsureSharedAnchorAssets(s.Home); err != nil {
		return err
	}
	shared, err := filepath.Abs(filepath.Join(s.Home, "anchor-shared"))
	if err != nil {
		return err
	}
	shared, err = filepath.EvalSymlinks(shared)
	if err != nil {
		return err
	}
	agents := filepath.Join(dir, "AGENTS.md")
	if info, e := os.Lstat(agents); e == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			real, e := filepath.EvalSymlinks(agents)
			if e != nil || real != filepath.Join(shared, "AGENTS.md") {
				return errors.New("已有 AGENTS.md 不是共享底座链接，未覆盖")
			}
		} else {
			b, e := os.ReadFile(agents)
			if e != nil {
				return e
			}
			if !bytes.HasPrefix(b, []byte("# 远端项目锚点提示")) && !bytes.HasPrefix(b, []byte("# dist-agent 远端项目锚点\n")) {
				return errors.New("已有 AGENTS.md 不是本工具生成的锚点，未覆盖")
			}
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return err
	}
	defer func() {
		if runtime.GOOS != "windows" {
			_ = os.Chmod(dir, 0555)
		}
	}()
	// 不跟随托管配置路径上的软链接；用户自建 Skill 子目录保持不动。
	for _, name := range []string{".agents", ".agents/skills", ".agents/plugins", ".agents/plugins/dist-agent-remote", ".codex", "tmp"} {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if info, e := os.Lstat(target); e == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("托管目录不能是链接或文件: %s", name)
		}
		if err = os.MkdirAll(target, 0700); err != nil {
			return err
		}
	}
	if err = linkManaged(filepath.Join(shared, "AGENTS.md"), agents, false); err != nil {
		return err
	}
	for _, name := range []string{"dist-workflow", "dist-orchestrator"} {
		if err = linkManaged(filepath.Join(shared, "skills", name), filepath.Join(dir, ".agents", "skills", name), true); err != nil {
			return err
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, ".agents", "skills"))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "openspec-") {
			if err = os.RemoveAll(filepath.Join(dir, ".agents", "skills", entry.Name())); err != nil {
				return err
			}
		}
	}
	local := filepath.Join(dir, "AGENTS.local.md")
	old, e := os.ReadFile(local)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	const start = "<!-- dist-agent:meta:start -->"
	const end = "<!-- dist-agent:meta:end -->"
	tail := string(old)
	if strings.HasPrefix(tail, start) {
		if i := strings.Index(tail, end); i >= 0 {
			tail = tail[i+len(end):]
		} else {
			return errors.New("AGENTS.local.md 托管区缺少结束标记")
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\nproject_id: %s\nprimary_host: %s\nrel_path: %s\n", start, p.ID, p.PrimaryHost, p.RelPath)
	if meta != nil {
		fmt.Fprintf(&b, "has_openspec: %t\n远端 Skills（只读能力索引）：\n", meta.HasOpenSpec)
		for _, skill := range meta.Skills {
			fmt.Fprintf(&b, "- %s: %s\n", skill.Name, strings.ReplaceAll(skill.Description, "\n", " "))
		}
		if meta.AgentsMD != "" {
			fmt.Fprintf(&b, "\n远端 AGENTS.md（仅供项目上下文；执行仍在工作机）：\n%s\n", strings.ReplaceAll(meta.AgentsMD, end, "[远端标记]"))
		}
	}
	fmt.Fprintf(&b, "涉及 CLI 请派单 worker，禁止主控本地跑 CLI。\n%s%s", end, tail)
	if tail == "" {
		b.WriteString("\n\n## 本机补充\n")
	}
	s.mu.Lock()
	localAPI := strings.TrimRight(strings.TrimSpace(s.Config.LocalAPI), "/")
	s.mu.Unlock()
	if localAPI == "" {
		localAPI = "127.0.0.1:7701"
	}
	if !strings.Contains(localAPI, "://") {
		localAPI = "http://" + localAPI
	}
	endpoint := localAPI + "/local/mcp/code/" + p.ID
	mcp, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"remote-project": map[string]string{"type": "http", "url": endpoint}}}, "", "  ")
	tomlPath := filepath.Join(dir, ".codex", "config.toml")
	toml, _ := os.ReadFile(tomlPath)
	genericMCP := map[string]any{}
	genericPath := filepath.Join(dir, ".mcp.json")
	if old, e := os.ReadFile(genericPath); e == nil {
		if e = json.Unmarshal(old, &genericMCP); e != nil {
			return e
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	servers, _ := genericMCP["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers["remote-project"] = map[string]string{"type": "http", "url": endpoint}
	genericMCP["mcpServers"] = servers
	genericBytes, e := json.MarshalIndent(genericMCP, "", "  ")
	if e != nil {
		return e
	}
	writes := map[string][]byte{local: []byte(b.String()), filepath.Join(dir, ".agents", "plugins", "dist-agent-remote", "plugin.json"): []byte(`{"name":"dist-agent-remote"}`), filepath.Join(dir, ".agents", "plugins", "dist-agent-remote", "mcp_config.json"): mcp, filepath.Join(dir, ".mcp.json"): genericBytes, tomlPath: []byte(replaceTOMLSection(string(toml), "mcp_servers.remote_project", fmt.Sprintf("[mcp_servers.remote_project]\nurl = %q\n", endpoint)))}
	for target, data := range writes {
		if info, e := os.Lstat(target); e == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("托管文件不能是软链接: " + target)
		}
		if err = writeAnchorFile(target, data); err != nil {
			return err
		}
	}
	legacy := filepath.Join(dir, ".agents", "mcp_config.json")
	if data, e := os.ReadFile(legacy); e == nil {
		var doc map[string]json.RawMessage
		var servers map[string]json.RawMessage
		if json.Unmarshal(data, &doc) == nil && len(doc) == 1 && json.Unmarshal(doc["mcpServers"], &servers) == nil && len(servers) == 1 && servers["remote-project"] != nil {
			if err = os.Remove(legacy); err != nil {
				return err
			}
		}
	}
	return os.Chmod(filepath.Join(dir, "tmp"), 0700)
}

func linkManaged(source, target string, directory bool) error {
	if old, err := os.Readlink(target); err == nil && old == source {
		return nil
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	if err := os.Symlink(source, target); err == nil {
		return nil
	} else if runtime.GOOS != "windows" {
		return err
	}
	if directory {
		b, err := os.ReadFile(filepath.Join(source, "SKILL.md"))
		if err != nil {
			return err
		}
		return writeAnchorFile(filepath.Join(target, "SKILL.md"), b)
	}
	b, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return writeAnchorFile(target, b)
}

func replaceTOMLSection(text, name, replacement string) string {
	var out []string
	skip, inserted := false, false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			section := strings.Trim(t, "[]")
			skip = section == name || strings.HasPrefix(section, name+".")
			if skip && !inserted {
				out = append(out, strings.TrimSpace(replacement))
				inserted = true
			}
		}
		if !skip {
			out = append(out, line)
		}
	}
	if !inserted {
		out = append(out, strings.TrimSpace(replacement))
	}
	return strings.TrimSpace(strings.Join(out, "\n")) + "\n"
}

// 活跃工作流与未知/等待输入/暂停任务均保留写入所有权。
func (s *Control) activeWorkflows(project string) (bool, map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := false
	ids := map[string]bool{}
	for _, t := range s.tasks {
		if t.Request.ProjectID == project && !protocol.IsTerminal(string(t.State)) {
			active = true
			ids[t.Request.WorkflowID] = true
		}
	}
	for _, f := range s.workflows {
		if f.ProjectID == project && isWorkflowOpenStatus(f.Status) {
			active = true
			ids[f.WorkflowID] = true
		}
	}
	return active, ids
}
func (s *Control) CleanAnchorTmp(home, projectRelPath, workflowID string, force bool) (int, error) {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if workflowID != "" && !defaults.ValidID(workflowID) {
		return 0, errors.New("非法 workflow_id")
	}
	p := defaults.Project{RelPath: projectRelPath}
	s.mu.Lock()
	for id := range s.projects {
		v := s.projectLocked(id)
		if v.RelPath == projectRelPath {
			p = v
			break
		}
	}
	s.mu.Unlock()
	if p.ID == "" || p.PrimaryHost == "control-local" {
		return 0, errors.New("未知锚点")
	}
	active, ids := s.activeWorkflows(p.ID)
	if !force && active && (workflowID == "" || ids[workflowID]) {
		return 0, nil
	}
	s.anchorMu.Lock()
	defer s.anchorMu.Unlock()
	dir, err := s.anchorDir(p)
	if err != nil {
		return 0, err
	}
	if _, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
		return 0, errors.New("真实工作副本不执行锚点清理")
	}
	dir = filepath.Join(dir, "tmp")
	if info, e := os.Lstat(dir); e == nil && info.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("tmp 不允许软链接")
	}
	if force || !active {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		n := 0
		for _, entry := range entries {
			if err = os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return n, err
			}
			n++
		}
		return n, os.Chmod(dir, 0700)
	}
	target := filepath.Join(dir, workflowID)
	if _, err = os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return 1, os.RemoveAll(target)
}
func (s *Control) cleanOrphanTmp(now time.Time) error {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	s.mu.Lock()
	if len(s.corruptedWorkflows) > 0 {
		// R08：存在无法识别归属的损坏台账时暂停孤儿临时目录破坏性清理。
		s.mu.Unlock()
		return nil
	}
	projects := make([]defaults.Project, 0, len(s.projects))
	for _, p := range s.projects {
		projects = append(projects, p)
	}
	s.mu.Unlock()
	for _, p := range projects {
		if p.PrimaryHost == "control-local" {
			continue
		}
		active, ids := s.activeWorkflows(p.ID)
		// 无 workflow_id 的活跃任务可能使用任意 tmp 文件，保守保留。
		if active && ids[""] {
			continue
		}
		dir, err := s.anchorDir(p)
		if err != nil {
			return err
		}
		if _, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
			continue
		}
		dir = filepath.Join(dir, "tmp")
		s.anchorMu.Lock()
		if info, e := os.Lstat(dir); e == nil && info.Mode()&os.ModeSymlink != 0 {
			s.anchorMu.Unlock()
			return errors.New("tmp 不允许软链接")
		}
		entries, e := os.ReadDir(dir)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			s.anchorMu.Unlock()
			return e
		}
		for _, entry := range entries {
			info, e := entry.Info()
			if e != nil {
				continue
			}
			if !ids[entry.Name()] && now.Sub(info.ModTime()) > 24*time.Hour {
				if e = os.RemoveAll(filepath.Join(dir, entry.Name())); e != nil {
					s.anchorMu.Unlock()
					return e
				}
			}
		}
		s.anchorMu.Unlock()
	}
	return nil
}

// Windows 的只读文件位会阻止替换，更新时暂时解除并恢复。
func writeAnchorFile(path string, data []byte) error {
	if runtime.GOOS == "windows" {
		if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() {
			if e = os.Chmod(path, 0600); e != nil {
				return e
			}
			defer os.Chmod(path, 0444)
		}
	}
	return worker.AtomicWrite(path, data, 0444)
}
