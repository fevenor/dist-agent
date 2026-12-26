package protocol

// HostState 4 种主机状态（纯内存维护）。
type HostState string

const (
	HostOffline     HostState = "offline"
	HostOnline      HostState = "online"
	HostBusy        HostState = "busy"
	HostUnreachable HostState = "unreachable"
)

// TaskState 7 种任务状态（与 docs/workflow.md 严格一致）。
type TaskState string

const (
	StateRunning      TaskState = "running"
	StateWaitingInput TaskState = "waiting_input"
	StatePaused       TaskState = "paused"
	StateCompleted    TaskState = "completed"
	StateFailed       TaskState = "failed"
	StateCancelled    TaskState = "cancelled"
	StateUnknown      TaskState = "unknown"
)

func isTerminal(event string) bool {
	return event == "completed" || event == "failed" || event == "cancelled"
}

// DeriveTaskState 纯函数：根据不可变事实推导出 7 种权威任务状态。
func DeriveTaskState(hostState HostState, f RunFacts, lastEvent string) TaskState {
	if hostState == HostUnreachable && !isTerminal(lastEvent) {
		return StateUnknown
	}
	if f.TerminationPending && !isTerminal(lastEvent) {
		if f.ProcessAlive {
			return StateRunning
		}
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

func IsTerminal(event string) bool { return isTerminal(event) }
