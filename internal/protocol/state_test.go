package protocol

import "testing"

func TestStateFacts(t *testing.T) {
	zero, one, need := 0, 1, 42
	for _, tc := range []struct {
		name  string
		host  HostState
		facts RunFacts
		event string
		want  TaskState
	}{
		{"offline task", HostUnreachable, RunFacts{ProcessAlive: true}, "started", StateUnknown},
		{"failed result", HostOnline, RunFacts{ResultReady: true, ExitCode: &one}, "failed", StateFailed},
		{"terminal survives pause", HostOnline, RunFacts{PausedByHuman: true, ExitCode: &zero}, "completed", StateCompleted},
		{"needs input", HostOnline, RunFacts{ExitCode: &need}, "needs_input", StateWaitingInput},
		{"desktop pending", HostOnline, RunFacts{Mode: "desktop"}, "", StateRunning},
		{"result alone unknown", HostOnline, RunFacts{ResultReady: true}, "", StateUnknown},
		{"accepted background", HostOnline, RunFacts{Mode: "background"}, "accepted", StateRunning},
		{"accepted but result ready", HostOnline, RunFacts{ResultReady: true}, "accepted", StateUnknown},
		{"accepted unreachable", HostUnreachable, RunFacts{}, "accepted", StateUnknown},
		{"accepted paused", HostOnline, RunFacts{PausedByHuman: true}, "accepted", StatePaused},
		{"accepted needs input", HostOnline, RunFacts{LastHook: "needs_input"}, "accepted", StateWaitingInput},
		{"accepted failed facts", HostOnline, RunFacts{ExitCode: &one}, "accepted", StateFailed},
		{"accepted completed facts", HostOnline, RunFacts{ExitCode: &zero}, "accepted", StateCompleted},
		{"cancelled", HostUnreachable, RunFacts{}, "cancelled", StateCancelled},
		{"termination pending blocks exit 0", HostOnline, RunFacts{TerminationPending: true, ExitCode: &zero, ProcessAlive: false}, "unknown", StateUnknown},
		{"termination pending alive", HostOnline, RunFacts{TerminationPending: true, ExitCode: &zero, ProcessAlive: true}, "started", StateRunning},
		{"termination pending ignored when terminal", HostOnline, RunFacts{TerminationPending: true, ExitCode: &zero}, "completed", StateCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveTaskState(tc.host, tc.facts, tc.event); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
