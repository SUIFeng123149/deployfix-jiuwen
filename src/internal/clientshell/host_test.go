package clientshell_test

// 宿主三档降级链的判据（**每一档都要响亮写日志**，不许静默降级）：
//
//	① 找 Edge 的**路径顺序**（`%ProgramFiles(x86)%` → `%ProgramFiles%` → `where msedge`）；
//	② 三档各自被选中时的日志文案（走了哪档、为什么没走上一档）；
//	③ "永远用默认浏览器"这种退化会被这组判据抓住（第一档可用时**必须**选 Edge）。
//
// 2026-12-16 从 `internal/setupgui/host_test.go` 搬来，**判据一条没删**；只改了两处：
// 包的 import 换成 `clientshell`，第 ③ 档的 needle 从「CLI 向导」换成「只打印地址」
// （自研 Setup 向导已删，第 ③ 档不再把地址交给它，只打印）。

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/clientshell"
)

func TestEdgeCandidatesOrder(t *testing.T) {
	environ := map[string]string{
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"ProgramFiles":      `C:\Program Files`,
	}
	candidates := clientshell.EdgeCandidates(func(name string) string { return environ[name] })
	if len(candidates) != 2 {
		t.Fatalf("候选路径应当是 2 条，实际 %d：%v", len(candidates), candidates)
	}
	if !strings.HasPrefix(candidates[0], `C:\Program Files (x86)`) {
		t.Errorf("第一条候选必须是 %%ProgramFiles(x86)%%：%q", candidates[0])
	}
	if !strings.HasPrefix(candidates[1], `C:\Program Files`) ||
		strings.HasPrefix(candidates[1], `C:\Program Files (x86)`) {
		t.Errorf("第二条候选必须是 %%ProgramFiles%%：%q", candidates[1])
	}
	for _, candidate := range candidates {
		if !strings.HasSuffix(candidate, filepath.Join("Microsoft", "Edge", "Application",
			"msedge.exe")) {
			t.Errorf("候选路径形状不对：%q", candidate)
		}
	}
	// 两个环境变量都没有（干净 Linux CI）⇒ 没有候选，只能靠 `where msedge`。
	if got := clientshell.EdgeCandidates(func(string) string { return "" }); len(got) != 0 {
		t.Errorf("环境变量缺省时不该凭空造路径：%v", got)
	}
}

func TestFindEdgeFallsBackToLookPath(t *testing.T) {
	looked := []string{}
	probe := clientshell.EdgeProbe{
		Environ: func(name string) string {
			if name == "ProgramFiles(x86)" {
				return `C:\Program Files (x86)`
			}
			return ""
		},
		Exists: func(path string) bool { return false },
		LookPath: func(name string) (string, bool) {
			looked = append(looked, name)
			return `C:\Edge\msedge.exe`, true
		},
	}
	found, ok := clientshell.FindEdge(probe)
	if !ok || found != `C:\Edge\msedge.exe` {
		t.Fatalf("FindEdge 兜底失败：%q %v", found, ok)
	}
	if len(looked) != 1 || looked[0] != "msedge" {
		t.Errorf("兜底应当是 `where msedge`（LookPath(\"msedge\")）：%v", looked)
	}
	// 第一条候选命中 ⇒ **不再**去 LookPath（顺序是契约）。
	hitPath := clientshell.EdgeCandidates(func(name string) string {
		if name == "ProgramFiles(x86)" {
			return `C:\Program Files (x86)`
		}
		return ""
	})[0]
	called := false
	probe.Exists = func(path string) bool { return path == hitPath }
	probe.LookPath = func(string) (string, bool) { called = true; return "", false }
	if found, ok := clientshell.FindEdge(probe); !ok || found != hitPath || called {
		t.Errorf("第一条候选命中后不该继续找：%q %v called=%v", found, ok, called)
	}
}

func TestChooseHostPicksEdgeFirst(t *testing.T) {
	logs := []string{}
	started := []string{}
	probes := clientshell.HostProbes{
		WindowPath:       func() (string, bool) { return `C:\edge\msedge.exe`, true },
		WindowCandidates: func() []string { return []string{`C:\edge\msedge.exe`} },
		StartWindow: func(exe string, url string) error {
			started = append(started, exe+"|"+url)
			return nil
		},
		OpenBrowser: func(string) (bool, error) {
			t.Error("第一档可用时**不该**去碰系统默认浏览器")
			return true, nil
		},
		Logf: func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	}
	decision := clientshell.ChooseHost(probes, "http://127.0.0.1:8988/?s=deadbeef")
	if decision.Tier != clientshell.HostWindow {
		t.Fatalf("第一档可用却选了 %q", decision.Tier)
	}
	if len(started) != 1 || started[0] != "C:\\edge\\msedge.exe|http://127.0.0.1:8988/?s=deadbeef" {
		t.Fatalf("起 Edge 的实参形状不对：%v", started)
	}
	argv := clientshell.EdgeAppArgv(`C:\edge\msedge.exe`, "http://127.0.0.1:8988/?s=deadbeef")
	if len(argv) != 2 || argv[0] != `C:\edge\msedge.exe` ||
		argv[1] != "--app=http://127.0.0.1:8988/?s=deadbeef" {
		t.Errorf("Edge 应用模式的 argv 不是 `<exe> --app=<url>`：%v", argv)
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "第 1 档") {
		t.Errorf("第一档选中没有写日志（降级链切换必须响亮）：%v", logs)
	}
}

