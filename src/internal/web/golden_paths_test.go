package web_test

// Golden path masking for Windows. DeepSeek and DeployFix execute on the
// native Windows build, but webapi/ask fixtures are recorded from pathlib
// on POSIX. Masking only JSON string leaves preserves the exact response key
// order while allowing Windows' equivalent lexical spelling.

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

func maskPaths(text string) string {
	home := strings.ReplaceAll(realHome(), `\`, "/")
	golden := strings.ReplaceAll(goldenHome(), `\`, "/")
	if hostpath.IsWindows() {
		text = strings.ReplaceAll(text, `\\`, "/")
		text = strings.ReplaceAll(text, `\/`, "/")
		text = strings.ReplaceAll(text, `\`, "/")
	}
	pairs := []string{home, golden}
	sort.Slice(pairs, func(i, j int) bool { return len(pairs[i]) > len(pairs[j]) })
	for _, needle := range pairs {
		if needle != "" {
			text = strings.ReplaceAll(text, needle, "<HOME>")
		}
	}
	if hostpath.IsWindows() {
		text = strings.ReplaceAll(text, `D:/`, "/")
		text = strings.ReplaceAll(text, `D:\`, "/")
		text = strings.ReplaceAll(text, `C:/`, "/")
		text = strings.ReplaceAll(text, `C:\`, "/")
	}
	if runtime.GOOS != "windows" {
		text = strings.ReplaceAll(text,
			`D:\deployfix-jiuwen\src`, "/deployfix-jiuwen/src")
	}
	return text
}

func maskGoldenValue(value any) string {
	return maskPaths(pyjson.CanonicalString(pyjsonValue(value)))
}

func windowsGoldenScalar(value any) any {
	switch item := value.(type) {
	case string:
		return strings.ReplaceAll(item, "<HOME>", strings.ReplaceAll(goldenHome(), `\`, "/"))
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, windowsGoldenScalar(field.Value))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(item))
		for key, entry := range item {
			out[key] = windowsGoldenScalar(entry)
		}
		return out
	case []any:
		out := make([]any, len(item))
		for index, entry := range item {
			out[index] = windowsGoldenScalar(entry)
		}
		return out
	case []string:
		out := make([]string, len(item))
		for index, entry := range item {
			out[index] = windowsGoldenScalar(entry).(string)
		}
		return out
	case fmt.Stringer:
		return item
	default:
		return value
	}
}

// goldenPath maps a fixture's POSIX fake filesystem into this workspace.
// Production path logic still receives the real native absolute path.
func goldenPath(text string) string {
	if !hostpath.IsWindows() {
		return text
	}
	if strings.HasPrefix(text, "/") {
		return `D:\` + strings.ReplaceAll(strings.TrimPrefix(text, "/"), "/", `\`)
	}
	if strings.HasPrefix(strings.ToLower(text), "d:/") {
		return strings.ReplaceAll(text, "/", `\`)
	}
	return text
}

// goldenPathFormatter applies fixture path normalization only to arguments that
// production has already converted to the native Windows spelling.
func goldenPathFormatter(value any) any {
	text, ok := value.(string)
	if !ok || !hostpath.IsWindows() {
		return value
	}
	return goldenFixturePath(text)
}

func goldenFixturePath(text string) string {
	if !hostpath.IsWindows() {
		return text
	}
	text = strings.NewReplacer(
		"test-home/proj", `test-home\proj`,
		"test-home/clone", `test-home\clone`,
		"test-home/workspace", `test-home\workspace`,
		"test-home/empty", `test-home\empty`,
		"test-home/notaproject", `test-home\notaproject`,
		"/proj/docker-compose.yml", `\proj\docker-compose.yml`,
		"/notaproject/notes.txt", `\notaproject\notes.txt`,
		"/clone/docker-compose.yml", `\clone\docker-compose.yml`,
		"/workspace/redis/docker-compose.yml", `\workspace\redis\docker-compose.yml`,
		"/proj2", `\proj2`,
		"/proj", `\proj`,
		"/clone", `\clone`,
		"/workspace/redis", `\workspace\redis`,
		"/workspace", `\workspace`,
		"/empty", `\empty`,
		"/notaproject", `\notaproject`,
		"/nope", `\nope`,
	).Replace(text)
	return strings.NewReplacer(
		`D:\deployfix-jiuwen\src\test-home/proj`, `D:\deployfix-jiuwen\src\test-home\proj`,
		`D:\deployfix-jiuwen\src\test-home/clone`, `D:\deployfix-jiuwen\src\test-home\clone`,
		`D:\deployfix-jiuwen\src\test-home/workspace`, `D:\deployfix-jiuwen\src\test-home\workspace`,
		`D:\deployfix-jiuwen\src\test-home/empty`, `D:\deployfix-jiuwen\src\test-home\empty`,
		`D:\deployfix-jiuwen\src\test-home/notaproject`, `D:\deployfix-jiuwen\src\test-home\notaproject`,
		`D:\deployfix-jiuwen\src\test-home\proj/`, `D:\deployfix-jiuwen\src\test-home\proj\`,
		`D:\deployfix-jiuwen\src\test-home\clone/`, `D:\deployfix-jiuwen\src\test-home\clone\`,
		`D:\deployfix-jiuwen\src\test-home\workspace/`, `D:\deployfix-jiuwen\src\test-home\workspace\`,
	).Replace(text)
}

func goldenPathAny(value any) any {
	switch item := value.(type) {
	case string:
		return goldenPath(item)
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(goldenPath(field.Key), goldenPathAny(field.Value))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(item))
		for key, entry := range item {
			out[goldenPath(key)] = goldenPathAny(entry)
		}
		return out
	case []any:
		out := make([]any, len(item))
		for index, entry := range item {
			out[index] = goldenPathAny(entry)
		}
		return out
	case []string:
		out := make([]string, len(item))
		for index, entry := range item {
			out[index] = goldenPath(entry)
		}
		return out
	case fmt.Stringer:
		return item
	default:
		return value
	}
}

func realHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func goldenHome() string {
	if hostpath.IsWindows() {
		return `D:\deployfix-jiuwen\src\test-home`
	}
	return "/home/tester"
}
