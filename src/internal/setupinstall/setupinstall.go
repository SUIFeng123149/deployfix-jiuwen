package setupinstall

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

type DockerPlan struct {
	Kind    string
	Message string
	NeedAsk bool
}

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

type PlanSource struct {
	Root string
	// Docker 是探测好的 Docker 三档。
	Docker DockerPlan
	// Payload 是内嵌载荷信息。
	Payload  PayloadInfo
	Elevated bool
}

// InstallRequest 是一次安装的输入。
type InstallRequest struct {
	Root     string `json:"root"`
	Shortcut bool   `json:"shortcut"`
	// OpenAfter 是「安装完成后自动打开妙手」。
	OpenAfter bool   `json:"open_after"`
	Docker    string `json:"docker"`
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
	Docker  *pyjson.Object
}

const (
	StateIdle      = "idle"
	StateRunning   = "running"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
	StateDryRun    = "dry-run"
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

type Actions struct {
	// Plan 取"原始事实"（安装位置 / Docker 三档 / 载荷 / 提权）。
	Plan    func() (PlanSource, error)
	Install func(jobID string, req InstallRequest, progress func(Progress)) (JobResult, error)
	// Cancel 取消一个任务（返回"真的取消了没有"）。
	Cancel func(jobID string) (bool, error)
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
