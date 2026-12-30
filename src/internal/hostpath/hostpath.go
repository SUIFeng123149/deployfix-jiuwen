// Package hostpath 是**宿主语义的 pathlib 代数**——全仓库的**唯一一份**。
//
// 为什么单独成包（docs §10.4 第 122 条）：`str(Path(p))` / `.name` / `.is_absolute()` /
// `.parents` / `.is_relative_to()` / `.relative_to()` / `PurePath.__eq__` 这一套在
// P2 第十七 / 第十八 / 第十九块里被**各写了一份**（`internal/intake` 的 `hostPathStr`、
// `internal/sandbox` 的 `hostpath.go`、`internal/packaging` 的 `cleanPath` 一族）。
// 三份的**口径差**（`..` 保不保留、双前导斜杠当不当 drive、Windows 上比不比大小写）
// 各自只被自己那一域的金标盯着 —— 那时没有收口是因为一改就要同时动三个域的金标。
// P2 第二十块（`internal/tools`）正要写**第四处**，所以按约定**先收口再写新代码**。
//
// 参考实现把字符串**构造成 `Path`** 再调方法，而 Go 的现成函数各有各的语义：
//
//	Path("")        → "."          （filepath.Clean("") == "."，但 filepath.Base("") == "."）
//	Path("a//b/")   → "a/b"
//	Path("a/../b")  → "a/../b"     （**`filepath.Clean` 会吃掉 `..` —— 那是改行为**）
//	Path("/").name  → ""           （filepath.Base("/") == "/"）
//	Path(".").name  → ""           （filepath.Base(".") == "."）
//
// **已知登记**：POSIX 下 `Path("//x")` 是 `//x`（双前导斜杠当 drive），这里给 `/x`。
package hostpath

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// HostOS 是当前宿主（`runtime.GOOS`；`PurePath` 的相等口径与分隔符都按它切）。
func HostOS() string { return runtime.GOOS }

// IsWindows 是"当前宿主是不是原生 Windows"。
func IsWindows() bool {
	if runtime.GOOS == "windows" && os.Getenv("DEPLOYFIX_HOSTPATH_POSIX_TEST") != "1" {
		return true
	}
	return false
}

// Separator 是当前宿主的路径分隔符（`os.sep`）。
func Separator() string { return string(filepath.Separator) }

