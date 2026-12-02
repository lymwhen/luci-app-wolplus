//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// x/sys does not export TOKEN_PRIMARY (the TOKEN_TYPE argument of DuplicateTokenEx).
const tokenPrimaryType = 1

// A single-instance app (Orca, VS Code, ...) hands its request to the running
// instance and exits with code 3 while the window is raised: that is a success.
const interactiveHandoffExitCode = 3

const interactiveDesktop = "winsta0\\default"

// per-user scratch folder for the delivered launcher scripts
const scratchDirName = "wol-agent-gui"

// Byte literals kept as named constants so the source stays free of nested quoting.
const (
	backslash = 0x5C
	equals    = 0x3D
)

// interactiveProcess is a process created inside another users logon session.
type interactiveProcess struct {
	PID    int
	handle windows.Handle
}

// exitCode blocks until the process is gone and reports its exit code.
func (p *interactiveProcess) exitCode() uint32 {
	if p.handle == 0 {
		return 0
	}
	if _, err := windows.WaitForSingleObject(p.handle, syscall.INFINITE); err != nil {
		return 0xFFFFFFFF
	}
	var code uint32
	_ = windows.GetExitCodeProcess(p.handle, &code)
	return code
}

func (p *interactiveProcess) close() {
	if p.handle != 0 {
		_ = windows.CloseHandle(p.handle)
		p.handle = 0
	}
}

// sameSessionUser tolerates DOMAIN\\user spellings and case differences, matching
// the session matching rules the App applies in wol_sessions.ts.
func sameSessionUser(a, b string) bool {
	short := func(s string) string {
		s = strings.TrimSpace(s)
		if i := strings.LastIndexByte(s, backslash); i >= 0 {
			s = s[i+1:]
		}
		return s
	}
	return strings.EqualFold(short(a), short(b))
}

var sessionStateRank = map[string]int{"Connected": 0, "Active": 1, "Disconnected": 2}

// pickInteractiveSession returns the session a GUI should be delivered to.
// A user may be pinned by name; otherwise the visible desktop wins over a
// disconnected session, and a genuine tie is reported instead of guessed.
func pickInteractiveSession(user string) (uint32, SessionInfo, error) {
	sessions, _, err := currentSessions()
	if err != nil {
		return 0, SessionInfo{}, err
	}
	var candidates []SessionInfo
	for _, item := range sessions {
		if item.User == "" {
			continue
		}
		if _, ok := sessionStateRank[item.State]; !ok {
			continue
		}
		if user != "" && !sameSessionUser(item.User, user) {
			continue
		}
		candidates = append(candidates, item)
	}
	if len(candidates) == 0 {
		if user != "" {
			return 0, SessionInfo{}, fmt.Errorf(
				"no interactive session for user %s: power the PC on and create a session first", user)
		}
		return 0, SessionInfo{}, errors.New("nobody is logged on to an interactive session")
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return sessionStateRank[candidates[i].State] < sessionStateRank[candidates[j].State]
	})
	if user == "" && len(candidates) > 1 &&
		sessionStateRank[candidates[0].State] == sessionStateRank[candidates[1].State] {
		described := make([]string, 0, len(candidates))
		for _, item := range candidates {
			described = append(described, fmt.Sprintf("%s(session %d, %s)", item.User, item.ID, item.State))
		}
		return 0, SessionInfo{}, fmt.Errorf(
			"several users share the same session state, pass \"user\" in the request: %s",
			strings.Join(described, ", "))
	}
	return uint32(candidates[0].ID), candidates[0], nil
}

// envBlockToMap decodes a double-NUL terminated environment block.
func envBlockToMap(block *uint16) map[string]string {
	values := make(map[string]string)
	if block == nil {
		return values
	}
	pos := unsafe.Pointer(block)
	for {
		entry := windows.UTF16PtrToString((*uint16)(pos))
		if entry == "" {
			break
		}
		// Entries such as "=C:=C:\dir" carry no usable name and are dropped.
		if i := strings.IndexByte(entry, equals); i > 0 {
			values[entry[:i]] = entry[i+1:]
		}
		pos = unsafe.Add(pos, (len(entry)+1)*2)
	}
	return values
}

