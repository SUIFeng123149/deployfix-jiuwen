package setupinstall

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

// defaultLogf 是日志出口的缺省实现（stderr；与搬迁前 `setupgui: ` 前缀同一形状，只换包名）。
func defaultLogf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, "setupinstall: "+format+"\n", args...)
}

// RealOptions 是真动作的装配参数。
type RealOptions struct {
	Win         *win.Deps
	Payload     string
	Info        PayloadInfo
	Root        string
	AdminProbe  func() bool
	Launch      func(root string) error
	StopRunning func(root string) ([]string, error)
	Logf        func(string, ...any)
}

func RealActions(opts RealOptions) Actions {
	if opts.Win == nil {
		panic("setupinstall: RealActions 需要 `Win`（`win.System(...)` 的产物）——" +
			"缺了它只能给假结论（docs/go-architecture.md §10.4 第 75 条）")
	}
	deps := opts.Win
	logf := opts.Logf
	if logf == nil {
		logf = defaultLogf
	}
	admin := opts.AdminProbe
	if admin == nil {
		admin = RealAdminProbe(deps, logf)
	}
	state := &realState{tokens: map[string]*win.CancelToken{}, results: map[string]JobResult{}}

	actions := Actions{
		Plan: func() (PlanSource, error) {
			raw, err := deps.DockerPlan()
			if err != nil {
				return PlanSource{}, err
			}
			return PlanSource{
				Root:     opts.Root,
				Docker:   DockerPlanFromObject(raw),
				Payload:  opts.Info,
				Elevated: admin(),
			}, nil
		},
		Install: func(jobID string, req InstallRequest, progress func(Progress)) (JobResult, error) {
			return state.install(deps, logf, opts, jobID, req, progress)
		},
		Cancel: func(jobID string) (bool, error) {
			return state.cancel(jobID), nil
		},
		Result: func(jobID string) (JobResult, bool) { return state.result(jobID) },
	}
	return actions.Require()
}

func RealAdminProbe(deps *win.Deps, logf func(string, ...any)) func() bool {
	if deps == nil {
		panic("setupinstall: RealAdminProbe 需要 `win.Deps`")
	}
	if logf == nil {
		logf = defaultLogf
	}
	return func() bool {
		elevated, err := win.IsAdmin(*deps, win.DockerOptions{})
		if err != nil {
			logf("提权判定没跑成（按参考实现口径折成 false = 可能需要管理员）：%v", err)
			return false
		}
		return elevated
	}
}

func DockerPlanFromObject(raw *pyjson.Object) DockerPlan {
	if raw == nil {
		return DockerPlan{}
	}
	return DockerPlan{
		Kind:    objectString(raw, "kind"),
		Message: objectString(raw, "message"),
		NeedAsk: objectBool(raw, "need_ask"),
	}
}

// realState 是进程内的任务簿记。
type realState struct {
	mu      sync.Mutex
	tokens  map[string]*win.CancelToken
	results map[string]JobResult
}

func (s *realState) begin(jobID string) *win.CancelToken {
	token := win.NewCancelToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[jobID] = token
	return token
}

func (s *realState) cancel(jobID string) bool {
	s.mu.Lock()
	token := s.tokens[jobID]
	_, finished := s.results[jobID]
	s.mu.Unlock()
	if finished {
		// 已经结束的 job 取消无效（绝不假装取消成功）。
		return false
	}
	return token.Cancel()
}

func (s *realState) finish(jobID string, result JobResult) JobResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results[jobID] = result
	return result
}

func (s *realState) result(jobID string) (JobResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, ok := s.results[jobID]
	return result, ok
}

func (s *realState) install(deps *win.Deps, logf func(string, ...any), opts RealOptions,
	jobID string, req InstallRequest, progress func(Progress)) (JobResult, error) {
	token := s.begin(jobID)
	last := 0.0
	report := func(fraction float64, text string) {
		last = fraction
		if progress != nil {
			progress(Progress{Fraction: fraction, Text: text})
		}
	}
	say := func(text string) {
		logf("%s", text)
		if progress != nil {
			progress(Progress{Fraction: last, Text: text})
		}
	}
	payload := strings.TrimSpace(opts.Payload)
	if payload == "" {
		if deps.EmbeddedBase == nil || deps.FS == nil {
			logf("内嵌载荷既没给、也没法现找（`EmbeddedBase`/`FS` 缺）——安装会如实报「找不到内嵌产物」")
		} else if found, ok := win.PayloadZip(*deps); ok {
			payload = found
		}
	}
	value, err := deps.PerformInstall(payload, win.PerformInstallOptions{
		Root:        req.Root,
		Shortcut:    req.Shortcut,
		Docker:      req.Docker,
		DryRun:      req.DryRun,
		Say:         say,
		Progress:    report,
		Cancelled:   token.Cancelled,
		StopRunning: stopRunningUnder(opts, deps),
	})
	if err != nil {
		if win.IsInstallCancelled(err) {
			result := JobResult{JobID: jobID, State: StateCancelled, OK: false, Reason: err.Error()}
			s.finish(jobID, result)
			return result, nil
		}
		result := JobResult{JobID: jobID, State: StateFailed, OK: false, Reason: err.Error()}
		s.finish(jobID, result)
		return result, nil
	}
	result := realJobResult(jobID, value)
	// 「安装完成后自动打开妙手」：装成功了才开、预演不开、开不起来不让整次安装失败。
	if req.OpenAfter && result.OK && result.State == StateSucceeded {
		root := objectString(value, "root")
		say("安装完成，正在打开妙手：" + win.ClientExePath(root))
		if err := launchApp(opts, deps)(root); err != nil {
			say("没能自动打开妙手（" + err.Error() + "）：双击「妙手（DeployFix）」即可")
		}
	}
	s.finish(jobID, result)
	return result, nil
}

// launchApp 取"把妙手打开"那条原语：调用方注入的优先，否则走 `win.LaunchClient` 的生产实现。
func launchApp(opts RealOptions, deps *win.Deps) func(root string) error {
	if opts.Launch != nil {
		return opts.Launch
	}
	return func(root string) error {
		_, err := win.LaunchClient(*deps, root)
		return err
	}
}

func stopRunningUnder(opts RealOptions, deps *win.Deps) func(root string) ([]string, error) {
	if opts.StopRunning != nil {
		return opts.StopRunning
	}
	return nil
}

func realJobResult(jobID string, value *pyjson.Object) JobResult {
	action := objectString(value, "action")
	ok := objectBool(value, "ok")
	docker, _ := value.Get("docker")
	dockerObject, _ := docker.(*pyjson.Object)
	switch {
	case action == "dry-run":
		return JobResult{JobID: jobID, State: StateDryRun, OK: false,
			Reason: "预演完成：上面就是将要执行的动作，什么都没改", Docker: dockerObject}
	case ok:
		return JobResult{JobID: jobID, State: StateSucceeded, OK: true,
			Reason: "安装完成（安装位置：" + objectString(value, "root") + "）", Docker: dockerObject}
	}
	return JobResult{JobID: jobID, State: StateFailed, OK: false,
		Reason: "安装未完成：安装位置没有铺开产物", Docker: dockerObject}
}

// ── 取字段（`pyjson.Object` 的两个小助手）───────────────────────────────────

func objectString(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, _ := object.Get(key)
	text, _ := value.(string)
	return text
}

func objectBool(object *pyjson.Object, key string) bool {
	if object == nil {
		return false
	}
	value, ok := object.Get(key)
	if !ok {
		return false
	}
	flag, isBool := value.(bool)
	return isBool && flag
}