func TestChooseHostLogsEveryFallbackReason(t *testing.T) {
	cases := []struct {
		name   string
		probes clientshell.HostProbes
		tier   string
		needle string
	}{
		{
			name: "Edge 不在 ⇒ 第 2 档（日志要说明找过哪些路径）",
			probes: clientshell.HostProbes{
				WindowPath:       func() (string, bool) { return "", false },
				WindowCandidates: func() []string { return []string{`C:\pf\msedge.exe`} },
				StartWindow:      func(string, string) error { return nil },
				OpenBrowser:      func(string) (bool, error) { return true, nil },
			},
			tier: clientshell.HostBrowser, needle: "没找到 msedge.exe",
		},
		{
			name: "Edge 起不来 ⇒ 第 2 档（日志要带上失败原因）",
			probes: clientshell.HostProbes{
				WindowPath:       func() (string, bool) { return `C:\edge\msedge.exe`, true },
				WindowCandidates: func() []string { return nil },
				StartWindow:      func(string, string) error { return errors.New("假启动失败") },
				OpenBrowser:      func(string) (bool, error) { return true, nil },
			},
			tier: clientshell.HostBrowser, needle: "假启动失败",
		},
		{
			name: "两档都不行 ⇒ 第 3 档只打印地址",
			probes: clientshell.HostProbes{
				WindowPath:       func() (string, bool) { return "", false },
				WindowCandidates: func() []string { return nil },
				StartWindow:      func(string, string) error { return nil },
				OpenBrowser:      func(string) (bool, error) { return false, nil },
			},
			tier: clientshell.HostNone, needle: "只打印地址",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			logs := []string{}
			probes := test.probes
			probes.Logf = func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			}
			decision := clientshell.ChooseHost(probes, "http://127.0.0.1:8988/?s=deadbeef")
			if decision.Tier != test.tier {
				t.Fatalf("选了 %q，want %q", decision.Tier, test.tier)
			}
			joined := strings.Join(logs, "\n")
			if !strings.Contains(joined, test.needle) {
				t.Errorf("日志里没有 %q：%s", test.needle, joined)
			}
			if !strings.Contains(joined, "第 1 档") {
				t.Errorf("日志没有交代第一档的去向：%s", joined)
			}
			if len(decision.Tried) == 0 || decision.Tried[0] != clientshell.HostWindow {
				t.Errorf("Tried 记账不对：%v", decision.Tried)
			}
		})
	}
}

func TestBrowserCommandMatchesPlatformTable(t *testing.T) {
	argv := clientshell.BrowserCommand("http://127.0.0.1:8988/")
	if len(argv) == 0 {
		t.Fatal("BrowserCommand 回了空 argv")
	}
	if argv[len(argv)-1] != "http://127.0.0.1:8988/" {
		t.Errorf("argv 里没有 URL：%v", argv)
	}
	switch runtime.GOOS {
	case "windows":
		if argv[0] != "rundll32" || argv[1] != "url.dll,FileProtocolHandler" {
			t.Errorf("Windows 的默认浏览器 argv 不对：%v", argv)
		}
	case "darwin":
		if argv[0] != "open" {
			t.Errorf("macOS 的默认浏览器 argv 不对：%v", argv)
		}
	default:
		if argv[0] != "xdg-open" {
			t.Errorf("Linux 的默认浏览器 argv 不对：%v", argv)
		}
	}
}

func TestHostTiersOrder(t *testing.T) {
	tiers := clientshell.HostTiers()
	want := []string{clientshell.HostWindow, clientshell.HostBrowser, clientshell.HostNone}
	if len(tiers) != len(want) {
		t.Fatalf("档位个数不对：%v", tiers)
	}
	for index := range want {
		if tiers[index] != want[index] {
			t.Fatalf("档位顺序不对（用户拍板的三档次序）：%v", tiers)
		}
	}
}
