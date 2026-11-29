//go:build unix

package execution

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureProcessTree(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

type processGroupTree struct {
	pid int
}

func startProcessTree(command *exec.Cmd) (processTree, error) {
	return processGroupTree{pid: command.Process.Pid}, nil
}

func (tree processGroupTree) terminate() error {
	err := syscall.Kill(-tree.pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (processGroupTree) close() error { return nil }
