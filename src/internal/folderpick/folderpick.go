// Package folderpick 是**系统目录选择器**的行为等价迁移（`src/deployfix/folder_pick.py`，124 行）。
//
// 用户报的（v0.56.43 原话）：「部署项目开头的部署地址只能手动输入，需要再额外做一个浏览按钮，
// 让用户使用系统自带的文件管理器进行选择」。
//
// # 为什么在引擎侧弹、而且单独起进程
//
// 界面既可能跑在客户端窗口里（pywebview），也可能直接在浏览器里打开（同一台机器）。
// 在**引擎侧**起一个**短命子进程**弹原生对话框，两种情况都能用；而 GUI 不该塞进引擎的
// HTTP 处理线程里（模态框会把引擎的手脚绑住）。所以契约是"短命子进程 + 一行 JSON 回传"：
//
//	python -m deployfix.folder_pick "D:\初始目录"   →   {"path": "D:\选中的目录"}
//	冻结产物： DeployFix.exe pick-folder "D:\初始目录"  →   同样的 JSON
//
// # 与参考实现的**一处有意差异**（逐条登记在 `docs/dev/go-architecture.md` 的小节里）
//
// Python 用 `tkinter.filedialog.askdirectory` **在引擎进程里**弹框（`pick`），只在
// `choose_folder` 里才改成起子进程。Go 没有 tkinter，于是：
//
//   - `PickerCommand` **只产出冻结产物的那一种 argv**（`[selfExe, "pick-folder", initial]`）——
//     参考实现的"源码态"那一种（`[python, "-m", "deployfix.folder_pick", …]`）在 Go 里没有对位物
//     （Go 引擎是单个二进制，"`-m` 不生效"这件事对它根本不存在）；
//   - `Pick` 换成起**平台自带的**选择器命令（Windows: PowerShell + WinForms；
//     macOS: `osascript`；Linux: `zenity` → `kdialog`），拿不到任何一个 → **响亮**抛
//     `PickUnavailable`（照抄参考实现的分支顺序：先"没有可用 GUI"、再"打不开图形界面"）；
//   - 参考实现的 `pick` 是**在进程内**弹框、`choose_folder` 才起子进程；Go 两条都走子进程
//     —— 差别只在"子进程是谁"，返回体与话术逐字对齐。
//
// # 闸门账（`go-lessons` 第 176 / 193 条：先数原语、再定闸门数）
//
// 本层原语只有一个：**起一个短命子进程**（`proc.RunText` —— `internal/proc` 是全树唯一的
// 子进程入口，容错解码 / 隐藏控制台 / 超时都在它那一层）。**本层新增 0 道闸门**：
// 参考实现里这道交互面本来就没有闸门，而"用户点的浏览按钮"与 `internal/deployed` 的
// `open-folder`（同一个 W4 动作面上的另一条，走 `proc.Start`、同样不挂闸门）是**同一档**
// 事情 —— 给一条用户主动点击的交互面凭空造一道 `DEPLOYFIX_*_ALLOW_*` 会让引擎在默认配置下
// 连"浏览…"都点不动，那不是防护，是一条假的"已防护"证据。
//
// # 六条纪律（照抄参考实现，一条都不许"顺手统一"）
//
//   - `Pick` 拿不到 GUI / 起不来 → **抛 `PickUnavailable`**（绝不返回空串假装"用户取消了"）；
//   - `Pick` **不猜路径**：用户取消就是 `""`；
//   - `ChooseFolder` 只解析**最后一行**以 `{` 开头的 JSON（tkinter 有时在 stdout 里夹警告）；
//   - 超时 / 起不来 / 没输出 / 看不懂 / 子进程报 `error` —— **五条各不相同**的话术，全部带
//     "（请手动输入路径）"这句出路；
//   - `Main` 的退出码：`PickUnavailable` → **2**、其它异常 → **3**、成功 → **0**；
//   - `Main` 的输出是**一行 JSON**（`json.dumps(..., ensure_ascii=False)` 的形状）。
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

// DefaultTimeout 是选择器的默认等待秒数（参考实现 `choose_folder(timeout=300)`）。
const DefaultTimeout = 300

