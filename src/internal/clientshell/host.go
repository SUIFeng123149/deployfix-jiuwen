package clientshell

// 宿主三档降级链（`handoff/GUI-PLAN.md` §4.1 + §8 第 1 条拍板；`DECISIONS` D45）：
//
//	① Edge 应用模式窗口（`msedge.exe --app=<url>`，无地址栏 / 无标签 / 独立任务栏项）
//	② 系统默认浏览器（Windows = `rundll32 url.dll,FileProtocolHandler <url>`）
//	③ **没有窗口宿主** ⇒ 只打印地址，让人自己开
//
// **每一档都响亮写日志**（走了哪一档、为什么没走上一档），不许静默降级 ——
// "降级档位切换必须有日志"是 `GUI-PLAN` §7 风险 1 的判据。
//
// # 这一份从哪来（2026-12-16 搬迁）
//
// 它原来在 `internal/setupgui` 里 —— 那一层是**自研的 Setup 向导**（本地回环 Web 面），
// 用户 2026-12-16 拍板：「原来老的 windows 的 setup 引导不要再留着了，现在只用 innosetup」。
// 向导整层删掉之后，这条降级链是**唯一活着的那块**：客户端壳（`internal/cli` 的窗口档）
// 一直在用它。于是整份搬到 `clientshell` —— 顺带把宿主档位的词表与 `WindowNative /
// WindowBrowser / WindowNone` 放到同一个包里（`Session.Window` 的词表本来就在这儿）。
//
// 搬迁时**判据一条没删**：三档次序、`Tried` 记账口径、每档日志文案、Edge 找法的路径顺序、
// `--app=` 的 argv 形状，全部由 `host_test.go` 逐条钉住。
//
// # 假件只出现在"外部世界"那一侧
//
// 这一层自己不读文件系统、不起进程：`WindowPath` / `WindowCandidates` / `StartWindow` /
// `OpenBrowser` 全是注入的。于是"Edge 在 / 不在 / 起不来"三条路径**在 Linux CI 上都能真跑**
// （否则这一层只能人眼看，等于没有判据 —— `GUI-PLAN` 硬约束 4）。

import (
	"errors"
	"path/filepath"
	"strings"
)

// 宿主三档的档位名（`Tried` 与 `HostDecision.Tier` 用的就是这三个字面量）。
const (
	// HostWindow 是第一档：Edge 应用模式窗口。
	HostWindow = "window"
	// HostBrowser 是第二档：系统默认浏览器。
	HostBrowser = "browser"
	// HostNone 是第三档：没有窗口宿主 ⇒ 只打印地址。
	HostNone = "none"
)

// HostTiers 是降级链的档位顺序（守卫按它对账：顺序本身就是契约）。
func HostTiers() []string { return []string{HostWindow, HostBrowser, HostNone} }

// HostProbes 是宿主链的注入面（**外部世界那一侧**）。
type HostProbes struct {
	// WindowPath 找第一档的宿主程序（Edge 应用模式的 exe）。找不到 → (空, false)。
	WindowPath func() (string, bool)
	// WindowCandidates 返回**找过哪些路径**（只用于日志：降级要说明为什么）。
	WindowCandidates func() []string
	// StartWindow 起第一档：`<exe> --app=<url>`（**非阻塞**：等 Edge 退出 = 等用户关窗口）。
	StartWindow func(exe string, url string) error
	// OpenBrowser 起第二档（`webbrowser.open(url)` 的对位）：返回"起没起来"。
	OpenBrowser func(url string) (bool, error)
	// Logf 是这一层的日志出口（nil → 不落日志）。
	Logf func(string, ...any)
}

// HostDecision 是一次宿主选择的结果。
//
// `Tried` 记"这条链**进过**哪几档"（第一档只要开始找 Edge 就算进过 —— 参考实现的
// `open_ui` 无论探没探到都会调一次窗口打开器，两边的记账口径因此一致）。
type HostDecision struct {
	Tier   string
	Tried  []string
	URL    string
	Detail string
}

// EdgeProbe 是"找 Edge"这一步的注入面（纯读，可假）。
type EdgeProbe struct {
	Environ  func(string) string
	Exists   func(string) bool
	LookPath func(string) (string, bool)
}

// EdgeCandidates 返回按 `GUI-PLAN` §4.1 顺序找过的路径：
// `%ProgramFiles(x86)%` → `%ProgramFiles%` →（最后兜底 `where msedge`，不在这个表里）。
func EdgeCandidates(environ func(string) string) []string {
	if environ == nil {
		environ = func(string) string { return "" }
	}
	out := []string{}
	for _, name := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		base := strings.TrimSpace(environ(name))
		if base == "" {
			continue
		}
		out = append(out, filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
	}
	return out
}

