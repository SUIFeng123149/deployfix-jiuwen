package win

import (
	"fmt"
	"io"
	"strings"
)

// ── `python -m deployfix.win_installer` 的命令体 ─────────────────────────────
//
// 参考实现：`deployfix/win_installer.py::main`（argparse，两个子命令
// `build` / `manifest`）。这里落的是**进程入口那一层**：参数解析、文案、退出码
// 逐条对齐；真正的动作仍走 `WingetManifests` / `ValidateManifest`
// （判据冻在 `acceptance/45` 的 ③ 段与 `acceptance/49` 的 ⑤ 段）。
//
// # 两个子命令的落点**不对称，是有意的**
//
//   - `manifest` —— 正文面早就迁完了（`packaging.go` 的 `WingetManifests` /
//     `ValidateManifest`），本层只把 argparse 那张表与 `safe_print` 的输出形状接上。
//   - `build` —— 参考实现这一步是 `build_setup`（起 PyInstaller、拷交付物、印 `steps`）。
//     Go 版**没有也不需要**打包器（`NotNeededModules` 逐条写了为什么），构建编排归
//     `internal/packaging`（`_scratch/build_setup_release.sh` 那条链）。
//     ⇒ 本层**响亮回未迁移**（`NotMigratedFor("win_installer.build_setup")`），
//     **绝不静默成功** —— `win_installer.main` 这条登记正是靠"两个子命令都有真落点"
//     才敢从 `NotMigratedModules` 销账（见 `notmigrated.go` 的销账口径）。
//
// ⚠ **有意差异（与 `internal/release` / `internal/install` / `internal/install/linux`
// 同一条口径）**：包内最小 argparse 替身只覆盖 `--flag value` / `--flag=value` /
// store_true / 位置参数；**故意不做** argparse 的前缀缩写匹配（`--vers` 能匹配
// `--version`）—— 做了就是"抄了一半的语义"，比不做更危险。
//
// `harden_streams()` / `safe_print()` 不在本层：安全打印由调用方（`src/cmd/`）
// 经 `internal/ui` 注入的 `io.Writer` 提供（见 `internal/ui/safewriter.go`）。
//
// # 闸门（本层的锁，**入口不补缺省**）
//
// `manifest` 落三份 YAML 走 `deps.FS.WriteText`（写盘闸门
// `DEPLOYFIX_INSTALL_ALLOW_WRITE=1`）；`--validate` 起 `winget` 走 `deps.Run`
// （子进程闸门 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1`）。
// `src/cmd/deployfix-win-installer` 是**构建机工具**，照 `cmd/deployfix-release`
// 的口径**不补闸门缺省**：自动化必须自己显式开。

// RunMain 复刻 `win_installer.main(argv)`：`build` / `manifest` 两个子命令。
//
// 返回进程退出码（与 argparse 那一版一致：成功 `0`、`manifest --validate` 没过 `1`、
// 参数不对 `2`；`build` 在 Go 侧是**未迁移**，也回 `1`）。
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

// runWinInstallerBuild 是 `build` 的**参数面**（argparse 那张表照抄）+ **响亮的未迁移出口**。
//
// 为什么参数面还要照抄：参考实现里 argparse 在 `build_setup` **之前**跑完，
// 于是 `build`（少位置参数）回 `2` 而不是 `1`。把"参数错"和"这一步没做"混成一个码，
// 自动化就分不出"我敲错了"和"这个版本还没做"。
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

// runWinInstallerManifest 复刻 `win_installer.py` 的 `manifest` 分支。
//
// 文案逐字对齐：先**逐条**印 `  {kind}: {path}`（顺序 = `WingetManifests` 返回的
// 保序对象：version → installer → locale），`--validate` 时再印一行
// `✓ …` / `✗ …`（只印校验输出的**最后一行** —— winget 的正文很长，参考实现也是这么截的）。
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
	// `--out` 的空串口径留给 `WingetManifests`（缺省 `dist/artifacts/winget`）——
	// 这里不再写第二份缺省，否则两处会各自漂移。
	outDir := parsed.or("--out", "")
	// `--silent-switch`（v0.56.184）：正式交付的 Windows 安装器换成 Inno Setup 的向导壳之后，
	// winget 那三处开关必须是 Inno 的 `/VERYSILENT` —— 内层自研 exe 认的是 `/S`，而 Inno **不认**
	// `/S`（它只认 `/SILENT` / `/VERYSILENT`），照抄 `/S` 会让 `winget install --silent` 弹出向导。
	// 缺省仍是 `/S`（`ARPSilentSwitch`）：不给这个参数时生成出来的清单逐字节不变。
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
	// 参考实现校验的是 `args.out`（**已过 argparse 缺省**的那一份），不是空串。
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

// winPrint 往流出写一行（`safe_print` 在这一层的对位）。
//
// **一处如实登记的缺口**：符号降级与 `harden_streams()` 住在 `internal/cli` /
// `internal/ui`，接线时那两件事由 `src/cmd/` 注入的 `ui.SafeWriter` 做
// （见 `internal/ui/safewriter.go` 与 `NotNeededModules` 里 `harden_streams` 那条）。
func winPrint(out io.Writer, text string) { fmt.Fprintln(out, text) }

// lastLineOf 复刻参考实现的 `output.strip().splitlines()[-1]`。
//
// 空文本回空串（Python 那一版在这里会 `IndexError` —— 那是崩溃不是契约，
// 而 `ValidateManifest` 在"没有 winget"与"起不来"两条路上都会回空输出，所以必须挡住）。
func lastLineOf(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	return strings.TrimRight(lines[len(lines)-1], "\r")
}
