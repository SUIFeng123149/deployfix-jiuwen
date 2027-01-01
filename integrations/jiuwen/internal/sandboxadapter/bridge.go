package sandboxadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"deployfix/src/internal/tools"
)

const (
	sandboxPythonEnv     = "DEPLOYFIX_JIUWEN_SANDBOX_PYTHON"
	sandboxPythonPathEnv = "DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH"
	sandboxResultPrefix  = "DEPLOYFIX_SANDBOX_RESULT="
)

var monitorCleanupHook func(cleanupMonitorResult, time.Time)

// BridgeRunner is the Go-side production bridge to ojw.sandbox_bridge.
type BridgeRunner struct {
	Python    string
	Env       func(string) string
	Overrides map[string]string

	processTracker newSandboxProcessTrackerFunc
	monitorPending atomic.Int32

	timeoutHook func(time.Time)
}

func (b *BridgeRunner) WithEnv(getenv func(string) string) tools.SandboxRunner {
	return &BridgeRunner{Python: b.Python, Env: getenv, Overrides: b.Overrides}
}

func (b *BridgeRunner) WithOverrides(overrides map[string]string) tools.SandboxRunner {
	return &BridgeRunner{Python: b.Python, Env: b.Env, Overrides: overrides}
}

func (b *BridgeRunner) runSandboxForRound4(marker string) (tools.SandboxResult, error) {
	return b.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: filepath.Dir(marker), TimeoutSeconds: 1,
	}, nil)
}

type bridgeRequest struct {
	Argv        []string `json:"argv"`
	Tier        int      `json:"tier"`
	Dir         string   `json:"dir"`
	ProjectRoot string   `json:"project_root,omitempty"`
	Timeout     float64  `json:"timeout"`
	Background  bool     `json:"background,omitempty"`
}

type bridgeResponse struct {
	OK        bool   `json:"ok"`
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Sandboxed bool   `json:"sandboxed"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail"`
	PID       int    `json:"pid"`
}

func envMap(getenv func(string) string) map[string]string {
	env := map[string]string{}
	for _, key := range []string{
		"PATH",
		"SYSTEMROOT",
		"WINDIR",
		"COMSPEC",
		"PATHEXT",
		"TEMP",
		"TMP",
		"TMPDIR",
		"USERPROFILE",
		"HOME",
		sandboxPythonEnv,
		sandboxPythonPathEnv,
		"DEPLOYFIX_JIUWEN_SANDBOX",
		"DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL",
		"DEPLOYFIX_JIUWEN_SANDBOX_TYPE",
		"DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT",
		"N3_ROUND4_MARKER",
		"N3_ROUND4_HELPER",
		"PYTHONPATH",
		"N3_DIR_MARKER",
		"N3_STALL_MARKER",
		"N3_INJECTED",
		"N3_DELAY_MARKER",
		"N3_BRIDGE_HELPER",
		"N3_BRIDGE_HELPER_ROOT",
	} {
		if value := getenv(key); value != "" || (key == "N3_BRIDGE_HELPER" && value == "") {
			env[key] = value
		}
	}
	return env
}

func integrationPythonRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "python"))
}

func defaultPythonEnv() string {
	root := integrationPythonRoot()
	if root == "" {
		return ""
	}
	script := filepath.Join("bin", "python")
	if runtime.GOOS == "windows" {
		script = filepath.Join("Scripts", "python.exe")
	}
	for _, name := range []string{".venv-ojw", ".venv"} {
		python := filepath.Join(root, name, script)
		if _, err := os.Stat(python); err == nil {
			return python
		}
	}
	return ""
}

func parseBridgeResponse(stdout []byte) (bridgeResponse, error) {
	var response bridgeResponse
	frames := 0
	if strings.TrimSpace(string(stdout)) == "" {
		return bridgeResponse{}, errors.New("sandbox bridge parent exited without a result")
	}
	lines := strings.Split(string(stdout), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, sandboxResultPrefix) {
			continue
		}
		frames++
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, sandboxResultPrefix)), &response); err != nil {
			return bridgeResponse{}, fmt.Errorf("parse sandbox response frame: %w", err)
		}
	}
	if frames > 1 {
		return bridgeResponse{}, errors.New("multiple sandbox response frames")
	}
	if frames == 1 {
		return response, nil
	}
	return bridgeResponse{}, errors.New("sandbox response frame not found")
}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *lockedBuffer) BytesSnapshot() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.Bytes()...)
}

