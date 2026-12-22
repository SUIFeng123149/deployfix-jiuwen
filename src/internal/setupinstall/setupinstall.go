// Package setupinstall 是安装动作的**无界面**那一层：`Actions` 四条缝的契约，
// 以及把它们接到 `internal/install/win` 真动作上的那一份实现（`RealActions`）。
//
// # 它从哪来（2026-12-16 搬迁）
//
// 这些类型原来住 `internal/setupgui` —— 那一层是**自研的 Setup 向导**（本地回环 Web 页 +
// 宿主三档降级链 + 页面）。用户 2026-12-16 拍板：「原来老的 windows 的 setup 引导不要再
// 留着了，现在只用 innosetup，老的直接删掉」。向导整层删掉之后：
//
//	宿主三档链 → 搬到 `internal/clientshell`（客户端壳一直在用它）
//	安装动作   → 搬到这里（Inno 的内层载荷 `DeployFix-Setup.exe /S` 还在用它）
//	页面 / HTTP / 鉴权 / SSE / 单实例 / 弹框 → 随向导一起删
//
// # 它是什么、不是什么
//
//   - **是** Inno Setup 那条安装链的**内层动作**：`DeployFix-Setup.exe /S --root {app}` 调
//     `Actions.Install` 一次，落盘 / install.json / 启动器 / engine.zip / ARP 登记全在
//     `internal/install/win.PerformInstall` 里（这一层只做形状转换）；
//   - **不是**第二份安装编排（D29）：安装本体、ARP 登记、Docker 引导全部薄转发 `win`。
//
// # 三条不许放宽的东西
//
//	① **不新增闸门**：真动作的闸门挂在 `internal/install/win` 自己的生产原语上
//	   （`DEPLOYFIX_WININSTALL_ALLOW_*` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）；
//	② **绝不假装取消成功**：取消落在步骤边界（`win.CancellableSteps()`），
//	   「已完成的步骤不回滚」由 `win.InstallCancelledError` 的人话如实交回；
//	③ **结果三档不许塌成一档**：成功 / 失败 / 取消各有自己的 `State`，预演另算一档
//	   （`StateDryRun` 的 `OK` 恒假 —— 预演不是成功）。
package setupinstall

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// ── 值类型：安装动作的输入/输出 ─────────────────────────────────────────────

// DockerPlan 是**已经探测好**的 Docker 状态与建议。
//
// `Kind` 的三档与参考实现 `docker_setup.plan_docker` 逐字对应：
//
//	"ready"   引擎已在跑（`need_ask=False`）
//	"install" 本机没有 Docker（`need_ask=True`）
//	"start"   装了但引擎没在跑（`need_ask=True`）
type DockerPlan struct {
	Kind    string
	Message string
	NeedAsk bool
}

// 三档取值（别用裸字符串，见 `go-lessons.md` 第 158 条的"漏一档 = 静默失效"）。
const (
	DockerReady   = "ready"
	DockerInstall = "install"
	DockerStart   = "start"
)

// PayloadInfo 是"内嵌载荷"的信息（由 `cmd/deployfix-setup/payload.go` 给）。
type PayloadInfo struct {
	Version    string `json:"version"`
	EngineZip  string `json:"engine_zip"`
	ClientZip  string `json:"client_zip"`
	PayloadDir string `json:"payload_dir"`
}

// PlanSource 是底座（`Actions.Plan`）交回来的**原始事实**（不带任何给用户看的文案）。
type PlanSource struct {
	// Root 是安装位置（空 → 由调用方按参考实现的次序取）。
	Root string
	// Docker 是探测好的 Docker 三档。
	Docker DockerPlan
	// Payload 是内嵌载荷信息。
	Payload PayloadInfo
	// Elevated 是"当前进程是不是管理员"（参考实现口径 `docker_setup.is_admin()`）。
	Elevated bool
}

