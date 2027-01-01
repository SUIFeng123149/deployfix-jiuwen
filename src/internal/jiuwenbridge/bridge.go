package jiuwenbridge

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/proc"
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
	LoadConfig func() map[string]any
	// ProbeModel performs one real, minimal model request. nil disables that
	// check (used by the process-only readiness probe and unit tests).
	ProbeModel   func(model, baseURL, apiKey string) error
	VerifyPython func(python, runtimeDir string) error
}

// Process is the subset of os/exec.Cmd needed for supervision.
type Process interface {
	Wait() error
	Kill() error
}

type commandProcess struct {
	wait func() error
	kill func() error
}

func (p commandProcess) Wait() error { return p.wait() }
func (p commandProcess) Kill() error { return p.kill() }

// Status is the stable payload consumed by the settings page and inspector.
type Status struct {
	Seq               int               `json:"seq,omitempty"`
	RunID             string            `json:"run_id,omitempty"`
	Status            string            `json:"status"`
	Detail            string            `json:"detail"`
	Project           string            `json:"project,omitempty"`
	ExpectedRoot      string            `json:"expected_root,omitempty"`
	Mission           string            `json:"mission,omitempty"`
	Installed         bool              `json:"installed"`
	ModelConfigured   bool              `json:"model_configured"`
	Model             string            `json:"model"`
	APIBase           string            `json:"api_base"`
	ModelVerified     bool              `json:"model_verified"`
	ModelVerifyDetail string            `json:"model_verify_detail,omitempty"`
	MCPAvailable      bool              `json:"mcp_available"`
	MCPPath           string            `json:"mcp_path"`
	Agents            AgentStatus       `json:"agents"`
	AgentProgress     []AgentStep       `json:"agent_progress,omitempty"`
	Sandbox           FeatureStatus     `json:"sandbox"`
	Memory            FeatureStatus     `json:"memory"`
	WorkflowComplete  bool              `json:"workflow_completed"`
	ProjectVerdict    string            `json:"project_verdict"`
	StartedAt         string            `json:"started_at,omitempty"`
	FinishedAt        string            `json:"finished_at,omitempty"`
	Error             string            `json:"error,omitempty"`
	Verification      map[string]any    `json:"verification,omitempty"`
	Observations      []ToolObservation `json:"observations,omitempty"`
	Flow              []FlowStep        `json:"flow,omitempty"`
	Executions        []ExecutionRecord `json:"executions,omitempty"`
	RunMemory         map[string]any    `json:"run_memory,omitempty"`
}

// ToolObservation is one machine-verifiable outcome reported by the runtime.
// It is intentionally small: it records what a tool actually reported, not
// secrets, full model responses or arbitrary host paths.
type ToolObservation struct {
	Agent          string `json:"agent,omitempty"`
	Tool           string `json:"tool,omitempty"`
	OK             bool   `json:"ok"`
	Port           int    `json:"port,omitempty"`
	PID            int    `json:"pid,omitempty"`
	URL            string `json:"url,omitempty"`
	PreviewURL     string `json:"preview_url,omitempty"`
	HTTPStatus     int    `json:"http_status,omitempty"`
	Sandboxed      bool   `json:"sandboxed,omitempty"`
	ExecutionPlane string `json:"execution_plane,omitempty"`
	Verified       bool   `json:"verified,omitempty"`
	ExitCode       *int   `json:"exit_code,omitempty"`
}

// FlowStep is one authoritative graph step and its evidence summary.
type FlowStep struct {
	State  string `json:"state,omitempty"`
	Status string `json:"status,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ExecutionRecord is authoritative host-side evidence for one sandbox-gated
// command. It is attached by deployfix-mcp, not by model prose.
type ExecutionRecord struct {
	Tool           string   `json:"tool"`
	OK             bool     `json:"ok"`
	Sandboxed      bool     `json:"sandboxed"`
	ExecutionPlane string   `json:"execution_plane,omitempty"`
	ExitCode       *int     `json:"exit_code,omitempty"`
	Port           int      `json:"port,omitempty"`
	PID            int      `json:"pid,omitempty"`
	URL            string   `json:"url,omitempty"`
	HTTPStatus     int      `json:"http_status,omitempty"`
	Detail         string   `json:"detail,omitempty"`
	Argv           []string `json:"argv,omitempty"`
}

type AgentStatus struct {
	Enabled bool   `json:"enabled"`
	Invoked bool   `json:"invoked"`
	Mode    string `json:"mode"`
	Status  string `json:"status"`
}

// AgentStep is the status payload's authoritative per-role progress. Keeping
// it in Status makes reconnects deterministic even when early SSE frames have
// already left the bounded event history.
type AgentStep struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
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
	RunID            string   `json:"run_id,omitempty"`
	State            string   `json:"state,omitempty"`
	Agent            string   `json:"agent,omitempty"`
	Mode             string   `json:"mode,omitempty"`
	OK               *bool    `json:"ok,omitempty"`
	Invoked          []string `json:"invoked,omitempty"`
	Tool             string   `json:"tool,omitempty"`
	Args             string   `json:"args,omitempty"`
	CallID           string   `json:"call_id,omitempty"`
	Output           string   `json:"output,omitempty"`
	DurationMS       int      `json:"duration_ms,omitempty"`
	ExitCode         *int     `json:"exit_code,omitempty"`
	Iteration        int      `json:"iteration,omitempty"`
	Summary          string   `json:"summary,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	ElapsedS         int      `json:"elapsed_s,omitempty"`
	Detail           string   `json:"detail,omitempty"`
	Code             string   `json:"code,omitempty"`
	WorkflowComplete bool     `json:"workflow_completed,omitempty"`
	ProjectVerdict   string   `json:"project_verdict,omitempty"`
	// Memory is the runtime's structured memory audit for this run
	// (`jiuwen` = openJiuwen long-term memory, `sqlite` = local case fallback).
	Memory       map[string]any    `json:"memory,omitempty"`
	Verification map[string]any    `json:"verification,omitempty"`
	Observations []ToolObservation `json:"observations,omitempty"`
	Flow         []FlowStep        `json:"flow,omitempty"`
	Executions   []ExecutionRecord `json:"executions,omitempty"`
	// These are transport-only ownership fields. They are copied into
	// Status above, while output frames keep their stable payload shape.
	Project      string `json:"-"`
	ExpectedRoot string `json:"-"`
	Mission      string `json:"-"`
}

