package protocol

import (
	"encoding/json"
	"time"
)

// ProtocolVersion 控制面协议主版本号（向后兼容新增可选字段时绝不递增）。
const ProtocolVersion = 1

const (
	HeartbeatInterval    = 15 * time.Second
	HeartbeatPingTimeout = 10 * time.Second
	HeartbeatTimeout     = 45 * time.Second
	HeartbeatMaxMisses   = 3
)

// ExitCodeNeedsInput 约定退出码：一次性 CLI 遇到需要人工拍板/授权时返回此退出码。
const ExitCodeNeedsInput = 42

// Envelope WebSocket 控制面统一外层信封。
type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	TS      string          `json:"ts"`
	Payload json.RawMessage `json:"payload"`
}

// HostHello Worker 上线与重连对账的首条必发消息。
type HostHello struct {
	Entries             map[string]Entry     `json:"entries,omitempty"`
	ActiveCodeProcesses int                  `json:"active_code_processes,omitempty"`
	ProtocolVersion     int                  `json:"protocol_version"`
	Capabilities        []string             `json:"capabilities,omitempty"`
	SyncItemDigests     map[string]string    `json:"sync_item_digests,omitempty"`
	HostID              string               `json:"host_id"`
	OS                  string               `json:"os"`
	Arch                string               `json:"arch"`
	DaemonVersion       string               `json:"daemon_version"`
	InstanceID          string               `json:"instance_id,omitempty"`
	BinaryHash          string               `json:"binary_hash,omitempty"`
	BuildTime           string               `json:"build_time,omitempty"`
	SyncHash            string               `json:"sync_hash"`
	DiskFreeGB          float64              `json:"disk_free_gb"`
	Draining            bool                 `json:"draining,omitempty"`
	DesktopCapable      bool                 `json:"desktop_capable"`
	DesktopPaused       bool                 `json:"desktop_paused"`
	Agents              []string             `json:"agents"`
	MCPBaseURL          string               `json:"mcp_base_url"`
	MCPEndpoints        MCPEndpoints         `json:"mcp_endpoints"`
	ReadOnly            map[string]bool      `json:"read_only,omitempty"`
	Candidates          map[string]Candidate `json:"candidates,omitempty"`
	Projects            []ProjectInfo        `json:"projects,omitempty"`
	RecentRuns          []ActiveRun          `json:"recent_runs,omitempty"`
	ActiveRuns          []ActiveRun          `json:"active_runs"`
	Harnesses           []HarnessCapability  `json:"harnesses,omitempty"`
}

// ModelCapability 描述工作机自动探测或配置上报的模型能力与思考档位。
type ModelCapability struct {
	ID               string   `json:"id" yaml:"id"`
	Label            string   `json:"label" yaml:"label,omitempty"`
	Provider         string   `json:"provider,omitempty" yaml:"provider,omitempty"`
	ReasoningLevels  []string `json:"reasoning_levels,omitempty" yaml:"reasoning_levels,omitempty"`
	DefaultReasoning string   `json:"default_reasoning,omitempty" yaml:"default_reasoning,omitempty"`
	IsDefault        bool     `json:"is_default,omitempty" yaml:"is_default,omitempty"`
}

// HarnessCapability 描述工作机上某个执行工具（CLI 或桌面应用）的可用状态及模型清单。
type HarnessCapability struct {
	Name      string            `json:"name"`
	Driver    string            `json:"driver"`  // acp | codex | cua-desktop | custom
	Surface   string            `json:"surface"` // cli | desktop
	Available bool              `json:"available"`
	Status    string            `json:"status,omitempty"` // available | unprobed | unavailable | restricted
	Version   string            `json:"version,omitempty"`
	Reason    string            `json:"reason,omitempty"`
	Models    []ModelCapability `json:"models,omitempty"`
}

type MCPEndpoints struct {
	Code   []string `json:"code"`
	CUA    bool     `json:"cua"`
	Global []string `json:"global"`
}

