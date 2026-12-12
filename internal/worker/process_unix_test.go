//go:build !windows

package worker

import (
	"bufio"
	"os/exec"
	"testing"
	"time"
)

func TestStopCommandGraceAndEscalation(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		trap := "exit 0"
		grace := 2 * time.Second
		if ignore {
			trap = ""
			grace = 60 * time.Millisecond
		}
		cmd := exec.Command("sh", "-c", "trap '"+trap+"' TERM; echo ready; while :; do :; done")
		prepareCommand(cmd)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if !bufio.NewScanner(stdout).Scan() {
			t.Fatal("进程未启动")
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		start := time.Now()
		if err = stopCommand(cmd, grace); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		if err = <-done; (err != nil) != ignore || (elapsed >= grace) != ignore {
			t.Fatal(ignore, err, elapsed)
		}
	}
}
