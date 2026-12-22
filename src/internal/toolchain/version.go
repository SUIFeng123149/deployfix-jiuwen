package toolchain

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pytext"
)

// 版本解析与"探版本" —— `parse_version` / `version_ok` / `_strip_ansi` / `_probe_version` /
// `host_tool` / `installed_tool`。

// ansiRe 是 TTY 下的颜色码（`mvn -v` 会输出 `Apache Maven \x1b[1m3.6.3\x1b[m`）。
//
// 与 Python 的 `re.compile(r"\x1b\[[0-9;]*[A-Za-z]")` 逐字一致（RE2 支持这一条）。
var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// digitRe 取"数字段"。
//
// **登记在案的差异**：Python 的 `\d` 在 str 模式下含 **Unicode** 十进制数字（`\p{Nd}`），
// Go 这边只认 ASCII 的 `[0-9]`。版本号里不可能出现非 ASCII 数字（真表 + 真机都不可见），
// 而"认出非 ASCII 数字再靠 `strconv.Atoi` 失败"会静默给出 0 —— 那才是更糟的形状。
var digitRe = regexp.MustCompile(`[0-9]+`)

// StripANSI 去掉 ANSI 颜色码（`_strip_ansi`）。
func StripANSI(text string) string { return ansiRe.ReplaceAllString(text, "") }

// ParseVersion 复刻 `parse_version(text)`：取**前三个**数字段；一个都没有 → 空。
//
// `"3.9.9"` → `[3,9,9]`；`"abc"` → `[]`；`"go1.23.4.windows-amd64"` → `[1,23,4]`。
// 注意 `"0.0.0"` 给的是 `[0,0,0]`（**非空**，真值判定为真）。
func ParseVersion(text *string) []int {
	if text == nil || *text == "" {
		return []int{}
	}
	matches := digitRe.FindAllString(*text, -1)
	out := make([]int, 0, 3)
	for _, match := range matches {
		if len(out) == 3 {
			break
		}
		number, err := strconv.Atoi(match)
		if err != nil {
			continue
		}
		out = append(out, number)
	}
	return out
}

// VersionOK 复刻 `version_ok(version, minimum)`：版本是否 ≥ minimum。
//
// 两条放行口径（都是"宁可放行也不误判"）：
//   - `minimum` 为空 → 不限制；
//   - **版本解析不出来** → 按满足处理（例如 `which` 到但版本输出认不出的那种形态）。
func VersionOK(version *string, minimum string) bool {
	if minimum == "" {
		return true
	}
	have := ParseVersion(version)
	if len(have) == 0 {
		return true
	}
	return tupleGE(have, ParseVersion(&minimum))
}

// tupleGE 复刻 Python 的元组比较（前缀短的那个更小）。
func tupleGE(have []int, need []int) bool {
	for index := 0; index < len(have) && index < len(need); index++ {
		if have[index] != need[index] {
			return have[index] > need[index]
		}
	}
	return len(have) >= len(need)
}

// decodeUTF8Replace 复刻 `bytes.decode("utf-8", "replace")` 的**粒度**：
// **每一个非法字节一个 U+FFFD**（不是 `strings.ToValidUTF8` 那种"一段一个"）。
func decodeUTF8Replace(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	text := string(raw)
	var builder strings.Builder
	builder.Grow(len(text))
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		if r == utf8.RuneError && size <= 1 {
			builder.WriteRune(utf8.RuneError)
			text = text[1:]
			continue
		}
		builder.WriteString(text[:size])
		text = text[size:]
	}
	return builder.String()
}

