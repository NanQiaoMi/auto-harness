package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
)

const (
	// processRingBytes is how much recent output stays in memory. The
	// full history always goes to the log file; the ring is what logs
	// can return without reading the file back.
	processRingBytes = 64 << 10
	// processStartGrace is how long start waits to catch a command that
	// fails immediately, so a broken dev server is visible in the start
	// result instead of the next status call.
	processStartGrace = 500 * time.Millisecond
	// processMaxRunning bounds how many processes one run can keep
	// alive. A model that starts a server per attempt would otherwise
	// accumulate them until the machine runs out of ports.
	processMaxRunning = 8
	// processStopGrace bounds the graceful phase of a stop.
	processStopGrace = 3 * time.Second
	// processDefaultLogLines is the tail size of a logs call.
	processDefaultLogLines = 80
	// processMaxLogLines caps a logs call's tail request.
	processMaxLogLines = 1000
)

// ProcessInfo is one row of the session's process table.
type ProcessInfo struct {
	ID       string
	Command  string
	Workdir  string
	State    string // "running", "exited" or "stopped"
	PID      int
	ExitCode int
	Started  time.Time
	Duration time.Duration
	LogPath  string
	Error    string
}

// ProcessManager owns the background processes of one runtime. It is
// the session-level process table: the process tool starts, inspects,
// reads and stops them, and Runtime.Close stops everything still
// running.
type ProcessManager struct {
	// DisabledReason, when set, refuses new processes while still
	// allowing inspection and stopping of the existing ones. The
	// runtime sets it when an OS sandbox is active: a background
	// process would otherwise run outside the sandbox that constrains
	// the bash tool.
	DisabledReason string

	ex     executor.Executor
	logDir string
	// maxRunning is processMaxRunning, lowered in tests.
	maxRunning int

	mu     sync.Mutex
	procs  map[string]*managedProcess
	order  []string
	next   int
	closed bool
}

type managedProcess struct {
	id      string
	command string
	workdir string
	started time.Time
	proc    executor.Process
	sink    *processSink
	logPath string

	// The fields below are guarded by the manager's mutex.
	exited        bool
	stopRequested bool
	ended         time.Time
	exitCode      int
	waitErr       string

	done chan struct{} // closed after the wait goroutine records the exit
}

// NewProcessManager creates a process table whose full logs are written
// under logDir. A nil executor or empty directory leaves the manager
// functional but unable to start processes.
func NewProcessManager(ex executor.Executor, logDir string) *ProcessManager {
	m := &ProcessManager{
		ex:         ex,
		logDir:     logDir,
		maxRunning: processMaxRunning,
		procs:      map[string]*managedProcess{},
		next:       existingProcessLogs(logDir),
	}
	return m
}

// existingProcessLogs returns the highest pN.log number already in dir,
// so a resumed session keeps numbering instead of overwriting the
// previous run's logs.
func existingProcessLogs(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	highest := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "p") || !strings.HasSuffix(name, ".log") {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "p"), ".log")); err == nil && n > highest {
			highest = n
		}
	}
	return highest
}