// mapToEnvBlock encodes the block, sorted case-insensitively like a real
// process environment, and terminates it with an extra NUL.
func mapToEnvBlock(values map[string]string) *uint16 {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return strings.ToUpper(keys[i]) < strings.ToUpper(keys[j])
	})
	var builder strings.Builder
	for _, key := range keys {
		builder.WriteString(key)
		builder.WriteByte(equals)
		builder.WriteString(values[key])
		builder.WriteByte(0)
	}
	builder.WriteByte(0)
	encoded := append(utf16.Encode([]rune(builder.String())), 0)
	return &encoded[0]
}

// mergeVolatileEnvironment adds the per-session variables that
// CreateEnvironmentBlock silently skips: it resolves
// "Volatile Environment\\<id>" with the *callers* session id, which is 0 for a
// service. Task Scheduler hits the same limitation, so a scheduled GUI task
// loses SESSIONNAME / CLIENTNAME as well - filling them in makes the launch
// closer to a real double-click than the scheduled task was.
func mergeVolatileEnvironment(values map[string]string, sid string, sessionID uint32) {
	if sid == "" {
		return
	}
	paths := []string{
		sid + "\\Volatile Environment",
		fmt.Sprintf("%s\\Volatile Environment\\%d", sid, sessionID),
	}
	for _, path := range paths {
		key, err := registry.OpenKey(registry.USERS, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, err := key.ReadValueNames(0)
		if err != nil {
			_ = key.Close()
			continue
		}
		for _, name := range names {
			text, _, err := key.GetStringValue(name)
			if err != nil {
				continue
			}
			if current, ok := values[name]; !ok || current == "" {
				values[name] = text
			}
		}
		_ = key.Close()
	}
}

func tokenSIDString(token windows.Token) string {
	account, err := token.GetTokenUser()
	if err != nil {
		return ""
	}
	return account.User.Sid.String()
}

// userProfileDir asks the token for the profile folder. The sizing call is meant
// to fail with ERROR_INSUFFICIENT_BUFFER while filling length, so its error is
// deliberately ignored - treating it as fatal left the working directory at the
// service own folder (D:\tools\wolplus), unlike a scheduled task or a double-click.
func userProfileDir(token windows.Token) string {
	var length uint32
	_ = windows.GetUserProfileDirectory(token, nil, &length)
	if length == 0 {
		return ""
	}
	buf := make([]uint16, length)
	if err := windows.GetUserProfileDirectory(token, &buf[0], &length); err != nil {
		return ""
	}
	return strings.Trim(windows.UTF16ToString(buf), string(rune(0)))
}

// startInteractiveCommand delivers command to the users interactive session the
// way Task Scheduler does it: the users primary token, an environment rebuilt
// from the registry, and winsta0\\default as the desktop. The command still runs
// through a temporary .bat so &&, pipes and redirection keep working and early
// failures (bad path, bad command) stay capturable.
// interactiveScratchDir returns a directory the target user is allowed to read.
// The service own temp is C:\Windows\Temp, whose ACL denies a non-elevated user,
// so a launcher .bat placed there makes cmd.exe print "Access is denied" before
// the command ever runs - the session delivery itself worked fine.
func interactiveScratchDir(values map[string]string, primary windows.Token) string {
	candidates := []string{values["TEMP"], values["TMP"], values["LOCALAPPDATA"], values["USERPROFILE"]}
	if dir := userProfileDir(primary); dir != "" {
		candidates = append(candidates, dir)
	}
	for _, dir := range candidates {
		dir = strings.TrimSpace(dir)
		if dir != "" && isDirectory(dir) {
			return filepath.Join(dir, scratchDirName)
		}
	}
	return filepath.Join(os.TempDir(), scratchDirName)
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// interactiveBatFile mirrors shellCommandLine but lives where the delivered
// process can read it, and sweeps its own leftovers.
func interactiveBatFile(dir string, command string) (string, func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	now := time.Now()
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			info, err := entry.Info()
			if err == nil && now.Sub(info.ModTime()) > commandRetention {
				_ = os.Remove(filepath.Join(dir, entry.Name()))
			}
		}
	}
	content := `@echo off
`
	if !isASCII(command) {
		content = `@chcp 65001 >nul
@echo off
`
	}
	content += command + "\r\n"
	file, err := os.CreateTemp(dir, "gui-*.bat")
	if err != nil {
		return "", nil, err
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", nil, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return "", nil, err
	}
	return file.Name(), func() { _ = os.Remove(file.Name()) }, nil
}

