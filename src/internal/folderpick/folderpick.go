package folderpick

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
const InjectionPointCount = 4

const DefaultTimeout = 300

const DetailCap = 200

type PickUnavailable struct {
	Detail string
}

func (e *PickUnavailable) Error() string { return e.Detail }

// IsPickUnavailable 认出"本机没有可用的图形界面"这一类（`Main` 的退出码 2 靠它）。
func IsPickUnavailable(err error) bool {
	var target *PickUnavailable
	return errors.As(err, &target)
}

type Deps struct {
	GOOS string
	// SelfExe 自己这个可执行文件的路径（`sys.executable` 的对位；`PickerCommand` 用它拼 argv）。
	SelfExe func() string
	// LookPath 找 PATH 上的可执行文件（`shutil.which` 的对位）。
	LookPath func(name string) (string, bool)
	Run      func(argv []string, opts proc.Options) (*proc.Result, error)
}

func System() Deps {
	return Deps{
		GOOS:     runtime.GOOS,
		SelfExe:  osExecutable,
		LookPath: lookPath,
		Run:      proc.RunText,
	}.Require()
}

func (d Deps) Require() Deps {
	missing := []string{}
	if d.GOOS == "" {
		missing = append(missing, "GOOS")
	}
	if d.SelfExe == nil {
		missing = append(missing, "SelfExe")
	}
	if d.LookPath == nil {
		missing = append(missing, "LookPath")
	}
	if d.Run == nil {
		missing = append(missing, "Run")
	}
	if len(missing) > 0 {
		panic("folderpick: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 GOOS 会去起别的平台的选择器、缺 SelfExe 就拼不出 `pick-folder` 的 argv、" +
			"缺 LookPath 永远找不到选择器、缺 Run 连子进程这一条原语都没有）")
	}
	return d
}

func (d Deps) goos() string {
	if d.GOOS != "" {
		return d.GOOS
	}
	return runtime.GOOS
}

func (d Deps) selfExe() string {
	if d.SelfExe != nil {
		return d.SelfExe()
	}
	return osExecutable()
}

func (d Deps) lookPath(name string) (string, bool) {
	if d.LookPath != nil {
		return d.LookPath(name)
	}
	return lookPath(name)
}

func (d Deps) run(argv []string, opts proc.Options) (*proc.Result, error) {
	if d.Run != nil {
		return d.Run(argv, opts)
	}
	return proc.RunText(argv, opts)
}

// ── `pick` 的注入面（"平台选择器"这一档）────────────────────────────────────

func (d Deps) Pick(initial string) (string, error) {
	d = d.Require()
	argv, ok := d.pickerArgv(initial)
	if !ok {
		return "", &PickUnavailable{Detail: "本机没有可用的图形界面（GoUnavailable: 这台机器上" +
			"没有可用的目录选择器 —— Windows 需要 powershell、Linux 需要 zenity 或 kdialog、" +
			"macOS 需要 osascript）"}
	}
	res, err := d.run(argv, proc.Options{Timeout: time.Duration(DefaultTimeout) * time.Second})
	if err != nil {
		return "", &PickUnavailable{Detail: fmt.Sprintf("打不开图形界面（%s: %v）",
			pyTypeName(err), err)}
	}
	if res == nil {
		return "", &PickUnavailable{Detail: "打不开图形界面（GoUnavailable: 选择器没有返回任何结果）"}
	}
	return strings.TrimRight(res.Stdout, "\r\n"), nil
}

// pickerArgv 找一个可用的平台选择器并给出它的 argv（`("", false)` = 这台机器上弹不出来）。
func (d Deps) pickerArgv(initial string) ([]string, bool) {
	switch d.goos() {
	case "windows":
		if _, ok := d.lookPath("powershell.exe"); !ok {
			return nil, false
		}
		return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-STA",
			"-Command", windowsPickerScript(initial)}, true
	case "darwin":
		if _, ok := d.lookPath("osascript"); !ok {
			return nil, false
		}
		script := `POSIX path of (choose folder with prompt "选择部署目录"`
		if initial != "" {
			script += ` default location POSIX file ` + osascriptQuote(initial)
		}
		return []string{"osascript", "-e", script + ")"}, true
	default:
		if exe, ok := d.lookPath("zenity"); ok {
			argv := []string{exe, "--file-selection", "--directory", "--title=选择部署目录"}
			if initial != "" {
				argv = append(argv, "--filename="+withTrailingSeparator(initial))
			}
			return argv, true
		}
		if exe, ok := d.lookPath("kdialog"); ok {
			target := initial
			if target == "" {
				target = "."
			}
			return []string{exe, "--getexistingdirectory", target}, true
		}
		return nil, false
	}
}

func windowsPickerScript(initial string) string {
	lines := []string{
		"Add-Type -AssemblyName System.Windows.Forms | Out-Null",
		"$d = New-Object System.Windows.Forms.FolderBrowserDialog",
		`$d.Description = '选择部署目录'`,
		"$d.ShowNewFolderButton = $true",
	}
	if initial != "" {
		lines = append(lines, "$d.SelectedPath = "+powershellQuote(initial))
	}
	lines = append(lines,
		"if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) "+
			"{ [Console]::Out.Write($d.SelectedPath) }")
	return strings.Join(lines, "; ")
}

