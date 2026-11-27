//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

type commandProcessTree struct {
	pid int
}

func shellCommandLine(command string) (string, []string, func(), error) {
	return "/bin/sh", []string{"-c", command}, func() {}, nil
}

func newDetachedAttr(_ bool) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func isBreakawayError(_ error) bool {
	return false
}

func configureCommandProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	return nil
}

func attachCommandProcessTree(cmd *exec.Cmd) (*commandProcessTree, error) {
	return &commandProcessTree{pid: cmd.Process.Pid}, nil
}

func (tree *commandProcessTree) kill() error {
	if tree == nil || tree.pid <= 0 {
		return nil
	}
	err := syscall.Kill(-tree.pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

// killPIDTree terminates the process group created by setsid.
func killPIDTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

func (tree *commandProcessTree) close() error {
	return nil
}