// RunRequest controls one workflow.
type RunRequest struct {
	Project      string
	Mission      string
	DeployMethod string
	Goal         string
	SourceURL    string
	// RunID is the owning DeployFix deployment session. Status and events
	// with a different RunID cannot be replayed into this session's panel.
	RunID        string
	ExpectedRoot string
	Session      AuthorizeSession
}

// AuthorizeSession is the narrow host approval seam used for destructive
// commands and patches. It deliberately exposes no arbitrary tool execution.
type AuthorizeSession func(RequestApproval) bool

// RequestApproval is the stable JSON shape emitted to the host by the bundled
// runtime. Description and Diff are display-only and truncated before routing.
type RequestApproval struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Tier        int    `json:"tier"`
	Danger      bool   `json:"danger"`
	Description string `json:"description"`
	Command     string `json:"command,omitempty"`
	Diff        string `json:"diff,omitempty"`
}

// Bridge serializes workflow starts and exposes a bounded event history.
type Bridge struct {
	opts         Options
	testStreams  *outputStreams
	startProcess func(context.Context, string, []string, string,
		[]string, *sessionAuthorizer) (*outputStreams, error)

	mu      sync.Mutex
	status  Status
	events  []Event
	nextSeq int
	cancel  context.CancelFunc
	running bool
	done    chan struct{}
	subs    map[chan Event]struct{}
}

// New creates a bridge. Empty paths are discovered from the product layout.
func New(opts Options) *Bridge {
	if opts.Environ == nil {
		opts.Environ = os.Environ
	}
	b := &Bridge{
		opts:   opts,
		status: Status{Status: StatusUnknown, ProjectVerdict: "not_run"},
		subs:   map[chan Event]struct{}{},
	}
	b.startProcess = b.startRuntime
	return b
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
	// The provider row in this test seam is intentionally a file fixture.
	// Keep the readiness probe about configuration/runtime assembly.
	return b.probeRuntime(ctx, python, runtimeDir, mcp)
}

func (b *Bridge) probeRuntime(ctx context.Context, python, runtimeDir, mcp string) Status {
	binaryOK := b.opts.LoadConfig != nil && isFile(mcp)
	proc, err := b.probeProcess(ctx, python,
		b.probeArgs(runtimeDir, mcp, "probe", "--binary", mcp), runtimeDir)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr,
			"deployfix openJiuwen probe launch: "+err.Error())
		return b.setProbe(Status{Status: StatusUnavailable,
			Detail: "启动 openJiuwen 探测失败（运行时：" +
				filepath.Join(runtimeDir, "ojw", "runtime.py") + "）：" + err.Error(),
			MCPPath:        mcp,
			ProjectVerdict: "not_run"})
	}
	stream := proc
	defer stream.Kill()
	waitErr := proc.Wait()
	if waitErr != nil {
		_, _ = fmt.Fprintln(os.Stderr,
			"deployfix openJiuwen probe output: "+stream.output.String())
		return b.setProbe(Status{Status: StatusUnavailable,
			Detail:         runtimeErrorDetail(stream.output.String(), waitErr),
			MCPPath:        mcp,
			ProjectVerdict: "not_run"})
	}
	status, err := parseProbe(stream.output.String())
	if err != nil {
		return b.setProbe(Status{Status: StatusUnavailable,
			Detail: "openJiuwen 探测返回无效：" + err.Error(), MCPPath: mcp,
			ProjectVerdict: "not_run"})
	}
	status.ProjectVerdict = "not_run"
	model := b.selectedModel()
	if b.opts.ProbeModel != nil && model.Model != "" && model.APIBase != "" {
		if err := b.opts.ProbeModel(model.Model, model.APIBase, model.APIKey); err != nil {
			status.ModelVerified = false
			status.ModelVerifyDetail = modelProbeDetail(err, model.APIKey)
		} else {
			status.ModelVerified = true
			status.ModelVerifyDetail = ""
		}
	}
	if binaryOK {
		status.MCPAvailable = true
		status.MCPPath = mcp
	}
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
	previous := b.status
	if previous.RunID != "" && previous.Agents.Invoked {
		status.RunID = previous.RunID
		status.Project = previous.Project
		status.ExpectedRoot = previous.ExpectedRoot
		status.Mission = previous.Mission
		status.Status = previous.Status
		status.Detail = previous.Detail
		status.Agents = previous.Agents
		status.AgentProgress = previous.AgentProgress
		status.WorkflowComplete = previous.WorkflowComplete
		status.ProjectVerdict = previous.ProjectVerdict
		status.StartedAt = previous.StartedAt
		status.FinishedAt = previous.FinishedAt
		status.Error = previous.Error
		status.Verification = previous.Verification
		status.Observations = previous.Observations
		status.Flow = previous.Flow
		status.Executions = previous.Executions
		status.RunMemory = previous.RunMemory
	}
	b.nextSeq++
	status.Seq = b.nextSeq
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

func (b *Bridge) Wait(ctx context.Context, runID string) Status {
	if b == nil {
		return Status{}
	}
	for {
		b.mu.Lock()
		status := b.status
		done := b.done
		b.mu.Unlock()
		if status.RunID != runID || status.Status == StatusCompleted ||
			status.Status == StatusFailed || done == nil {
			return status
		}
		select {
		case <-ctx.Done():
			return b.Status()
		case <-done:
		}
	}
}