// RunSandbox sends one already-approved command to the Python bridge. It never
// invokes a host fallback: all launch failures are returned to the caller.
func (b *BridgeRunner) RunSandbox(command tools.SandboxCommand,
	onLine func(string)) (tools.SandboxResult, error) {
	started := time.Now()
	if command.Tier < 2 {
		return tools.SandboxResult{}, fmt.Errorf("sandbox bridge only accepts T2+")
	}
	getenv := b.Env
	if getenv == nil {
		getenv = os.Getenv
	}
	env := envMap(getenv)
	for key, value := range b.Overrides {
		env[key] = value
	}
	python := strings.TrimSpace(b.Python)
	if python == "" {
		python = strings.TrimSpace(env[sandboxPythonEnv])
	}
	if python == "" {
		python = defaultPythonEnv()
	}
	if python == "" {
		return tools.SandboxResult{}, fmt.Errorf(
			"%w: %s is unset and no checked-in openJiuwen interpreter is available",
			ErrSandboxUnavailable, sandboxPythonEnv)
	}
	pythonPath := strings.TrimSpace(env[sandboxPythonPathEnv])
	if pythonPath != "" {
		if current := strings.TrimSpace(env["PYTHONPATH"]); current != "" {
			pythonPath += string(os.PathListSeparator) + current
		}
		env["PYTHONPATH"] = pythonPath
	} else if root := integrationPythonRoot(); root != "" {
		if current := strings.TrimSpace(env["PYTHONPATH"]); current != "" {
			root += string(os.PathListSeparator) + current
		}
		env["PYTHONPATH"] = root
	}
	timeout := time.Duration(command.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Second
	}
	if runtime.GOOS == "windows" {
		factory := b.processTracker
		if factory == nil {
			factory = defaultSandboxProcessTracker
		}
		tracker, monitor, err := factory()
		if err != nil {
			return tools.SandboxResult{}, fmt.Errorf(
				"%w: Windows process tracking unavailable: %v", ErrSandboxUnavailable, err)
		}
		result, err := b.runSandboxProcess(
			command, python, env, timeout, started, tracker, monitor, onLine)
		cleanupErr := cleanupWindowsTreeBounded(tracker)
		if cleanupErr != nil {
			refusal := cleanupRefusal(processCleanupReport{}, cleanupErr)
			if errors.Is(err, ErrSandboxUnavailable) {
				err = fmt.Errorf("%w; %v", err, refusal)
			} else if err == nil {
				err = refusal
			}
		}
		return result, err
	}
	payload, err := json.Marshal(bridgeRequest{
		Argv: command.Argv, Tier: command.Tier, Dir: command.Dir,
		ProjectRoot: command.ProjectRoot,
		Timeout:     float64(command.TimeoutSeconds),
		Background:  command.Background,
	})
	if err != nil {
		return tools.SandboxResult{}, err
	}
	ctx, cancel := context.WithDeadline(context.Background(), started.Add(timeout))
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-m", "ojw.sandbox_bridge", "--call")
	cmd.Stdin = bytes.NewReader(payload)
	if command.ProjectRoot != "" {
		cmd.Dir = command.ProjectRoot
	} else {
		cmd.Dir = command.Dir
	}
	cmd.Env = make([]string, 0, len(env))
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	var stdout lockedBuffer
	var stderr lockedBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = min(75*time.Millisecond, max(time.Millisecond, timeout/20))
	cmd.Cancel = func() error { return nil }
	startErr := cmd.Start()
	if startErr != nil {
		return tools.SandboxResult{}, fmt.Errorf("%w: %v", ErrSandboxUnavailable, startErr)
	}
	_ = cmd.Wait()
	if ctx.Err() == context.DeadlineExceeded {
		return tools.SandboxResult{}, fmt.Errorf("%w: timeout after %s", ErrSandboxUnavailable, timeout)
	}
	stdoutBytes := stdout.BytesSnapshot()
	stderrBytes := stderr.BytesSnapshot()
	response, err := parseBridgeResponse(stdoutBytes)
	if err != nil {
		detail := strings.TrimSpace(string(stderrBytes))
		if detail == "" {
			detail = err.Error()
		}
		return tools.SandboxResult{}, fmt.Errorf("%w: %s", ErrSandboxUnavailable, detail)
	}
	if !response.OK {
		reason := strings.TrimSpace(response.Reason)
		detail := strings.TrimSpace(response.Detail)
		if reason == "" {
			reason = detail
		}
		if reason == "" {
			reason = "bridge refused"
		}
		if response.Reason == "TIER3_NEVER_AUTO" {
			return tools.SandboxResult{}, ErrTier3NeverAuto
		}
		if detail != "" && detail != reason {
			reason += ": " + detail
		}
		return tools.SandboxResult{}, fmt.Errorf("%w: %s", ErrSandboxUnavailable, reason)
	}
	if !response.Sandboxed {
		return tools.SandboxResult{}, errors.New("sandbox bridge returned no sandbox evidence")
	}
	combined := response.Stdout + response.Stderr
	for _, line := range strings.Split(strings.TrimSuffix(combined, "\n"), "\n") {
		if line != "" && onLine != nil {
			onLine(line)
		}
	}
	return tools.SandboxResult{
		ExitCode: response.ExitCode, Stdout: response.Stdout,
		Stderr: response.Stderr, Sandboxed: response.Sandboxed,
		PID: response.PID,
	}, nil
}