// InstallRequest 是一次安装的输入。
type InstallRequest struct {
	// Root 是安装位置（空 → 计划里的默认值）。
	Root string `json:"root"`
	// Shortcut 是"建桌面快捷方式"（参考实现的默认值是 True）。
	Shortcut bool `json:"shortcut"`
	// OpenAfter 是「安装完成后自动打开妙手」。
	OpenAfter bool `json:"open_after"`
	// Docker 三档（与参考实现 `win_setup.py` 的 `docker=` 取值同词表）：
	// `"install"` 装并启动 / `"yes"` 只启动 / `"no"` 跳过 / `""` 不用管。
	Docker string `json:"docker"`
	// DryRun 是只写日志、不落盘那一档。
	DryRun bool `json:"dry_run"`
}

// Progress 是一次进度上报（分数 + 人话）。
type Progress struct {
	Fraction float64
	Text     string
}

// JobResult 是一次安装的终局（+ 人话原因 + 日志尾部）。
type JobResult struct {
	JobID   string
	State   string
	OK      bool
	Reason  string
	LogTail []string
	// Docker 是"处理 Docker 那一步"的**子结果**（`win.InstallDocker` 的原样对象；
	// 没走到那一步 ⇒ nil）。
	//
	// v0.56.63（用户第 1 条）：在它之前这一格被**整格丢掉** ⇒ "Docker 没起来"也显示成
	// 「✔ 安装完成」，用户只能从日志尾部 20 行里猜。
	Docker *pyjson.Object
}

// 任务状态五档（参考实现 `win_setup.py` 的 `action` 词表 + 本层的运行中/已取消）。
const (
	StateIdle      = "idle"
	StateRunning   = "running"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
	// StateDryRun 是「预演」的终局（参考实现里 `action = "dry-run"`，**不算成功**）。
	StateDryRun = "dry-run"
)

// Object 把终局编成保序对象（键序即契约）。
func (r JobResult) Object() *pyjson.Object {
	tail := make([]any, 0, len(r.LogTail))
	for _, line := range r.LogTail {
		tail = append(tail, line)
	}
	docker := any(nil)
	if r.Docker != nil {
		docker = r.Docker
	}
	return pyjson.NewObjectFrom(
		pyjson.F("job_id", r.JobID),
		pyjson.F("state", r.State),
		pyjson.F("ok", r.OK),
		pyjson.F("reason", r.Reason),
		pyjson.F("log_tail", tail),
		pyjson.F("docker", docker))
}

// ── 注入面：安装动作 ────────────────────────────────────────────────────────

// Actions 是安装动作的**四个缝**。
//
// 为什么是结构体而不是 interface：本仓库的装配风格是"结构体 + 逐项非 nil 判据"
// （`internal/httpapi.Deps` / `internal/clientshell.Deps` 同一形状）——
// interface 的 nil 与"装了个 nil 实现"分不开，而结构体逐项判得动（§10.4 第 69/222 条）。
type Actions struct {
	// Plan 取"原始事实"（安装位置 / Docker 三档 / 载荷 / 提权）。
	Plan func() (PlanSource, error)
	// Install 执行一次安装（**阻塞到结束**）。进度经 progress 回调上报。
	//
	// `jobID` 由调用方生成 ⇒ 底座按同一个 id 记终局，`Result(jobID)` 才查得到。
	Install func(jobID string, req InstallRequest, progress func(Progress)) (JobResult, error)
	// Cancel 取消一个任务（返回"真的取消了没有"）。
	Cancel func(jobID string) (bool, error)
	// Result 取"不是当前 job"的历史终局。
	Result func(jobID string) (JobResult, bool)
}

// Require 逐个点名缺口（假件与真动作都必须四个缝齐全）。
func (a Actions) Require() Actions {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("Plan", a.Plan != nil)
	check("Install", a.Install != nil)
	check("Cancel", a.Cancel != nil)
	check("Result", a.Result != nil)
	if len(missing) > 0 {
		panic("setupinstall: Actions 缺少 " + strings.Join(missing, "、") +
			"（缺一个都会给出「看着像成功」的假结论，见 docs/go-architecture.md §10.4 第 33/43 条）")
	}
	return a
}
