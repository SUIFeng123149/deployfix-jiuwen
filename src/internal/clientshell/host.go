package clientshell

import (
	"errors"
	"path/filepath"
	"strings"
)

// 宿主三档的档位名（`Tried` 与 `HostDecision.Tier` 用的就是这三个字面量）。
const (
	HostWindow  = "window"
	HostBrowser = "browser"
	HostNone    = "none"
)

// HostTiers 是降级链的档位顺序（守卫按它对账：顺序本身就是契约）。
func HostTiers() []string { return []string{HostWindow, HostBrowser, HostNone} }

type HostProbes struct {
	WindowPath       func() (string, bool)
	WindowCandidates func() []string
	StartWindow      func(exe string, url string) error
	OpenBrowser      func(url string) (bool, error)
	Logf             func(string, ...any)
}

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

func EdgeAppArgv(exe string, url string) []string {
	return []string{exe, "--app=" + url}
}

func ChooseHost(p HostProbes, url string) HostDecision {
	logf := p.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	decision := HostDecision{URL: url}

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

	decision.Tier = HostNone
	decision.Detail = "没有窗口宿主：只打印地址"
	logf("宿主第 3 档：没有窗口宿主 —— 只打印地址（请手动打开）")
	return decision
}

func startHostWindow(p HostProbes, exe string, url string) error {
	if p.StartWindow == nil {
		return errNoStartWindow
	}
	return p.StartWindow(exe, url)
}

func BrowserCommand(url string) []string { return browserCommand(url) }

// errNoStartWindow 是"没注入启动器"（装配缺口要响亮，不许静默当成"起不来"）。
var errNoStartWindow = errors.New("clientshell: 没有注入宿主启动器（StartWindow）")
