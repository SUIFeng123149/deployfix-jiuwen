package cli

import (
	"errors"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupwizard"
	"deployfix/src/internal/winservice"
)

// ── `service *`（`cli/main.py` 2585–2684）─────────────────────────────────────
//
// 四条命令体都是"**先打计划、再决定要不要执行**"：
//
//	plan       只打印计划（`--json` 走 `plan.to_dict()`）；生成不了 → 红字 + 1
//	install    先把计划打出来（**打计划与执行是两件事**）；`--dry-run` 只打"将要做什么"；
//	           没有 `--yes` 要过一道 `typer.confirm`（默认 Yes）；执行失败 → 1
//	uninstall  plan_uninstall 的计划 → 确认 → 执行（**不判 result.ok**，参考实现就是这样）
//	status     本机能力（`describe`）+（给了名字时）这个自启项/服务在不在；`--json` 走一份
//	           保序对象 `{"describe": …, "status": …}`
var errAborted = errors.New("Aborted!")

// commandServicePlan `cli/main.py::service_plan`（2585–2605）。
func commandServicePlan(deps Deps, values map[string][]string) int {
	plan := deps.ServicePlan(firstValue(values, "name"), firstValue(values, "command"),
		firstValue(values, "workdir"), firstValue(values, "mechanism"))
	if flagValue(values, "as_json") {
		return writeJSON(deps, plan.ToDict())
	}
	if !plan.OK() {
		writeConsole(deps, "✗ 生成不了计划："+plan.Reason+"\n")
		return ExitBusiness
	}
	writeConsole(deps, plan.Display()+"\n")
	return ExitOK
}

// commandServiceInstall `cli/main.py::service_install`（2608–2638）。
func commandServiceInstall(deps Deps, values map[string][]string) int {
	plan := deps.ServicePlan(firstValue(values, "name"), firstValue(values, "command"),
		firstValue(values, "workdir"), firstValue(values, "mechanism"))
	if !plan.OK() {
		writeConsole(deps, "✗ 生成不了计划："+plan.Reason+"\n")
		return ExitBusiness
	}
	writeConsole(deps, plan.Display()+"\n")
	if flagValue(values, "dry_run") {
		writeConsole(deps, deps.ServiceApply(plan, true).Display()+"\n")
		return ExitOK
	}
	if !flagValue(values, "yes") {
		ok, err := deps.Confirm("按上面的计划执行（不含需要管理员的步骤）？", true)
		if err != nil {
			writeText(deps.Stderr, err.Error()+"\n")
			return ExitBusiness
		}
		if !ok {
			writeConsole(deps, "已取消\n")
			return ExitBusiness
		}
	}
	result := deps.ServiceApply(plan, false)
	writeConsole(deps, result.Display()+"\n")
	if !result.OK() {
		return ExitBusiness
	}
	return ExitOK
}

// commandServiceUninstall `cli/main.py::service_uninstall`（2641–2655）。
//
// 参考实现**不判 `result.ok`**（卸载失败也只打计划 + 结果那一屏）—— 照抄，不"顺手加严"。
func commandServiceUninstall(deps Deps, values map[string][]string) int {
	plan := deps.ServicePlanUninstall(firstValue(values, "name"))
	writeConsole(deps, plan.Display()+"\n")
	if !flagValue(values, "yes") {
		ok, err := deps.Confirm("按上面的计划清理？", true)
		if err != nil {
			writeText(deps.Stderr, err.Error()+"\n")
			return ExitBusiness
		}
		if !ok {
			writeConsole(deps, "已取消\n")
			return ExitBusiness
		}
	}
	writeConsole(deps, deps.ServiceApply(plan, false).Display()+"\n")
	return ExitOK
}

// commandServiceStatus `cli/main.py::service_status`（2658–2684）。
func commandServiceStatus(deps Deps, values map[string][]string) int {
	name := firstValue(values, "name")
	describe := deps.ServiceDescribe()
	status := (*pyjson.Object)(nil)
	if name != "" {
		status = deps.ServiceStatus(name)
	}
	if flagValue(values, "as_json") {
		info := pyjson.NewObject()
		info.Set("describe", describe)
		if status != nil {
			info.Set("status", status)
		}
		return writeJSON(deps, info)
	}

	writeConsole(deps, "服务形态（"+pyStr(rowGet(describe, "platform"))+"）：默认机制 "+
		pyStr(rowGet(describe, "default_mechanism"))+"｜管理员权限："+
		elevatedText(rowGet(describe, "elevated"))+"\n")
	writeConsole(deps, "  "+pyStr(rowGet(describe, "reason"))+"\n")
	writeConsole(deps, "  用户级目录："+pyStr(rowGet(describe, "user_scope_dir"))+"\n")
	writeConsole(deps, "  工具："+toolFlagsText(rowGet(describe, "tools"))+"\n")
	if name == "" || status == nil {
		return ExitOK
	}
	checks := rowGet(status, "checks")
	if object, ok := checks.(*pyjson.Object); ok {
		for _, field := range object.Fields() {
			writeConsole(deps, "  "+field.Key+"："+existsText(rowGet(field.Value, "exists"))+
				stateSuffix(rowGet(field.Value, "state"))+"\n")
		}
	}
	return ExitOK
}