type ActiveRun struct {
	StartedAt        time.Time     `json:"started_at,omitempty"`
	UpdatedAt        time.Time     `json:"updated_at,omitempty"`
	DeadlineAt       time.Time     `json:"deadline_at,omitempty"`
	DeadlineRevision int           `json:"deadline_revision,omitempty"`
	LastProgressAt   time.Time     `json:"last_progress_at,omitempty"`
	TimeoutSource    string        `json:"timeout_source,omitempty"`
	Request          *TaskDispatch `json:"request,omitempty"`
	Result     *TaskEvent    `json:"result,omitempty"`
	LastEvent  string        `json:"last_event,omitempty"`
	DispatchID string        `json:"dispatch_id"`
	TaskID     string        `json:"task_id"`
	ProjectID  string        `json:"project_id"`
	Mode       string        `json:"mode"`
	SessionID  string        `json:"session_id,omitempty"`
	Facts      RunFacts      `json:"facts"`
}

type RunFacts struct {
	Mode               string `json:"mode,omitempty"`
	ProcessAlive       bool   `json:"process_alive"`
	OSUnit             string `json:"os_unit,omitempty"`
	ExitCode           *int   `json:"exit_code"`
	LastHook           string `json:"last_hook,omitempty"`
	ResultReady        bool   `json:"result_ready"`
	PausedByHuman      bool   `json:"paused_by_human,omitempty"`
	TerminationPending bool   `json:"termination_pending,omitempty"`
}

// TaskDispatch Control 下发给 Worker 的统一任务单（仅 background / desktop 两种模式）。
type TaskDispatch struct {
	SourceProject     string            `json:"source_project,omitempty"`
	References        []string          `json:"references,omitempty"`
	ReferencePolicies map[string]string `json:"reference_policies,omitempty"`
	Selection
	Execution      *Execution      `json:"execution,omitempty"`
	RequireVerdict bool            `json:"require_verdict,omitempty"`
	WorkflowID     string          `json:"workflow_id,omitempty"`
	StageID        string          `json:"stage_id,omitempty"`
	OwnerSessionID string          `json:"owner_session_id,omitempty"`
	TargetHost     string          `json:"host_id,omitempty"`
	DispatchID     string          `json:"dispatch_id"`
	TaskID         string          `json:"task_id"`
	Title          string          `json:"title,omitempty"` // 面向用户的简短任务标题。
	Phase          string          `json:"phase"`
	Role           string          `json:"role"`
	ProjectID      string          `json:"project_id"`
	ProjectRelPath string          `json:"project_rel_path"`
	Mode           string          `json:"mode"` // "background" | "desktop"
	AgentName      string          `json:"agent_name"`
	SessionMode    string          `json:"session_mode"` // "new" | "new_clean" | "resume"
	SessionID      string          `json:"session_id,omitempty"`
	ResumeFrom     string          `json:"resume_from,omitempty"` // 已退出且等待输入的原派单，由 Control 指定。
	TimeoutSec     int             `json:"timeout_sec"`
	TimeoutSource  string          `json:"timeout_source,omitempty"`
	VCSAndScope    VCSAndScope     `json:"vcs_and_scope"`
	Payload        DispatchPayload `json:"payload"`
	Reporting      ReportingSpec   `json:"reporting"`
}

type VCSAndScope struct {
	BaselineCommit    string   `json:"baseline_commit"`
	CandidateTreeHash string   `json:"candidate_tree_hash,omitempty"`
	AllowedWritePaths []string `json:"allowed_write_paths,omitempty"`
	ReadOnly          bool     `json:"read_only"`
}

type DispatchPayload struct {
	PromptChars    int      `json:"prompt_chars,omitempty"`
	Prompt         string   `json:"prompt"`
	Attachments    []string `json:"attachments,omitempty"`
	CompletionMode string   `json:"completion_mode"` // "process_exit" | "hook" | "file_sentinel"
}

type ReportingSpec struct {
	RequireChangedFiles bool `json:"require_changed_files"`
	RequireTreeHash     bool `json:"require_tree_hash"`
}

