// Package jiuwenbridge supervises the optional openJiuwen runtime.
//
// The bridge does not execute deployment tools itself. The Python runtime
// connects to deployfix-mcp, whose tool calls share DeployFix's registry,
// gates, audit trail, and approval mechanism.
package jiuwenbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	StatusUnknown            = "unknown"
	StatusUnavailable        = "unavailable"
	StatusNeedsConfiguration = "needs_configuration"
	StatusReady              = "ready"
	StatusRunning            = "running"
	StatusCompleted          = "completed"
	StatusFailed             = "failed"
)

// Options contains the filesystem and process seams used by tests.
type Options struct {
	Home       string
	Python     string
	RuntimeDir string
	MCP        string
	Environ    func() []string
	Start      func(context.Context, string, []string, []string, io.Writer) (Process, error)
}

// Process is the subset of os/exec.Cmd needed for supervision.
type Process interface {
	Wait() error
	Kill() error
}

type commandProcess struct {
	cmd *exec.Cmd
}

func (p commandProcess) Wait() error { return p.cmd.Wait() }
func (p commandProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// Status is the stable payload consumed by the settings page and inspector.
type Status struct {
	Status           string        `json:"status"`
	Detail           string        `json:"detail"`
	Installed        bool          `json:"installed"`
	ModelConfigured  bool          `json:"model_configured"`
	Model            string        `json:"model"`
	APIBase          string        `json:"api_base"`
	MCPAvailable     bool          `json:"mcp_available"`
	MCPPath          string        `json:"mcp_path"`
	Agents           AgentStatus   `json:"agents"`
	Sandbox          FeatureStatus `json:"sandbox"`
	Memory           FeatureStatus `json:"memory"`
	WorkflowComplete bool          `json:"workflow_completed"`
	ProjectVerdict   string        `json:"project_verdict"`
	StartedAt        string        `json:"started_at,omitempty"`
	FinishedAt       string        `json:"finished_at,omitempty"`
	Error            string        `json:"error,omitempty"`
}

type AgentStatus struct {
	Enabled bool   `json:"enabled"`
	Invoked bool   `json:"invoked"`
	Mode    string `json:"mode"`
	Status  string `json:"status"`
}

type FeatureStatus struct {
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
}

// Event is one validated runtime JSON line.
type Event struct {
	Seq              int      `json:"seq"`
	Event            string   `json:"event"`
	State            string   `json:"state,omitempty"`
	Agent            string   `json:"agent,omitempty"`
	Mode             string   `json:"mode,omitempty"`
	OK               *bool    `json:"ok,omitempty"`
	Invoked          []string `json:"invoked,omitempty"`
	Summary          string   `json:"summary,omitempty"`
	Detail           string   `json:"detail,omitempty"`
	Code             string   `json:"code,omitempty"`
	WorkflowComplete bool     `json:"workflow_completed,omitempty"`
	ProjectVerdict  string   `json:"project_verdict,omitempty"`
}

// RunRequest controls one workflow.
type RunRequest struct {
	Project      string
	Mission      string
	DeployMethod string
}

// Bridge serializes workflow starts and exposes a bounded event history.
type Bridge struct {
	opts Options

	mu      sync.Mutex
	status  Status
	events  []Event
	cancel  context.CancelFunc
	running bool
	subs    map[chan Event]struct{}
}

// New creates a bridge. Empty paths are discovered from the product layout.
func New(opts Options) *Bridge {
	if opts.Environ == nil {
		opts.Environ = os.Environ
	}
	if opts.Start == nil {
		opts.Start = startCommand
	}
	return &Bridge{
		opts:   opts,
		status: Status{Status: StatusUnknown, ProjectVerdict: "not_run"},
		subs:   map[chan Event]struct{}{},
	}
}

// Probe runs the runtime's dependency-only probe. It starts no agents.
func (b *Bridge) Probe(ctx context.Context) Status {
	if b == nil {
		return Status{Status: StatusUnavailable, Detail: "openJiuwen 桥未装配",
			ProjectVerdict: "not_run"}
	}
	python, runtimeDir, mcp, err := b.paths()
	if err != nil {
		return b.setProbe(Status{Status: StatusUnavailable, Detail: err.Error(),
			ProjectVerdict: "not_run"})
	}
	var out strings.Builder
	proc, err := b.opts.Start(ctx, python,
		[]string{"-m", "ojw.runtime", "probe", "--binary", mcp},
		b.environment(runtimeDir), &out)
	if err != nil {
		return b.setProbe(Status{Status: StatusUnavailable,
			Detail: "启动 openJiuwen 探测失败：" + err.Error(), MCPPath: mcp,
			ProjectVerdict: "not_run"})
	}
	waitErr := proc.Wait()
	if waitErr != nil {
		return b.setProbe(Status{Status: StatusUnavailable,
			Detail: "openJiuwen 探测失败：" + waitErr.Error(), MCPPath: mcp,
			ProjectVerdict: "not_run"})
	}
	status, err := parseProbe(out.String())
	if err != nil {
		return b.setProbe(Status{Status: StatusUnavailable,
			Detail: "openJiuwen 探测返回无效：" + err.Error(), MCPPath: mcp,
			ProjectVerdict: "not_run"})
	}
	status.ProjectVerdict = "not_run"
	return b.setProbe(status)
}

func (b *Bridge) setProbe(status Status) Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		current := b.status
		current.Detail = "工作流正在运行"
		return current
	}
	b.status = status
	return status
}