// elevatedText 复刻 `{True: "是", False: "否", None: "不适用"}[desc["elevated"]]`。
func elevatedText(value any) string {
	if value == nil {
		return "不适用"
	}
	if truthy(value) {
		return "是"
	}
	return "否"
}

// toolFlagsText 复刻 `"、".join(f"{k}={'有' if v else '无'}" …)`（**按声明序**）。
func toolFlagsText(value any) string {
	object, ok := value.(*pyjson.Object)
	if !ok {
		return ""
	}
	parts := make([]string, 0, object.Len())
	for _, field := range object.Fields() {
		flag := "无"
		if truthy(field.Value) {
			flag = "有"
		}
		parts = append(parts, field.Key+"="+flag)
	}
	return strings.Join(parts, "、")
}

func existsText(value any) string {
	if truthy(value) {
		return "在"
	}
	return "不在"
}

// stateSuffix 复刻 `(f"（{row.get('state')}）" if row.get("state") else "")`。
func stateSuffix(value any) string {
	text := pyStr(value)
	if text == "" {
		return ""
	}
	return "（" + text + "）"
}

// systemService 装配 `service *` 的六条钩子（判据层 `internal/winservice`）。
//
// `Confirm` 复用 `internal/setupwizard` 的**两个原语**（`IsTTY` + `Prompt`）——
// 与 `setup` 命令体走的是同一份生产装配（这一层自己没有终端原语，也不许有）。
// 一处**如实差异（登记在 docs_section）**：参考实现的 `typer.confirm` 在非法输入上会
// **循环重问**，这里只问一次（非法输入按默认值处置）；非交互 stdin 仍然照 click 的口径
// 回 `Aborted!` + 退出码 1。
func systemService(deps *Deps, ctx systemFacts) {
	serviceDeps := winservice.System(winservice.SystemOptions{
		Environ: ctx.Environ,
		GateEnv: ctx.Environ,
	})
	wizardDeps := setupwizard.System(setupwizard.SystemOptions{
		Version:    ctx.Version,
		Home:       ctx.Home,
		ConfigFile: ctx.ConfigFile,
		GateEnv:    ctx.Environ,
	})

	deps.ServicePlan = func(name string, command string, workdir string,
		prefer string) winservice.ServicePlan {
		return winservice.PlanInstall(serviceDeps, name, command,
			winservice.PlanInstallOptions{Workdir: workdir, Prefer: prefer})
	}
	deps.ServicePlanUninstall = func(name string) winservice.ServicePlan {
		return winservice.PlanUninstall(serviceDeps, name, winservice.PlanUninstallOptions{})
	}
	deps.ServiceApply = func(plan winservice.ServicePlan, dryRun bool) winservice.ServiceResult {
		return winservice.ApplyPlan(serviceDeps, plan, nil, nil, dryRun)
	}
	deps.ServiceDescribe = func() *pyjson.Object {
		return winservice.Describe(serviceDeps, "")
	}
	deps.ServiceStatus = func(name string) *pyjson.Object {
		return winservice.Status(serviceDeps, name, "", nil)
	}
	deps.Confirm = func(prompt string, defaultValue bool) (bool, error) {
		if !wizardDeps.IsTTY() {
			// click 在非交互 stdin 上抛的就是 `Abort`（进程退出码 1、stderr 一行 Aborted!）。
			return false, errAborted
		}
		hint := " [Y/n]: "
		if !defaultValue {
			hint = " [y/N]: "
		}
		answer := strings.ToLower(strings.TrimSpace(wizardDeps.Prompt(prompt+hint, ctx.Stdout)))
		switch answer {
		case "":
			return defaultValue, nil
		case "y", "yes", "是":
			return true, nil
		case "n", "no", "否":
			return false, nil
		}
		return defaultValue, nil
	}
}
