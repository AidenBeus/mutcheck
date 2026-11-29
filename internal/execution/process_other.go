//go:build !windows && !unix

package execution

import (
	"os/exec"
)

func configureProcessTree(*exec.Cmd) {}

type directProcessTree struct {
	command *exec.Cmd
}

func startProcessTree(command *exec.Cmd) (processTree, error) {
	return directProcessTree{command: command}, nil
}

func (tree directProcessTree) terminate() error {
	return tree.command.Process.Kill()
}

func (directProcessTree) close() error { return nil }
