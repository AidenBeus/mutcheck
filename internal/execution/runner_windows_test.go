//go:build windows

package execution

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGoTestRunnerTerminatesChildProcessOnCancellation(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "slow-test.pid")
	t.Setenv("MUTCHECK_SLOW_PID_FILE", pidFile)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := (GoTestRunner{}).Run(ctx, filepath.Join("testdata", "slow"), "./...")
		result <- err
	}()

	pid := waitForPID(t, pidFile)
	cancel()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("Run() error = %v; want cancellation error", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for processExists(pid) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if processExists(pid) {
		t.Fatalf("test child PID %d is still running after cancellation", pid)
	}
}

func waitForPID(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		contents, err := os.ReadFile(pidFile)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(contents)))
			if parseErr != nil {
				t.Fatalf("parse test child PID: %v", parseErr)
			}
			return pid
		}
		if !os.IsNotExist(err) {
			t.Fatalf("read test child PID: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for slow test child to start")
	return 0
}

func processExists(pid int) bool {
	command := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH")
	output, err := command.Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(output), ",\""+strconv.Itoa(pid)+"\",")
}