// DetailCap 是"选择器没有返回结果"那条话术里细节文本的截断长度（参考实现 `[:200]`）。
const DetailCap = 200

// PickUnavailable 本机没有可用的图形目录选择器（参考实现 `PickUnavailable(RuntimeError)`）。
//
// **响亮**：调用方据此告诉用户"请手动输入"，绝不当成"用户取消了"（第 75 条）。
type PickUnavailable struct {
	Detail string
}

func (e *PickUnavailable) Error() string { return e.Detail }

// IsPickUnavailable 认出"本机没有可用的图形界面"这一类（`Main` 的退出码 2 靠它）。
func IsPickUnavailable(err error) bool {
	var target *PickUnavailable
	return errors.As(err, &target)
}

// Deps 是这一层的全部注入点（生产用 `System()`）。
//
// 四条都是"读机器"：平台标识、自己这个可执行文件在哪、PATH 上有没有某个选择器、以及
// "真起一个子进程"这条唯一的原语。
type Deps struct {
	// GOOS 平台标识（`runtime.GOOS`；**当输入**：金标在 Linux 上冻 Windows/macOS 的分支）。
	GOOS string
	// SelfExe 自己这个可执行文件的路径（`sys.executable` 的对位；`PickerCommand` 用它拼 argv）。
	SelfExe func() string
	// LookPath 找 PATH 上的可执行文件（`shutil.which` 的对位）。
	LookPath func(name string) (string, bool)
	// Run 起一个短命子进程并拿到**已解码**的输出（生产 = `proc.RunText`）。
	//
	// 返回的 error 只表示"这个进程起不来 / 超时"；非零退出码不是 error（与
	// `subprocess.run(check=False)` 同口径，调用方自己看 `ReturnCode`）。
	Run func(argv []string, opts proc.Options) (*proc.Result, error)
}

