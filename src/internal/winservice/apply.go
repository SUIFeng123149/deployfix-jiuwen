package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// Runner 是参考实现里那个 `runner(argv) -> (code, out)` 接缝
// （`apply_plan` / `status` 的关键字参数；`nil` → 走 `_default_run`）。
type Runner func(argv []string) (int, string)

// WriteFileFunc 是参考实现里那个 `write_file(path, content)` 接缝
// （`apply_plan` 的关键字参数；`nil` → 走 `_write_file`）。
type WriteFileFunc func(path string, content string) error

// defaultRunner 复刻 `_default_run(argv, timeout=120)`：
// 薄转发 `internal/proc.RunText`（子进程只有那一个入口）。
//
// 超时 120 是参考实现的默认值，**进金标**（假 `proc.run_text` 逐字记 `(argv, timeout)`）。
func defaultRunner(deps Deps) Runner {
	return func(argv []string) (int, string) { return deps.Run(argv, 120) }
}

// defaultWriteFile 复刻 `_write_file(path, content)`：
// 先 `mkdir(parents=True, exist_ok=True)` 再 `write_text(newline="\n")`。
//
// **两步都要走 `Deps.FS`**（不是 Go 的 `os` 直写）：写面原语是挂闸门的地方。
func defaultWriteFile(deps Deps) WriteFileFunc {
	return func(path string, content string) error {
		if err := deps.FS.MkdirAll(parentOf(path)); err != nil {
			return err
		}
		return deps.FS.WriteText(path, content, "\n")
	}
}

// ApplyPlan 复刻 `apply_plan(plan, *, runner, write_file, dry_run, elevated)`：
// 执行计划 —— **只跑不需要提权的步骤**；要提权的**列出来交给用户**（永不代跑，D4）。
//
// `dryRun=true`：什么都不做，只把"会跑什么"报告出来（要提权的步骤无论 `dryRun`
// 与否都不会被执行）。
//
// **D4 的结构性事实就在这里**：`plan.ElevatedSteps` 在整棵源码树里**只有一处被引用**
// —— 下面那一条 `append(result.Blocked, plan.ElevatedSteps...)`。它**从不**被交给
// `runner` / `writeFile`。守卫 `guard_test.go` 用 `go/parser` 钉住这条。
func ApplyPlan(deps Deps, plan ServicePlan, runner Runner, writeFile WriteFileFunc,
	dryRun bool) ServiceResult {
	result := ServiceResult{Name: plan.Name, Mechanism: plan.Mechanism, DryRun: dryRun}
	if !plan.OK() {
		result.Notes = append(result.Notes, "计划不完整："+plan.Reason)
		return result
	}
	result.Blocked = append(result.Blocked, plan.ElevatedSteps...)

	if dryRun {
		result.Ran = append(result.Ran, plan.Steps...)
		result.Wrote = append(result.Wrote, filesKeys(plan.Files)...)
		result.Notes = append(result.Notes, "（--dry-run：没有做任何改动）")
		return result
	}

	if plan.Files != nil && plan.Files.Len() > 0 {
		writer := writeFile
		if writer == nil {
			writer = defaultWriteFile(deps)
		}
		for _, field := range plan.Files.Fields() {
			path := field.Key
			content, _ := field.Value.(string)
			if err := writer(path, content); err != nil {
				result.Failed = append(result.Failed,
					Failure{Command: []string{"write", path}, Code: 1, Output: err.Error()})
				return result
			}
			result.Wrote = append(result.Wrote, path)
			result.Notes = append(result.Notes, "已写入 "+path)
		}
	}

	for _, path := range plan.Removals {
		if deps.FS.IsFile(path) {
			if err := deps.FS.Unlink(path); err != nil {
				result.Failed = append(result.Failed,
					Failure{Command: []string{"delete", path}, Code: 1, Output: err.Error()})
				return result
			}
			result.Notes = append(result.Notes, "已删除 "+path)
			continue
		}
		result.Notes = append(result.Notes, "（本来就没有："+path+"）")
	}

	run := runner
	if run == nil {
		run = defaultRunner(deps)
	}
	for _, step := range plan.Steps {
		code, out := run(step)
		if code != 0 {
			result.Failed = append(result.Failed,
				Failure{Command: step, Code: code, Output: out})
			return result
		}
		result.Ran = append(result.Ran, step)
	}

	if len(result.Blocked) > 0 {
		result.Notes = append(result.Notes,
			"下面这些命令需要管理员权限，请自己开一个**提权终端**执行：\n      "+plan.Manual)
	}
	return result
}

