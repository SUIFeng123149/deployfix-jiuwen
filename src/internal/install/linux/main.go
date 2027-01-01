package linux

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func RunMain(deps Deps, args []string, out io.Writer) int {
	if len(args) == 0 {
		return linuxUsageError(out, "linux_package", "需要子命令：build / appimage / inspect")
	}
	switch args[0] {
	case "build":
		return runLinuxBuild(deps, args[1:], out)
	case "appimage":
		return runLinuxAppImage(deps, args[1:], out)
	case "inspect":
		return runLinuxInspect(deps, args[1:], out)
	}
	return linuxUsageError(out, "linux_package", "未知子命令："+args[0])
}

func runLinuxBuild(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseLinuxCLI(args,
		[]string{"--out", "--version", "--maintainer"}, []string{"--json"})
	if err != nil {
		return linuxUsageError(out, "linux_package build", err.Error())
	}
	if len(parsed.rest) != 1 {
		return linuxUsageError(out, "linux_package build", "需要一个位置参数：产物目录")
	}
	result, buildErr := deps.BuildDeb(parsed.rest[0], DebOptions{
		OutDir:     parsed.or("--out", ""),
		Version:    parsed.or("--version", ""),
		Maintainer: parsed.or("--maintainer", ""),
	})
	if buildErr != nil {
		fmt.Fprintln(out, "✗ "+buildErr.Error())
		return 1
	}
	if parsed.flag("--json") {
		text, encodeErr := pyjson.Serialize(result.ToDict(deps))
		if encodeErr != nil {
			fmt.Fprintln(out, "✗ "+encodeErr.Error())
			return 1
		}
		linuxPrint(out, text)
		return 0
	}
	linuxPrint(out, "OK 产物："+result.Path)
	linuxPrint(out, "  包："+PackageName+" "+result.Version+"（"+result.Arch+"）"+
		"｜"+fmt.Sprintf("%d", result.Files)+" 个文件"+
		"｜载荷 "+formatFloatFixed(result.PayloadMB, 1)+" MB"+
		"｜包 "+formatFloatFixed(result.DebMB, 1)+" MB")
	linuxPrint(out, "  安装：sudo dpkg -i "+result.Path)
	linuxPrint(out, "  或先看内容：dpkg-deb -c "+result.Path+" | head")
	return 0
}

func runLinuxAppImage(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseLinuxCLI(args,
		[]string{"--out", "--version", "--icon", "--runtime"},
		[]string{"--allow-unpinned-runtime", "--json"})
	if err != nil {
		return linuxUsageError(out, "linux_package appimage", err.Error())
	}
	if len(parsed.rest) != 1 {
		return linuxUsageError(out, "linux_package appimage", "需要一个位置参数：产物目录")
	}
	icon := parsed.or("--icon", "")
	if icon == "" {
		defaultIcon := "assets/" + PackageName + ".png"
		if deps.FS.IsFile(defaultIcon) {
			icon = defaultIcon
		}
	}
	result, buildErr := deps.BuildAppImage(parsed.rest[0], AppImageOptions{
		OutDir:               parsed.or("--out", ""),
		Version:              parsed.or("--version", ""),
		Icon:                 icon,
		Runtime:              parsed.or("--runtime", ""),
		AllowUnpinnedRuntime: parsed.flag("--allow-unpinned-runtime"),
	})
	if buildErr != nil {
		fmt.Fprintln(out, "✗ "+buildErr.Error())
		return 1
	}
	if parsed.flag("--json") {
		text, encodeErr := pyjson.Serialize(result.ToDict(deps))
		if encodeErr != nil {
			fmt.Fprintln(out, "✗ "+encodeErr.Error())
			return 1
		}
		linuxPrint(out, text)
		return 0
	}
	linuxPrint(out, "OK 产物："+result.Path)
	linuxPrint(out, "  单文件："+PackageName+" "+result.Version+"（"+result.Arch+"）"+
		"｜"+fmt.Sprintf("%d", result.Files)+" 个文件"+
		"｜载荷 "+formatFloatFixed(result.PayloadMB, 1)+" MB"+
		"｜镜像 "+formatFloatFixed(result.ImageMB, 1)+" MB"+
		"（runtime "+formatFloatFixed(result.RuntimeMB, 2)+" MB）")
	linuxPrint(out, "  直接跑：chmod +x "+result.Path+" && "+result.Path+" --help")
	linuxPrint(out, "  免 FUSE：加 --appimage-extract-and-run")
	return 0
}

func runLinuxInspect(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseLinuxCLI(args, nil, nil)
	if err != nil {
		return linuxUsageError(out, "linux_package inspect", err.Error())
	}
	if len(parsed.rest) != 1 {
		return linuxUsageError(out, "linux_package inspect", "需要一个位置参数：.deb 路径")
	}
	payload, inspectErr := deps.InspectDeb(parsed.rest[0])
	if inspectErr != nil {
		fmt.Fprintln(out, "✗ "+inspectErr.Error())
		return 1
	}
	if !linuxPyTruthy(linuxMustGet(payload, "exists")) {
		linuxPrint(out, "x 找不到 "+parsed.rest[0])
		return 1
	}
	control := linuxPyText(linuxMustGet(payload, "control"))
	linuxPrint(out, strings.TrimSpace(control))
	files := pyjson.AsList(linuxMustGet(payload, "files"))
	linuxPrint(out, "\n文件数："+fmt.Sprintf("%d", len(files)))
	limit := 12
	if len(files) < limit {
		limit = len(files)
	}
	for _, line := range files[:limit] {
		linuxPrint(out, "  "+linuxPyText(line))
	}
	return 0
}

// ── 包内最小 argparse 替身 ───────────────────────────────────────────────────

type linuxCLI struct {
	values map[string]string
	flags  map[string]bool
	rest   []string
}

func parseLinuxCLI(args []string, valueFlags []string, boolFlags []string) (*linuxCLI, error) {
	wants := make(map[string]bool, len(valueFlags))
	for _, name := range valueFlags {
		wants[name] = true
	}
	switches := make(map[string]bool, len(boolFlags))
	for _, name := range boolFlags {
		switches[name] = true
	}
	parsed := &linuxCLI{values: map[string]string{}, flags: map[string]bool{}}
	for index := 0; index < len(args); index++ {
		token := args[index]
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
			if index+1 >= len(args) {
				return nil, fmt.Errorf("%s 需要一个值", name)
			}
			index++
			parsed.values[name] = args[index]
		default:
			return nil, fmt.Errorf("未知参数：%s", name)
		}
	}
	return parsed, nil
}

func (c *linuxCLI) or(name string, fallback string) string {
	if value, present := c.values[name]; present {
		return value
	}
	return fallback
}

func (c *linuxCLI) flag(name string) bool { return c.flags[name] }

// ── 打印与取值小工具 ─────────────────────────────────────────────────────────

func linuxPrint(out io.Writer, text string) { fmt.Fprintln(out, text) }

// linuxUsageError 对应 argparse 的"用法错误 + 退出码 2"。
func linuxUsageError(out io.Writer, command string, message string) int {
	fmt.Fprintln(out, "用法错误（"+command+"）："+message)
	return 2
}

func formatFloatFixed(value float64, digits int) string {
	return strconv.FormatFloat(value, 'f', digits, 64)
}

func linuxMustGet(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

func linuxPyText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}

func linuxPyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	}
	return true
}
