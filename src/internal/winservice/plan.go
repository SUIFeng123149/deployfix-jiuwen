package winservice

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type ServicePlan struct {
	// Name 服务名（已 `strip()`）。
	Name string
	// Command 真正要常驻的命令（如 `cmd /c start.ps1`）。
	Command string
	// Mechanism 机制名（`startup-folder` / `scm` / …；空串 = 计划不完整）。
	Mechanism string
	// Steps 免提权步骤（会真的执行）。
	Steps         [][]string
	ElevatedSteps [][]string
	// Removals 卸载时要删掉的文件。
	Removals []string
	Manual   string
	Reason   string
	Files    *pyjson.Object
	// Workdir 工作目录。
	Workdir string
}

func (p ServicePlan) RequiresElevation() bool { return len(p.ElevatedSteps) > 0 }

func (p ServicePlan) OK() bool {
	return len(p.Steps) > 0 || len(p.ElevatedSteps) > 0 ||
		(p.Files != nil && p.Files.Len() > 0) || len(p.Removals) > 0
}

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

func JoinText(command string) string { return Join([]string{command}) }

// Failure 是一次失败的步骤（`(cmd, code, out)` 三元组）。
type Failure struct {
	// Command 失败的 argv（写盘失败时是 `["write", path]` / `["delete", path]`）。
	Command []string
	Code    int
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
	Ran     [][]string
	Blocked [][]string
	// Failed 失败的那一步。
	Failed []Failure
	Notes  []string
	// Wrote 落盘/将落盘的文件。
	Wrote []string
	// DryRun 是不是空跑。
	DryRun bool
}

func (r ServiceResult) OK() bool {
	return len(r.Failed) == 0 && (len(r.Ran) > 0 || len(r.Blocked) > 0 || len(r.Wrote) > 0)
}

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