// TaskEvent Worker 上报的任务状态变更与终态结果。
type TaskEvent struct {
	DispatchID            string         `json:"dispatch_id"`
	Event                 string         `json:"event"` // needs_input | paused | completed | failed | cancelled
	SessionID             string         `json:"session_id,omitempty"`
	Summary               string         `json:"summary,omitempty"`
	StructuredResult      map[string]any `json:"structured_result,omitempty"`
	ChangedFiles          []string       `json:"changed_files,omitempty"`
	TaskChangedFiles      []string       `json:"task_changed_files,omitempty"`       // 本派单相对启动瞬间工作树快照的增量改动。
	TaskChangedFilesKnown bool           `json:"task_changed_files_known,omitempty"` // 为真时空切片表示本轮零改动；旧版 Worker 不上报时主控回退 ChangedFiles。
	NewTreeHash           string         `json:"new_tree_hash,omitempty"`
	ContentFingerprint    string         `json:"content_fingerprint,omitempty"`
	EvidencePaths         []string       `json:"evidence_paths,omitempty"`
	EvidenceError         string         `json:"evidence_error,omitempty"` // 无法核验 Git 变更的原因，与执行失败分开记录。
	LogURL                string         `json:"log_url,omitempty"`
	ErrorCategory         string         `json:"error_category,omitempty"`
	TerminationReason     string         `json:"termination_reason,omitempty"`
	CleanupWarning        string         `json:"cleanup_warning,omitempty"`
	TerminateRequested    bool           `json:"terminate_requested,omitempty"`
	LastProgressAt        time.Time      `json:"last_progress_at,omitempty"`
	LastActivity          string         `json:"last_activity,omitempty"`
	ToolSummary           map[string]int `json:"tool_summary,omitempty"`
	ACPMeta               *ACPRunMeta    `json:"acp_meta,omitempty"`
	NeedsInputReason      string         `json:"needs_input_reason,omitempty"`
	ScreenshotURL         string         `json:"screenshot_url,omitempty"`
	Facts                 RunFacts       `json:"facts"`
}

