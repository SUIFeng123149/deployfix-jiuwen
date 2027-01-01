package hostpath

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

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

func IsAbs(path string) bool { return filepath.IsAbs(path) }

func AsPosix(path string) string {
	return strings.ReplaceAll(Str(path), `\`, "/")
}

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

func ParentsContain(path string, root string) bool {
	want := Str(root)
	for _, parent := range Parents(path) {
		if Equal(parent, want) {
			return true
		}
	}
	return false
}

func Equal(left string, right string) bool {
	if IsWindows() {
		return strings.EqualFold(left, right)
	}
	return left == right
}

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

func Join(base string, names ...string) string {
	parts := append([]string{base}, names...)
	return Str(filepath.Join(parts...))
}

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

func Absolute(base string, path string) string {
	if IsAbs(path) {
		return Str(path)
	}
	return Concat(base, path)
}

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

func ExpandUser(path string, home string) string {
	if path == "~" {
		return Str(home)
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return Str(home + path[1:])
	}
	return Str(path)
}