// Start launches a command in the background and waits briefly so an
// immediately failing command reports its exit instead of "running".
func (m *ProcessManager) Start(ctx context.Context, command, workdir string) (ProcessInfo, error) {
	if m == nil {
		return ProcessInfo{}, fmt.Errorf("background processes are not available")
	}
	starter, ok := m.ex.(executor.ProcessStarter)
	if !ok || m.ex == nil {
		return ProcessInfo{}, fmt.Errorf("the %s executor does not support background processes", executorName(m.ex))
	}
	if m.DisabledReason != "" {
		return ProcessInfo{}, errors.New(m.DisabledReason)
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return ProcessInfo{}, fmt.Errorf("command is required")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ProcessInfo{}, fmt.Errorf("the process table is closed")
	}
	if m.runningLocked() >= m.maxRunning {
		m.mu.Unlock()
		return ProcessInfo{}, fmt.Errorf("already running %d background processes; stop one first", m.maxRunning)
	}
	m.next++
	id := "p" + strconv.Itoa(m.next)
	m.mu.Unlock()

	sink, logPath, err := m.openSink(id)
	if err != nil {
		return ProcessInfo{}, err
	}
	// The entry is inserted before the executor starts so the process
	// limit counts it and list/status see a coherent row during the
	// start. A failed start removes it again.
	mp := &managedProcess{
		id:       id,
		command:  command,
		workdir:  workdir,
		started:  time.Now(),
		sink:     sink,
		logPath:  logPath,
		exitCode: -1,
		done:     make(chan struct{}),
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		sink.close()
		_ = os.Remove(logPath)
		return ProcessInfo{}, fmt.Errorf("the process table is closed")
	}
	m.procs[id] = mp
	m.order = append(m.order, id)
	m.mu.Unlock()

	proc, err := starter.StartProcess(ctx, executor.Command{Command: command, Workdir: workdir}, sink)
	if err != nil {
		sink.close()
		_ = os.Remove(logPath)
		m.mu.Lock()
		delete(m.procs, id)
		for i, existing := range m.order {
			if existing == id {
				m.order = append(m.order[:i], m.order[i+1:]...)
				break
			}
		}
		m.mu.Unlock()
		return ProcessInfo{}, err
	}

	m.mu.Lock()
	mp.proc = proc
	m.mu.Unlock()

	go m.await(mp)

	// Give a command that fails at startup time to fail, so the answer
	// is "exited with code 1" rather than a promise that it is running.
	select {
	case <-mp.done:
	case <-time.After(processStartGrace):
	}
	return m.Info(id)
}

// await records the exit once the process ends.
func (m *ProcessManager) await(mp *managedProcess) {
	code, err := mp.proc.Wait()
	mp.sink.close()

	m.mu.Lock()
	mp.exited = true
	mp.ended = time.Now()
	mp.exitCode = code
	if err != nil {
		mp.waitErr = err.Error()
	}
	m.mu.Unlock()
	close(mp.done)
}

// SetLogDir points new processes at another log directory. The runtime
// calls it when the session changes, so the logs stay with the session
// that owns them.
func (m *ProcessManager) SetLogDir(dir string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.logDir = dir
	m.mu.Unlock()
}

func (m *ProcessManager) openSink(id string) (*processSink, string, error) {
	m.mu.Lock()
	dir := m.logDir
	m.mu.Unlock()
	if dir == "" {
		return &processSink{ring: newRingBuffer(processRingBytes)}, "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", fmt.Errorf("create process log directory: %w", err)
	}
	logPath := filepath.Join(dir, id+".log")
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("create process log: %w", err)
	}
	return &processSink{ring: newRingBuffer(processRingBytes), file: file}, logPath, nil
}

// Info returns one process.
func (m *ProcessManager) Info(id string) (ProcessInfo, error) {
	if m == nil {
		return ProcessInfo{}, fmt.Errorf("background processes are not available")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mp := m.procs[id]
	if mp == nil {
		return ProcessInfo{}, unknownProcess(id)
	}
	return m.infoLocked(mp), nil
}

// List returns every process in start order.
func (m *ProcessManager) List() []ProcessInfo {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ProcessInfo, 0, len(m.order))
	for _, id := range m.order {
		if mp := m.procs[id]; mp != nil {
			out = append(out, m.infoLocked(mp))
		}
	}
	return out
}

// Logs returns the last tailLines lines of a process's output. The
// second result reports whether the in-memory buffer dropped earlier
// output; the log file always has all of it.
func (m *ProcessManager) Logs(id string, tailLines int) (ProcessInfo, string, bool, error) {
	if m == nil {
		return ProcessInfo{}, "", false, fmt.Errorf("background processes are not available")
	}
	if tailLines <= 0 {
		tailLines = processDefaultLogLines
	}
	if tailLines > processMaxLogLines {
		tailLines = processMaxLogLines
	}
	m.mu.Lock()
	mp := m.procs[id]
	if mp == nil {
		m.mu.Unlock()
		return ProcessInfo{}, "", false, unknownProcess(id)
	}
	info := m.infoLocked(mp)
	sink := mp.sink
	m.mu.Unlock()

	text, dropped := sink.snapshot()
	return info, tailLinesOf(text, tailLines), dropped, nil
}