// Cancel stops the named workflow if it is still running. A stale run id is
// ignored so a reused Bridge cannot cancel a newer deployment by accident.
func (b *Bridge) Cancel(runID string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running || (runID != "" && b.status.RunID != runID) || b.cancel == nil {
		return false
	}
	b.cancel()
	return true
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
	expectedRoot := strings.TrimSpace(req.ExpectedRoot)
	if expectedRoot != "" {
		expectedRoot, err = filepath.Abs(expectedRoot)
		if err != nil {
			return b.failStart(errors.New("预期项目目录无效：" + expectedRoot))
		}
		req.ExpectedRoot = expectedRoot
	}
	python, runtimeDir, mcp, err := b.paths()
	if err != nil {
		return b.failStart(err)
	}
	if err := b.verifyPython(python, runtimeDir); err != nil {
		return b.failStart(err)
	}
	model := b.selectedModel()

	b.mu.Lock()
	if b.running {
		b.mu.Unlock()
		return b.status, errors.New("openJiuwen 工作流已在运行")
	}
	authorizer, err := newSessionAuthorizer(req.Session)
	if err != nil {
		b.mu.Unlock()
		return b.failStart(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.running = true
	b.done = make(chan struct{})
	b.events = nil
	b.nextSeq++
	runID := strings.TrimSpace(req.RunID)
	previous := b.status
	b.status = Status{
		Seq: b.nextSeq, RunID: runID,
		Status: StatusRunning, Detail: "正在启动 openJiuwen",
		MCPPath: mcp, ProjectVerdict: "not_run",
		Project: project, ExpectedRoot: expectedRoot, Mission: req.Mission,
		Agents: AgentStatus{Enabled: true, Invoked: false, Mode: "live",
			Status: StatusRunning},
		AgentProgress:     initialAgentProgress(),
		StartedAt:         time.Now().UTC().Format(time.RFC3339),
		Installed:         previous.Installed,
		ModelConfigured:   previous.ModelConfigured,
		Model:             previous.Model,
		APIBase:           previous.APIBase,
		ModelVerified:     previous.ModelVerified,
		ModelVerifyDetail: previous.ModelVerifyDetail,
		MCPAvailable:      previous.MCPAvailable || isFile(mcp),
		Sandbox:           previous.Sandbox,
		Memory:            previous.Memory,
	}
	if b.status.Model == "" && model.Model != "" && model.APIBase != "" {
		b.status.Model = model.Model
		b.status.APIBase = model.APIBase
		b.status.ModelConfigured = true
	}
	current := b.status
	b.mu.Unlock()
	b.emit(Event{Event: "runtime_started", Agent: "Workflow", Mode: "live",
		RunID:   runID,
		Project: project, ExpectedRoot: expectedRoot, Mission: req.Mission,
		Summary: "正在启动 IntakeScout"})

	go b.run(ctx, python, runtimeDir, mcp, project, req, authorizer)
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
	req RunRequest, authorizer *sessionAuthorizer) {
	defer authorizer.Close()
	args := runtimeArgs(runtimeDir, "run",
		"--binary", mcp, "--project", project, "--mission", req.Mission,
		"--deploy-method", req.DeployMethod,
	)
	if req.ExpectedRoot != "" {
		args = append(args, "--expected-root", req.ExpectedRoot)
	}
	if req.SourceURL != "" {
		args = append(args, "--source-url", req.SourceURL)
	}
	if req.Goal != "" {
		args = append(args, "--goal", req.Goal)
	}
	_, _ = fmt.Fprintln(os.Stderr,
		"deployfix runtime identity: "+runtimeIdentity(runtimeDir, python))
	streams, err := b.startProcess(ctx, python, args, runtimeDir, []string{project},
		authorizer)
	if err != nil {
		b.finish(fmt.Errorf("启动 openJiuwen 失败: %w", err))
		return
	}
	stdout, err := streams.Stdout()
	if err != nil {
		_ = streams.Kill()
		_ = streams.Wait()
		b.finish(fmt.Errorf("读取 openJiuwen 事件失败: %w", err))
		return
	}
	stderr, err := streams.Stderr()
	if err != nil {
		_ = streams.Kill()
		_ = streams.Wait()
		b.finish(fmt.Errorf("读取 openJiuwen 日志失败: %w", err))
		return
	}
	defer func() {
		if b.Status().Status == StatusRunning {
			b.finish(errors.New("openJiuwen 工作流意外结束"))
		}
	}()
	var stderrText tailBuffer
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(&stderrText, stderr)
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
	waitErr := streams.Wait()
	<-stderrDone
	if scanErr != nil {
		b.finish(fmt.Errorf("读取 openJiuwen 事件失败: %w", scanErr))
		return
	}
	if waitErr != nil {
		detail := runtimeErrorDetail(stderrText.String(), waitErr)
		if detail == "" {
			detail = waitErr.Error()
		}
		b.finish(errors.New(detail))
		return
	}
	b.mu.Lock()
	if b.status.Status != StatusCompleted {
		b.mu.Unlock()
		detail := runtimeErrorDetail(stderrText.String(), nil)
		message := "openJiuwen 进程结束但没有给出工作流结论"
		if detail != "" {
			message += "：" + detail
		}
		b.finish(errors.New(message))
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
	b.closeDoneLocked()
	b.mu.Unlock()
	b.emit(Event{Event: "runtime_failed", Detail: err.Error()})
}

func cloneStatusMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

const runtimeErrorLimit = 2400
const runtimeErrorHeadLines = 8
const runtimeErrorLineLimit = 500
const runtimeSchemaLineLimit = 800

func runtimeErrorDetail(stderr string, waitErr error) string {
	// Keep the real failure, not the tail of a dumped MCP tool schema. The
	// bridge spawns the runtime with stderr captured, and some SDK failures
	// append the full JSON schema of the tool that rejected the call.
	type candidate struct {
		text  string
		head  bool
		score int
	}
	lines := strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n")
	candidates := make([]candidate, 0, 12)
	capturingTraceback := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "Traceback (most recent call last)") {
			capturingTraceback = true
			candidates = append(candidates, candidate{text: line, score: 90})
			continue
		}
		if capturingTraceback {
			if isRuntimeLogLine(line) {
				capturingTraceback = false
				continue
			}
			candidates = append(candidates, candidate{text: line, score: 70})
			continue
		}
		lower := strings.ToLower(line)
		if isRuntimeLogLine(line) {
			continue
		}
		if isMCPSchemaNoise(line, lower) {
			continue
		}
		score := errorLineScore(lower)
		if score > 0 {
			candidates = append(candidates, candidate{text: line, score: score, head: true})
		}
	}
	if len(candidates) == 0 {
		if waitErr != nil {
			return waitErr.Error()
		}
		return ""
	}
	// Stable sort: structured error summaries first, then traceback and
	// generic "error" mentions. Within the same score keep stderr order.
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})
	seen := map[string]bool{}
	head := []string{}
	for _, item := range candidates {
		text := clipRuntimeErrorLine(item.text, runtimeErrorLineLimit)
		if seen[text] {
			continue
		}
		seen[text] = true
		head = append(head, text)
		if len(head) >= runtimeErrorHeadLines {
			break
		}
	}
	last := ""
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || isRuntimeLogLine(line) || isMCPSchemaNoise(line, strings.ToLower(line)) {
			continue
		}
		lower := strings.ToLower(line)
		if errorLineScore(lower) > 0 {
			last = clipRuntimeErrorLine(line, runtimeErrorLineLimit)
		}
	}
	out := append([]string{}, head...)
	if last != "" && !seen[last] {
		out = append(out, last)
	}
	detail := strings.Join(out, "\n")
	if runes := []rune(detail); len(runes) > runtimeErrorLimit {
		detail = string(runes[:runtimeErrorLimit])
		if !strings.HasSuffix(detail, "…") {
			detail = strings.TrimRight(detail, "\n ") + "…"
		}
	}
	return detail
}

