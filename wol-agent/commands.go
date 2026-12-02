package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ==================== agent configuration (config.toml) ====================

const apiTokenEnv = "WOL_AGENT_TOKEN"

var (
	apiTokenFlag = flag.String("token", os.Getenv(apiTokenEnv),
		"Bearer token required by the whole agent API; overrides the value from the config file")
	configPathFlag = flag.String("config", "",
		"path to the agent config file (default: config.toml next to the executable)")
)

type agentSettings struct {
	Port         string
	APIToken string
	ConfigPath   string
}

var settings agentSettings

// parseFlatToml parses a small flat subset of TOML: `key = "value"` lines at
// the document level. Comments, blank lines and table headers are ignored.
func parseFlatToml(raw []byte) map[string]string {
	values := make(map[string]string)
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		value := strings.TrimSpace(line[eq+1:])
		if len(value) > 0 && value[0] != '"' && value[0] != '\'' {
			if hash := strings.Index(value, "#"); hash >= 0 {
				value = strings.TrimSpace(value[:hash])
			}
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		values[key] = value
	}
	return values
}

func configCandidatePaths() []string {
	var paths []string
	if explicit := strings.TrimSpace(*configPathFlag); explicit != "" {
		paths = append(paths, explicit)
	}
	if exePath, err := os.Executable(); err == nil {
		paths = append(paths, filepath.Join(filepath.Dir(exePath), "config.toml"))
	}
	if wd, err := os.Getwd(); err == nil {
		paths = append(paths, filepath.Join(wd, "config.toml"))
	}
	return paths
}

// loadAgentSettings fills settings from the first config file that exists.
// Command-line flags (or the environment) take precedence over the file.
func loadAgentSettings() {
	for _, path := range configCandidatePaths() {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		values := parseFlatToml(raw)
		settings.ConfigPath = path
		settings.Port = strings.TrimSpace(values["port"])
		settings.APIToken = strings.TrimSpace(values["token"])
		break
	}
	if fromFlag := strings.TrimSpace(*apiTokenFlag); fromFlag != "" {
		settings.APIToken = fromFlag
	}
}

// ==================== command tasks ====================

const (
	commandModeInstant     = "INSTANT"
	commandModeLongRunning = "LONG_RUNNING"
	commandModeInteractive = "INTERACTIVE"

	commandInstantTimeout  = 15 * time.Second
	commandLongGracePeriod = 3 * time.Second
	commandMaxInputLen     = 8192
	commandOutputKeep      = 256 << 10
	commandRetention       = 10 * time.Minute
	commandHistoryLimit    = 64
)

type commandTask struct {
	ID         string
	Mode       string
	Command    string
	Status     string // RUNNING | SUCCESS | FAILED
	Output     string
	Error      string
	CreatedAt  time.Time
	FinishedAt time.Time
	PID        int
	Stopped    bool // a user requested stop through /command/stop
	Exited     bool // the spawned process tree is gone
}