// ACPRunMeta 记录 ACP 会话协商与选项回读快照，不含凭据、推理内容或原始权限参数。
type ACPRunMeta struct {
	ProtocolVersion int             `json:"protocol_version,omitempty"`
	AgentName       string          `json:"agent_name,omitempty"`
	AgentVersion    string          `json:"agent_version,omitempty"`
	ModelID         string          `json:"model_id,omitempty"`
	ReasoningID     string          `json:"reasoning_id,omitempty"`
	Reasoning       string          `json:"reasoning,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	StopReason      string          `json:"stop_reason,omitempty"`
	IsolationSource string          `json:"isolation_source,omitempty"`
	CancelRace      bool            `json:"cancel_race,omitempty"`
	Capabilities    map[string]bool `json:"capabilities,omitempty"`
}

// ACPConfigOptionValue 描述 ACP 会话选项的可选值。
type ACPConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
	GroupName   string `json:"group_name,omitempty"`
}

// ACPConfigOption 描述 ACP 会话配置选项（按 category 匹配用途，按 id 提交 value）。
type ACPConfigOption struct {
	ID           string                 `json:"id"`
	Name         string                 `json:"name,omitempty"`
	Category     string                 `json:"category,omitempty"`
	CurrentValue string                 `json:"current_value,omitempty"`
	Options      []ACPConfigOptionValue `json:"options,omitempty"`
}

// ACPModelOption 描述探测到的真实模型选项及其支持档位。
type ACPModelOption struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	Provider  string   `json:"provider,omitempty"`
	IsDefault bool     `json:"is_default,omitempty"`
	Reasoning []string `json:"reasoning,omitempty"`
}

// EntryProbeRequest 请求 Worker 探测本机执行入口能力。
type EntryProbeRequest struct {
	HostID    string `json:"host_id,omitempty"`
	Agent     string `json:"agent"`
	ProjectID string `json:"project_id,omitempty"`
	Level     string `json:"level,omitempty"` // handshake | session
}

// EntryProbeResult 返回探测到的能力快照，不含认证信息。
type EntryProbeResult struct {
	HostID           string            `json:"host_id,omitempty"`
	Agent            string            `json:"agent"`
	Runtime          string            `json:"runtime"`
	TemplateHash     string            `json:"template_hash,omitempty"`
	Installed        bool              `json:"installed"`
	Status           string            `json:"status"` // available | unprobed | restricted | unavailable
	ProtocolVersion  int               `json:"protocol_version,omitempty"`
	AgentName        string            `json:"agent_name,omitempty"`
	AgentVersion     string            `json:"agent_version,omitempty"`
	Methods          []string          `json:"methods,omitempty"`
	Capabilities     map[string]bool   `json:"capabilities,omitempty"`
	ConfigOptions    []ACPConfigOption `json:"config_options,omitempty"`
	Models           []ACPModelOption  `json:"models,omitempty"`
	RestrictedReason string            `json:"restricted_reason,omitempty"`
	DurationMs       int64             `json:"duration_ms,omitempty"`
	ProbedAt         time.Time         `json:"probed_at"`
	Level            string            `json:"level,omitempty"`
}

// ExtendRequest 请求延长在途后台任务的执行截止时间。
type ExtendRequest struct {
	DispatchID       string `json:"dispatch_id"`
	OperationID      string `json:"operation_id"`
	ExpectedRevision int    `json:"expected_revision"`
	AddSec           int    `json:"add_sec"`
}

// ExtendResponse 返回延时操作结果或待确认状态。
type ExtendResponse struct {
	OK               bool      `json:"ok"`
	Pending          bool      `json:"pending,omitempty"`
	DispatchID       string    `json:"dispatch_id"`
	OperationID      string    `json:"operation_id"`
	DeadlineAt       time.Time `json:"deadline_at,omitempty"`
	DeadlineRevision int       `json:"deadline_revision,omitempty"`
	Error            string    `json:"error,omitempty"`
}

// CancelResponse 返回取消请求已记录的意图与当前真实状态。
type CancelResponse struct {
	OK                 bool      `json:"ok"`
	DispatchID         string    `json:"dispatch_id"`
	IntentRecorded     bool      `json:"intent_recorded"`
	Event              string    `json:"event"`
	State              TaskState `json:"state,omitempty"`
	TerminationPending bool      `json:"termination_pending,omitempty"`
	Message            string    `json:"message,omitempty"`
}

type CommandResult struct {
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}
type Candidate struct {
	Branch         string `json:"branch,omitempty"`
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id"`
	TreeHash       string `json:"tree_hash"`
	BaselineCommit string `json:"baseline_commit"`
}
type ProjectInfo struct {
	ID         string `json:"id"`
	RelPath    string `json:"rel_path"`
	MCPBackend string `json:"mcp_backend,omitempty"`
}
type GitRequest struct {
	ProjectID         string `json:"project_id"`
	TaskID            string `json:"task_id"`
	BaselineCommit    string `json:"baseline_commit"`
	CandidateTreeHash string `json:"candidate_tree_hash"`
	Message           string `json:"message,omitempty"`
}
type Hook struct {
	StructuredResult map[string]any `json:"structured_result,omitempty"`
	Verdict          string         `json:"verdict,omitempty"`
	DispatchID       string         `json:"dispatch_id"`
	Event            string         `json:"event"`
	SessionID        string         `json:"session_id,omitempty"`
	Summary          string         `json:"summary,omitempty"`
	ResultFile       string         `json:"result_file,omitempty"`
	ErrorCategory    string         `json:"error_category,omitempty"`
	NeedsInputReason string         `json:"needs_input_reason,omitempty"`
}

