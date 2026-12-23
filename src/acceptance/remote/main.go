// Command remote 是 **P1 第八包的真机验收**：远程目标/传输层（`internal/remote`）。
//
// 为什么必须真机：金标把 argv/文案逐字冻住了，但**冻不住装配** —— 真 `ssh` 到底在不在、
// 带密码时那个 0600 临时文件是不是真被删掉、真探测会不会"挂住不返回"。这三件事只有真机判。
//
// 判据：
//  1. 目标解析与命令形态（纯逻辑，两个平台都跑）；
//  2. **快速失败**：探测一个**没人监听**的本机端口 → 必须"不可达 + 有可读原因 + 限时内返回"
//     （`BatchMode=yes` + `ConnectTimeout=10` 的意义就在这里：绝不交互、绝不挂住）；
//  3. **密码不进 argv**：带密码的目标，argv 里不能出现秘密，且环境里要给 `SSH_ASKPASS`；
//  4. **秘密的存活期 = 一次调用**：临时秘密文件在调用期间存在且是 **0600**，`close` 之后
//     文件与目录都不在了（Windows 源码运行会"如实拒绝"，也判通过 —— 那是既定行为）；
//  5. 分发包版本读取（真 zip / 真目录）与"复用还是推送"的三条分支；
//  6. 真 ssh 能用时，把 DNS 失败与连接被拒的**文案**也核一遍；用不了（沙箱拦进程树）就 `WARN`
//     并把原始输出贴出来（PLAYBOOK §2.3：`WARN` 不计入失败，但必须带证据）。
//
// 用法：`remote-accept.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/remote"
)

var failures int

func main() {
	os.Exit(run())
}