func withTrailingSeparator(path string) string {
	if strings.HasSuffix(path, "/") {
		return path
	}
	return path + "/"
}

// osascriptQuote / powershellQuote：把路径嵌进脚本字面量（AppleScript 用双引号、PowerShell 用单引号）。
func osascriptQuote(text string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), `"`, `\"`) + `"`
}

func powershellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// ── `picker_command` / `choose_folder` / `main` ─────────────────────────────

func (d Deps) PickerCommand(initial string) []string {
	return []string{d.selfExe(), "pick-folder", initial}
}

func (d Deps) ChooseFolder(initial string, timeoutSeconds int) *pyjson.Object {
	d = d.Require()
	if timeoutSeconds <= 0 {
		timeoutSeconds = DefaultTimeout
	}
	argv := d.PickerCommand(initial)
	res, err := d.run(argv, proc.Options{
		Timeout: time.Duration(timeoutSeconds) * time.Second})
	switch {
	case errors.Is(err, proc.ErrTimeout):
		return failedFolder("选择器超过 " + strconv.Itoa(timeoutSeconds) +
			"s 没返回（已放弃等待，可手动输入路径）")
	case err != nil:
		return failedFolder("起不了目录选择器：" + pyTypeName(err) + ": " + err.Error() +
			"（请手动输入路径）")
	}
	stdout, stderr, returnCode := "", "", -1
	if res != nil {
		stdout, stderr, returnCode = res.Stdout, res.Stderr, res.ReturnCode
	}
	lines := []string{}
	for _, line := range pytext.SplitLines(strings.Trim(stdout, " \t\r\n\v\f")) {
		if strings.HasPrefix(strings.TrimSpace(line), "{") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		detail := strings.TrimSpace(stdout + stderr)
		if detail != "" {
			detail = pytext.TruncateRunes(detail, DetailCap)
		} else {
			detail = "无输出"
		}
		return failedFolder("选择器没有返回结果（退出码 " + strconv.Itoa(returnCode) + "）：" +
			detail + "（请手动输入路径）")
	}
	decoded, err := pyjson.Decode([]byte(lines[len(lines)-1]))
	if err != nil {
		return failedFolder("选择器返回的内容看不懂（请手动输入路径）")
	}
	table, ok := decoded.(*pyjson.Object)
	if !ok {
		return failedFolder("选择器返回的内容看不懂（请手动输入路径）")
	}
	if value, present := table.Get("error"); present && pyTruthy(value) {
		return failedFolder("这台机器弹不出目录选择器：" + pyStr(value) + "（请手动输入路径）")
	}
	path, present := table.Get("path")
	cancelled := !present || !pyTruthy(path)
	if value, hasCancelled := table.Get("cancelled"); hasCancelled && pyTruthy(value) {
		cancelled = true
	}
	if cancelled {
		return pyjson.NewObjectFrom(
			pyjson.F("ok", false), pyjson.F("cancelled", true),
			pyjson.F("message", "已取消选择"))
	}
	return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("path", pyStr(path)))
}

func failedFolder(message string) *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("ok", false), pyjson.F("message", message))
}

func (d Deps) Main(args []string, out io.Writer) int {
	d = d.Require()
	initial := ""
	if len(args) > 0 {
		initial = args[0]
	}
	chosen, err := d.Pick(initial)
	switch {
	case IsPickUnavailable(err):
		_, _ = io.WriteString(out, encodeLine(pyjson.NewObjectFrom(
			pyjson.F("error", err.Error()))))
		return 2
	case err != nil:
		_, _ = io.WriteString(out, encodeLine(pyjson.NewObjectFrom(
			pyjson.F("error", pyTypeName(err)+": "+err.Error()))))
		return 3
	}
	if chosen != "" {
		_, _ = io.WriteString(out, encodeLine(pyjson.NewObjectFrom(
			pyjson.F("path", chosen))))
		return 0
	}
	_, _ = io.WriteString(out, encodeLine(pyjson.NewObjectFrom(
		pyjson.F("cancelled", true))))
	return 0
}

func encodeLine(payload any) string {
	text, err := pyjson.Serialize(payload)
	if err != nil {
		return `{"error": "` + err.Error() + `"}` + "\n"
	}
	return text + "\n"
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func pyTypeName(err error) string {
	var named interface{ PyTypeName() string }
	if errors.As(err, &named) {
		return named.PyTypeName()
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "FileNotFoundError"
	case errors.Is(err, fs.ErrPermission):
		return "PermissionError"
	case errors.Is(err, proc.ErrTimeout):
		return "TimeoutExpired"
	}
	return "OSError"
}

func pyTruthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		number, err := strconv.ParseFloat(item.String(), 64)
		return err == nil && number != 0
	case *pyjson.Object:
		return len(item.Fields()) > 0
	case []any:
		return len(item) > 0
	}
	return true
}

func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case bool:
		if item {
			return "True"
		}
		return "False"
	case string:
		return item
	case json.Number:
		return item.String()
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatRepr(item)
	case *pyjson.Object:
		text, err := pyjson.Serialize(item)
		if err != nil {
			return ""
		}
		return text
	case []any:
		text, err := pyjson.Serialize(item)
		if err != nil {
			return ""
		}
		return text
	}
	return fmt.Sprint(value)
}