// Stop ends a process. A process that already exited is returned as is.
func (m *ProcessManager) Stop(ctx context.Context, id string) (ProcessInfo, error) {
	if m == nil {
		return ProcessInfo{}, fmt.Errorf("background processes are not available")
	}
	m.mu.Lock()
	mp := m.procs[id]
	if mp == nil {
		m.mu.Unlock()
		return ProcessInfo{}, unknownProcess(id)
	}
	if mp.exited {
		info := m.infoLocked(mp)
		m.mu.Unlock()
		return info, nil
	}
	proc := mp.proc
	if proc == nil {
		m.mu.Unlock()
		return ProcessInfo{}, fmt.Errorf("%s is still starting; retry stop in a moment", id)
	}
	mp.stopRequested = true
	m.mu.Unlock()

	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), processStopGrace)
	defer cancel()
	stopErr := proc.Stop(stopCtx)
	// Wait for the exit to be recorded so the returned info is final.
	select {
	case <-mp.done:
	case <-time.After(2 * time.Second):
	}
	info, err := m.Info(id)
	if err != nil {
		return ProcessInfo{}, err
	}
	return info, stopErr
}

// StopAll stops every process still running and keeps the table open.
// The runtime calls it when the session changes.
func (m *ProcessManager) StopAll() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	procs := make([]*managedProcess, 0, len(m.order))
	for _, id := range m.order {
		if mp := m.procs[id]; mp != nil {
			procs = append(procs, mp)
		}
	}
	m.mu.Unlock()

	var errs []error
	for _, mp := range procs {
		m.mu.Lock()
		exited := mp.exited
		proc := mp.proc
		if !exited {
			mp.stopRequested = true
		}
		m.mu.Unlock()
		if exited || proc == nil {
			// A nil handle means the executor is still starting this
			// one; it is not reachable to stop yet.
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), processStopGrace)
		err := proc.Stop(ctx)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", mp.id, err))
		}
		select {
		case <-mp.done:
		case <-time.After(2 * time.Second):
		}
	}
	return errors.Join(errs...)
}

// Reset stops every process and clears the table. A resumed session
// must not inherit the previous session's processes.
func (m *ProcessManager) Reset() error {
	err := m.StopAll()
	if m == nil {
		return err
	}
	m.mu.Lock()
	m.procs = map[string]*managedProcess{}
	m.order = nil
	m.mu.Unlock()
	return err
}

// Close stops every process still running and refuses new ones.
// Runtime.Close calls it before the executor closes: ending a Docker
// process needs the container.
func (m *ProcessManager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()
	return m.StopAll()
}

// infolocked builds a snapshot. The caller holds m.mu.
func (m *ProcessManager) infoLocked(mp *managedProcess) ProcessInfo {
	info := ProcessInfo{
		ID:       mp.id,
		Command:  mp.command,
		Workdir:  mp.workdir,
		State:    "running",
		Started:  mp.started,
		LogPath:  mp.logPath,
		Error:    mp.waitErr,
		ExitCode: mp.exitCode,
	}
	if mp.proc != nil {
		info.PID = mp.proc.PID()
	}
	switch {
	case !mp.exited:
		info.Duration = time.Since(mp.started)
	case mp.stopRequested:
		info.State = "stopped"
		info.Duration = mp.ended.Sub(mp.started)
	default:
		info.State = "exited"
		info.Duration = mp.ended.Sub(mp.started)
	}
	return info
}

func (m *ProcessManager) runningLocked() int {
	count := 0
	for _, mp := range m.procs {
		if !mp.exited {
			count++
		}
	}
	return count
}

func unknownProcess(id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("id is required (use action=list to see running processes)")
	}
	return fmt.Errorf("unknown process %q (use action=list to see the process table)", id)
}

func executorName(ex executor.Executor) string {
	if ex == nil {
		return "local"
	}
	return ex.Name()
}

// processSink streams a process's output to the ring buffer and the log
// file. It is written from one goroutine at a time (the executor's copy
// loop) and read from logs calls, so it has its own lock.
type processSink struct {
	mu   sync.Mutex
	ring *ringBuffer
	file *os.File
}

func (s *processSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.ring.Write(p)
	if s.file != nil {
		// A full disk must not kill the process; the in-memory ring
		// still serves logs for the recent output.
		_, _ = s.file.Write(p)
	}
	s.mu.Unlock()
	return len(p), nil
}

