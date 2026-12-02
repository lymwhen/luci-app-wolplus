//go:build !windows

package main

import "errors"

// launchInteractiveTask is only meaningful on Windows: a GUI has to be
// delivered into a logon session, which the Windows agent does through
// WTSQueryUserToken + CreateProcessAsUser.
func launchInteractiveTask(taskID string, command string, user string) error {
	return errors.New("INTERACTIVE mode requires the Windows agent")
}
