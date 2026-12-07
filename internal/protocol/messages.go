package protocol

import "encoding/json"

// ProtocolVersion 控制面协议主版本号（向后兼容新增可选字段时绝不递增）。
const ProtocolVersion = 1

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
	ProtocolVersion int                  `json:"protocol_version"`
	HostID          string               `json:"host_id"`
	OS              string               `json:"os"`
	Arch            string               `json:"arch"`
	DaemonVersion   string               `json:"daemon_version"`
	SyncHash        string               `json:"sync_hash"`
	DiskFreeGB      float64              `json:"disk_free_gb"`
	DesktopCapable  bool                 `json:"desktop_capable"`
	DesktopPaused   bool                 `json:"desktop_paused"`
	Agents          []string             `json:"agents"`
	MCPBaseURL      string               `json:"mcp_base_url"`
	MCPEndpoints    MCPEndpoints         `json:"mcp_endpoints"`
	ReadOnly        map[string]bool      `json:"read_only,omitempty"`
	Candidates      map[string]Candidate `json:"candidates,omitempty"`
	Projects        []ProjectInfo        `json:"projects,omitempty"`
	ActiveRuns      []ActiveRun          `json:"active_runs"`
}

type MCPEndpoints struct {
	Code   []string `json:"code"`
	CUA    bool     `json:"cua"`
	Global []string `json:"global"`
}

type ActiveRun struct {
	Request    *TaskDispatch `json:"request,omitempty"`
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
	Mode          string `json:"mode,omitempty"`
	ProcessAlive  bool   `json:"process_alive"`
	OSUnit        string `json:"os_unit,omitempty"`
	ExitCode      *int   `json:"exit_code"`
	LastHook      string `json:"last_hook,omitempty"`
	ResultReady   bool   `json:"result_ready"`
	PausedByHuman bool   `json:"paused_by_human,omitempty"`
}

// TaskDispatch Control 下发给 Worker 的统一任务单（仅 background / desktop 两种模式）。
type TaskDispatch struct {
	OwnerSessionID string          `json:"owner_session_id,omitempty"`
	TargetHost     string          `json:"host_id,omitempty"`
	DispatchID     string          `json:"dispatch_id"`
	TaskID         string          `json:"task_id"`
	Phase          string          `json:"phase"`
	Role           string          `json:"role"`
	ProjectID      string          `json:"project_id"`
	ProjectRelPath string          `json:"project_rel_path"`
	Mode           string          `json:"mode"` // "background" | "desktop"
	AgentName      string          `json:"agent_name"`
	SessionMode    string          `json:"session_mode"` // "new" | "new_clean" | "resume"
	SessionID      string          `json:"session_id,omitempty"`
	TimeoutSec     int             `json:"timeout_sec"`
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
	DispatchID       string         `json:"dispatch_id"`
	Event            string         `json:"event"` // needs_input | paused | completed | failed | cancelled
	SessionID        string         `json:"session_id,omitempty"`
	Summary          string         `json:"summary,omitempty"`
	StructuredResult map[string]any `json:"structured_result,omitempty"`
	ChangedFiles     []string       `json:"changed_files,omitempty"`
	NewTreeHash      string         `json:"new_tree_hash,omitempty"`
	EvidencePaths    []string       `json:"evidence_paths,omitempty"`
	LogURL           string         `json:"log_url,omitempty"`
	ErrorCategory    string         `json:"error_category,omitempty"`
	NeedsInputReason string         `json:"needs_input_reason,omitempty"`
	ScreenshotURL    string         `json:"screenshot_url,omitempty"`
	Facts            RunFacts       `json:"facts"`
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
	DispatchID       string `json:"dispatch_id"`
	Event            string `json:"event"`
	SessionID        string `json:"session_id,omitempty"`
	Summary          string `json:"summary,omitempty"`
	ResultFile       string `json:"result_file,omitempty"`
	ErrorCategory    string `json:"error_category,omitempty"`
	NeedsInputReason string `json:"needs_input_reason,omitempty"`
}