func (s *processSink) snapshot() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ring.String(), s.ring.dropped
}

func (s *processSink) close() {
	s.mu.Lock()
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	s.mu.Unlock()
}

// ringBuffer keeps the most recent capacity bytes. It is a fixed-size
// circular buffer: a chatty server must not make memory grow.
type ringBuffer struct {
	buf     []byte
	start   int
	size    int
	dropped bool
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{buf: make([]byte, capacity)}
}

// Write appends p, discarding the oldest bytes when it does not fit.
func (r *ringBuffer) Write(p []byte) {
	capacity := len(r.buf)
	n := len(p)
	if n >= capacity {
		copy(r.buf, p[n-capacity:])
		r.start = 0
		r.size = capacity
		r.dropped = true
		return
	}
	if free := capacity - r.size; n > free {
		over := n - free
		r.start = (r.start + over) % capacity
		r.size -= over
		r.dropped = true
	}
	end := (r.start + r.size) % capacity
	written := copy(r.buf[end:], p)
	copy(r.buf, p[written:])
	r.size += n
}

// String returns the buffered bytes in order.
func (r *ringBuffer) String() string {
	if r.size == 0 {
		return ""
	}
	if r.start+r.size <= len(r.buf) {
		return string(r.buf[r.start : r.start+r.size])
	}
	return string(r.buf[r.start:]) + string(r.buf[:r.size-(len(r.buf)-r.start)])
}