func run() int {
	env := remote.System()
	fmt.Println("== internal/remote · 远程目标与传输层（真机验收）==")
	fmt.Printf("  平台    : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	sshPath := lookSSH()
	sshCode, sshText := sshVersion()
	fmt.Printf("  ssh     : %q\n", sshPath)
	fmt.Printf("  ssh -V  : rc=%d 输出=%q\n\n", sshCode, sshText)

	checkParse()

	// ② 快速失败：探测一个没人监听的本机端口
	dead := mustTarget("127.0.0.1:1")
	started := time.Now()
	result, err := remote.Probe(dead, env)
	elapsed := time.Since(started)
	if err != nil {
		check("2.1 探测不可达目标：如实报错（不是崩）", false, err.Error())
	} else {
		check("2.1 探测不可达目标：reachable=false 且有可读原因",
			!result.Reachable && result.Error != "",
			fmt.Sprintf("reachable=%v error=%q", result.Reachable, trim(result.Error)))
		check("2.2 快速失败：限时内返回（BatchMode + ConnectTimeout）", elapsed < 25*time.Second,
			fmt.Sprintf("耗时 %.1fs", elapsed.Seconds()))
	}
	if sshPath == "" {
		warn("2.3 本机没有 ssh → 上面的探测走的是「本机没有 ssh 命令」这条如实降级路径", "")
	}

	// ③④ 密码交付：不进 argv、临时文件 0600、用完即删
	checkAskpass(env)

	// ⑤ 分发包
	checkBundles()

	// ⑥ 真 ssh 可用时，把两条典型失败文案核一遍
	checkRemoteTexts(env, sshPath)

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// checkParse 目标解析与命令形态（两个平台都能判）。
func checkParse() {
	target, err := remote.ParseTarget("root@example.com:2222")
	if err != nil {
		check("1.1 解析 user@host:port", false, err.Error())
		return
	}
	check("1.1 解析 user@host:port",
		target.Dest() == "root@example.com" && target.Label() == "root@example.com:2222",
		fmt.Sprintf("dest=%s label=%s", target.Dest(), target.Label()))

	argv := strings.Join(target.SSHArgv("uname -s"), " ")
	check("1.2 命令形态：BatchMode 在、端口/主机在",
		strings.Contains(argv, "BatchMode=yes") && strings.Contains(argv, "-p 2222") &&
			strings.HasSuffix(argv, "root@example.com uname -s"), argv)

	if _, err := remote.ParseTarget("::1"); err == nil {
		check("1.3 坏目标（裸 IPv6）被拒绝", false, "居然解析成功了")
	} else {
		check("1.3 坏目标（裸 IPv6）被拒绝", strings.Contains(err.Error(), "目标格式不对"),
			trim(err.Error()))
	}
}

// checkAskpass 密码交付的三条硬判据（**这一层最危险的失败模式**）。
func checkAskpass(env remote.Env) {
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		check("3.1 造带密码的目标", false, err.Error())
		return
	}
	secret := "p@ss-w0rd-口令-🔐"
	target.AskpassSecret = secret
	argv := target.SSHArgv("true")
	check("3.1 密码不进 argv", !strings.Contains(strings.Join(argv, " "), secret),
		fmt.Sprintf("argv=%s", strings.Join(argv, " ")))
	check("3.2 有密码时放开密码认证（去掉 BatchMode）",
		!strings.Contains(strings.Join(argv, " "), "BatchMode=yes") &&
			strings.Contains(strings.Join(argv, " "), "NumberOfPasswordPrompts=1"),
		strings.Join(argv, " "))

	helper, closeScope, err := target.AskpassScope(env)
	if err != nil {
		// Windows 源码运行：**如实拒绝**（没有 exe 能当 ssh 的 askpass 助手）——这是既定行为
		check("3.3 拿不到 askpass 助手时如实报错（Windows 源码运行）",
			strings.Contains(err.Error(), "打包版") || strings.Contains(err.Error(), "凭据"),
			trim(err.Error()))
		return
	}
	defer closeScope()
	path := helper["DEPLOYFIX_ASKPASS_FILE"]
	if path == "" {
		check("3.3 助手环境里有秘密文件路径", false, fmt.Sprintf("env=%v", helper))
		return
	}
	info, statErr := os.Stat(path)
	mode := os.FileMode(0)
	if statErr == nil {
		mode = info.Mode().Perm()
	}
	check("3.3 秘密文件存在且是 0600", statErr == nil && mode == 0o600,
		fmt.Sprintf("path=%s mode=%#o err=%v", path, mode, statErr))
	check("3.4 助手环境里传的是路径（不是秘密本身）",
		!strings.Contains(fmt.Sprint(helper), secret), fmt.Sprintf("env=%v", helper))
	closeScope()
	_, afterErr := os.Stat(path)
	_, dirErr := os.Stat(filepath.Dir(path))
	check("3.5 用完即删：秘密文件与临时目录都不在了",
		os.IsNotExist(afterErr) && os.IsNotExist(dirErr),
		fmt.Sprintf("文件 err=%v 目录 err=%v", afterErr, dirErr))
}

// checkBundles 分发包版本 + "复用还是推送"三条分支（用真 zip / 真目录）。
func checkBundles() {
	dir, err := os.MkdirTemp("", "df-accept-remote-")
	if err != nil {
		check("5.1 建临时目录", false, err.Error())
		return
	}
	defer os.RemoveAll(dir)

	zipPath := filepath.Join(dir, "bundle.zip")
	if err := writeBundleZip(zipPath, "0.1.0"); err != nil {
		check("5.1 造真 zip 分发包", false, err.Error())
		return
	}
	check("5.1 从真 zip 里读到版本", remote.BundleVersion(zipPath) == "0.1.0",
		fmt.Sprintf("version=%q", remote.BundleVersion(zipPath)))
	dirBundle := filepath.Join(dir, "bundle-dir")
	if err := os.MkdirAll(dirBundle, 0o777); err != nil {
		check("5.2 造目录分发包", false, err.Error())
		return
	}
	writeFile(filepath.Join(dirBundle, "bundle.json"), `{"version": "2.0.0"}`)
	check("5.2 从真目录里读到版本", remote.BundleVersion(dirBundle) == "2.0.0",
		fmt.Sprintf("version=%q", remote.BundleVersion(dirBundle)))

	probe := remote.ProbeResult{Reachable: true, OSName: "linux", Python: "/usr/bin/python3"}
	plan := remote.PlanBootstrap(mustTarget("root@host"), zipPath, probe, false)
	check("5.3 远端没装 → push", plan.Action == "push" && len(plan.Steps) == 3,
		fmt.Sprintf("action=%s steps=%d", plan.Action, len(plan.Steps)))
	probe.Installed = true
	probe.InstalledVersion = "0.1.0"
	plan = remote.PlanBootstrap(mustTarget("root@host"), zipPath, probe, false)
	check("5.4 版本一致 → reuse", plan.Action == "reuse", fmt.Sprintf("action=%s reason=%s",
		plan.Action, plan.Reason))
	plan = remote.PlanBootstrap(mustTarget("root@host"), zipPath, remote.ProbeResult{}, false)
	check("5.5 不可达 → blocked", plan.Action == "blocked", fmt.Sprintf("action=%s reason=%s",
		plan.Action, plan.Reason))
}

// checkRemoteTexts 真 ssh 跑得动时，把两条典型失败的**文案**核一遍。
func checkRemoteTexts(env remote.Env, sshPath string) {
	if sshPath == "" {
		warn("6.0 本机没有 ssh → 跳过真实失败文案的核对", "")
		return
	}
	dns := mustTarget("no-such-host.invalid")
	if result, err := remote.Probe(dns, env); err == nil {
		if result.Reachable {
			check("6.1 DNS 失败：必须不可达", false, "居然可达")
		} else if strings.Contains(result.Error, "主机名解析失败") {
			check("6.1 DNS 失败：文案指向「检查拼写与 DNS/VPN」", true, trim(result.Error))
		} else {
			warn("6.1 拿到的是「别的失败形态」（沙箱把 ssh 的进程树拦了？）",
				fmt.Sprintf("error=%q raw=%q", trim(result.Error), trim(result.Raw)))
		}
	} else {
		warn("6.1 DNS 探测抛错（如实上抛）", trim(err.Error()))
	}
	refused := mustTarget("127.0.0.1:1")
	if result, err := remote.Probe(refused, env); err == nil && !result.Reachable {
		if strings.Contains(result.Error, "连接被拒") {
			check("6.2 连接被拒：文案指向「确认 sshd 在跑、端口是否正确」", true, trim(result.Error))
		} else {
			warn("6.2 拿到的是「别的失败形态」", fmt.Sprintf("error=%q raw=%q",
				trim(result.Error), trim(result.Raw)))
		}
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func mustTarget(spec string) remote.Target {
	target, err := remote.ParseTarget(spec)
	if err != nil {
		panic(err)
	}
	return target
}

// lookSSH 找 ssh（与 `remote.System()` 的 `Which` 同一口径）。
func lookSSH() string {
	found, err := exec.LookPath("ssh")
	if err != nil {
		return ""
	}
	return found
}

// sshVersion 跑 `ssh -V`（**Windows 上它不往管道写** —— 这是 v0.27.0 的真机实测，
// 所以只当"证据"打印，不当判据）。
func sshVersion() (int, string) {
	if lookSSH() == "" {
		return -1, ""
	}
	result, err := proc.RunText([]string{"ssh", "-V"}, proc.Options{Timeout: 15 * time.Second})
	if result == nil {
		return -1, fmt.Sprint(err)
	}
	return result.ReturnCode, trim(result.Stdout + result.Stderr)
}

func writeBundleZip(path, version string) error {
	handle, err := os.Create(path)
	if err != nil {
		return err
	}
	defer handle.Close()
	writer := zip.NewWriter(handle)
	entry, err := writer.Create("bundle.json")
	if err != nil {
		return err
	}
	if _, err := entry.Write([]byte(`{"version": "` + version + `"}`)); err != nil {
		return err
	}
	return writer.Close()
}

func writeFile(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Println("WARN  写文件失败:", err)
	}
}

func check(name string, ok bool, evidence string) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, evidence)
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, evidence)
}

func warn(name, evidence string) {
	fmt.Printf("WARN  %s — %s\n", name, evidence)
}

func trim(text string) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
	if len([]rune(joined)) > 240 {
		joined = string([]rune(joined)[:240]) + "…"
	}
	return joined
}
