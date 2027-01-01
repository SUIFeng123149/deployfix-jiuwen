package install

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func RunEngineMain(deps Deps, args []string, out io.Writer) int {
	if len(args) == 0 {
		return engineUsageError(out, "installer", "需要子命令：install / verify / status / uninstall")
	}
	switch args[0] {
	case "install":
		return runEngineInstall(deps, args[1:], out)
	case "verify":
		return runEngineVerify(deps, args[1:], out)
	case "status":
		return runEngineStatus(deps, args[1:], out)
	case "uninstall":
		return runEngineUninstall(deps, args[1:], out)
	}
	return engineUsageError(out, "installer", "未知子命令："+args[0])
}

func runEngineInstall(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args,
		[]string{"--bundle", "--root", "--runtime"},
		[]string{"--from-uv", "--force", "--dry-run", "--no-verify"})
	if err != nil {
		return engineUsageError(out, "installer install", err.Error())
	}
	bundle, present := parsed.value("--bundle")
	if !present {
		return engineUsageError(out, "installer install", "缺少必填参数 --bundle")
	}
	root := parsed.or("--root", "")
	runtime := parsed.or("--runtime", "")
	if parsed.flag("--dry-run") {
		plan, planErr := EnginePlanInstall(deps, bundle, EnginePlanOptions{
			Root: root, Runtime: runtime, DryRun: true})
		if planErr != nil {
			fmt.Fprintln(out, "✗ "+planErr.Error())
			return 1
		}
		enginePrint(out, "安装计划（--dry-run，未写入任何文件）：")
		for _, step := range plan.Steps {
			enginePrint(out, "  · "+step)
		}
		return 0
	}
	manifest, installErr := EngineInstall(deps, bundle, EngineInstallOptions{
		Root: root, Runtime: runtime, Force: parsed.flag("--force"),
		FromUV: parsed.flag("--from-uv"), Verify: !parsed.flag("--no-verify"),
		Say: func(message string) { enginePrint(out, "  "+message) },
	})
	if installErr != nil {
		fmt.Fprintln(out, "✗ "+installErr.Error())
		return 1
	}
	enginePrint(out, "✓ 安装完成："+pyStr(manifest, "root")+"（v"+pyStr(manifest, "version")+"，"+
		strconv.FormatInt(installPyInt(manifest, "file_count"), 10)+" 个文件）")
	enginePrint(out, "  入口："+pyStr(manifest, "launcher"))
	return 0
}

func runEngineVerify(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"}, nil)
	if err != nil {
		return engineUsageError(out, "installer verify", err.Error())
	}
	root := parsed.or("--root", "")
	if root == "" {
		root = EngineDefaultRoot(deps, "")
	}
	ok, output := EngineVerifyInstall(deps, root, 300)
	prefix := "✗ "
	if ok {
		prefix = "✓ "
	}
	enginePrint(out, prefix+output)
	if ok {
		return 0
	}
	return 1
}

func runEngineStatus(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"}, nil)
	if err != nil {
		return engineUsageError(out, "installer status", err.Error())
	}
	text, encodeErr := pyjson.Indent(EngineStatus(deps, parsed.or("--root", "")), "  ")
	if encodeErr != nil {
		fmt.Fprintln(out, "✗ "+encodeErr.Error())
		return 1
	}
	enginePrint(out, text)
	return 0
}

func runEngineUninstall(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"}, []string{"--purge", "--force"})
	if err != nil {
		return engineUsageError(out, "installer uninstall", err.Error())
	}
	_, uninstallErr := EngineUninstall(deps, EngineUninstallOptions{
		Root: parsed.or("--root", ""), Purge: parsed.flag("--purge"),
		Force: parsed.flag("--force"),
		Say:   func(message string) { enginePrint(out, "  "+message) },
	})
	if uninstallErr != nil {
		fmt.Fprintln(out, "✗ "+uninstallErr.Error())
		return 1
	}
	return 0
}

// ── client_installer.main 的命令体 ──────────────────────────────────────────

