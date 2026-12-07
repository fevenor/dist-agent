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
		{"cancelled", HostUnreachable, RunFacts{}, "cancelled", StateCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveTaskState(tc.host, tc.facts, tc.event); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
