package worker

import (
	"testing"

	"dist-agent/internal/protocol"
)

func TestResumeRetiresOnlyWaitingPredecessor(t *testing.T) {
	w := newTestWorker(t)
	original := protocol.TaskDispatch{Mode: "background", ProjectID: "demo", DispatchID: "old", Selection: protocol.Selection{Harness: "dsh"}}
	code := protocol.ExitCodeNeedsInput
	r := Run{Request: original, Stage: "finished", Event: protocol.TaskEvent{Event: "needs_input", SessionID: "session", Facts: protocol.RunFacts{ExitCode: &code, ResultReady: true}}}
	if err := w.Store.Create(&r); err != nil {
		t.Fatal(err)
	}
	next := original
	next.DispatchID, next.SessionMode, next.SessionID, next.ResumeFrom = "new", "resume", "wrong", original.DispatchID
	w.finishWaiting(next)
	if run, err := w.Store.Read("old"); err != nil || run.Event.Event != "needs_input" {
		t.Fatal(run, err)
	}
	next.SessionID = "session"
	w.finishWaiting(next)
	done, err := w.Store.Read("old")
	if err != nil || done.Event.Event != "cancelled" || done.Event.Facts.ExitCode != nil {
		t.Fatal(done, err)
	}
	w.finishWaiting(next)
	if again, err := w.Store.Read("old"); err != nil || !again.UpdatedAt.Equal(done.UpdatedAt) {
		t.Fatal(again, err)
	}
}