func RunClientMain(deps Deps, args []string, out io.Writer) int {
	if len(args) == 0 {
		return engineUsageError(out, "client_installer",
			"需要子命令：install / status / verify / uninstall")
	}
	switch args[0] {
	case "install":
		return runClientInstall(deps, args[1:], out)
	case "status":
		return runClientStatus(deps, args[1:], out)
	case "verify":
		return runClientVerify(deps, args[1:], out)
	case "uninstall":
		return runClientUninstall(deps, args[1:], out)
	}
	return engineUsageError(out, "client_installer", "未知子命令："+args[0])
}

func runClientInstall(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"},
		[]string{"--force", "--shortcut", "--no-verify", "--dry-run"})
	if err != nil {
		return engineUsageError(out, "client_installer install", err.Error())
	}
	if len(parsed.rest) != 1 {
		return engineUsageError(out, "client_installer install", "需要一个位置参数：安装源")
	}
	source := parsed.rest[0]
	root := parsed.or("--root", "")
	if parsed.flag("--dry-run") {
		plan, planErr := ClientPlanInstall(deps, source, root, "")
		if planErr != nil {
			fmt.Fprintln(out, "✗ "+planErr.Error())
			return 1
		}
		enginePrint(out, "安装计划（未做任何改动）：")
		for _, raw := range installArrOf(mustGet(plan, "steps")) {
			enginePrint(out, "  · "+installPyText(raw))
		}
		return 0
	}
	result, installErr := ClientInstall(deps, source, ClientInstallOptions{
		Root: root, Force: parsed.flag("--force"), Shortcut: parsed.flag("--shortcut"),
		Verify: !parsed.flag("--no-verify"), Timeout: 300,
		Say: func(message string) { enginePrint(out, "  "+message) },
	})
	if installErr != nil {
		fmt.Fprintln(out, "✗ "+installErr.Error())
		return 1
	}
	enginePrint(out, "✓ 安装完成："+result.Root)
	enginePrint(out, "  程序："+result.Exe+"（"+result.Version+"）")
	enginePrint(out, "  入口："+strings.Join(result.Launchers, "、"))
	if len(result.Shortcuts) > 0 {
		enginePrint(out, "  快捷方式："+strings.Join(result.Shortcuts, "、"))
	}
	enginePrint(out, "  数据目录（不动）："+result.DataDir)
	verified := "通过"
	if !result.Verified {
		verified = result.VerifyOutput
	}
	enginePrint(out, "  自检："+verified)
	return 0
}

func runClientStatus(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"}, []string{"--json"})
	if err != nil {
		return engineUsageError(out, "client_installer status", err.Error())
	}
	payload := ClientStatus(deps, parsed.or("--root", ""))
	if parsed.flag("--json") {
		text, encodeErr := pyjson.Indent(payload, "  ")
		if encodeErr != nil {
			fmt.Fprintln(out, "✗ "+encodeErr.Error())
			return 1
		}
		enginePrint(out, text)
		return 0
	}
	if !installPyTruthy(mustGet(payload, "installed")) {
		enginePrint(out, "未安装（检查位置："+pyStr(payload, "root")+"）")
		return 1
	}
	enginePrint(out, "✓ 已安装："+pyStr(payload, "root"))
	enginePrint(out, "  版本 "+pyStr(payload, "version")+"｜平台 "+pyStr(payload, "platform")+
		"｜"+strconv.FormatInt(installPyInt(payload, "file_count"), 10)+" 个文件｜"+
		formatInstallMB1(installPyInt(payload, "size_bytes"))+" MB")
	enginePrint(out, "  程序 "+pyStr(payload, "exe"))
	changed := installPyInt(payload, "changed_count")
	if changed != 0 {
		names := []string{}
		for _, raw := range installArrOf(mustGet(payload, "changed")) {
			if len(names) >= 5 {
				break
			}
			names = append(names, installPyText(raw))
		}
		enginePrint(out, "  ⚠ 有 "+strconv.FormatInt(changed, 10)+
			" 个文件与安装时不一致（用户改过？）："+strings.Join(names, "、"))
	}
	return 0
}