// Str 复刻 `str(Path(p))` 的宿主词法归一。
//
// **登记在案**：POSIX 下 `Path("//x")` 是 `//x`（双前导斜杠当 drive），这里给 `/x`。
func Str(path string) string {
	if path == "" {
		return "."
	}
	if !IsWindows() {
		rooted := strings.HasPrefix(path, "/")
		parts := []string{}
		for _, part := range strings.FieldsFunc(path, func(r rune) bool {
			return r == '/'
		}) {
			if part == "." {
				continue
			}
			parts = append(parts, part)
		}
		out := strings.Join(parts, "/")
		if rooted {
			return "/" + out
		}
		if out == "" {
			return "."
		}
		return out
	}
	volume := filepath.VolumeName(path)
	rest := path[len(volume):]
	rooted := strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)
	slashStyle := !IsWindows() && strings.HasPrefix(rest, "/") &&
		!(IsAbs(path) && strings.ContainsAny(rest, `\`))
	parts := []string{}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool {
		return os.IsPathSeparator(uint8(r))
	}) {
		if part == "." {
			continue
		}
		parts = append(parts, part)
	}
	separator := string(filepath.Separator)
	if slashStyle {
		separator = "/"
	}
	out := volume
	if rooted {
		out += separator
	}
	out += strings.Join(parts, separator)
	if out == "" {
		return "."
	}
	return out
}

// Name 复刻 `Path(p).name`（**去掉 drive 与根之后的最后一个分量**）。
func Name(path string) string {
	normalized := Str(path)
	if normalized == "." {
		return ""
	}
	volume := filepath.VolumeName(normalized)
	rest := normalized[len(volume):]
	if rest == "" || rest == "/" || rest == `\` {
		return ""
	}
	base := filepath.Base(normalized)
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

// IsAbs 复刻 `Path(p).is_absolute()`。
func IsAbs(path string) bool { return filepath.IsAbs(path) }

// AsPosix 复刻 `Path(p).as_posix()`。
func AsPosix(path string) string {
	return strings.ReplaceAll(Str(path), `\`, "/")
}

// Parent 复刻 `Path(p).parent`（`Path(".").parent == Path(".")`、`Path("/").parent == Path("/")`）。
func Parent(path string) string {
	normalized := Str(path)
	if normalized == "." {
		return "."
	}
	if !IsWindows() {
		index := strings.LastIndex(normalized, "/")
		if index < 0 {
			return "."
		}
		if index == 0 {
			return "/"
		}
		return normalized[:index]
	}
	parent := filepath.Dir(normalized)
	if parent == normalized {
		return normalized
	}
	return Str(parent)
}

// Parents 复刻 `Path(p).parents`（**从直接父目录一直到根**）。
func Parents(path string) []string {
	out := []string{}
	current := Str(path)
	for {
		parent := Parent(current)
		if parent == current {
			break
		}
		out = append(out, parent)
		current = parent
	}
	return out
}

// ParentsContain 复刻 `project_root in Path(p).parents`。
func ParentsContain(path string, root string) bool {
	want := Str(root)
	for _, parent := range Parents(path) {
		if Equal(parent, want) {
			return true
		}
	}
	return false
}

// Equal 复刻 `PurePath.__eq__`（Windows 上**大小写不敏感**）。
func Equal(left string, right string) bool {
	if IsWindows() {
		return strings.EqualFold(left, right)
	}
	return left == right
}

// IsRelativeTo 复刻 `Path(p).is_relative_to(root)`（**纯词法**，不碰文件系统）。
func IsRelativeTo(path string, root string) bool {
	target, base := Str(path), Str(root)
	if Equal(target, base) {
		return true
	}
	if base == "." {
		return true
	}
	return strings.HasPrefix(target, strings.TrimRight(base, `/\`)+Separator())
}

// RelativeTo 复刻 `Path(p).relative_to(root)`。
func RelativeTo(path string, root string) string {
	target, base := Str(path), Str(root)
	if base == "." {
		return target
	}
	prefix := strings.TrimRight(base, `/\`) + Separator()
	if strings.HasPrefix(target, prefix) {
		return target[len(prefix):]
	}
	return target
}

// Join 复刻 `Path(base) / name / …`（**不做 `..` 消除**：先按宿主编，再走构造期归一）。
func Join(base string, names ...string) string {
	parts := append([]string{base}, names...)
	return Str(filepath.Join(parts...))
}

// Concat 复刻 `Path(base) / Path(part)` 的**纯拼接**语义（pathlib 的 `/` 运算符）。
//
// 与 `Join` 的区别：`filepath.Join` 会顺手 `Clean`（吃掉 `..`、去掉多余分隔符），
// 而 pathlib 的 `/` **只拼接**：`Path("/proj") / "../etc"` 仍是 `/proj/../etc`
// （要不要消 `..` 由后面的 `resolve()` 决定）。混用这两者就是改行为（§10.4 第 109 条）。
func Concat(base string, part string) string {
	if part == "" {
		return Str(base)
	}
	if IsAbs(part) {
		return Str(part)
	}
	head := Str(base)
	if head == "." {
		return Str(part)
	}
	separator := Separator()
	if strings.HasSuffix(head, separator) {
		return Str(head + part)
	}
	return Str(head + separator + part)
}

// Absolute 复刻 `Path(p.expanduser())` 之后那一半：把相对路径接到某个基上（纯词法）。
func Absolute(base string, path string) string {
	if IsAbs(path) {
		return Str(path)
	}
	return Concat(base, path)
}

// Resolve 复刻 `Path(p).resolve(strict=False)`：**词法**消掉 `.` 与 `..`（不碰文件系统）。
//
// 与 `Str` 的区别：`Str` 是**构造期**归一（`..` 原样保留），`resolve()` 会把它消掉
// —— 参考实现里两者都出现过，混用就是改行为（§10.4 第 109 条）。
func Resolve(path string) string {
	if path == "" {
		return "."
	}
	volume := filepath.VolumeName(path)
	rest := path[len(volume):]
	rooted := strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)
	slashStyle := !IsWindows() && strings.HasPrefix(rest, "/") &&
		!(IsAbs(path) && strings.ContainsAny(rest, `\`))
	stack := []string{}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool {
		return os.IsPathSeparator(uint8(r))
	}) {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(stack) > 0 && stack[len(stack)-1] != ".." {
				stack = stack[:len(stack)-1]
				continue
			}
			if rooted {
				continue
			}
			stack = append(stack, part)
		default:
			stack = append(stack, part)
		}
	}
	separator := string(filepath.Separator)
	if slashStyle {
		separator = "/"
	}
	out := volume
	if rooted {
		out += separator
	}
	out += strings.Join(stack, separator)
	if out == "" {
		return "."
	}
	return out
}

// ExpandUser 复刻 `Path(p).expanduser()`（`~` / `~/x` → home；其余原样）。
func ExpandUser(path string, home string) string {
	if path == "~" {
		return Str(home)
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return Str(home + path[1:])
	}
	return Str(path)
}