// System 生产用注入点。
//
// **自己调 `.Require()`**（第八批阶段 A / F 轨补上）：本包**没有别的地方**替它把关 ——
// `Pick` / `ChooseFolder` / `Main` 虽然各自开头都有 `d = d.Require()`，但那只在被调到的那一刻
// 才响；而"装配缺一块"最该在**装配的那一刻**就炸。此前这里不调 `Require()`，包内也没有任何
// 测试对 `System()` 的产物调 `Require()` ⇒ 实测**把 `LookPath` 整个丢掉之后 `go test` 全绿**
// （生产调用点 `internal/web/web.go` / `internal/cli/system.go` 直接用 `System()`，
// 漏接要等用户点"浏览…"才 panic）。守这一条的现在是两道：
//   - `internal/assemblyguard` 的结构面守卫 R1（AST：构造函数的**函数体里真的调了** Require）；
//   - `assembly_test.go` 的"逐项非 nil"真判据 + `drops` 行为判据。
func System() Deps {
	return Deps{
		GOOS:     runtime.GOOS,
		SelfExe:  osExecutable,
		LookPath: lookPath,
		Run:      proc.RunText,
	}.Require()
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 / 80 条）。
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

// Pick 弹系统目录选择器；返回选中的路径（用户取消 → `""`）。
//
// 只做一件事：把系统自带的对话框交给用户。**不猜路径** —— 取消就是取消；
// 拿不到 GUI 就抛 `PickUnavailable`（调用方去说人话）。
//
// 分支顺序照抄参考实现：① 找不到可用的选择器 → "本机没有可用的图形界面（…）"；
// ② 起不来（ENOENT / 超时）→ "打不开图形界面（…）"。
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
	// 平台选择器的输出是**一行路径**（zenity/osascript/powershell 都会带上行尾换行），
	// 而参考实现的 `askdirectory` 返回的就是裸路径 —— 这里只剥行尾换行，不 strip 别的字符
	// （路径里的前后空格是路径的一部分）。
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

// windowsPickerScript 是给 `powershell.exe -Command` 的那段脚本：WinForms 的
// `FolderBrowserDialog`，选中了才把路径写到 stdout（取消 = 什么都不写 ⇒ 调用方看到 `""`）。
//
// 为什么用 PowerShell 而不是 `syscall`：Go 侧没有 Win32 通用对话框的绑定，
// 而 Windows 自带 Windows PowerShell 5.1 + .NET WinForms —— 那是"系统自带的文件管理器对话框"
// 最直的一条路（与参考实现用 tkinter 是同一档：拿系统自带的控件，不自绘）。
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

// withTrailingSeparator 给 zenity 的 `--filename=` 补一个尾部分隔符：zenity 把"以分隔符结尾的
// 路径"当**起始目录**（不补的话它会把最后一段当成要预选的文件名）。
//
// 分隔符恒用 `/`：zenity 是 POSIX 工具（只有在非 Windows / 非 macOS 那一支才会被选中），
// 用 `filepath.Separator` 会让"在 Windows 上跑这一支"的 argv 随宿主平台变 —— 那不是契约。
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

// PickerCommand 怎么把"选择器"跑起来。
//
// **Go 只有一种形态**（参考实现有源码态 / 冻结产物两套 argv）：Go 引擎是**单个二进制**，
// `sys.executable` 与"`-m` 在冻结产物里不生效"这两件事都不存在 —— 所以恒回
// `[selfExe, "pick-folder", initial]`（即参考实现的**冻结产物**那一支，也是唯一真正跑得起来的那支）。
func (d Deps) PickerCommand(initial string) []string {
	return []string{d.selfExe(), "pick-folder", initial}
}

// ChooseFolder 起一个短命进程弹对话框，返回
// `{ok, path}` / `{ok:false, cancelled:true, message}` / `{ok:false, message}`。
//
// 只解析**最后一行**以 `{` 开头的 JSON（tkinter 有时会在 stdout 里夹警告）。
//
// 返回 `*pyjson.Object`（**键序是契约**：`ok` 在最前；HTTP 面直接用它写出响应体）。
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
		// JSON 合法但顶层不是对象：`data.get(...)` 会 AttributeError —— 参考实现在
		// `except ValueError` 之外**没有**兜这一档（那就是一次内部错误）。
		return failedFolder("选择器返回的内容看不懂（请手动输入路径）")
	}
	if value, present := table.Get("error"); present && pyTruthy(value) {
		return failedFolder("这台机器弹不出目录选择器：" + pyStr(value) + "（请手动输入路径）")
	}
	// `if data.get("cancelled") or not data.get("path")` —— 两个条件合起来就是"没有可用路径"：
	// 显式 `cancelled` 为真、或 `path` 缺席/为假值（`""`/`null`/`0`）都算取消。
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

// Main 命令行入口：把结果写成一行 JSON（引擎按行解析）。
//
// 退出码照抄参考实现：拿不到 GUI → **2**、其它异常 → **3**、成功（含取消）→ **0**。
// `args` 是**子命令之后**的参数（参考实现 `main(argv=[initial])` 的 `argv`）。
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

// encodeLine 复刻 `print(json.dumps(v, ensure_ascii=False))`：Python 默认分隔符
// （`, ` / `: `）+ 行尾换行；序列化失败时回一个**响亮**的 JSON（绝不静默空行）。
func encodeLine(payload any) string {
	text, err := pyjson.Serialize(payload)
	if err != nil {
		return `{"error": "` + err.Error() + `"}` + "\n"
	}
	return text + "\n"
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// pyTypeName 近似 Python 的 `type(exc).__name__`（错误文案里那句话的一部分）。
//
// 能自报名字的错误优先（`PyTypeName()` —— 注入点造的错误用它把名字带进契约），
// 其余按 `errors.Is` 落到 Python 侧最可能的那一类。**近似**这件事逐条登记在
// `docs/dev/go-architecture.md` 的"有意差异"里：Go 的错误类型名与 Python 不同构。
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

// pyTruthy 复刻 Python 的真值判定（`if data.get("cancelled") or not data.get("path")`）。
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

// pyStr 复刻 Python 的 `str(value)`（`{"path": 5}` → `"5"`、`True` → `"True"`）。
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
