package win

import (
	"fmt"
	"io"
	"strings"
)

func RunMain(deps Deps, args []string, out io.Writer) int {
	if len(args) == 0 {
		return winUsageError(out, "win_installer", "需要子命令：build / manifest")
	}
	switch args[0] {
	case "build":
		return runWinInstallerBuild(args[1:], out)
	case "manifest":
		return runWinInstallerManifest(deps, args[1:], out)
	}
	return winUsageError(out, "win_installer", "未知子命令："+args[0])
}

func runWinInstallerBuild(args []string, out io.Writer) int {
	parsed, err := parseWinCLI(args,
		[]string{"--out", "--version", "--icon"}, []string{"--json"})
	if err != nil {
		return winUsageError(out, "win_installer build", err.Error())
	}
	if len(parsed.rest) != 1 {
		return winUsageError(out, "win_installer build", "需要一个位置参数：产物 zip")
	}
	fmt.Fprintln(out, "✗ "+NotMigratedFor("win_installer.build_setup").Error())
	return 1
}

func runWinInstallerManifest(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseWinCLI(args,
		[]string{"--version", "--url", "--out", "--silent-switch"}, []string{"--validate"})
	if err != nil {
		return winUsageError(out, "win_installer manifest", err.Error())
	}
	if len(parsed.rest) != 1 {
		return winUsageError(out, "win_installer manifest", "需要一个位置参数：一键安装器")
	}
	version, hasVersion := parsed.value("--version")
	if !hasVersion {
		return winUsageError(out, "win_installer manifest", "缺少必填参数 --version")
	}
	url, hasURL := parsed.value("--url")
	if !hasURL {
		return winUsageError(out, "win_installer manifest", "缺少必填参数 --url")
	}
	outDir := parsed.or("--out", "")
	silentSwitch := parsed.or("--silent-switch", "")
	files, manifestErr := WingetManifests(deps, WingetOptions{
		SetupExe: parsed.rest[0], Version: version, URL: url, OutDir: outDir,
		SilentSwitch: silentSwitch})
	if manifestErr != nil {
		fmt.Fprintln(out, "✗ "+manifestErr.Error())
		return 1
	}
	for _, field := range files.Fields() {
		path, _ := field.Value.(string)
		winPrint(out, "  "+field.Key+": "+path)
	}
	if !parsed.flag("--validate") {
		return 0
	}
	directory := outDir
	if directory == "" {
		directory = "dist/artifacts/winget"
	}
	ok, output := ValidateManifest(deps, directory, "")
	prefix := "✗ "
	if ok {
		prefix = "✓ "
	}
	winPrint(out, prefix+lastLineOf(output))
	if ok {
		return 0
	}
	return 1
}

// ── 最小的 argparse 替身（与 `internal/release` / `internal/install` 那一份同形；各包各持一份）──
type winCLI struct {
	values map[string]string
	flags  map[string]bool
	rest   []string
}

func parseWinCLI(args []string, valueFlags []string, boolFlags []string) (*winCLI, error) {
	wants := map[string]bool{}
	for _, name := range valueFlags {
		wants[name] = true
	}
	switches := map[string]bool{}
	for _, name := range boolFlags {
		switches[name] = true
	}
	parsed := &winCLI{values: map[string]string{}, flags: map[string]bool{}}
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

func (c *winCLI) value(name string) (string, bool) {
	value, present := c.values[name]
	return value, present
}

func (c *winCLI) or(name, fallback string) string {
	if value, present := c.values[name]; present {
		return value
	}
	return fallback
}

func (c *winCLI) flag(name string) bool { return c.flags[name] }

// winUsageError 是"参数不对"的统一出口（argparse 也是退出码 2）。
func winUsageError(out io.Writer, command string, message string) int {
	fmt.Fprintln(out, "用法错误（"+command+"）："+message)
	return 2
}

func winPrint(out io.Writer, text string) { fmt.Fprintln(out, text) }

func lastLineOf(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	return strings.TrimRight(lines[len(lines)-1], "\r")
}
