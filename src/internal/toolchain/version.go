package toolchain

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pytext"
)

// ansiRe 是 TTY 下的颜色码（`mvn -v` 会输出 `Apache Maven \x1b[1m3.6.3\x1b[m`）。
//
// 与 Python 的 `re.compile(r"\x1b\[[0-9;]*[A-Za-z]")` 逐字一致（RE2 支持这一条）。
var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

var digitRe = regexp.MustCompile(`[0-9]+`)

// StripANSI 去掉 ANSI 颜色码（`_strip_ansi`）。
func StripANSI(text string) string { return ansiRe.ReplaceAllString(text, "") }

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

func tupleGE(have []int, need []int) bool {
	for index := 0; index < len(have) && index < len(need); index++ {
		if have[index] != need[index] {
			return have[index] > need[index]
		}
	}
	return len(have) >= len(need)
}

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
		return nil
	}
	text := StripANSI(decodeUTF8Replace(stdout) + decodeUTF8Replace(stderr))
	re, err := regexp.Compile(spec.VersionRe)
	if err != nil {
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

func HostTool(deps Deps, spec *Spec) HostProbe {
	exe := deps.Which(spec.Executable)
	if exe == "" {
		return HostProbe{}
	}
	return HostProbe{Exe: &exe, Version: ProbeVersion(deps, spec, &exe)}
}

func InstalledTool(deps Deps, spec *Spec, config map[string]any) *string {
	base := InstallDir(deps, spec, config)
	if deps.FS.Exists(PosixJoin(base, spec.Bin, spec.Executable)) {
		return &base
	}
	return nil
}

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