// FindEdge 按顺序找 Edge：两个 Program Files 路径 → `where msedge`（`LookPath`）。
func FindEdge(p EdgeProbe) (string, bool) {
	exists := p.Exists
	if exists == nil {
		exists = func(string) bool { return false }
	}
	for _, candidate := range EdgeCandidates(p.Environ) {
		if exists(candidate) {
			return candidate, true
		}
	}
	if p.LookPath != nil {
		if found, ok := p.LookPath("msedge"); ok && found != "" {
			return found, true
		}
	}
	return "", false
}

// EdgeAppArgv 是第 ① 档的 argv：`<msedge.exe> --app=<url>`（无地址栏 / 无标签 / 独立任务栏项）。
//
// 单独抽出来是为了**判据能落在 argv 上**（`host_test.go` 钉形状）：起进程那一句在调用方
// （客户端壳走 `internal/proc`）—— 本包一个子进程原语都不持有。
func EdgeAppArgv(exe string, url string) []string {
	return []string{exe, "--app=" + url}
}

// ChooseHost 依次尝试三档，返回选中哪一档 + 进过哪几档（**每档都写日志**）。
//
// `url` 由调用方给（客户端壳给的是带一次性令牌的那个界面地址）。
func ChooseHost(p HostProbes, url string) HostDecision {
	logf := p.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	decision := HostDecision{URL: url}

	// ── 第 ① 档：Edge 应用模式窗口 ──────────────────────────────────────
	decision.Tried = append(decision.Tried, HostWindow)
	exe, found := "", false
	if p.WindowPath != nil {
		exe, found = p.WindowPath()
	}
	if !found {
		candidates := []string{}
		if p.WindowCandidates != nil {
			candidates = p.WindowCandidates()
		}
		logf("宿主第 1 档（Edge 应用模式窗口）不可用：没找到 msedge.exe（找过：%s）→ 降级",
			strings.Join(candidates, "、"))
	} else if err := startHostWindow(p, exe, url); err != nil {
		logf("宿主第 1 档（Edge 应用模式窗口）启动失败：%v（%s）→ 降级", err, exe)
	} else {
		decision.Tier = HostWindow
		decision.Detail = "Edge 应用模式窗口：" + exe
		logf("宿主第 1 档：Edge 应用模式窗口已发起（%s --app=%s）", exe, url)
		return decision
	}

	// ── 第 ② 档：系统默认浏览器 ────────────────────────────────────────
	decision.Tried = append(decision.Tried, HostBrowser)
	opened := false
	var browserErr error
	if p.OpenBrowser != nil {
		opened, browserErr = p.OpenBrowser(url)
	}
	if browserErr == nil && opened {
		decision.Tier = HostBrowser
		decision.Detail = "系统默认浏览器"
		logf("宿主第 2 档：系统默认浏览器已拉起（%s）", url)
		return decision
	}
	if browserErr != nil {
		logf("宿主第 2 档（系统默认浏览器）失败：%v → 降级", browserErr)
	} else {
		logf("宿主第 2 档（系统默认浏览器）没起来（打开器回了假）→ 降级")
	}

	// ── 第 ③ 档：只打印地址 ────────────────────────────────────────────
	decision.Tier = HostNone
	decision.Detail = "没有窗口宿主：只打印地址"
	logf("宿主第 3 档：没有窗口宿主 —— 只打印地址（请手动打开）")
	return decision
}

// startHostWindow 起第一档（`<exe> --app=<url>`）。
func startHostWindow(p HostProbes, exe string, url string) error {
	if p.StartWindow == nil {
		return errNoStartWindow
	}
	return p.StartWindow(exe, url)
}

// BrowserCommand 是第 ② 档的 argv（`webbrowser.open(url)` 的平台对位）：
//
//	windows → `rundll32 url.dll,FileProtocolHandler <url>`；darwin → `open <url>`；其它 → `xdg-open <url>`。
//
// 实现只有一份：`system.go` 的 `browserCommand`（第 ② 档真正起进程时用的就是它）。
// 这里导出是为了**判据能直接落在 argv 上** —— 之前它有第二份实现（`setupgui.BrowserCommand`），
// 两份平台的表各写一遍是隐患；2026-12-16 搬迁时并成一份。
func BrowserCommand(url string) []string { return browserCommand(url) }

// errNoStartWindow 是"没注入启动器"（装配缺口要响亮，不许静默当成"起不来"）。
var errNoStartWindow = errors.New("clientshell: 没有注入宿主启动器（StartWindow）")