// 目录浏览只返回元数据，路径始终相对于工作机 projects_root。
type BrowseRequest struct {
	HostID  string `json:"host_id,omitempty"`
	RelPath string `json:"rel_path,omitempty"`
}
type BrowseCrumb struct {
	Name    string `json:"name"`
	RelPath string `json:"rel_path"`
}
type BrowseEntry struct {
	Name               string `json:"name"`
	RelPath            string `json:"rel_path"`
	IsDir              bool   `json:"is_dir"`
	IsGit              bool   `json:"is_git"`
	HasAgentsMD        bool   `json:"has_agents_md"`
	HasOpenSpec        bool   `json:"has_openspec"`
	SkillCount         int    `json:"skill_count"`
	RecommendedBackend string `json:"recommended_backend"`
	AlreadyMapped      bool   `json:"already_mapped"`
	ProjectID          string `json:"project_id"`
}
type BrowseResponse struct {
	HostID       string        `json:"host_id"`
	ProjectsRoot string        `json:"projects_root"`
	RelPath      string        `json:"rel_path"`
	Crumbs       []BrowseCrumb `json:"crumbs"`
	Entries      []BrowseEntry `json:"entries"`
}
type ProjectMetaPull struct {
	IncludeContent bool   `json:"include_content,omitempty"`
	ProjectID      string `json:"project_id"`
}
type SkillMeta struct {
	RelPath     string `json:"rel_path,omitempty"`
	Content     string `json:"content,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}
type ProjectMeta struct {
	ProjectPath string      `json:"project_path,omitempty"`
	HasAgentsMD bool        `json:"has_agents_md,omitempty"`
	AgentsMD    string      `json:"agents_md,omitempty"`
	Skills      []SkillMeta `json:"skills,omitempty"`
	HasOpenSpec bool        `json:"has_openspec,omitempty"`
}
type DiffRequest struct {
	ProjectID         string `json:"project_id"`
	HostID            string `json:"host_id,omitempty"`
	BaselineCommit    string `json:"baseline_commit"`
	CandidateTreeHash string `json:"candidate_tree_hash"`
}
type DiffResponse struct {
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
	Bytes     int    `json:"bytes"`
}

// GitStatus 是工作机项目仓库的只读状态；路径相对仓库根目录。
type GitStatus struct {
	Head           string   `json:"head"`            // HEAD 提交哈希；仓库尚无提交时为空串。
	Branch         string   `json:"branch"`          // 当前分支；分离 HEAD 时为空串。
	Dirty          bool     `json:"dirty"`           // 存在已变更或未跟踪文件。
	ChangedFiles   []string `json:"changed_files"`   // 已跟踪文件的变更（含暂存与未暂存）。
	UntrackedFiles []string `json:"untracked_files"` // 未跟踪文件。
	LastCommit     string   `json:"last_commit"`     // "<完整提交哈希> <提交标题>"；尚无提交时为空串。
}

// 工作区文件 RPC 仅传递相对路径与有界只读内容。
type ProjectFileListRequest struct {
	ProjectID string `json:"project_id,omitempty"`
	Path      string `json:"path,omitempty"`
}
type ProjectDirEntry struct {
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
	Size int64  `json:"size,omitempty"`
}
type ProjectFileListResponse struct {
	Path      string            `json:"path,omitempty"`
	Entries   []ProjectDirEntry `json:"entries,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
}
type ProjectFileStatRequest struct {
	ProjectID string `json:"project_id,omitempty"`
	RelPath   string `json:"rel_path,omitempty"`
}
type ProjectFileStatResponse struct {
	RelPath string `json:"rel_path,omitempty"`
	Version string `json:"version,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}
type ProjectFileReadRequest struct {
	ProjectID string `json:"project_id,omitempty"`
	RelPath   string `json:"rel_path,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}
type ProjectFileReadResponse struct {
	ProjectFileStatResponse
	Offset int    `json:"offset,omitempty"`
	Text   string `json:"text,omitempty"`
	Lines  int    `json:"lines,omitempty"`
	EOF    bool   `json:"eof,omitempty"`
}
type ProjectFileReadBytesRequest struct {
	ProjectID string `json:"project_id,omitempty"`
	RelPath   string `json:"rel_path,omitempty"`
	BaseFile  string `json:"base_file,omitempty"`
	Offset    int64  `json:"offset,omitempty"`
	Length    int64  `json:"length,omitempty"`
	HasRange  bool   `json:"has_range,omitempty"`
}
type ProjectFileReadBytesResponse struct {
	ProjectFileStatResponse
	Offset     int64  `json:"offset,omitempty"`
	DataBase64 string `json:"data_base64,omitempty"`
	EOF        bool   `json:"eof,omitempty"`
}
type ProjectFileSearchRequest struct {
	ProjectID        string   `json:"project_id,omitempty"`
	Path             string   `json:"path,omitempty"`
	Query            string   `json:"query,omitempty"`
	ExcludedPaths    []string `json:"excluded_paths,omitempty"`
	IncludeHidden    bool     `json:"include_hidden,omitempty"`
	RespectGitignore bool     `json:"respect_gitignore,omitempty"`
}
type ProjectFileSearchMatch struct {
	Path string `json:"path,omitempty"`
	Type string `json:"type,omitempty"`
}
type ProjectFileSearchResponse struct {
	Matches    []ProjectFileSearchMatch `json:"matches,omitempty"`
	Truncated  bool                     `json:"truncated,omitempty"`
	Incomplete bool                     `json:"incomplete,omitempty"`
}