func isMCPSchemaNoise(line, lower string) bool {
	// A single-line JSON dump of a whole tool schema is never a useful error
	// summary; it is the MCP server describing its accepted arguments.
	if len(line) <= runtimeSchemaLineLimit {
		return false
	}
	for _, key := range []string{
		`"properties"`, `"required"`, `"additionalproperties"`,
		`"jsonschema"`, `"inputschema"`, `"parameters"`, `"description"`,
	} {
		if strings.Contains(lower, strings.ToLower(key)) {
			return true
		}
	}
	return false
}

func errorLineScore(lower string) int {
	for _, key := range []string{
		`"error":`, `"detail":`, `"message":`,
		"runtimeerror", "modulenotfounderror", "importerror", "filenotfounderror",
		"permissionerror", "valueerror", "typeerror", "keyerror",
		"validationerror", "sandboxrefused",
		"user rejected", "user denied", "rejected by user", "denied by user",
		"用户拒绝", "已拒绝", "审批拒绝",
		"traceback (most recent call last)",
	} {
		if strings.Contains(lower, key) {
			return 100
		}
	}
	for _, key := range []string{"error", "exception", "failed", "failure", "fatal", "panic"} {
		if strings.Contains(lower, key) {
			return 60
		}
	}
	return 0
}

func clipRuntimeErrorLine(line string, limit int) string {
	runes := []rune(line)
	if len(runes) <= limit {
		return line
	}
	return string(runes[:limit]) + "…"
}
func isRuntimeLogLine(line string) bool {
	if _, rest, ok := strings.Cut(line, " | "); ok {
		for _, level := range []string{"DEBUG", "INFO", "WARNING", "WARN"} {
			if strings.HasPrefix(rest, level+" | ") {
				return true
			}
		}
	}
	for _, prefix := range []string{
		"DEBUG:", "INFO:", "WARNING:", "WARN:",
		"DEBUG ", "INFO ", "WARNING ", "WARN ",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func (b *Bridge) applyEvent(event Event) {
	b.mu.Lock()
	event.Seq = b.nextEventSeqLocked()
	event.RunID = firstNonEmpty(b.status.RunID, event.RunID)
	if event.Event == "runtime_started" && event.Project != "" {
		b.status.Project = event.Project
		b.status.ExpectedRoot = event.ExpectedRoot
		b.status.Mission = event.Mission
	}
	switch event.Event {
	case "agent_started":
		if event.Project != "" {
			// Keep ownership on the first role even though Python's
			// agent_started frames do not repeat run metadata.
			b.status.Project = firstNonEmpty(b.status.Project, event.Project)
			b.status.ExpectedRoot = firstNonEmpty(
				b.status.ExpectedRoot, event.ExpectedRoot)
			b.status.Mission = firstNonEmpty(b.status.Mission, event.Mission)
		}
		b.status.Detail = event.Agent + " 正在执行"
		b.status.Agents.Invoked = true
		b.status.Agents.Status = StatusRunning
		b.setAgentProgress(event.Agent, StatusRunning, "")
	case "agent_step":
		if event.Agent != "" && event.Reason != "" &&
			(event.OK == nil || !*event.OK) {
			b.updateAgentRunningSummary(
				event.Agent, briefStatusText(event.Reason, 80))
		}
	case "agent_skipped":
		if event.Agent != "" {
			b.setAgentProgress(event.Agent, "skipped", event.Reason)
		}
	case "agent_waiting":
		if event.Agent != "" {
			summary := fmt.Sprintf("等待模型响应（%ds）", event.ElapsedS)
			b.status.Detail = event.Agent + " · " + summary
			b.updateAgentRunningSummary(event.Agent, summary)
		}
	case "agent_tool_started":
		if event.Agent != "" {
			tool := firstNonEmpty(event.Tool, "tool")
			summary := "正在调用 " + tool
			if preview := briefStatusText(event.Args, 48); preview != "" {
				summary += " · " + preview
			}
			b.status.Detail = event.Agent + " · " + summary
			b.status.Agents.Invoked = true
			b.setAgentToolRunning(event.Agent, summary)
		}
	case "agent_tool_finished":
		if event.Agent != "" {
			ok := event.OK == nil || *event.OK
			tool := firstNonEmpty(event.Tool, "tool")
			summary := "完成 " + tool
			if !ok {
				summary = "调用失败 " + tool
			}
			if event.DurationMS >= 1000 {
				summary += fmt.Sprintf(" · %.1fs", float64(event.DurationMS)/1000)
			}
			b.status.Detail = event.Agent + " · " + summary
			b.updateAgentRunningSummary(event.Agent, summary)
		}
	case "warning":
		// Surface retry/liveness warnings in the status line so the user can
		// see "network hiccup, retrying" instead of a frozen spinner.
		if event.Code != "" && event.Detail != "" {
			b.status.Detail = briefStatusText(event.Detail, 160)
		}
	case "agent_completed":
		ok := event.OK != nil && *event.OK
		agentState := StatusFailed
		if ok {
			agentState = StatusCompleted
		}
		if !b.setAgentProgressTerminal(event.Agent, agentState, event.Summary) {
			break
		}
		if !ok {
			b.status.Error = event.Summary
			b.status.Detail = event.Agent + " 未完成"
		}
	case "workflow_completed":
		b.running = false
		b.cancel = nil
		b.status.Status = StatusCompleted
		b.status.WorkflowComplete = event.WorkflowComplete
		b.status.ProjectVerdict = event.ProjectVerdict
		b.status.Verification = cloneStatusMap(event.Verification)
		b.status.Observations = append([]ToolObservation(nil), event.Observations...)
		b.status.Flow = append([]FlowStep(nil), event.Flow...)
		b.status.Executions = append([]ExecutionRecord(nil), event.Executions...)
		b.status.RunMemory = cloneStatusMap(event.Memory)
		b.status.Agents.Status = StatusCompleted
		b.status.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		for index := range b.status.AgentProgress {
			row := &b.status.AgentProgress[index]
			if row.Status == StatusReady {
				row.Status = "skipped"
				if row.Summary == "" {
					row.Summary = "本次工作流未触发此阶段"
				}
			}
		}
		blocked := false
		for index := range b.status.AgentProgress {
			row := &b.status.AgentProgress[index]
			if row.Status == "skipped" {
				continue
			}
			if row.Status == StatusFailed {
				blocked = true
				continue
			}
			if row.Status != StatusRunning || !blocked {
				continue
			}
			row.Status = "skipped"
			if row.Summary == "" {
				row.Summary = "前置阶段未完成，本次工作流未触发此阶段"
			}
		}
		if event.WorkflowComplete {
			b.status.Error = ""
			b.status.Detail = "四 Agent 工作流已完成"
		} else if b.status.Error == "" {
			b.status.Detail = "四 Agent 工作流未完整执行"
		}
		b.closeDoneLocked()
	}
	b.status.Seq = event.Seq
	b.publishLocked(event)
	b.mu.Unlock()
}

// closeDoneLocked wakes Wait callers once the current run is terminal. The
// caller must hold b.mu.
func (b *Bridge) closeDoneLocked() {
	if b.done != nil {
		close(b.done)
		b.done = nil
	}
}

func initialAgentProgress() []AgentStep {
	return []AgentStep{
		{Name: "IntakeScout", Status: StatusReady},
		{Name: "DependencyPlanner", Status: StatusReady},
		{Name: "Diagnoser", Status: StatusReady},
		{Name: "Verifier", Status: StatusReady},
	}
}

// setAgentToolRunning records a tool invocation without reopening a role that
// already reached a terminal outcome. Called with b.mu held.
func (b *Bridge) setAgentToolRunning(name, summary string) {
	for index := range b.status.AgentProgress {
		row := &b.status.AgentProgress[index]
		if row.Name != name {
			continue
		}
		if row.Status == StatusCompleted || row.Status == StatusFailed ||
			row.Status == "skipped" {
			return
		}
		row.Status = StatusRunning
		row.Summary = summary
		return
	}
	b.status.AgentProgress = append(b.status.AgentProgress,
		AgentStep{Name: name, Status: StatusRunning, Summary: summary})
}

// updateAgentRunningSummary keeps the compact inspector summary fresh without
// overwriting a terminal role or reviving it. Called with b.mu held.
func (b *Bridge) updateAgentRunningSummary(name, summary string) bool {
	for index := range b.status.AgentProgress {
		row := &b.status.AgentProgress[index]
		if row.Name != name {
			continue
		}
		if row.Status != StatusRunning {
			return false
		}
		row.Summary = summary
		return true
	}
	return false
}

// setAgentProgress is called with b.mu held.
func (b *Bridge) setAgentProgress(name, status, summary string) {
	for index := range b.status.AgentProgress {
		if b.status.AgentProgress[index].Name == name {
			b.status.AgentProgress[index].Status = status
			b.status.AgentProgress[index].Summary = summary
			return
		}
	}
	b.status.AgentProgress = append(b.status.AgentProgress,
		AgentStep{Name: name, Status: status, Summary: summary})
}

// setAgentProgressTerminal applies a completion only while the role is still
// running. Ready is reserved for a role that has not started, and a later
// duplicate event must not reopen or overwrite an already terminal row.
func (b *Bridge) setAgentProgressTerminal(
	name, status, summary string,
) bool {
	for index := range b.status.AgentProgress {
		row := &b.status.AgentProgress[index]
		if row.Name != name {
			continue
		}
		if row.Status != StatusRunning {
			return false
		}
		row.Status = status
		row.Summary = summary
		return true
	}
	return false
}

func (b *Bridge) emit(event Event) {
	b.mu.Lock()
	b.lockEventStream()
	event.RunID = firstNonEmpty(b.status.RunID, event.RunID)
	event.Seq = b.nextEventSeqLocked()
	b.status.Seq = event.Seq
	b.publishLocked(event)
	b.mu.Unlock()
}

// nextEventSeqLocked advances the authoritative status/event revision.
// The event history is bounded, so its tail alone cannot be used as the
// sequence allocator.
func (b *Bridge) nextEventSeqLocked() int {
	if b.nextSeq < b.status.Seq {
		b.nextSeq = b.status.Seq
	}
	if len(b.events) > 0 && b.nextSeq < b.events[len(b.events)-1].Seq {
		b.nextSeq = b.events[len(b.events)-1].Seq
	}
	b.nextSeq++
	return b.nextSeq
}

// lockEventStream keeps event revisions positive and strictly increasing.
// A readiness probe does not emit an SSE event, so a new idle stream cannot
// skip over the site's initial EventSource cursor.
func (b *Bridge) lockEventStream() {
	if b.nextSeq < 1 {
		b.nextSeq = 1
	}
}

// publishLocked records and broadcasts an event while b.mu is held.
// Updating the status before releasing the lock guarantees that a status
// snapshot can never be older than an event already visible to subscribers.
func (b *Bridge) publishLocked(event Event) {
	b.status.Seq = event.Seq
	b.events = append(b.events, event)
	if len(b.events) > 500 {
		b.events = append([]Event{}, b.events[len(b.events)-500:]...)
	}
	subs := make([]chan Event, 0, len(b.subs))
	for ch := range b.subs {
		subs = append(subs, ch)
	}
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
	if after <= 0 {
		b.lockEventStream()
	}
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
	var latest *Status
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var wrapper struct {
			Event string `json:"event"`
			Status
		}
		if err := json.Unmarshal([]byte(line), &wrapper); err != nil {
			continue
		}
		if wrapper.Event == "status" {
			status := wrapper.Status
			latest = &status
		}
	}
	if latest != nil {
		return *latest, nil
	}
	return Status{}, errors.New("没有 status 事件")
}

var executablePath = os.Executable

func (b *Bridge) paths() (python, runtimeDir, mcp string, err error) {
	env := envMap(b.opts.Environ())
	home := firstNonEmpty(b.opts.Home, env["DEPLOYFIX_HOME"])
	root := firstNonEmpty(b.opts.RuntimeDir, env["DEPLOYFIX_JIUWEN_RUNTIME"])
	executable, _ := executablePath()
	exeDir := filepath.Dir(executable)
	executableDir := exeDir
	if base := strings.ToLower(filepath.Base(executableDir)); base == "bin" {
		executableDir = filepath.Dir(executableDir)
	}
	if base := strings.ToLower(filepath.Base(executableDir)); base == "deployfix" {
		executableDir = filepath.Dir(executableDir)
	}
	python = b.opts.Python
	mcp = b.opts.MCP

	candidates := []string{
		root,
		// Installed layout: the Inno installer unpacks the runtime beside the
		// executable (<root>\app\DeployFix\jiuwen).
		filepath.Join(exeDir, "jiuwen"),
		filepath.Join(exeDir, "..", "jiuwen"),
		// Legacy / dev layouts kept for existing installations and tests.
		filepath.Join(executableDir, "..", ".runtime"),
		filepath.Join(executableDir, ".runtime"),
		filepath.Join(home, "jiuwen-runtime"),
	}
	for index, candidate := range candidates {
		if runtimeDir == "" && candidate != "" && isDir(candidate) &&
			(index == 0 || isFile(filepath.Join(
				candidate, "ojw", "runtime.py"))) {
			runtimeDir = filepath.Clean(candidate)
			break
		}
	}
	if runtimeDir == "" {
		return "", "", "", errors.New("找不到 openJiuwen 运行时目录")
	}
	if python != "" && !withinRuntime(python, runtimeDir) {
		python = ""
	}
	if mcp != "" && !withinRuntime(mcp, runtimeDir) {
		mcp = ""
	}
	if python == "" {
		for _, candidate := range []string{
			filepath.Join(runtimeDir, "python", "python.exe"),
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
	if !withinRuntime(mcp, runtimeDir) {
		return "", "", "", errors.New(
			"deployfix-mcp.exe 不在选定的 openJiuwen 运行时目录内")
	}
	return filepath.Clean(python), filepath.Clean(runtimeDir),
		filepath.Clean(mcp), nil
}

func withinRuntime(path, runtimeDir string) bool {
	relative, err := filepath.Rel(runtimeDir, path)
	return err == nil && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (b *Bridge) sessionDir() string {
	if b == nil {
		return ""
	}
	if b.opts.Home != "" {
		runID := strings.TrimSpace(b.Status().RunID)
		if runID != "" {
			return filepath.Join(b.opts.Home, "sessions", runID)
		}
	}
	return ""
}

func (b *Bridge) environment(runtimeDir string, projectRoot []string) []string {
	env := make([]string, 0, len(b.opts.Environ())+16)
	for _, entry := range b.opts.Environ() {
		separator := strings.Index(entry, "=")
		if separator > 0 {
			switch strings.ToUpper(entry[:separator]) {
			case "PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE":
				continue
			}
		}
		env = append(env, entry)
	}
	set := func(key, value string) {
		for i, entry := range env {
			separator := strings.Index(entry, "=")
			if separator > 0 && strings.EqualFold(entry[:separator], key) {
				env[i] = key + "=" + value
				return
			}
		}
		env = append(env, key+"="+value)
	}
	// Only the runtime root contains ojw. Adding python/ here would let a
	// user-site or system site-packages directory shadow the bundled packages.
	set("PYTHONPATH", runtimeDir)
	set("DEPLOYFIX_JIUWEN_RUNTIME_ROOT", runtimeDir)
	set("DEPLOYFIX_JIUWEN_SANDBOX_PYTHON", runtimePythonPath(runtimeDir))
	set("PYTHONUTF8", "1")
	set("PYTHONUNBUFFERED", "1")
	set("PYTHONNOUSERSITE", "1")
	set("no_proxy", "127.0.0.1,localhost")
	set("DEPLOYFIX_JIUWEN_AGENTS", "1")
	set("DEPLOYFIX_JIUWEN_MCP", "1")
	if sessionDir := strings.TrimSpace(b.sessionDir()); sessionDir != "" {
		set("DEPLOYFIX_JIUWEN_MCP_SESSION_DIR", sessionDir)
	}
	// The runtime inherits this value and must pass it unchanged to every MCP
	// tool call. A fresh random ID per MCP process breaks bg_pids continuity.
	if runID := strings.TrimSpace(b.Status().RunID); runID != "" {
		set("DEPLOYFIX_JIUWEN_MCP_SESSION", runID)
	}
	explicitSandbox := strings.TrimSpace(os.Getenv("DEPLOYFIX_JIUWEN_SANDBOX"))
	explicitMemory := strings.TrimSpace(os.Getenv("DEPLOYFIX_JIUWEN_MEMORY"))
	if explicitSandbox != "" {
		set("DEPLOYFIX_JIUWEN_SANDBOX", explicitSandbox)
	}
	if explicitMemory != "" {
		set("DEPLOYFIX_JIUWEN_MEMORY", explicitMemory)
	}
	set("DEPLOYFIX_JIUWEN_MCP_WRITE", "1")
	set("DEPLOYFIX_JIUWEN_MCP_UNATTENDED", "1")
	set("DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF", "0")
	// Bind headless script approval to the exact project being deployed.
	// This is a path, never a credential.
	if len(projectRoot) > 0 && strings.TrimSpace(projectRoot[0]) != "" {
		set("DEPLOYFIX_MCP_CONFIRM_CONTEXT",
			strings.ToLower(filepath.Clean(projectRoot[0])))
		set("DEPLOYFIX_GIT_USR_BIN", `C:\Program Files\Git\usr\bin`)
	}
	if home := b.opts.Home; home != "" {
		set("DEPLOYFIX_HOME", home)
	}
	b.applyConfig(set)
	if explicitSandbox != "" {
		set("DEPLOYFIX_JIUWEN_SANDBOX", explicitSandbox)
	}
	if explicitMemory != "" {
		set("DEPLOYFIX_JIUWEN_MEMORY", explicitMemory)
	}
	return env
}

func runtimePythonPath(runtimeDir string) string {
	if os.PathSeparator == '\\' {
		return filepath.Join(runtimeDir, "python", "python.exe")
	}
	return filepath.Join(runtimeDir, "python", "bin", "python3")
}

func runtimeIdentity(runtimeDir string, python string) string {
	paths := []string{
		filepath.Join(runtimeDir, "ojw", "runtime.py"),
		filepath.Join(runtimeDir, "ojw", "agents", "assembly.py"),
		python,
	}
	hashes := make([]string, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			hashes = append(hashes, path+"=unreadable")
			continue
		}
		sum := sha256.Sum256(data)
		hashes = append(hashes, path+"="+hex.EncodeToString(sum[:]))
	}
	return strings.Join(hashes, ";")
}

func normalizePythonPath(rows []string, runtimeDir string) []string {
	out := make([]string, 0, len(rows)+1)
	for _, row := range rows {
		separator := strings.Index(row, "=")
		if separator > 0 && strings.EqualFold(row[:separator], "PYTHONPATH") {
			continue
		}
		out = append(out, row)
	}
	return append(out, "PYTHONPATH="+runtimeDir)
}

func (b *Bridge) applyConfig(set func(string, string)) {
	cfg := b.loadUserConfig()
	if len(cfg) == 0 {
		return
	}
	override := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			set(key, value)
		}
	}
	model := b.selectedModel()
	if model.APIBase != "" && model.Model != "" {
		override("DEPLOYFIX_JIUWEN_API_BASE", model.APIBase)
		override("DEPLOYFIX_JIUWEN_MODEL", model.Model)
		override("DEPLOYFIX_API_KEY", model.APIKey)
	}
	jiuwen, _ := cfg["jiuwen"].(map[string]any)
	agents, _ := jiuwen["agents"].(map[string]any)
	sandbox, _ := jiuwen["sandbox"].(map[string]any)
	memory, _ := jiuwen["memory"].(map[string]any)
	if enabled, ok := agents["enabled"].(bool); ok {
		set("DEPLOYFIX_JIUWEN_AGENTS", boolEnv(enabled))
	}
	if enabled, ok := sandbox["enabled"].(bool); ok {
		set("DEPLOYFIX_JIUWEN_SANDBOX", boolEnv(enabled))
	}
	override("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL", text(sandbox["base_url"]))
	override("DEPLOYFIX_JIUWEN_SANDBOX_TYPE", text(sandbox["type"]))
	override("DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT", text(sandbox["timeout_s"]))
	if enabled, ok := memory["enabled"].(bool); ok {
		set("DEPLOYFIX_JIUWEN_MEMORY", boolEnv(enabled))
	}
	override("DEPLOYFIX_JIUWEN_EMBED_BASE", text(memory["embed_base"]))
	override("DEPLOYFIX_JIUWEN_EMBED_MODEL", text(memory["embed_model"]))
	override("DEPLOYFIX_JIUWEN_EMBED_API_KEY", text(memory["embed_api_key"]))
	override("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT", text(memory["recall_timeout_s"]))
}

type selectedModel struct {
	Model   string
	APIBase string
	APIKey  string
}

func (b *Bridge) selectedModel() selectedModel {
	cfg := b.loadUserConfig()
	llmSection, _ := cfg["llm"].(map[string]any)
	providers, _ := llmSection["providers"].([]map[string]any)
	if rows, ok := llmSection["providers"].([]any); ok {
		for _, row := range rows {
			if provider, ok := row.(map[string]any); ok {
				providers = append(providers, provider)
			}
		}
	}
	var selected map[string]any
	bestPriority := 0
	for _, provider := range providers {
		if strings.TrimSpace(text(provider["model"])) == "" ||
			strings.TrimSpace(text(provider["base_url"])) == "" {
			continue
		}
		rank := 1
		switch number := provider["priority"].(type) {
		case int:
			rank = number
		case int64:
			rank = int(number)
		case float64:
			rank = int(number)
		}
		if selected == nil || rank < bestPriority {
			selected, bestPriority = provider, rank
		}
	}
	if selected == nil {
		return selectedModel{}
	}
	key := text(selected["api_key"])
	env := envMap(b.opts.Environ())
	if key == "" || key == "sk-..." {
		key = strings.TrimSpace(env["DEPLOYFIX_API_KEY"])
	}
	return selectedModel{
		Model: text(selected["model"]), APIBase: text(selected["base_url"]), APIKey: key,
	}
}

func modelProbeDetail(err error, apiKey string) string {
	detail := strings.TrimSpace(err.Error())
	if apiKey != "" {
		detail = strings.ReplaceAll(detail, apiKey, "sk-***")
	}
	const limit = 180
	if len(detail) > limit {
		detail = detail[:limit]
	}
	return detail
}

func (b *Bridge) loadUserConfig() map[string]any {
	if b.opts.LoadConfig != nil {
		return b.opts.LoadConfig()
	}
	home := strings.TrimSpace(b.opts.Home)
	if home == "" {
		home = strings.TrimSpace(os.Getenv("DEPLOYFIX_HOME"))
	}
	if home == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		return nil
	}
	var cfg map[string]any
	if _, err := toml.Decode(string(raw), &cfg); err != nil {
		return nil
	}
	return cfg
}

