//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const errorBreakawayFromJob syscall.Errno = 1104 // ERROR_BREAKAWAY_FROM_JOB

var batWorkDir = filepath.Join(os.TempDir(), "wol-agent-cmd")

type commandProcessTree struct {
	job windows.Handle
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 127 {
			return false
		}
	}
	return true
}

// sweepBatWorkDir removes stale launcher scripts left by finished commands.
// Files still locked by a running child are skipped silently.
func sweepBatWorkDir() {
	entries, err := os.ReadDir(batWorkDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-commandRetention)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(batWorkDir, entry.Name()))
	}
}

// shellCommandLine runs the command through a temporary batch file so that
// quotes and shell metacharacters survive Go's argument quoting intact.
// The returned cleanup deletes the launcher (best effort).
func shellCommandLine(command string) (string, []string, func(), error) {
	if err := os.MkdirAll(batWorkDir, 0o755); err != nil {
		return "", nil, nil, err
	}
	sweepBatWorkDir()
	content := "@echo off\r\n"
	if !isASCII(command) {
		content = "@chcp 65001 >nul\r\n@echo off\r\n"
	}
	content += command + "\r\n"
	file, err := os.CreateTemp(batWorkDir, "task-*.bat")
	if err != nil {
		return "", nil, nil, err
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", nil, nil, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return "", nil, nil, err
	}
	cleanup := func() { _ = os.Remove(file.Name()) }
	return "cmd.exe", []string{"/c", file.Name()}, cleanup, nil
}

func newDetachedAttr(withBreakaway bool) *syscall.SysProcAttr {
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	if withBreakaway {
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	return &syscall.SysProcAttr{CreationFlags: flags}
}

func isBreakawayError(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == errorBreakawayFromJob
}

func configureCommandProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
	return nil
}

func attachCommandProcessTree(cmd *exec.Cmd) (*commandProcessTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}

	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	defer windows.CloseHandle(process)

	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &commandProcessTree{job: job}, nil
}

func (tree *commandProcessTree) kill() error {
	if tree == nil || tree.job == 0 {
		return nil
	}
	return windows.TerminateJobObject(tree.job, 1)
}

// killPIDTree terminates a process and every descendant (used by the stop
// endpoint for detached long-running tasks that have no job handle).
func killPIDTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	return exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}

func (tree *commandProcessTree) close() error {
	if tree == nil || tree.job == 0 {
		return nil
	}
	err := windows.CloseHandle(tree.job)
	tree.job = 0
	return err
}
