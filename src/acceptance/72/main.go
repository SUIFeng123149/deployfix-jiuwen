// 验收 72：「没有窗口宿主」那一档，弹了框**但进程照样自退**（v0.56.118）。
//
// 判据来历（候选③的正式化）：v0.56.116 之前，setup 的「出路指引」是**同步**弹 `MessageBoxW` 的 ——
// 没有人点那个框，进程就卡在 `waitForDone` 之前，自退看门狗压根没开始跑。
// v0.56.116 把**只有「出路指引」那一档**挪到后台线程弹，v0.56.117 用 _scratch 里的 PowerShell
// 脚本做过一次真机取证；本程序把它立成正式判据。
//
// 四条判据（少一条就会假绿）：
//
//	①.1 进程**自己**退出（没人点框），且在 45 秒预算内；
//	①.2 那个框**真的弹出来了**（抓到窗口标题）—— 没有这一条，①.1 在「压根没弹」时也会绿；
//	①.3 指引文本（地址 / 「手动」）进了 stdout 或 stderr —— 框会随进程消失，地址必须另有出处；
//	①.4 退出码是 4（tier-none 自退，见 src/cmd/deployfix-setup/main.go 的 tier-none 分支）。
//
// 为什么要强制 tier-3：只有「没有窗口宿主 + 没有控制台」那一档才走这条自退路径。于是子进程环境里
// ①清掉 ProgramFiles / ProgramFiles(x86)（tier-1 用绝对路径，压 PATH 没用），
// ②PATH 只留 C:\Windows（不含 System32 ⇒ tier-2 的裸名 rundll32 找不到）。
//
// 平台：本程序只在原生 Windows 上有意义 —— 其它平台自报 SKIP（不假绿）。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/proc"
)

const (
	// exitBudget 是「自退」的预算：脚本实测 5~6 秒，留足余量但不至于把「卡住」当通过。
	exitBudget = 45 * time.Second
	// windowGrep 是那个框的标题特征（「DeployFix-Setup：没有窗口宿主…」）。
	windowGrep = "DeployFix-Setup"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var (
	checks   int
	failures int
)

func check(name string, ok bool, detail string) {
	status := "PASS"
	if !ok {
		status = "FAIL"
		failures++
	}
	checks++
	fmt.Printf("%s  %s", status, name)
	if detail != "" {
		fmt.Printf(" —— %s", detail)
	}
	fmt.Println()
}

func runtimeLabel() string { return runtime.GOOS + "/" + runtime.GOARCH }

// findExe 找那个**带真载荷**的安装器。
//
// v0.56.119（候选③）：不再只认一个字面名字。开发产物叫 DeployFix-Setup.exe，而发行链的交付物
// 叫 deployfix-setup-windows-x86_64-<版本>.exe —— 验收是**对产物**的判据，不该因为产物换了
// 名字就从 PASS 掉成 SKIP。所以：环境变量 > dist/gobuild 与 dist/artifacts 下所有 `*setup*.exe`，
// 按修改时间取最新（新编出来的那个就是这次的）。
func findExe() string {
	if p := strings.TrimSpace(os.Getenv("DEPLOYFIX_SETUP_EXE")); p != "" {
		return p
	}
	roots := []string{
		filepath.Join("dist", "gobuild"),
		filepath.Join("dist", "artifacts"),
		filepath.Join("deployfix", "dist", "gobuild"),
		filepath.Join("deployfix", "dist", "artifacts"),
	}
	best := ""
	bestTime := time.Time{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := strings.ToLower(entry.Name())
			if !strings.HasSuffix(name, ".exe") || !strings.Contains(name, "setup") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if best == "" || info.ModTime().After(bestTime) {
				best = filepath.Join(root, entry.Name())
				bestTime = info.ModTime()
			}
		}
	}
	return best
}

