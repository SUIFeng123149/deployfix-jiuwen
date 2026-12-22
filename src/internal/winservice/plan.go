package winservice

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ServicePlan 是"把项目装成服务 / 自启项"的**完整计划**（**先摊开、再动手**）。
//
// `Steps` 是不需要提权的步骤（会真的执行）；`ElevatedSteps` 是需要管理员的步骤 ——
// **永不代跑**，只列给用户（D4：不提供提权 helper）。
type ServicePlan struct {
	// Name 服务名（已 `strip()`）。
	Name string
	// Command 真正要常驻的命令（如 `cmd /c start.ps1`）。
	Command string
	// Mechanism 机制名（`startup-folder` / `scm` / …；空串 = 计划不完整）。
	Mechanism string
	// Steps 免提权步骤（会真的执行）。
	Steps [][]string
	// ElevatedSteps 需提权的步骤（**永远只列出来**）。
	ElevatedSteps [][]string
	// Removals 卸载时要删掉的文件。
	Removals []string
	// Manual 需提权时的完整命令行（**复制即用**）。
	Manual string
	// Reason 为什么选这个机制 / 为什么不能自动做。
	Reason string
	// Files 要落盘的文件（启动文件夹 `.cmd` / autostart `.desktop` / 用户 systemd 单元）。
	// **保序**（`*pyjson.Object`）—— 写入次序就是它的插入序。
	Files *pyjson.Object
	// Workdir 工作目录。
	Workdir string
}

// RequiresElevation 复刻 `bool(self.elevated_steps)`。
func (p ServicePlan) RequiresElevation() bool { return len(p.ElevatedSteps) > 0 }

// OK 复刻 `bool(self.steps or self.elevated_steps or self.files or self.removals)`。
func (p ServicePlan) OK() bool {
	return len(p.Steps) > 0 || len(p.ElevatedSteps) > 0 ||
		(p.Files != nil && p.Files.Len() > 0) || len(p.Removals) > 0
}

// ToDict 复刻 `ServicePlan.to_dict()`（**键序照抄**）。
func (p ServicePlan) ToDict() *pyjson.Object {
	out := pyjson.NewObject()
	out.Set("name", p.Name)
	out.Set("mechanism", p.Mechanism)
	out.Set("ok", p.OK())
	out.Set("steps", argvList(p.Steps))
	out.Set("elevated_steps", argvList(p.ElevatedSteps))
	out.Set("files", filesObject(p.Files))
	out.Set("removals", pyjson.AsList(p.Removals))
	out.Set("requires_elevation", p.RequiresElevation())
	out.Set("manual", p.Manual)
	out.Set("reason", p.Reason)
	out.Set("workdir", p.Workdir)
	out.Set("command", p.Command)
	return out
}

// Display 复刻 `ServicePlan.display()` —— 摊开给用户看的那一份（含提权命令的原文）。
func (p ServicePlan) Display() string {
	lines := []string{"机制：" + p.Mechanism, "  理由：" + p.Reason}
	if p.Workdir != "" {
		lines = append(lines, "工作目录："+p.Workdir)
	}
	for _, step := range p.Steps {
		lines = append(lines, "  $ "+Join(step))
	}
	for _, path := range filesKeys(p.Files) {
		lines = append(lines, "  （写入文件）"+path)
	}
	for _, path := range p.Removals {
		lines = append(lines, "  （删除文件）"+path)
	}
	for _, step := range p.ElevatedSteps {
		lines = append(lines, "  ⚠ 需要管理员，**不会替你执行**："+Join(step))
	}
	if p.RequiresElevation() {
		lines = append(lines, "      （系统级那步要管理员：把上面的命令整条复制到提权终端跑）")
	}
	return strings.Join(lines, "\n")
}

// Join 复刻 `_join(command)`：把 argv 拼成一行**给人看的**命令
// （Windows 风格引号；仅用于展示 / 手工执行 —— **不参与执行**）。
func Join(command []string) string {
	out := make([]string, 0, len(command))
	for _, part := range command {
		if strings.Contains(part, " ") && !strings.HasPrefix(part, `"`) {
			out = append(out, `"`+part+`"`)
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, " ")
}

// JoinText 是 `_join` 收**单个字符串**那一档（`isinstance(command, str)`）。
func JoinText(command string) string { return Join([]string{command}) }

// Failure 是一次失败的步骤（`(cmd, code, out)` 三元组）。
type Failure struct {
	// Command 失败的 argv（写盘失败时是 `["write", path]` / `["delete", path]`）。
	Command []string
	// Code 退出码（写盘/删除失败恒 1 —— 与参考实现一致）。
	Code int
	// Output 子进程/异常的输出文本。
	Output string
}

// ServiceResult 是"执行计划"的结局。
type ServiceResult struct {
	// Name 服务名。
	Name string
	// Mechanism 机制名。
	Mechanism string
	// Ran 真的跑过的步骤。
	Ran [][]string
	// Blocked 需要提权 → **没跑**（D4）。
	Blocked [][]string
	// Failed 失败的那一步。
	Failed []Failure
	// Notes 逐条说明（含"--dry-run 没做改动"与提权命令的提示）。
	Notes []string
	// Wrote 落盘/将落盘的文件。
	Wrote []string
	// DryRun 是不是空跑。
	DryRun bool
}

// OK 复刻 `not self.failed and (bool(self.ran) or bool(self.blocked) or bool(self.wrote))`。
func (r ServiceResult) OK() bool {
	return len(r.Failed) == 0 && (len(r.Ran) > 0 || len(r.Blocked) > 0 || len(r.Wrote) > 0)
}

// ToDict 复刻 `ServiceResult.to_dict()`（**键序照抄**）。
func (r ServiceResult) ToDict() *pyjson.Object {
	out := pyjson.NewObject()
	out.Set("name", r.Name)
	out.Set("mechanism", r.Mechanism)
	out.Set("ok", r.OK())
	out.Set("dry_run", r.DryRun)
	out.Set("ran", argvList(r.Ran))
	out.Set("blocked", argvList(r.Blocked))
	out.Set("wrote", pyjson.AsList(r.Wrote))
	failed := make([]any, 0, len(r.Failed))
	for _, item := range r.Failed {
		failed = append(failed, []any{
			argvList([][]string{item.Command})[0], item.Code, item.Output})
	}
	out.Set("failed", failed)
	out.Set("notes", pyjson.AsList(r.Notes))
	return out
}

// Display 复刻 `ServiceResult.display()`。
func (r ServiceResult) Display() string {
	verb := "已执行"
	wroteVerb := "已写入"
	mark := "✓"
	if r.DryRun {
		verb = "将执行（--dry-run，未真的执行）"
		wroteVerb = "将写入（--dry-run，未真的写入）"
		mark = "·"
	}
	lines := []string{}
	for _, command := range r.Ran {
		lines = append(lines, "  "+mark+" "+verb+"："+Join(command))
	}
	for _, path := range r.Wrote {
		lines = append(lines, "  "+mark+" "+wroteVerb+"："+path)
	}
	for _, command := range r.Blocked {
		lines = append(lines, "  ⚠ 需管理员，**未执行**："+Join(command))
	}
	for _, item := range r.Failed {
		lines = append(lines, "  ✗ 失败（退出码 "+strconv.Itoa(item.Code)+"）："+Join(item.Command)+
			"\n      "+pytext.TruncateRunes(strings.TrimSpace(item.Output), 200))
	}
	for _, note := range r.Notes {
		lines = append(lines, "  "+note)
	}
	return strings.Join(lines, "\n")
}