func boolEnv(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func text(value any) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

type tailBuffer struct {
	data []byte
	size int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if b.size <= 0 {
		b.size = 64 * 1024
	}
	if len(p) >= b.size {
		b.data = append(b.data[:0], p[len(p)-b.size:]...)
		return len(p), nil
	}
	if overflow := len(b.data) + len(p) - b.size; overflow > 0 {
		b.data = append(b.data[:0], b.data[overflow:]...)
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *tailBuffer) String() string { return string(b.data) }

type outputStreams struct {
	stdout io.ReadCloser
	stderr io.ReadCloser
	wait   func() error
	kill   func() error
}

type probeProcess struct {
	command *exec.Cmd
	output  *tailBuffer
	process Process
}

// probeProcess uses the same directory and environment as a real workflow, so
// a readiness probe cannot fail merely because the launch paths differ.
func (b *Bridge) probeProcess(ctx context.Context, python string, args []string,
	runtimeDir string,
) (*probeProcess, error) {
	cmd := b.runtimeCommand(ctx, python, args, runtimeDir, nil, nil)
	output := &tailBuffer{size: 1024 * 1024}
	cmd.Stdout = output
	cmd.Stderr = output
	var process Process
	var err error
	if b.opts.Start != nil {
		process, err = b.opts.Start(ctx, python, args, cmd.Env, output)
	} else if err = cmd.Start(); err == nil {
		process = commandProcess{wait: cmd.Wait, kill: func() error { return killProcessTree(cmd.Process) }}
	}
	if err != nil {
		return nil, err
	}
	return &probeProcess{command: cmd, output: output, process: process}, nil
}

func (p *probeProcess) Wait() error { return p.process.Wait() }
func (p *probeProcess) Kill() error { return p.process.Kill() }

func (p *outputStreams) Stdout() (io.ReadCloser, error) { return p.stdout, nil }
func (p *outputStreams) Stderr() (io.ReadCloser, error) { return p.stderr, nil }
func (p *outputStreams) Wait() error                    { return p.wait() }
func (p *outputStreams) Kill() error                    { return p.kill() }

func (b *Bridge) runtimeCommand(ctx context.Context, python string, args []string,
	runtimeDir string, projectRoot []string, authorizer *sessionAuthorizer,
) *exec.Cmd {
	env := b.environment(runtimeDir, projectRoot)
	if authorizer != nil {
		env = append(env,
			"DEPLOYFIX_JIUWEN_APPROVAL_URL="+authorizer.URL(),
			"DEPLOYFIX_JIUWEN_APPROVAL_TOKEN="+authorizer.Token())
	}
	cmd, err := proc.CommandContext(ctx, append([]string{python}, args...), proc.Options{
		Dir: runtimeDir,
		Env: env,
	})
	if err != nil {
		panic(err)
	}
	cmd.Cancel = func() error {
		return killProcessTree(cmd.Process)
	}
	// The Python workflow may need to linger on a patch card and start its own
	// MCP child. Let it shut down only after the runtime's workflow verdict.
	cmd.WaitDelay = 12 * time.Second
	return cmd
}

func (b *Bridge) verifyPythonImport(python, runtimeDir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	check := []string{"-c",
		"import sys; sys.path.insert(0, r" +
			strconv.Quote(filepath.Clean(runtimeDir)) + "); import ojw.runtime"}
	streams, err := b.startProcess(
		ctx, python, check, runtimeDir, nil, nil)
	if err != nil {
		return errors.New("启动 openJiuwen Python 导入自检失败：" + err.Error())
	}
	var output tailBuffer
	output.size = 64 * 1024
	stdout, err := streams.Stdout()
	if err != nil {
		_ = streams.Kill()
		return errors.New("读取 openJiuwen Python 导入自检失败：" + err.Error())
	}
	stderr, err := streams.Stderr()
	if err != nil {
		_ = streams.Kill()
		return errors.New("读取 openJiuwen Python 导入自检失败：" + err.Error())
	}
	var copyWait sync.WaitGroup
	copyWait.Add(2)
	go func() {
		defer copyWait.Done()
		_, _ = io.Copy(&output, stdout)
	}()
	go func() {
		defer copyWait.Done()
		_, _ = io.Copy(&output, stderr)
	}()
	waitErr := streams.Wait()
	copyWait.Wait()
	if waitErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("openJiuwen Python 导入自检超时")
	}
	detail := runtimeErrorDetail(output.String(), waitErr)
	if detail == "" {
		detail = waitErr.Error()
	}
	return errors.New("openJiuwen Python 导入自检失败：" + detail)
}

func (b *Bridge) verifyPython(python, runtimeDir string) error {
	if b.opts.VerifyPython != nil {
		return b.opts.VerifyPython(python, runtimeDir)
	}
	return b.verifyPythonImport(python, runtimeDir)
}

func (b *Bridge) probeArgs(runtimeDir, mcp string, args ...string) []string {
	if !isFile(filepath.Join(runtimeDir, "ojw", "runtime.py")) {
		return runtimeArgs(runtimeDir, args...)
	}
	return append([]string{"-m", "ojw.runtime"}, args...)
}

func runtimeArgs(runtimeDir string, args ...string) []string {
	return append([]string{filepath.Join(runtimeDir, "ojw", "runtime.py")},
		args...)
}

func (b *Bridge) startRuntime(ctx context.Context, python string,
	args []string, runtimeDir string, projectRoot []string,
	authorizer *sessionAuthorizer,
) (*outputStreams, error) {
	cmd := b.runtimeCommand(ctx, python, args, runtimeDir, projectRoot,
		authorizer)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &outputStreams{
		stdout: stdout,
		stderr: stderr,
		wait:   cmd.Wait,
		kill:   func() error { return cmd.Process.Kill() },
	}, nil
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

func briefStatusText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if index := strings.IndexAny(text, "\r\n"); index >= 0 {
		text = strings.TrimSpace(text[:index])
	}
	runes := []rune(text)
	if limit > 0 && len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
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