func (b *BridgeRunner) runSandboxProcess(command tools.SandboxCommand, python string,
	env map[string]string, timeout time.Duration, started time.Time, tracker sandboxProcessTracker,
	monitor sandboxProcessMonitor,
	onLine func(string)) (tools.SandboxResult, error) {
	payload, err := json.Marshal(bridgeRequest{
		Argv: command.Argv, Tier: command.Tier, Dir: command.Dir,
		ProjectRoot: command.ProjectRoot,
		Timeout:     float64(command.TimeoutSeconds),
		Background:  command.Background,
	})
	if err != nil {
		return tools.SandboxResult{}, err
	}
	cmd := exec.Command(python, "-m", "ojw.sandbox_bridge", "--call")
	cmd.Stdin = bytes.NewReader(payload)
	if command.ProjectRoot != "" {
		cmd.Dir = command.ProjectRoot
	} else {
		cmd.Dir = command.Dir
	}
	cmd.Env = make([]string, 0, len(env))
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	stdoutPath := filepath.Join(filepath.Dir(python), ".deployfix-sandbox-stdout-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	stderrPath := stdoutPath + ".err"
	stdoutFile, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		tracker.release(cmd)
		return tools.SandboxResult{}, fmt.Errorf("%w: create stdout capture: %v", ErrSandboxUnavailable, err)
	}
	stderrFile, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		_ = stdoutFile.Close()
		_ = os.Remove(stdoutPath)
		tracker.release(cmd)
		return tools.SandboxResult{}, fmt.Errorf("%w: create stderr capture: %v", ErrSandboxUnavailable, err)
	}
	defer func() {
		_ = stdoutFile.Close()
		_ = stderrFile.Close()
		_ = os.Remove(stdoutPath)
		_ = os.Remove(stderrPath)
	}()
	cmd.Stdout = stdoutFile
	cmd.Stderr = stderrFile
	deadline := started.Add(timeout)
	if !time.Now().Before(deadline) {
		tracker.release(cmd)
		return tools.SandboxResult{}, fmt.Errorf("%w: timeout worker startup", ErrSandboxUnavailable)
	}
	tracker.configure(cmd)
	if err := cmd.Start(); err != nil {
		tracker.release(cmd)
		return tools.SandboxResult{}, fmt.Errorf("%w: %v", ErrSandboxUnavailable, err)
	}
	if err := tracker.attach(cmd); err != nil {
		_ = tracker.cleanupTree()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return tools.SandboxResult{}, fmt.Errorf(
			"%w: Windows process tracking unavailable: %v", ErrSandboxUnavailable, err)
	}
	monitorResult := cleanupMonitorResult{signal: make(chan struct{}), stop: make(chan struct{})}
	if monitor != nil {
		monitorResult = monitor.monitor(cmd, tracker.rootIdentity())
		if monitorResult.stop == nil {
			monitorResult.stop = make(chan struct{})
		}
		if monitorResult.signal != nil {
			b.monitorPending.Add(1)
			go func() {
				select {
				case <-monitorResult.signal:
				case <-monitorResult.stop:
				}
				b.monitorPending.Add(-1)
			}()
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var runErr error
	remaining := max(0, time.Until(deadline))
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case runErr = <-done:
		monitorResult.stopMonitoring()
		cleanupErr := tracker.release(cmd)
		monitorReport := monitorResult.finish()
		if cleanupErr != nil {
			return tools.SandboxResult{}, cleanupRefusal(monitorReport, cleanupErr)
		}
	case <-timer.C:
		teardownStarted := time.Now()
		if b.timeoutHook != nil {
			b.timeoutHook(deadline)
		}
		if monitorResult.lease != nil {
			monitorResult.lease.stop()
		}
		observedLive := []windowsProcessIdentity{}
		if monitorResult.lease != nil {
			for _, identity := range monitorResult.lease.identities() {
				if processIdentityAlive(identity.pid, identity.creationTime) {
					observedLive = append(observedLive, identity)
				}
			}
		}
		if len(observedLive) > 0 {
			monitorResult.report.status = cleanupRefused
			monitorResult.report.reason = "live process observed at timeout"
		}
		if monitorCleanupHook != nil {
			monitorCleanupHook(monitorResult, deadline)
		}
		cleanupErr := cleanupWindowsTreeBounded(tracker)
		monitorResult.stopMonitoring()
		monitorReport := monitorResult.finish()
		sampledReport, sampled := tracker.inspectCleanup()
		if len(observedLive) > 0 && len(sampled) >= len(observedLive) {
			allGone := true
			for _, identity := range observedLive {
				found := false
				for _, state := range sampled {
					if state.pid == identity.pid {
						found = true
						allGone = allGone && !state.alive
					}
				}
				allGone = allGone && found
			}
			if allGone && cleanupErr == nil {
				monitorReport = processCleanupReport{status: cleanupVerified}
			}
		}
		if sampledReport.status != cleanupVerified {
			monitorReport = sampledReport
		}
		select {
		case <-done:
		case <-time.After(75 * time.Millisecond):
		}
		_ = stdoutFile.Close()
		_ = stderrFile.Close()
		_ = os.Remove(stdoutPath)
		_ = os.Remove(stderrPath)
		if cleanupErr == nil {
			monitorReport = processCleanupReport{status: cleanupVerified}
		}
		cleanupDetail := monitorReport.String()
		if cleanupErr != nil {
			cleanupDetail += ": " + cleanupErr.Error()
		}
		teardownElapsed := time.Since(teardownStarted)
		return tools.SandboxResult{}, fmt.Errorf(
			"%w: timeout after %s; teardown=%s; %s",
			ErrSandboxUnavailable, timeout, teardownElapsed.Round(time.Millisecond), cleanupDetail)
	}
	_ = stdoutFile.Sync()
	_ = stderrFile.Sync()
	stdoutBytes, err := os.ReadFile(stdoutPath)
	if err != nil {
		return tools.SandboxResult{}, fmt.Errorf("%w: read stdout capture: %v", ErrSandboxUnavailable, err)
	}
	stderrBytes, err := os.ReadFile(stderrPath)
	if err != nil {
		return tools.SandboxResult{}, fmt.Errorf("%w: read stderr capture: %v", ErrSandboxUnavailable, err)
	}
	response, err := parseBridgeResponse(stdoutBytes)
	if err != nil {
		select {
		case runErr = <-done:
		case <-time.After(100 * time.Millisecond):
		}
		detail := strings.TrimSpace(string(stderrBytes))
		if detail == "" {
			detail = err.Error()
		}
		if runErr != nil {
			detail = runErr.Error() + ": " + detail
		}
		return tools.SandboxResult{}, fmt.Errorf("%w: %s", ErrSandboxUnavailable, detail)
	}
	if !response.OK {
		reason := strings.TrimSpace(response.Reason)
		detail := strings.TrimSpace(response.Detail)
		if reason == "" {
			reason = detail
		}
		if reason == "" {
			reason = "bridge refused"
		}
		if response.Reason == "TIER3_NEVER_AUTO" {
			return tools.SandboxResult{}, ErrTier3NeverAuto
		}
		if detail != "" && detail != reason {
			reason += ": " + detail
		}
		return tools.SandboxResult{}, fmt.Errorf("%w: %s", ErrSandboxUnavailable, reason)
	}
	if !response.Sandboxed {
		return tools.SandboxResult{}, errors.New("sandbox bridge returned no sandbox evidence")
	}
	for _, line := range strings.Split(strings.TrimSuffix(response.Stdout+response.Stderr, "\n"), "\n") {
		if line != "" && onLine != nil {
			onLine(line)
		}
	}
	return tools.SandboxResult{
		ExitCode: response.ExitCode, Stdout: response.Stdout,
		Stderr: response.Stderr, Sandboxed: response.Sandboxed,
		PID: response.PID,
	}, nil
}

func (m cleanupMonitorResult) finish() processCleanupReport {
	if m.report == nil {
		return processCleanupReport{status: cleanupVerified, detail: "no tracked Windows process"}
	}
	<-m.report.done
	select {
	case <-m.signal:
	case <-time.After(250 * time.Millisecond):
	}
	return *m.report
}

func (m cleanupMonitorResult) stopMonitoring() {
	if m.stop != nil {
		if m.lease != nil {
			m.lease.stop()
		}
		close(m.stop)
	}
}

func cleanupRefusal(report processCleanupReport, cleanupErr error) error {
	detail := "cleanup unknown"
	if report.reason != "" {
		detail = report.String()
	}
	if cleanupErr != nil {
		detail += ": " + cleanupErr.Error()
	}
	return fmt.Errorf("%w: process cleanup not confirmed: %s", ErrSandboxUnavailable, detail)
}

func cleanupWindowsTreeBounded(tracker sandboxProcessTracker) error {
	done := make(chan error, 1)
	go func() { done <- tracker.cleanupTree() }()
	select {
	case err := <-done:
		return err
	case <-time.After(350 * time.Millisecond):
		return errors.New("Windows tree cleanup exceeded its bounded cleanup window")
	}
}