// ProbeVersion 复刻 `_probe_version(spec, exe=None)`：跑一条探版本命令并从输出里取版本号。
//
// 三处**短路**（金标都钉着）：
//
//  1. `exe` 非空时它**覆盖 argv[0]**（`if exe:` —— 空串不算，与 Python 的真值判定一致）；
//  2. `which(argv[0])` 与 `Path(argv[0]).is_file()` **都不成立就不起子进程**（返回 nil）；
//  3. 起不来（`OSError`）/ 超时 → nil（**只吞这两类**：参考实现里其它异常会冒泡）。
//
// 输出按 `stdout + stderr` 拼接后解码，再 `_strip_ansi`，最后 `re.search(version_re)` 取**第 1 组**。
// 注意**不做 strip**：`match.group(1)` 原样返回（金标 `probe_capture_group_not_stripped`）。
//
// **登记在案的差异**：`version_re` 没有捕获组、或第 1 组没参与匹配时，Python 的
// `match.group(1)` 会抛 `IndexError` / `AttributeError`（**冒泡**出 `_probe_version`）；
// 这里退回"整体匹配"（无组）或空串。真表里每条 `version_re` 都有第 1 组，故未进金标。
func ProbeVersion(deps Deps, spec *Spec, exe *string) *string {
	argv := append([]string{}, spec.Probe...)
	if len(argv) == 0 {
		argv = []string{spec.Executable, "--version"}
	}
	if exe != nil && *exe != "" {
		argv[0] = *exe
	}
	if deps.Which(argv[0]) == "" && !deps.FS.IsFile(argv[0]) {
		return nil
	}
	stdout, stderr, err := deps.Runner(argv, ProbeTimeoutS)
	if err != nil {
		return nil // OSError / TimeoutExpired —— 一律按"没探到"
	}
	text := StripANSI(decodeUTF8Replace(stdout) + decodeUTF8Replace(stderr))
	re, err := regexp.Compile(spec.VersionRe)
	if err != nil { // Python 的 `re.error` 会冒泡；这里按"认不出来"处理（登记在案）
		return nil
	}
	match := re.FindStringSubmatch(text)
	if match == nil {
		return nil
	}
	if len(match) > 1 {
		return &match[1]
	}
	return &match[0]
}

// HostProbe 是 `host_tool(spec)` 的返回形状：`(exe, version)`，两条都可能"没有"。
type HostProbe struct {
	// Exe = `shutil.which(spec.executable)`（空 = `None`）。
	Exe *string
	// Version = 探到的版本（nil = 没探到 / 探测失败 / 闸门关着）。
	Version *string
}

// HostTool 复刻 `host_tool(spec)`：本机 PATH 上的可执行文件与版本（未装 → 两个 nil）。
//
// `which` 找不到就**不探版本**（一次子进程都不起）—— 这是最要紧的一条短路。
func HostTool(deps Deps, spec *Spec) HostProbe {
	exe := deps.Which(spec.Executable)
	if exe == "" {
		return HostProbe{}
	}
	return HostProbe{Exe: &exe, Version: ProbeVersion(deps, spec, &exe)}
}

// InstalledTool 复刻 `installed_tool(spec, config)`：用户级安装目录（**已解包且可执行才认**）。
//
// 判据是 `<tools_dir>/<key>-<version>/<bin>/<executable>` **存在**（`bin = ""` 时就是安装根）——
// 目录在、可执行文件不在，一律不算装过。
func InstalledTool(deps Deps, spec *Spec, config map[string]any) *string {
	base := InstallDir(deps, spec, config)
	if deps.FS.Exists(PosixJoin(base, spec.Bin, spec.Executable)) {
		return &base
	}
	return nil
}

// PosixJoin 拼路径并走 `PurePosixPath` 的词法归一（空名字自动被吃掉：`bin = ""` 就用安装根）。
//
// 第一个分量走 `PosixPathNormalize`（`Path(x)` 的语义），后续分量走 `PosixPathJoin`
// （`Path(x) / name`）—— 别从空串起步：那会给相对路径**加一根前导斜杠**。
func PosixJoin(parts ...string) string {
	if len(parts) == 0 {
		return ""
	}
	out := pytext.PosixPathNormalize(parts[0])
	for _, part := range parts[1:] {
		out = pytext.PosixPathJoin(out, part)
	}
	return out
}