// Status 复刻 `status(name, *, platform_name, runner)`：服务/自启项的**现状**（**只读**）。
//
// Windows：启动文件夹（`is_file`）/ 计划任务（`schtasks /query` 的退出码）/ SCM 服务
// （`winhost.service_state`）。POSIX：XDG autostart（`is_file`）+ 用户 systemd
// （`systemctl --user is-active` 的退出码 + 单元文件在不在）。
func Status(deps Deps, name string, platformName string, runner Runner) *pyjson.Object {
	clean := strings.TrimSpace(name)
	run := runner
	if run == nil {
		run = defaultRunner(deps)
	}
	info := pyjson.NewObject()
	info.Set("name", clean)
	checks := pyjson.NewObject()

	if IsWindows(deps, platformName) {
		entry := StartupEntryPath(deps, clean, "")
		checks.Set(MechanismStartup, pyjson.NewObjectFrom(
			pyjson.F("exists", deps.FS.IsFile(entry)),
			pyjson.F("detail", entry)))
		code, out := run([]string{"schtasks", "/query", "/tn", TaskName(clean)})
		checks.Set(MechanismScheduledTask, pyjson.NewObjectFrom(
			pyjson.F("exists", code == 0),
			pyjson.F("detail", pytext.TruncateRunes(strings.TrimSpace(out), 400))))
		state := deps.ServiceState(clean)
		checks.Set(MechanismSCM, pyjson.NewObjectFrom(
			pyjson.F("exists", state.Exists),
			pyjson.F("state", state.State),
			pyjson.F("detail", state.RawState)))
		info.Set("checks", checks)
		return info
	}

	desktop := AutostartEntryPath(deps, clean, "", "")
	checks.Set(MechanismXDGAutostart, pyjson.NewObjectFrom(
		pyjson.F("exists", deps.FS.IsFile(desktop)),
		pyjson.F("detail", desktop)))
	unit := UserUnitPath(deps, clean, "")
	code, out := run([]string{"systemctl", "--user", "is-active", UnitName(clean)})
	stateText := "inactive"
	if code == 0 {
		stateText = strings.TrimSpace(out)
	}
	checks.Set(MechanismSystemdUser, pyjson.NewObjectFrom(
		pyjson.F("exists", deps.FS.IsFile(unit)),
		pyjson.F("state", stateText),
		pyjson.F("detail", unit)))
	info.Set("checks", checks)
	return info
}

// Describe 复刻 `describe(*, which, platform_name)`：能力自述（给 doctor/诊断包用）——
// 本机能不能装服务、装成什么形态。
//
// `elevated` 在 JSON 里是**三态**：`true` / `false` / `null`（拿不到 token 或非 Windows
// → `null` —— **如实说不知道**，不冒充未提权）。
func Describe(deps Deps, platformName string) *pyjson.Object {
	windows := IsWindows(deps, platformName)
	var elevatedPtr *bool
	var elevatedAny any
	if windows {
		if value, known := IsElevated(deps); known {
			elevatedPtr = &value
			elevatedAny = value
		}
	}
	mechanism, reason := ChooseMechanism(deps, platformName, elevatedPtr, "")

	platform := "posix"
	entry := AutostartEntryPath(deps, "app", "", "")
	if windows {
		platform = "windows"
		entry = StartupEntryPath(deps, "app", "")
	}

	out := pyjson.NewObject()
	out.Set("platform", platform)
	out.Set("elevated", elevatedAny)
	out.Set("default_mechanism", mechanism)
	out.Set("reason", reason)
	out.Set("user_scope_dir", parentOf(entry))
	tools := pyjson.NewObject()
	tools.Set("sc", deps.Which("sc"))
	tools.Set("schtasks", deps.Which("schtasks"))
	tools.Set("nssm", deps.Which("nssm"))
	tools.Set("systemctl", deps.Which("systemctl"))
	out.Set("tools", tools)
	return out
}
