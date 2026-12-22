// 验收 73：安装器肚子里到底有没有货（`payload.embedded`）+ 它是不是 GUI 子系统。
//
// 为什么需要：`--selftest` 的 `payload.embedded` 一直是**手工核**的一条（PLAYBOOK 的五条判据之一），
// 它最要命的那种失败是「响亮地回 2 却什么都看不见」：exe 编出来了、双击也起来了，但 go:embed 的
// 输入目录是空的 ⇒ 安装时在「找不到内嵌产物」处停下。手工核意味着**没人核**。
//
// 判据（Windows 原生；其它平台自报 SKIP —— 要真跑 exe 才算数）：
//
//	①.1 找到安装器（`DEPLOYFIX_SETUP_EXE` 或 dist/{gobuild,artifacts} 下最新的 `*setup*.exe`）
//	①.2 `--selftest --json` 退出码 0（总判 PASS）
//	①.3 报告里 `payload.embedded` 的 state 必须是 **ok**（**warn 就是肚子里没货**，正是要抓的那种）
//	①.4 那条 detail 里点了客户端产物的名字（不是空目录凑出来的 ok）
//	①.5 PE 子系统 == 2（GUI：双击不弹黑框；与 PLAYBOOK 那条判据同一个数）
//	①.6 PE 机器类型 == amd64（别把 386/arm64 的产物当 x86_64 发出去）
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/proc"
)

const exitBudget = 120 * time.Second

var (
	checks   int
	failures []string
)

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		if detail != "" {
			fmt.Printf("      └ %s\n", detail)
		}
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s\n", name)
	if detail != "" {
		fmt.Printf("      └ %s\n", detail)
	}
}

func skipWith(reason string) {
	fmt.Println(reason)
	fmt.Println("ACCEPT_RESULT=SKIP")
}

func main() {
	fmt.Println("验收 73：安装器的载荷与子系统")
	fmt.Printf("平台：%s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	if !hostIsWindows() {
		skipWith("这一条要**真跑**安装器（--selftest --json），只能在 Windows 上判 ⇒ SKIP（不是通过）")
		return
	}

	exe := findExe()
	if exe == "" {
		skipWith("找不到安装器（dist/gobuild 或 dist/artifacts 下没有 *setup*.exe）。\n" +
			"先跑：DEPLOYFIX_CLIENT_ZIP=… DEPLOYFIX_ENGINE_ZIP=… bash _scratch/build_setup_release.sh")
		return
	}
	if absolute, err := filepath.Abs(exe); err == nil {
		exe = absolute
	}
	fmt.Println("安装器：" + exe)
	info, statErr := os.Stat(exe)
	var size int64
	if info != nil {
		size = info.Size()
	}
	fromRelease := strings.Contains(strings.ToLower(filepath.ToSlash(exe)), "/dist/artifacts/")
	note := fmt.Sprintf("%d 字节", size)
	if fromRelease {
		// 从 dist/artifacts 里挑到的是**发行档**的历史产物，不是这次刚编的 —— 说清楚，别让人以为在测本次构建。
		note = note + "（来自 dist/artifacts：发行档的历史产物，不是 dist/gobuild 里这次的构建）"
	}
	check("①.1 找到安装器", statErr == nil && size > 0, note)

	result, runErr := proc.RunText([]string{exe, "--selftest", "--json"}, proc.Options{Timeout: exitBudget})
	stdout := ""
	code := -1
	if result != nil {
		stdout = result.Stdout
		code = result.ReturnCode
	}
	// 总判是 PASS 就该是 0；WARN 不会让它变红（这是**有意**的：只有载荷那条才是本程序的判据）。
	check("①.2 --selftest --json 退出码 0（总判 PASS）", runErr == nil && code == 0,
		fmt.Sprintf("rc=%d err=%v", code, runErr))

	payloadState, payloadDetail, selftestVersion, parseErr := payloadCheck(stdout)
	check("①.3 payload.embedded 的 state == ok（warn 就是肚子里没货）",
		parseErr == nil && payloadState == "ok",
		fmt.Sprintf("state=%q err=%v%s", payloadState, parseErr, tailOf(payloadDetail)))
	check("①.4 载荷里点了客户端产物的名字",
		strings.Contains(strings.ToLower(payloadDetail), "deployfix-client") ||
			strings.Contains(payloadDetail, "客户端"),
		tailOf(payloadDetail))
	// ①.7（v0.56.121）：光「有载荷」不够 —— 载荷得是**这一版**。打包脚本若沿用了上一次的 zip
	// （或者 go:embed 的目录没清），state 照样是 ok、名字照样有，但装出来的东西是旧的。
	// 版本号取自 exe 自己的 --selftest 报告（不是从文件名里抠），两边对不上就红。
	wantClient := "deployfix-client-windows-x86_64-" + selftestVersion + ".zip"
	wantEngine := "deployfix-engine-" + selftestVersion + ".zip"
	check("①.7 载荷里是**这一版**的产物（版本对不上就是陈货）",
		selftestVersion != "" &&
			strings.Contains(payloadDetail, wantClient) && strings.Contains(payloadDetail, wantEngine),
		fmt.Sprintf("报告版本=%q 期望 %s + %s", selftestVersion, wantClient, wantEngine))

	// ①.8（v0.56.121）：这条判据要保证「测的就是这次编出来的那个 exe」。
	// 实测踩到：把 dist/gobuild 的 exe 藏起来后，findExe 会退到 dist/artifacts 里的**发行档旧产物**，
	// 它的自检自洽（版本与载荷一致）⇒ ①.3/①.7 全绿，可被测的根本不是本轮构建。
	// 期望版本取自 dist/gobuild 里最新的引擎包（那个包只有构建才会产生），对不上就红。
	wantVersion := newestEngineVersion()
	check("①.8 被测的安装器就是这次构建的（不是 artifacts 里的旧产物）",
		wantVersion == "" || selftestVersion == wantVersion,
		fmt.Sprintf("安装器报 %q，dist/gobuild 最新引擎包是 %q", selftestVersion, wantVersion))

	subsystem, machine, peErr := peHeader(exe)
	check("①.5 PE 子系统 == 2（GUI：双击不弹黑框）", peErr == nil && subsystem == 2,
		fmt.Sprintf("subsystem=%d err=%v", subsystem, peErr))
	check("①.6 PE 机器类型 == amd64（0x8664）", peErr == nil && machine == 0x8664,
		fmt.Sprintf("machine=0x%04x err=%v", machine, peErr))

	if len(failures) > 0 {
		fmt.Printf("\nACCEPT_RESULT=FAIL（%d/%d 条红：%s）\n", len(failures), checks, strings.Join(failures, "、"))
		os.Exit(1)
	}
	fmt.Printf("\nACCEPT_RESULT=PASS（%d 条判据全绿）\n", checks)
}

