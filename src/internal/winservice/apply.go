package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type Runner func(argv []string) (int, string)

type WriteFileFunc func(path string, content string) error

func defaultRunner(deps Deps) Runner {
	return func(argv []string) (int, string) { return deps.Run(argv, 120) }
}

func defaultWriteFile(deps Deps) WriteFileFunc {
	return func(path string, content string) error {
		if err := deps.FS.MkdirAll(parentOf(path)); err != nil {
			return err
		}
		return deps.FS.WriteText(path, content, "\n")
	}
}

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