// Status returns the latest probe/run state.
func (b *Bridge) Status() Status {
	if b == nil {
		return Status{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status
}

// Start launches one workflow. Concurrent starts are rejected.
func (b *Bridge) Start(req RunRequest) (Status, error) {
	if b == nil {
		return Status{}, errors.New("openJiuwen 桥未装配")
	}
	project, err := filepath.Abs(strings.TrimSpace(req.Project))
	if err != nil || strings.TrimSpace(req.Project) == "" {
		return b.failStart(errors.New("项目路径不能为空"))
	}
	info, err := os.Stat(project)
	if err != nil || !info.IsDir() {
		return b.failStart(errors.New("项目目录不存在：" + project))
	}
	python, runtimeDir, mcp, err := b.paths()
	if err != nil {
		return b.failStart(err)
	}

	b.mu.Lock()
	if b.running {
		b.mu.Unlock()
		return b.status, errors.New("openJiuwen 工作流已在运行")
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.running = true
	b.events = nil
	b.status = Status{
		Status: StatusRunning, Detail: "正在启动 openJiuwen",
		MCPPath: mcp, ProjectVerdict: "not_run",
		Agents: AgentStatus{Enabled: true, Invoked: true, Mode: "live",
			Status: StatusRunning},
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	current := b.status
	b.mu.Unlock()
	b.emit(Event{Event: "runtime_started", Agent: "Workflow", Mode: "live",
		Summary: "正在启动 IntakeScout"})

	go b.run(ctx, python, runtimeDir, mcp, project, req)
	return current, nil
}

func (b *Bridge) failStart(err error) (Status, error) {
	b.mu.Lock()
	b.status.Status = StatusFailed
	b.status.Detail = err.Error()
	b.status.Error = err.Error()
	b.status.Agents.Status = StatusFailed
	b.status.ProjectVerdict = "not_run"
	current := b.status
	b.mu.Unlock()
	return current, err
}

func (b *Bridge) run(ctx context.Context, python, runtimeDir, mcp, project string,
	req RunRequest) {
	cmd := exec.CommandContext(ctx, python, "-m", "ojw.runtime", "run",
		"--binary", mcp, "--project", project, "--mission", req.Mission,
		"--deploy-method", req.DeployMethod)
	cmd.Dir = runtimeDir
	cmd.Env = b.environment(runtimeDir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		b.finish(err)
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		b.finish(err)
		return
	}
	if err := cmd.Start(); err != nil {
		b.finish(fmt.Errorf("启动 openJiuwen 失败: %w", err))
		return
	}
	defer func() {
		if b.Status().Status == StatusRunning {
			b.finish(errors.New("openJiuwen 工作流意外结束"))
		}
	}()
	var stderrText strings.Builder
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(&stderrText, io.LimitReader(stderr, 64*1024))
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		event, err := parseEvent(scanner.Bytes())
		if err != nil {
			b.emit(Event{Event: "warning", Code: "invalid_runtime_event",
				Detail: err.Error()})
			continue
		}
		b.applyEvent(event)
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()
	<-stderrDone
	if scanErr != nil {
		b.finish(fmt.Errorf("读取 openJiuwen 事件失败: %w", scanErr))
		return
	}
	if waitErr != nil {
		detail := strings.TrimSpace(stderrText.String())
		if detail == "" {
			detail = waitErr.Error()
		}
		b.finish(errors.New(detail))
		return
	}
	b.mu.Lock()
	if b.status.Status != StatusCompleted {
		b.mu.Unlock()
		b.finish(errors.New("openJiuwen 进程结束但没有给出工作流结论"))
		return
	}
	b.mu.Unlock()
}

func (b *Bridge) finish(err error) {
	b.mu.Lock()
	b.running = false
	b.cancel = nil
	b.status.Status = StatusFailed
	b.status.Error = err.Error()
	b.status.Detail = err.Error()
	b.status.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	b.status.Agents.Status = StatusFailed
	b.status.ProjectVerdict = "not_run"
	b.mu.Unlock()
	b.emit(Event{Event: "runtime_failed", Detail: err.Error()})
}

func (b *Bridge) applyEvent(event Event) {
	b.mu.Lock()
	switch event.Event {
	case "agent_started":
		b.status.Detail = event.Agent + " 正在执行"
		b.status.Agents.Status = StatusRunning
	case "agent_completed":
		ok := event.OK != nil && *event.OK
		if !ok {
			b.status.Error = event.Summary
		}
	case "workflow_completed":
		b.running = false
		b.cancel = nil
		b.status.Status = StatusCompleted
		b.status.Detail = "四 Agent 工作流已完成"
		b.status.WorkflowComplete = event.WorkflowComplete
		b.status.ProjectVerdict = event.ProjectVerdict
		b.status.Agents.Status = StatusCompleted
		b.status.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	b.mu.Unlock()
	b.emit(event)
}

func (b *Bridge) emit(event Event) {
	b.mu.Lock()
	if event.Seq == 0 {
		last := 0
		if len(b.events) > 0 {
			last = b.events[len(b.events)-1].Seq
		}
		event.Seq = last + 1
	}
	b.events = append(b.events, event)
	if len(b.events) > 500 {
		b.events = append([]Event{}, b.events[len(b.events)-500:]...)
	}
	subs := make([]chan Event, 0, len(b.subs))
	for ch := range b.subs {
		subs = append(subs, ch)
	}
	b.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- event:
		default:
		}
	}
}

// EmitForTest publishes a synthetic event without starting a process. It is
// intentionally exported only so tests in adjacent packages can exercise the
// HTTP replay contract; production callers should use Start.
func (b *Bridge) EmitForTest(event Event) {
	b.emit(event)
}

// Events returns events after a sequence plus a live subscription.
func (b *Bridge) Events(after int) ([]Event, <-chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Event, 0, len(b.events))
	for _, event := range b.events {
		if event.Seq > after {
			out = append(out, event)
		}
	}
	ch := make(chan Event, 64)
	b.subs[ch] = struct{}{}
	remove := func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
	return out, ch, remove
}

func parseEvent(line []byte) (Event, error) {
	var event Event
	if err := json.Unmarshal(line, &event); err != nil {
		return Event{}, err
	}
	if event.Event == "" {
		return Event{}, errors.New("event 字段为空")
	}
	return event, nil
}

func parseProbe(text string) (Status, error) {
	var wrapper struct {
		Event string `json:"event"`
		Status
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &wrapper); err != nil {
			return Status{}, err
		}
		if wrapper.Event == "status" {
			return wrapper.Status, nil
		}
	}
	return Status{}, errors.New("没有 status 事件")
}

func (b *Bridge) paths() (python, runtimeDir, mcp string, err error) {
	env := envMap(b.opts.Environ())
	home := firstNonEmpty(b.opts.Home, env["DEPLOYFIX_HOME"])
	root := firstNonEmpty(b.opts.RuntimeDir, env["DEPLOYFIX_JIUWEN_RUNTIME"])
	python = firstNonEmpty(b.opts.Python, env["DEPLOYFIX_JIUWEN_PYTHON"])
	mcp = firstNonEmpty(b.opts.MCP, env["DEPLOYFIX_JIUWEN_MCP_BIN"])

	candidates := []string{
		root,
		filepath.Join(filepath.Dir(os.Args[0]), "jiuwen"),
		filepath.Join(filepath.Dir(os.Args[0]), "..", "jiuwen"),
		filepath.Join(home, "jiuwen-runtime"),
	}
	for _, candidate := range candidates {
		if runtimeDir == "" && candidate != "" && isDir(candidate) {
			runtimeDir = filepath.Clean(candidate)
			break
		}
	}
	if runtimeDir == "" {
		return "", "", "", errors.New("找不到 openJiuwen 运行时目录")
	}
	if python == "" {
		for _, candidate := range []string{
			filepath.Join(runtimeDir, "python", "python.exe"),
			filepath.Join(runtimeDir, "python.exe"),
			filepath.Join(runtimeDir, "runtime", "python.exe"),
		} {
			if isFile(candidate) {
				python = candidate
				break
			}
		}
	}
	if python == "" {
		return "", "", "", errors.New("找不到 openJiuwen Python 运行时")
	}
	if mcp == "" {
		for _, candidate := range []string{
			filepath.Join(runtimeDir, "deployfix-mcp.exe"),
			filepath.Join(runtimeDir, "bin", "deployfix-mcp.exe"),
			filepath.Join(filepath.Dir(os.Args[0]), "deployfix-mcp.exe"),
		} {
			if isFile(candidate) {
				mcp = candidate
				break
			}
		}
	}
	if mcp == "" {
		return "", "", "", errors.New("找不到 deployfix-mcp.exe")
	}
	return filepath.Clean(python), filepath.Clean(runtimeDir),
		filepath.Clean(mcp), nil
}

func (b *Bridge) environment(runtimeDir string) []string {
	env := append([]string{}, b.opts.Environ()...)
	set := func(key, value string) {
		prefix := key + "="
		for i, entry := range env {
			if strings.HasPrefix(strings.ToUpper(entry), strings.ToUpper(prefix)) {
				env[i] = key + "=" + value
				return
			}
		}
		env = append(env, key+"="+value)
	}
	set("PYTHONPATH", joinPathList(runtimeDir, filepath.Join(runtimeDir, "python")))
	set("PYTHONUTF8", "1")
	set("PYTHONUNBUFFERED", "1")
	set("DEPLOYFIX_JIUWEN_AGENTS", "1")
	set("DEPLOYFIX_JIUWEN_MCP", "1")
	return env
}

func startCommand(ctx context.Context, name string, args []string, env []string,
	out io.Writer) (Process, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return commandProcess{cmd: cmd}, nil
}

func envMap(rows []string) map[string]string {
	out := map[string]string{}
	for _, row := range rows {
		if index := strings.Index(row, "="); index > 0 {
			out[row[:index]] = row[index+1:]
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func joinPathList(values ...string) string {
	return strings.Join(values, string(os.PathListSeparator))
}