func startInteractiveCommand(command string, user string) (*interactiveProcess, SessionInfo, *commandPipes, *commandOutput, func(), error) {
	sessionID, session, err := pickInteractiveSession(user)
	if err != nil {
		return nil, SessionInfo{}, nil, nil, nil, err
	}

	var sessionToken windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &sessionToken); err != nil {
		return nil, session, nil, nil, nil, fmt.Errorf(
			"WTSQueryUserToken(session %d) failed - the agent must run as LocalSystem: %w", sessionID, err)
	}
	defer windows.CloseHandle(windows.Handle(sessionToken))

	var primary windows.Token
	access := uint32(windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_DUPLICATE |
		windows.TOKEN_QUERY | windows.TOKEN_ADJUST_DEFAULT | windows.TOKEN_ADJUST_SESSIONID)
	if err := windows.DuplicateTokenEx(sessionToken, access, nil,
		uint32(windows.SecurityImpersonation), tokenPrimaryType, &primary); err != nil {
		return nil, session, nil, nil, nil, fmt.Errorf("DuplicateTokenEx failed: %w", err)
	}
	defer windows.CloseHandle(windows.Handle(primary))

	var raw *uint16
	if err := windows.CreateEnvironmentBlock(&raw, primary, false); err != nil {
		return nil, session, nil, nil, nil, fmt.Errorf("CreateEnvironmentBlock failed: %w", err)
	}
	values := envBlockToMap(raw)
	_ = windows.DestroyEnvironmentBlock(raw)
	mergeVolatileEnvironment(values, tokenSIDString(primary), sessionID)
	env := mapToEnvBlock(values)

	pipes, err := newCommandPipes()
	if err != nil {
		return nil, session, nil, nil, nil, err
	}
	out := &commandOutput{}

	batPath, cleanup, err := interactiveBatFile(interactiveScratchDir(values, primary), command)
	if err != nil {
		pipes.closeAll()
		return nil, session, nil, nil, nil, err
	}
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		systemRoot = "C:\\Windows"
	}
	line := `"` + filepath.Join(systemRoot, "System32", "cmd.exe") + `" /c "` + batPath + `"`
	cmdLine := utf16Slice(line)
	desktop := utf16Slice(interactiveDesktop)

	var workDirBuf []uint16
	for _, candidate := range []string{userProfileDir(primary), values["USERPROFILE"]} {
		if dir := strings.TrimSpace(candidate); dir != "" && isDirectory(dir) {
			workDirBuf = utf16Slice(dir)
			break
		}
	}

	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		cleanup()
		pipes.closeAll()
		return nil, session, nil, nil, nil, err
	}
	defer func() { _ = stdinWrite.Close() }()

	var info windows.StartupInfo
	info.Cb = uint32(unsafe.Sizeof(info))
	info.Desktop = &desktop[0]
	info.Flags = windows.STARTF_USESTDHANDLES
	info.StdInput = windows.Handle(stdinRead.Fd())
	info.StdOutput = windows.Handle(pipes.stdoutWrite.Fd())
	info.StdErr = windows.Handle(pipes.stderrWrite.Fd())

	var procInfo windows.ProcessInformation
	base := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW)
	flags := []uint32{base | windows.CREATE_BREAKAWAY_FROM_JOB, base}
	var lastErr error
	for _, flag := range flags {
		lastErr = windows.CreateProcessAsUser(primary, nil, &cmdLine[0], nil, nil, true,
			flag, env, firstUTF16(workDirBuf), &info, &procInfo)
		if lastErr == nil {
			break
		}
		if errno, ok := lastErr.(syscall.Errno); ok && errno == errorBreakawayFromJob {
			continue
		}
		break
	}
	_ = stdinRead.Close()
	if lastErr != nil {
		cleanup()
		pipes.closeAll()
		return nil, session, nil, nil, nil, fmt.Errorf(
			"CreateProcessAsUser failed for session %d (%s): %w", sessionID, session.User, lastErr)
	}
	pipes.closeWrites()
	go func() { _, _ = io.Copy(out.stdoutWriter(), pipes.stdoutRead) }()
	go func() { _, _ = io.Copy(out.stderrWriter(), pipes.stderrRead) }()
	_ = windows.CloseHandle(procInfo.Thread)

	return &interactiveProcess{PID: int(procInfo.ProcessId), handle: procInfo.Process},
		session, pipes, out, cleanup, nil
}