func tailOf(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= 180 {
		return text
	}
	return "…" + text[len(text)-180:]
}

// payloadCheck 从 `--selftest --json` 的报告里取 `payload.embedded` 那一条。
func payloadCheck(stdout string) (string, string, string, error) {
	start := strings.Index(stdout, "{")
	end := strings.LastIndex(stdout, "}")
	if start < 0 || end <= start {
		return "", "", "", fmt.Errorf("输出里没有 JSON（前 100 字：%s）", headOf(stdout))
	}
	var report struct {
		Version string `json:"version"`
		Checks  []struct {
			Name   string `json:"name"`
			State  string `json:"state"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(stdout[start:end+1]), &report); err != nil {
		return "", "", "", err
	}
	for _, item := range report.Checks {
		if item.Name == "payload.embedded" {
			return item.State, item.Detail, strings.TrimSpace(report.Version), nil
		}
	}
	return "", "", strings.TrimSpace(report.Version), fmt.Errorf("报告里没有 payload.embedded 这条（共 %d 条）", len(report.Checks))
}

func headOf(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= 100 {
		return text
	}
	return text[:100]
}

// peHeader 直接读 PE 头：e_lfanew(0x3C) → PE 签名 → COFF 头（20 字节）→ 可选头的 Subsystem(0x44)。
// 自己读而不用工具，是因为验收要能在**没装 dumpbin / objdump** 的机器上判 —— 判据不能依赖装了没装工具。
func peHeader(path string) (int, uint16, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	if len(raw) < 0x40 || raw[0] != 0x4D || raw[1] != 0x5A {
		return 0, 0, fmt.Errorf("不是 PE（没有 MZ）")
	}
	peOffset := int(binary.LittleEndian.Uint32(raw[0x3C:]))
	if peOffset <= 0 || peOffset+24+0x46 > len(raw) {
		return 0, 0, fmt.Errorf("e_lfanew 越界：0x%x", peOffset)
	}
	if raw[peOffset] != 0x50 || raw[peOffset+1] != 0x45 {
		return 0, 0, fmt.Errorf("PE 签名不对")
	}
	machine := binary.LittleEndian.Uint16(raw[peOffset+4:])
	optional := peOffset + 24
	magic := binary.LittleEndian.Uint16(raw[optional:])
	if magic != 0x10B && magic != 0x20B {
		return 0, machine, fmt.Errorf("可选头 magic 不认识：0x%x", magic)
	}
	return int(binary.LittleEndian.Uint16(raw[optional+0x44:])), machine, nil
}

func hostIsWindows() bool { return runtime.GOOS == "windows" }

// findExe 与 acceptance/72 同一套找法：环境变量优先，其次 dist/{gobuild,artifacts} 下最新的 *setup*.exe。
// 两份实现是有意的：验收程序之间不互相 import（一条挂了不该带倒另一条）。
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
	type hit struct {
		path string
		mod  time.Time
	}
	found := []hit{}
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
			found = append(found, hit{path: filepath.Join(root, entry.Name()), mod: info.ModTime()})
		}
	}
	if len(found) == 0 {
		return ""
	}
	sort.Slice(found, func(i, j int) bool { return found[i].mod.After(found[j].mod) })
	return found[0].path
}

// newestEngineVersion 从 dist/gobuild 里最新的 `deployfix-engine-<ver>.zip` 抠版本号。
// 没有引擎包（还没构建）就回空串 —— 那时跳过这条判据，而不是猜一个版本。
func newestEngineVersion() string {
	roots := []string{
		filepath.Join("dist", "gobuild"),
		filepath.Join("deployfix", "dist", "gobuild"),
	}
	bestVersion := ""
	var bestMod time.Time
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, "deployfix-engine-") || !strings.HasSuffix(name, ".zip") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if bestVersion == "" || info.ModTime().After(bestMod) {
				bestMod = info.ModTime()
				bestVersion = strings.TrimSuffix(strings.TrimPrefix(name, "deployfix-engine-"), ".zip")
			}
		}
	}
	return bestVersion
}