func runClientVerify(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"}, nil)
	if err != nil {
		return engineUsageError(out, "client_installer verify", err.Error())
	}
	root := parsed.or("--root", "")
	if root == "" {
		root = ClientDefaultRoot(deps, "")
	}
	ok, output := ClientVerifyInstall(deps, root, 300, nil)
	prefix := "✗ 自检失败："
	if ok {
		prefix = "✓ 自检通过："
	}
	enginePrint(out, prefix+output)
	if ok {
		return 0
	}
	return 1
}

func runClientUninstall(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseInstallCLI(args, []string{"--root"}, []string{"--purge"})
	if err != nil {
		return engineUsageError(out, "client_installer uninstall", err.Error())
	}
	result, uninstallErr := ClientUninstall(deps, ClientUninstallOptions{
		Root: parsed.or("--root", ""), Purge: parsed.flag("--purge"),
		Say: func(message string) { enginePrint(out, "  "+message) },
	})
	if uninstallErr != nil {
		fmt.Fprintln(out, "✗ "+uninstallErr.Error())
		return 1
	}
	if len(installArrOf(mustGet(result, "removed"))) == 0 &&
		pyStr(result, "reason") == "" {
		return 1
	}
	return 0
}

// ── 最小的 argparse 替身（与 `internal/release` 那一份同形；两个包各自持有一份）──
type installCLI struct {
	values map[string]string
	flags  map[string]bool
	rest   []string
}

func parseInstallCLI(args []string, valueFlags []string, boolFlags []string) (*installCLI, error) {
	wants := map[string]bool{}
	for _, name := range valueFlags {
		wants[name] = true
	}
	switches := map[string]bool{}
	for _, name := range boolFlags {
		switches[name] = true
	}
	parsed := &installCLI{values: map[string]string{}, flags: map[string]bool{}}
	index := 0
	for index < len(args) {
		token := args[index]
		index++
		if !strings.HasPrefix(token, "--") {
			parsed.rest = append(parsed.rest, token)
			continue
		}
		name, inline, hasInline := strings.Cut(token, "=")
		switch {
		case switches[name]:
			parsed.flags[name] = true
		case wants[name]:
			if hasInline {
				parsed.values[name] = inline
				continue
			}
			if index >= len(args) {
				return nil, fmt.Errorf("%s 需要一个值", name)
			}
			parsed.values[name] = args[index]
			index++
		default:
			return nil, fmt.Errorf("未知参数：%s", name)
		}
	}
	return parsed, nil
}

func (c *installCLI) value(name string) (string, bool) {
	value, present := c.values[name]
	return value, present
}

func (c *installCLI) or(name, fallback string) string {
	if value, present := c.values[name]; present {
		return value
	}
	return fallback
}

func (c *installCLI) flag(name string) bool { return c.flags[name] }

// engineUsageError 是"参数不对"的统一出口（argparse 也是退出码 2）。
func engineUsageError(out io.Writer, command string, message string) int {
	fmt.Fprintln(out, "用法错误（"+command+"）："+message)
	return 2
}

func enginePrint(out io.Writer, text string) { fmt.Fprintln(out, text) }

func formatInstallMB1(sizeBytes int64) string {
	return strconv.FormatFloat(float64(sizeBytes)/1048576.0, 'f', 1, 64)
}

func installArrOf(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func installPyInt(obj *pyjson.Object, key string) int64 {
	value := mustGet(obj, key)
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err == nil {
			return parsed
		}
		asFloat, floatErr := typed.Float64()
		if floatErr != nil {
			return 0
		}
		return int64(asFloat)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err == nil {
			return parsed
		}
	}
	return 0
}

func installPyTruthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return typed != ""
	case int64:
		return typed != 0
	case int:
		return typed != 0
	case float64:
		return typed != 0
	case nil:
		return false
	case []any:
		return len(typed) > 0
	case *pyjson.Object:
		return typed != nil
	}
	return true
}

func installPyText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	}
	return fmt.Sprint(value)
}