// tailLinesOf returns the last n lines of text.
func tailLinesOf(text string, n int) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// NewProcessTool returns the background process tool. ex and root are
// used to resolve a workdir argument exactly like the bash tool.
func NewProcessTool(ex executor.Executor, root string, mgr *ProcessManager) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	if mgr == nil {
		mgr = NewProcessManager(ex, "")
	}
	return &Tool{
		Name:          "process",
		Label:         "Process",
		Description:   "Start and manage long-lived background processes such as a dev server, a file watcher or a slow build. The process keeps running between tool calls; use bash to exercise it and logs to read its output.",
		PromptSnippet: "process: run and manage background processes (dev servers, watchers, long builds)",
		PromptGuidelines: []string{
			"Use bash for one-shot commands; use process for servers and watchers that must keep running.",
			"After start, call logs to confirm the process is ready before using it.",
			"Stop background processes you no longer need; the run's end stops whatever is left.",
		},
		ReadOnly:  false,
		Exclusive: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"start", "status", "logs", "stop", "list"},
					"description": "start: launch a command in the background; status: show one process; logs: read recent output; stop: end a process; list: show the process table",
				},
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command to run in the background (start only)",
				},
				"workdir": map[string]any{
					"type":        "string",
					"description": "Working directory for the command (start only, optional)",
				},
				"id": map[string]any{
					"type":        "string",
					"description": "Process id returned by start, e.g. p1 (status, logs and stop)",
				},
				"tail_lines": map[string]any{
					"type":        "integer",
					"description": "How many recent output lines logs returns (default 80)",
				},
			},
			"required": []string{"action"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Action    string `json:"action"`
				Command   string `json:"command"`
				Workdir   string `json:"workdir"`
				ID        string `json:"id"`
				TailLines int    `json:"tail_lines"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			content, err := runProcessAction(ctx, ex, root, mgr, params.Action, params.Command, params.Workdir, params.ID, params.TailLines)
			if err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			return Result{Content: content}, nil
		},
	}
}

func runProcessAction(ctx context.Context, ex executor.Executor, root string, mgr *ProcessManager,
	action, command, workdir, id string, tailLines int) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start":
		resolved, err := resolveCommandWorkdir(ctx, root, workdir, ex)
		if err != nil {
			return "", err
		}
		info, err := mgr.Start(ctx, command, resolved)
		if err != nil {
			return "", err
		}
		return formatProcessStart(mgr, info), nil
	case "status":
		info, err := mgr.Info(id)
		if err != nil {
			return "", err
		}
		return formatProcessStatus(info), nil
	case "logs":
		info, text, dropped, err := mgr.Logs(id, tailLines)
		if err != nil {
			return "", err
		}
		return formatProcessLogs(info, text, dropped), nil
	case "stop":
		info, err := mgr.Stop(ctx, id)
		if err != nil {
			return "", err
		}
		return formatProcessStop(info), nil
	case "list":
		return formatProcessList(mgr.List()), nil
	case "":
		return "", fmt.Errorf("action is required (start, status, logs, stop or list)")
	default:
		return "", fmt.Errorf("unknown action %q (use start, status, logs, stop or list)", action)
	}
}

func formatProcessStart(mgr *ProcessManager, info ProcessInfo) string {
	var b strings.Builder
	switch info.State {
	case "running":
		fmt.Fprintf(&b, "started %s (pid %d)\n", info.ID, info.PID)
	default:
		fmt.Fprintf(&b, "%s\n", processStateLine(info))
	}
	fmt.Fprintf(&b, "command: %s\n", oneLine(info.Command))
	if info.Workdir != "" {
		fmt.Fprintf(&b, "workdir: %s\n", info.Workdir)
	}
	if info.LogPath != "" {
		fmt.Fprintf(&b, "logs: %s\n", info.LogPath)
	}
	if info.Error != "" {
		fmt.Fprintf(&b, "error: %s\n", info.Error)
	}
	_, text, _, _ := mgr.Logs(info.ID, 20)
	if strings.TrimSpace(text) != "" {
		b.WriteString("\nrecent output:\n")
		b.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func formatProcessStatus(info ProcessInfo) string {
	var b strings.Builder
	b.WriteString(processStateLine(info))
	b.WriteString("\n")
	fmt.Fprintf(&b, "command: %s\n", oneLine(info.Command))
	if info.Workdir != "" {
		fmt.Fprintf(&b, "workdir: %s\n", info.Workdir)
	}
	if info.LogPath != "" {
		fmt.Fprintf(&b, "logs: %s\n", info.LogPath)
	}
	if info.Error != "" {
		fmt.Fprintf(&b, "error: %s\n", info.Error)
	}
	return b.String()
}

func formatProcessLogs(info ProcessInfo, text string, dropped bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", processStateLine(info))
	if strings.TrimSpace(text) == "" {
		b.WriteString("(no output yet)")
		if info.State == "running" {
			b.WriteString("; the command may still be starting")
		}
		return b.String()
	}
	if dropped {
		b.WriteString("(earlier output dropped from the in-memory buffer")
		if info.LogPath != "" {
			b.WriteString("; the log file has the full history")
		}
		b.WriteString(")\n")
	}
	b.WriteString(text)
	if !strings.HasSuffix(text, "\n") {
		b.WriteString("\n")
	}
	return b.String()
}

func formatProcessStop(info ProcessInfo) string {
	if info.State == "stopped" {
		return fmt.Sprintf("stopped %s after %s\n", info.ID, formatProcessAge(info.Duration))
	}
	return processStateLine(info) + "\n"
}

func formatProcessList(infos []ProcessInfo) string {
	if len(infos) == 0 {
		return "no background processes"
	}
	sort.SliceStable(infos, func(i, j int) bool { return infos[i].Started.Before(infos[j].Started) })
	var b strings.Builder
	for _, info := range infos {
		fmt.Fprintf(&b, "%-4s %-38s %s\n", info.ID, processStateLine(info), oneLine(info.Command))
	}
	return strings.TrimRight(b.String(), "\n")
}

// processStateLine is the one-line state used by every action.
func processStateLine(info ProcessInfo) string {
	age := formatProcessAge(info.Duration)
	switch info.State {
	case "running":
		return fmt.Sprintf("%s running (%s, pid %d)", info.ID, age, info.PID)
	case "stopped":
		return fmt.Sprintf("%s stopped after %s", info.ID, age)
	default:
		return fmt.Sprintf("%s exited with code %d after %s", info.ID, info.ExitCode, age)
	}
}

func formatProcessAge(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return d.Round(100 * time.Millisecond).String()
}

// oneLine flattens a command for a table row.
func oneLine(command string) string {
	flat := strings.Join(strings.Fields(command), " ")
	if len(flat) > 120 {
		flat = flat[:117] + "..."
	}
	return flat
}
