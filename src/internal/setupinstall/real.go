package setupinstall

// P1：把 `Actions` 的四条缝接上 `internal/install/win` 的**真动作**（`§13.27` 的接线表）。
//
// # 这一份是什么、不是什么
//
//   - **是**产品路径：`DeployFix-Setup.exe /S`（Inno 的内层载荷）用它 —— `Plan` 走真的
//     `docker_setup.plan_docker`、`Install` 走真的 `win.PerformInstall`（阻塞式那一份）、
//     `Cancel` 走真的取消令牌、`Result` 走真结果；
//   - **不是**第二份安装编排：安装本体、ARP 登记、Docker 引导全部薄转发 `internal/install/win`
//     （D29：判据只有一份）。这里只做**形状转换**：`win` 的 pyjson 结果 ↔ 本层的契约值类型。
//
// # 三条不许放宽的东西
//
//	① **不新增闸门**：真动作的闸门挂在 `internal/install/win` 自己的生产原语上
//	   （`DEPLOYFIX_WININSTALL_ALLOW_*` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）；
//	② **绝不假装取消成功**：取消落在步骤边界（`win.CancellableSteps()`），
//	   "已完成的步骤不回滚"由 `win.InstallCancelledError` 的人话如实交回；
//	③ **结果不塌成一档**：成功 / 失败 / 取消 / 预演各有自己的 `State`。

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
	// Win 是 `internal/install/win` 的装配产物（`win.System(...)`）。**必填**。
	Win *win.Deps
	// Payload 是内嵌载荷（`deployfix-client-*.zip` 的路径；由入口摊到临时目录给）。
	//
	// 空 ⇒ 每次安装时用 `win.PayloadZip` 现找（"产物自己旁边"那一份）。
	Payload string
	// Info 是载荷信息（入口由内嵌的产物清单给；零值 ⇒ `PayloadInfo{}`）。
	Info PayloadInfo
	// Root 是**命令行给的安装位置**（`--root` / Inno 的 `{app}`）。
	//
	// 空 ⇒ 交给调用方按参考实现的次序取（`DEPLOYFIX_SETUP_ROOT` → 默认位置）。
	Root string
	// AdminProbe 判"是不是管理员"（空 ⇒ `RealAdminProbe(Win)`，即参考实现口径）。
	AdminProbe func() bool
	// Launch 是"装完之后把妙手打开"那条原语（空 ⇒ `win.LaunchClient(Win, root)`）。
	Launch func(root string) error
	// StopRunning 是"装之前先把**这个安装根里正在跑的妙手**停掉"那条原语
	// （空 ⇒ 整段不做）。
	//
	// 为什么需要它（用户 2026-09-24 现场）：客户端开着的时候再点安装 ⇒ 安装根被删掉一半、
	// 最后卡在正在运行的 `app\DeployFix\DeployFix.exe` 上（`remove …: Access is denied.`）
	// ⇒ 用户看到「没装成功」，而旧安装已经删残。
	StopRunning func(root string) ([]string, error)
	// Logf 是日志出口（空 ⇒ `defaultLogf`）。
	Logf func(string, ...any)
}

// RealActions 造一份**接真动作**的 `Actions`。
//
// 四条缝的语义（逐条与 `Actions` 的注释对位）：
//
//	Plan     `win.DockerPlan()`（真的 `docker_setup.plan_docker`）+ 注入的提权判定 + 载荷信息
//	Install  `win.PerformInstall(...)`（**阻塞**）
//	Cancel   `win.CancelToken.Cancel()`（**第一次才回 true** —— 绝不"每次都回 true"）
//	Result   进程内按 job 记的真结果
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
				// **原样冒泡**（闸门关着 / 探不动都如实报），绝不回一个"看着像成功"的空计划。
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

// RealAdminProbe 是 `AdminProbe` 的**参考实现口径**：`docker_setup.is_admin()`
// （Windows 上跑 `net session`，**退出码 == 0** 即为真；其余平台恒假）。
//
// ⚠ **不是** `verify.IsElevated` 的 token 检查 —— 两者在 UAC 虚拟化 / 服务账户下会分叉。
//
// 闸门关着（子进程原语没跑）⇒ `win.IsAdmin` 回 `(false, error)`；这一格按参考实现
// "命令失败 = False" 的口径折成 `false`（**保守方向**），同时**响亮记一行**日志。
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

// DockerPlanFromObject 把 `docker_setup.plan_docker` 的结果映射成本层的 `DockerPlan`。
//
// 三档取值**逐字对应**（`ready` / `install` / `start`）—— 参考实现里没有第四档，
// 本层也不发明（D29）。`kind` 认不出来时**原样带过去**（"悄悄折成 ready"会让界面显示
// "已就绪"这种假结论）。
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

// install 跑一次真安装并把结果映射成契约里的 `JobResult`。
//
// **进度两条通道**：`win.PerformInstall` 的 `say` → 进度**文本**、`progress` → `Progress{Fraction}`。
// `say` 带上"最近一次的真分数"：进度条不会因为一句说明文字而回退。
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
		// 「产物自己旁边」那一份（`win.PayloadZip` 的两条认法在 `internal/install/win` 里）。
		// 缺了那两条缝（部分注入的 deps）⇒ **如实记一行**，把空载荷往下传：
		// `PerformInstall` 会响亮报"找不到内嵌产物"，绝不在这里 panic 掉整次安装。
		if deps.EmbeddedBase == nil || deps.FS == nil {
			logf("内嵌载荷既没给、也没法现找（`EmbeddedBase`/`FS` 缺）——安装会如实报「找不到内嵌产物」")
		} else if found, ok := win.PayloadZip(*deps); ok {
			payload = found
		}
	}
	// **走注入面**（`Deps.PerformInstall`），不是包级函数：生产装配里那一格就是
	// `win.PerformInstall` 本体（`win.System()` 接的），而"谁装配谁注入"这条纪律让
	// 单测/验收能整体替换它 —— 直接调包级函数会把那一缝绕过去（§10.4 第 218 条）。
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
		// 取消是**一类终局**（不是失败）：如实回 `StateCancelled` + 边界那一句人话。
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

// stopRunningUnder 取"装之前先停掉本根里在跑的妙手"那条原语。
//
// **空缝 = 整段不做**：单测 / 验收直接调 `RealActions(...)` 时不会平白多起一条 PowerShell；
// 生产装配在入口里把它填成 `win.StopRunningClient`。
func stopRunningUnder(opts RealOptions, deps *win.Deps) func(root string) ([]string, error) {
	if opts.StopRunning != nil {
		return opts.StopRunning
	}
	return nil
}

// realJobResult 把 `win.PerformInstall` 的结果对象映射成契约里的终局。
//
// 判据（**逐条**，别让它退化成"看起来成功"）：
//
//	action == "dry-run" ⇒ `StateDryRun` + **`OK=false`**（预演不算成功）；
//	ok == true          ⇒ `StateSucceeded`；
//	其余                ⇒ `StateFailed`（`win.PerformInstall` 的 `ok` 就是
//	                      `ClientStatus(root).installed`，为假说明文件没铺开）。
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