type commandResponse struct {
	Status string `json:"status"`
	TaskID string `json:"taskId,omitempty"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

type commandLiveView struct {
	TaskID      string    `json:"taskId"`
	Command     string    `json:"command"`
	Mode        string    `json:"mode"`
	PID         int       `json:"pid"`
	StartedAt   time.Time `json:"startedAt"`
	ElapsedSecs int64     `json:"elapsedSecs"`
}

type commandStore struct {
	mu    sync.Mutex
	tasks map[string]*commandTask
	order []string
}

var commands = &commandStore{tasks: make(map[string]*commandTask)}

func (s *commandStore) add(task *commandTask) {
	s.mu.Lock()
	s.tasks[task.ID] = task
	s.order = append(s.order, task.ID)
	s.gcLocked(time.Now())
	s.mu.Unlock()
}

func (s *commandStore) gcLocked(now time.Time) {
	keep := s.order[:0]
	for _, id := range s.order {
		task := s.tasks[id]
		if task == nil {
			continue
		}
		if task.Exited && task.Status != "RUNNING" && now.Sub(task.FinishedAt) > commandRetention {
			delete(s.tasks, id)
			continue
		}
		keep = append(keep, id)
	}
	s.order = keep
	for len(s.order) > commandHistoryLimit {
		oldest := s.order[0]
		if task := s.tasks[oldest]; task != nil && !task.Exited {
			break
		}
		delete(s.tasks, oldest)
		s.order = s.order[1:]
	}
}

func (s *commandStore) setPID(id string, pid int) {
	s.mu.Lock()
	if task := s.tasks[id]; task != nil {
		task.PID = pid
	}
	s.mu.Unlock()
}

func (s *commandStore) markExited(id string) {
	s.mu.Lock()
	if task := s.tasks[id]; task != nil {
		task.Exited = true
	}
	s.mu.Unlock()
}

// live returns tasks whose spawned process is still running.
func (s *commandStore) live() []commandLiveView {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	views := make([]commandLiveView, 0, len(s.order))
	for _, id := range s.order {
		task := s.tasks[id]
		if task == nil || task.Exited {
			continue
		}
		views = append(views, commandLiveView{
			TaskID:      task.ID,
			Command:     task.Command,
			Mode:        task.Mode,
			PID:         task.PID,
			StartedAt:   task.CreatedAt,
			ElapsedSecs: int64(now.Sub(task.CreatedAt).Seconds()),
		})
	}
	return views
}

// requestStop flags a live task for stopping and reports its PID.
func (s *commandStore) requestStop(id string) (pid int, ok bool, alreadyGone bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[id]
	if task == nil {
		return 0, false, false
	}
	if task.Exited {
		return 0, false, true
	}
	task.Stopped = true
	return task.PID, true, false
}

func (s *commandStore) wasStopped(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[id]
	return task != nil && task.Stopped
}

// finishIfRunning settles a still-running task; returns true when applied.
func (s *commandStore) finishIfRunning(id, status, output, errMsg string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[id]
	if task == nil || task.Status != "RUNNING" {
		return false
	}
	task.Status = status
	task.Output = output
	task.Error = errMsg
	task.FinishedAt = time.Now()
	return true
}

func (s *commandStore) get(id string) (*commandTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[id]
	if task == nil {
		return nil, false
	}
	snapshot := *task
	return &snapshot, true
}

func commandResponseFor(task *commandTask) commandResponse {
	switch task.Status {
	case "RUNNING":
		return commandResponse{Status: "RUNNING", TaskID: task.ID}
	case "SUCCESS":
		return commandResponse{Status: "SUCCESS", Output: task.Output}
	default:
		return commandResponse{Status: "FAILED", Error: task.Error}
	}
}

func randomTaskID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("task-%d", time.Now().UnixNano())
	}
	return "task-" + hex.EncodeToString(raw[:])
}

// ==================== output capture ====================

type commandOutput struct {
	mu            sync.Mutex
	stdout        bytes.Buffer
	stderr        bytes.Buffer
	stdoutDropped bool
	stderrDropped bool
	stop          bool
}

func (o *commandOutput) disableCapture() {
	o.mu.Lock()
	o.stop = true
	o.mu.Unlock()
}

func (o *commandOutput) appendStreamLocked(buf *bytes.Buffer, dropped *bool, p []byte) {
	if o.stop {
		return
	}
	remaining := commandOutputKeep - buf.Len()
	if remaining <= 0 {
		*dropped = true
		return
	}
	if len(p) > remaining {
		buf.Write(p[:remaining])
		*dropped = true
		return
	}
	buf.Write(p)
}

type limitWriter struct {
	out    *commandOutput
	stderr bool
}

func (w *limitWriter) Write(p []byte) (int, error) {
	w.out.mu.Lock()
	if w.stderr {
		w.out.appendStreamLocked(&w.out.stderr, &w.out.stderrDropped, p)
	} else {
		w.out.appendStreamLocked(&w.out.stdout, &w.out.stdoutDropped, p)
	}
	w.out.mu.Unlock()
	return len(p), nil
}

func (o *commandOutput) stdoutWriter() io.Writer { return &limitWriter{out: o} }
func (o *commandOutput) stderrWriter() io.Writer { return &limitWriter{out: o, stderr: true} }

func (o *commandOutput) snapshot() (stdout, stderr string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	stdout = o.stdout.String()
	if o.stdoutDropped {
		stdout += "\n...(output truncated)..."
	}
	stderr = o.stderr.String()
	if o.stderrDropped {
		stderr += "\n...(output truncated)..."
	}
	return stdout, stderr
}

// ==================== process spawning ====================

// commandPipes holds the read/write ends used to capture stdout and stderr.
// The parent-side write ends are closed right after the child starts.
type commandPipes struct {
	stdoutRead  io.ReadCloser
	stdoutWrite *os.File
	stderrRead  io.ReadCloser
	stderrWrite *os.File
}

func newCommandPipes() (*commandPipes, error) {
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	return &commandPipes{
		stdoutRead:  stdoutR,
		stdoutWrite: stdoutW,
		stderrRead:  stderrR,
		stderrWrite: stderrW,
	}, nil
}

func (p *commandPipes) closeWrites() {
	_ = p.stdoutWrite.Close()
	_ = p.stderrWrite.Close()
}

func (p *commandPipes) closeAll() {
	p.closeWrites()
	_ = p.stdoutRead.Close()
	_ = p.stderrRead.Close()
}

// startCommand launches `shell -c <command>` with capture pipes. For instant
// commands the whole process tree is attached so it can be killed later.
// Long-running commands are started fully detached (no tree handle); the read
// ends stay open so an orphaned grandchild never sees a broken pipe.
func startCommand(command string, detached bool) (*exec.Cmd, *commandPipes, *commandOutput, *commandProcessTree, func(), error) {
	pipes, err := newCommandPipes()
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	out := &commandOutput{}
	attempts := []bool{false}
	if detached {
		attempts = []bool{true, false} // try breaking away from a job first
	}
	for i, breakaway := range attempts {
		name, args, cleanup, err := shellCommandLine(command)
		if err != nil {
			pipes.closeAll()
			return nil, nil, nil, nil, nil, err
		}
		cmd := exec.Command(name, args...)
		cmd.Stdout = pipes.stdoutWrite
		cmd.Stderr = pipes.stderrWrite
		if detached {
			cmd.SysProcAttr = newDetachedAttr(breakaway)
		} else if err := configureCommandProcess(cmd); err != nil {
			cleanup()
			pipes.closeAll()
			return nil, nil, nil, nil, nil, err
		}
		if err := cmd.Start(); err != nil {
			if detached && i == 0 && isBreakawayError(err) {
				cleanup()
				continue
			}
			cleanup()
			pipes.closeAll()
			return nil, nil, nil, nil, nil, err
		}
		pipes.closeWrites()
		go func() { _, _ = io.Copy(out.stdoutWriter(), pipes.stdoutRead) }()
		go func() { _, _ = io.Copy(out.stderrWriter(), pipes.stderrRead) }()
		if detached {
			return cmd, pipes, out, nil, cleanup, nil
		}
		tree, err := attachCommandProcessTree(cmd)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			cleanup()
			pipes.closeAll()
			return nil, nil, nil, nil, nil, err
		}
		return cmd, pipes, out, tree, cleanup, nil
	}
	pipes.closeAll()
	return nil, nil, nil, nil, nil, fmt.Errorf("failed to start command")
}

// ==================== execution flows ====================

func runInstantTask(taskID string, cmd *exec.Cmd, pipes *commandPipes, out *commandOutput, tree *commandProcessTree, cleanup func()) {
	defer cleanup()

	killed := make(chan struct{})
	watchdog := time.AfterFunc(commandInstantTimeout, func() {
		_ = tree.kill()
		close(killed)
	})
	defer watchdog.Stop()

	waitErr := cmd.Wait()
	commands.markExited(taskID)
	timedOut := false
	select {
	case <-killed:
		timedOut = true
	default:
	}
	// Instant commands never outlive the request: sweep the whole tree.
	_ = tree.kill()
	_ = tree.close()

	// Give the copy goroutines a moment to flush the last buffered bytes.
	time.Sleep(150 * time.Millisecond)
	out.disableCapture()
	stdout, stderr := out.snapshot()
	pipes.closeAll()

	stopped := commands.wasStopped(taskID)
	switch {
	case stopped:
		message := "command stopped by user"
		commands.finishIfRunning(taskID, "FAILED", "", joinFailure(message, stdout, stderr))
	case timedOut:
		message := fmt.Sprintf("command timed out after %d seconds and was killed", int(commandInstantTimeout/time.Second))
		commands.finishIfRunning(taskID, "FAILED", "", joinFailure(message, stdout, stderr))
	case waitErr != nil:
		message := fmt.Sprintf("command exited with code %d", exitCodeOf(cmd))
		commands.finishIfRunning(taskID, "FAILED", "", joinFailure(message, stdout, stderr))
	default:
		joined := stdout
		if stderr != "" {
			joined += "\n--- stderr ---\n" + stderr
		}
		commands.finishIfRunning(taskID, "SUCCESS", joined, "")
	}
}

func joinFailure(message, stdout, stderr string) string {
	parts := []string{message}
	if stderr != "" {
		parts = append(parts, "--- stderr ---\n"+stderr)
	}
	if stdout != "" {
		parts = append(parts, "--- stdout ---\n"+stdout)
	}
	return strings.Join(parts, "\n")
}

func exitCodeOf(cmd *exec.Cmd) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return -1
}

// observeLongRunning reports an early crash as FAILED. Once the grace period
// elapses with the process still alive, the task is settled as SUCCESS and
// stays in the live ledger until the process actually exits.
func observeLongRunning(taskID string, cmd *exec.Cmd, out *commandOutput, cleanup func()) {
	waitErr := cmd.Wait()
	cleanup()
	time.AfterFunc(time.Hour, cleanup)
	commands.markExited(taskID)
	// The direct child died; drain whatever it managed to write.
	time.Sleep(200 * time.Millisecond)
	out.disableCapture()
	stdout, stderr := out.snapshot()
	stopped := commands.wasStopped(taskID)
	if waitErr == nil && !stopped {
		// The command finished cleanly during the grace period (for example a
		// launcher that backgrounds the real process). Treat as started OK.
		joined := stdout
		if stderr != "" {
			joined += "\n--- stderr ---\n" + stderr
		}
		commands.finishIfRunning(taskID, "SUCCESS", joined, "")
		return
	}
	message := fmt.Sprintf("process exited during startup with code %d", exitCodeOf(cmd))
	if stopped {
		message = "task stopped by user"
	}
	commands.finishIfRunning(taskID, "FAILED", "", joinFailure(message, stdout, stderr))
}

func armLongRunningGrace(out *commandOutput, taskID string) {
	time.AfterFunc(commandLongGracePeriod, func() {
		if commands.finishIfRunning(taskID, "SUCCESS", "", "") {
			out.disableCapture()
		}
	})
}

// ==================== HTTP handlers ====================

func apiAuthOK(r *http.Request) bool {
	expected := settings.APIToken
	if strings.TrimSpace(expected) == "" {
		return false
	}
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, prefix) {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

func writeCommandJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeCommandFailed(w http.ResponseWriter, message string) {
	writeCommandJSON(w, http.StatusOK, commandResponse{Status: "FAILED", Error: message})
}

func writeUnauthorized(w http.ResponseWriter) {
	message := "missing or invalid bearer token"
	if strings.TrimSpace(settings.APIToken) == "" {
		message = "API disabled: no token configured on the agent"
	}
	writeCommandJSON(w, http.StatusUnauthorized, map[string]string{
		"error":   "unauthorized",
		"message": message,
	})
}

func handleCommandExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeCommandJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
		return
	}
	if !apiAuthOK(r) {
		writeUnauthorized(w)
		return
	}
	var req struct {
		Command string `json:"command"`
		Mode    string `json:"mode"`
		User    string `json:"user"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, commandMaxInputLen+1024))
	if err := decoder.Decode(&req); err != nil {
		writeCommandFailed(w, "invalid JSON body: "+err.Error())
		return
	}
	command := strings.TrimSpace(req.Command)
	mode := strings.ToUpper(strings.TrimSpace(req.Mode))
	if command == "" {
		writeCommandFailed(w, "command is empty")
		return
	}
	if len(command) > commandMaxInputLen {
		writeCommandFailed(w, "command is too long")
		return
	}
	if mode != commandModeInstant && mode != commandModeLongRunning && mode != commandModeInteractive {
		writeCommandFailed(w, "mode must be INSTANT, LONG_RUNNING or INTERACTIVE")
		return
	}

	taskID := randomTaskID()
	// INTERACTIVE delivers the command into a logged-on user desktop session
	// instead of the service own Session 0, so the window is actually visible.
	if mode == commandModeInteractive {
		if err := launchInteractiveTask(taskID, command, strings.TrimSpace(req.User)); err != nil {
			writeCommandFailed(w, err.Error())
			return
		}
		writeCommandJSON(w, http.StatusOK, commandResponse{Status: "RUNNING", TaskID: taskID})
		return
	}
	long := mode == commandModeLongRunning
	cmd, pipes, out, tree, cleanup, err := startCommand(command, long)
	if err != nil {
		writeCommandFailed(w, "failed to start command: "+err.Error())
		return
	}
	commands.add(&commandTask{
		ID:        taskID,
		Mode:      mode,
		Command:   command,
		Status:    "RUNNING",
		CreatedAt: time.Now(),
		PID:       cmd.Process.Pid,
	})
	if long {
		go observeLongRunning(taskID, cmd, out, cleanup)
		armLongRunningGrace(out, taskID)
	} else {
		go runInstantTask(taskID, cmd, pipes, out, tree, cleanup)
	}
	writeCommandJSON(w, http.StatusOK, commandResponse{Status: "RUNNING", TaskID: taskID})
}

func handleCommandStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeCommandJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
		return
	}
	if !apiAuthOK(r) {
		writeUnauthorized(w)
		return
	}
	taskID := strings.TrimSpace(r.URL.Query().Get("taskId"))
	if taskID == "" {
		writeCommandFailed(w, "taskId query parameter is required")
		return
	}
	task, ok := commands.get(taskID)
	if !ok {
		writeCommandFailed(w, "task not found or expired")
		return
	}
	writeCommandJSON(w, http.StatusOK, commandResponseFor(task))
}

func handleCommandTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeCommandJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
		return
	}
	if !apiAuthOK(r) {
		writeUnauthorized(w)
		return
	}
	writeCommandJSON(w, http.StatusOK, map[string]any{"tasks": commands.live()})
}

func handleCommandStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeCommandJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
		return
	}
	if !apiAuthOK(r) {
		writeUnauthorized(w)
		return
	}
	var req struct {
		TaskID string `json:"taskId"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 512))
	if err := decoder.Decode(&req); err != nil {
		writeCommandFailed(w, "invalid JSON body: "+err.Error())
		return
	}
	taskID := strings.TrimSpace(req.TaskID)
	if taskID == "" {
		writeCommandFailed(w, "taskId is required")
		return
	}
	pid, ok, alreadyGone := commands.requestStop(taskID)
	if !ok {
		if alreadyGone {
			writeCommandFailed(w, "task already exited")
		} else {
			writeCommandFailed(w, "task not found or expired")
		}
		return
	}
	if pid <= 0 {
		writeCommandFailed(w, "task has no recorded pid")
		return
	}
	if err := killPIDTree(pid); err != nil {
		writeCommandFailed(w, "failed to stop task: "+err.Error())
		return
	}
	writeCommandJSON(w, http.StatusOK, commandResponse{Status: "SUCCESS"})
}

func registerCommandRoutes() {
	http.HandleFunc("/api/v1/command/execute", handleCommandExecute)
	http.HandleFunc("/api/v1/command/status", handleCommandStatus)
	http.HandleFunc("/api/v1/command/tasks", handleCommandTasks)
	http.HandleFunc("/api/v1/command/stop", handleCommandStop)
}