func utf16Slice(text string) []uint16 {
	return append(windows.StringToUTF16(text), 0)
}

// firstUTF16 yields the block pointer a Win32 call expects, or nil when unset.
func firstUTF16(buf []uint16) *uint16 {
	if len(buf) == 0 {
		return nil
	}
	return &buf[0]
}


// launchInteractiveTask registers the task, then delivers the command into the
// users session. The process is deliberately not attached to a job object: the
// GUI must outlive the agent, exactly like a process owned by Task Scheduler.
func launchInteractiveTask(taskID string, command string, user string) error {
	proc, session, pipes, out, cleanup, err := startInteractiveCommand(command, user)
	if err != nil {
		return err
	}
	commands.add(&commandTask{
		ID:        taskID,
		Mode:      commandModeInteractive,
		Command:   command,
		Status:    "RUNNING",
		CreatedAt: time.Now(),
		PID:       proc.PID,
	})
	where := fmt.Sprintf("session %d (user %s, %s)", session.ID, session.User, session.State)
	time.AfterFunc(commandLongGracePeriod, func() {
		message := fmt.Sprintf("launched in %s, pid %d. The window belongs to that desktop session.", where, proc.PID)
		if commands.finishIfRunning(taskID, "SUCCESS", message, "") {
			out.disableCapture()
		}
	})
	go finishInteractiveTask(taskID, proc, where, pipes, out, cleanup)
	return nil
}

func finishInteractiveTask(taskID string, proc *interactiveProcess, where string,
	pipes *commandPipes, out *commandOutput, cleanup func()) {
	code := proc.exitCode()
	proc.close()
	cleanup()
	commands.markExited(taskID)
	time.Sleep(200 * time.Millisecond)
	out.disableCapture()
	stdout, stderr := out.snapshot()
	pipes.closeAll()

	if commands.wasStopped(taskID) {
		commands.finishIfRunning(taskID, "FAILED", "", joinFailure("task stopped by user", stdout, stderr))
		return
	}
	switch code {
	case 0, interactiveHandoffExitCode:
		message := fmt.Sprintf("exited with code %d in %s", code, where)
		if code == interactiveHandoffExitCode {
			message = fmt.Sprintf(
				"an existing instance was handed the request (exit code %d, normal for single-instance apps) in %s",
				code, where)
		}
		commands.finishIfRunning(taskID, "SUCCESS", joinFailure(message, stdout, stderr), "")
	default:
		message := fmt.Sprintf(
			"the launched process exited with code %d before it stayed up; "+
				"a wrong executable path reports 1 and prints \"is not recognized\"", code)
		commands.finishIfRunning(taskID, "FAILED", "", joinFailure(message, stdout, stderr))
	}
}