// childEnv 造「逼 tier-3」的环境：清掉两个 ProgramFiles，PATH 只留 C:\Windows。
func childEnv(tempDir string) []string {
	blocked := map[string]bool{
		"programfiles":                 true,
		"programfiles(x86)":            true,
		"path":                         true,
		"deployfix_setup_idle_seconds": true,
	}
	env := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if blocked[strings.ToLower(strings.TrimSpace(name))] {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"ProgramFiles=",
		"ProgramFiles(x86)=",
		"PATH=C:\\Windows",
		"DEPLOYFIX_SETUP_IDLE_SECONDS=5",
		"DEPLOYFIX_HOME="+filepath.Join(tempDir, "home"),
	)
	return env
}

func orNone(text string) string {
	if strings.TrimSpace(text) == "" {
		return "（没抓到）"
	}
	return text
}

// skipWith 是「前提不成立」的响亮出口：自报 SKIP，而不是假绿。
func skipWith(reason string) {
	fmt.Println()
	fmt.Println(reason)
	fmt.Println("⇒ SKIP（不是通过：这一轮没有真机证据）")
	fmt.Println("ACCEPT_RESULT=SKIP")
}

func main() {
	fmt.Println("本程序：" + os.Args[0])
	fmt.Println("平台：" + runtimeLabel())
	if !hostIsWindows() {
		skipWith("本程序只在原生 Windows 上有意义（那条自退路径要先「派」一个 GUI 子系统进程）。")
		return
	}

	exe := findExe()
	if exe == "" {
		skipWith("找不到带真载荷的安装器（dist/gobuild 或 dist/artifacts 下没有 *setup*.exe）。\n" +
			"先跑：bash _scratch/build_setup_release.sh（或设 DEPLOYFIX_SETUP_EXE 指过去）")
		return
	}
	if absolute, err := filepath.Abs(exe); err == nil {
		exe = absolute
	}
	fmt.Println("安装器：" + exe)

	tempDir, err := os.MkdirTemp("", "df-acc72-")
	if err != nil {
		fmt.Printf("建临时目录失败：%v\n", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	defer os.RemoveAll(tempDir)

	fmt.Println()
	fmt.Println("① 第 3 档（没有窗口宿主）⇒ 框弹出来、但**没人点**，进程必须自己走")
	out := &syncBuffer{}
	child, err := proc.Start([]string{exe}, proc.Options{Env: childEnv(tempDir), Dir: tempDir}, out)
	if err != nil {
		fmt.Printf("起不来：%v\n", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}

	started := time.Now()
	var (
		windowTitle string
		exited      bool
		code        = -1
	)
	for time.Since(started) < exitBudget {
		if windowTitle == "" {
			windowTitle = windowTitleOf(child.PID())
		}
		if c, done := child.Poll(); done {
			code, exited = c, true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !exited {
		// 收尾：把它打掉，别把「卡住的向导」留在机器上。
		forceKill(child.PID())
		code = child.Wait()
	}
	elapsed := time.Since(started)
	// 退出之后再抓一次：框可能是「最后时刻」才出现的。
	if windowTitle == "" {
		windowTitle = windowTitleOf(child.PID())
	}

	detail := "耗时 " + elapsed.Round(100*time.Millisecond).String()
	check("①.1 进程**自己**退出（没人点框，"+strconv.Itoa(int(exitBudget.Seconds()))+" 秒预算）", exited, detail)
	check("①.2 那个模态框**真的弹出来了**（没有这一条，①.1 在「压根没弹」时也会绿）", windowTitle != "", "窗口标题："+orNone(windowTitle))
	text := out.String()
	check("①.3 指引文本进了 stdout / stderr（框会随进程消失，地址必须另有出处）",
		strings.Contains(text, "127.0.0.1") || strings.Contains(text, "手动"),
		"输出 "+strconv.Itoa(len(text))+" 字节")
	check("①.4 退出码是 4（tier-none 自退，见 main.go 的 tier-none 分支）", code == 4,
		"退出码="+strconv.Itoa(code))

	fmt.Println()
	if failures > 0 {
		fmt.Printf("ACCEPT_RESULT=FAIL（%d/%d 条红）\n", failures, checks)
		os.Exit(1)
	}
	fmt.Printf("ACCEPT_RESULT=PASS（%d 条判据全绿）\n", checks)
}
