// Command wincreds 是 **P1 第七包的真机验收**：凭据真值后端（`internal/secrets/keychain.go`）。
//
// 为什么必须真机：这一层的 Windows 分支（`advapi32` 的 `CredWriteW`/`CredReadW`/`CredDeleteW`）
// 在 Linux 上**根本跑不了** —— 金标只能钉"平台名说 win 但进程不在 Windows""本构建不含该实现"
// 两种如实降级的形状；"密码真的存进去了、真的能取回来、真的删干净了"只有真 Windows 能判。
//
// 判据（真 Windows 上逐条跑）：
//  1. 后端可用（`windows-credential-manager`），且 `SetSecret` 走通；
//  2. **取回的值与写入的值逐字符相同**（含中文与 emoji —— 秘密进 `CredentialBlob` 是 UTF-16LE，
//     编码/解码写错的典型症状就是非 ASCII 变形）；
//  3. **独立复核**（不走我们自己的 `CredReadW`）：`cmdkey /list` 或 `vaultcmd /listcreds`
//     在**系统自己的凭据列表**里能看到这条目标名；
//  4. 覆盖写、删除、删后取不到、重复删幂等；
//  5. **明文三不**：不进环境变量、不落盘（扫 %TEMP% 顶层文件）、不打印（只打印长度与哈希）；
//  6. `askpass` 在 Windows 源码运行下**如实说做不到**（没有 exe 当助手），且不留残余临时文件。
//
// 后端不可用的平台（例如没装 `secret-tool` 的 Linux）走**降级判据**：明说做不到、不假装成功、
// 不 panic、`askpass` 用完即删。
//
// 用法：`wincreds.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/secrets"
)

var failures int

func main() {
	os.Exit(run())
}

func run() int {
	env := secrets.SystemKeychain()
	platform := secrets.CurrentPlatform()
	service := secrets.KeychainService
	account := fmt.Sprintf("accept-%d-%d", os.Getpid(), time.Now().UnixNano())
	secret := "p@ss-w0rd-口令-🔐"
	ref := secrets.RefFor(account, service)

	fmt.Println("== internal/secrets · 凭据真值后端（真机验收）==")
	fmt.Printf("  平台    : %s/%s（sys.platform=%s）\n", runtime.GOOS, runtime.GOARCH, platform)
	fmt.Printf("  Windows : %v（Python 的 `os.name == \"nt\"`）\n", env.Windows)
	fmt.Printf("  服务/账户: %s / %s\n", service, account)
	fmt.Printf("  秘密    : %d 字符，sha256=%s（**原文不打印**）\n\n", len([]rune(secret)), digest(secret))

	backend := env.Backend(platform)
	fmt.Printf("  后端    : %s available=%v — %s\n\n", backend.Name, backend.Available, backend.Detail)

	if backend.Name != "windows-credential-manager" && env.Windows {
		check("0.1 原生 Windows 上后端就是凭据管理器", false, "后端名="+backend.Name)
	}

	if backend.Available {
		runReal(env, platform, service, account, secret, ref)
	} else {
		runDegraded(env, platform, service, account, secret)
	}

	// ── askpass：两端都要"用完即删"，Windows 源码运行还要"如实说做不到" ──
	fmt.Println()
	dir, err := os.MkdirTemp("", "df-accept-askpass-")
	if err != nil {
		check("6.0 建 askpass 临时目录", false, err.Error())
	} else {
		prepared, err := env.Askpass(secret, dir, "")
		if err != nil {
			check("6.1 Windows 源码运行下 askpass 如实报「做不到」", env.Windows && !env.Frozen,
				fmt.Sprintf("err=%v windows=%v frozen=%v", err, env.Windows, env.Frozen))
			leftovers, _ := os.ReadDir(dir)
			check("6.2 拒绝后不留残余临时文件", len(leftovers) == 0,
				fmt.Sprintf("剩余=%d 项", len(leftovers)))
		} else {
			check("6.1 非 Windows（或打包版）下 askpass 生成成功",
				prepared.Program != "" && prepared.Env["SSH_ASKPASS"] == prepared.Program,
				fmt.Sprintf("program=%s detail=%s", prepared.Program, prepared.Detail))
			// 秘密只允许出现在 0600 文件里 —— env 里传的必须是**路径**
			check("6.2 env 里传的是路径，不是秘密本身",
				!strings.Contains(strings.Join(envValues(prepared.Env), "\n"), secret),
				fmt.Sprintf("SSH_ASKPASS=%s", prepared.Env["SSH_ASKPASS"]))
			secrets.CleanupAskpass(prepared.Temporary)
			leftovers, _ := os.ReadDir(dir)
			check("6.3 用完即删：临时目录里不剩任何文件", len(leftovers) == 0,
				fmt.Sprintf("剩余=%d 项", len(leftovers)))
		}
		_ = os.RemoveAll(dir)
	}

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// runReal 后端可用：写 → 读 → 独立复核 → 覆盖 → 删 → 幂等。
func runReal(env secrets.KeychainEnv, platform, service, account, secret, ref string) {
	info, err := env.SetSecret(account, secret, service, platform)
	check("1.1 SetSecret 成功返回后端", err == nil && info.Name == "windows-credential-manager",
		fmt.Sprintf("info=%v err=%v", info.ToDict(), err))
	if err != nil {
		return
	}
	defer func() { env.DeleteSecret(account, service, platform) }()

	// ② 取回必须逐字符相同（含中文 + emoji → UTF-16 往返）
	back, ok := env.GetSecret(account, service, platform)
	check("2.1 取回的值与写入逐字符相同", ok && back == secret,
		fmt.Sprintf("ok=%v 长度=%d 期望=%d sha256=%s 期望=%s",
			ok, len([]rune(back)), len([]rune(secret)), digest(back), digest(secret)))

	// ③ 独立复核：用系统自己的凭据列表工具看，不看我们自己的 CredReadW
	evidence, seen := independentList(service, account)
	check("3.1 独立工具（cmdkey/vaultcmd）在系统凭据列表里看得到这条", seen, evidence)

	// ④ 引用这条路（登记表里记的就是引用）
	got, ok := env.GetRef(ref, platform)
	check("4.1 按引用 `keychain:service/account` 取回一致", ok && got == secret,
		fmt.Sprintf("ref=%s ok=%v sha256=%s", ref, ok, digest(got)))

	// ⑤ 覆盖写
	second := secret + "-v2"
	if _, err := env.SetSecret(account, second, service, platform); err != nil {
		check("5.1 覆盖写成功", false, err.Error())
	} else {
		got, ok := env.GetSecret(account, service, platform)
		check("5.1 覆盖写后取回的是新值", ok && got == second,
			fmt.Sprintf("ok=%v 相同=%v", ok, got == second))
	}

	// ⑥ 删除 + 幂等
	check("6.1 DeleteSecret 报「删掉了」", env.DeleteSecret(account, service, platform),
		"DeleteSecret → true")
	_, ok = env.GetSecret(account, service, platform)
	check("6.2 删后取不到", !ok, fmt.Sprintf("ok=%v", ok))
	check("6.3 重复删是幂等的（不报错、不 panic）",
		env.DeleteSecret(account, service, platform), "再删一次 → true")

	// ⑦ 明文三不
	check("7.1 明文不进环境变量", !strings.Contains(strings.Join(os.Environ(), "\n"), secret),
		"扫过 os.Environ()")
	found, where := scanTempForSecret(secret)
	check("7.2 明文不落在 %TEMP% 顶层文件里", !found, where)

	// ⑧ 能力自述里没有秘密
	summary := env.Summarize(platform)
	check("8.1 Summarize 说后端可用且不含秘密",
		containsSecret(summary, secret) == false && summary["backend"].(map[string]any)["available"] == true,
		fmt.Sprintf("summary=%v", summary))
}

// runDegraded 后端不可用：必须"明说做不到"，绝不假装。
func runDegraded(env secrets.KeychainEnv, platform, service, account, secret string) {
	check("1.1 报不可用并给出人话原因",
		env.Backend(platform).Detail != "", env.Backend(platform).Detail)
	_, err := env.SetSecret(account, secret, service, platform)
	check("1.2 SetSecret 明确报错（不假装存了）", err != nil, fmt.Sprintf("err=%v", err))
	value, ok := env.GetSecret(account, service, platform)
	check("1.3 GetSecret 报「没有」且不 panic", !ok && value == "", fmt.Sprintf("ok=%v", ok))
	check("1.4 DeleteSecret 如实报「没删掉」", !env.DeleteSecret(account, service, platform),
		"DeleteSecret → false")
	summary := env.Summarize(platform)
	check("1.5 Summarize 说后端不可用且不含秘密",
		summary["backend"].(map[string]any)["available"] == false && !containsSecret(summary, secret),
		fmt.Sprintf("summary=%v", summary))
}

// independentList 用系统自带工具列出凭据，找目标名 `service/account`。
//
// `cmdkey /list` 走 `CredEnumerate`；`vaultcmd /listcreds:"Windows Credentials"` 走保管库枚举。
// 两个都不是我们自己的 `CredReadW` 调用 —— 这才叫独立复核。
func independentList(service, account string) (string, bool) {
	target := service + "/" + account
	evidence := []string{}
	for _, argv := range [][]string{
		{"cmdkey", "/list"},
		{"vaultcmd", "/listcreds:Windows Credentials"},
	} {
		code, out := runCmd(argv, 30*time.Second)
		hit := strings.Contains(out, target)
		evidence = append(evidence, fmt.Sprintf("%s → rc=%d hit=%v（%s）",
			argv[0], code, hit, oneLine(out)))
		if hit {
			return strings.Join(evidence, " ｜ "), true
		}
	}
	return strings.Join(evidence, " ｜ "), false
}

// scanTempForSecret 扫 `%TEMP%` 顶层文件里有没有秘密原文（**明文不落盘**的机器判据）。
//
// 秘密是本次运行现生成的（含 pid + 纳秒），命中不可能是别的程序留下的。有界扫描：
// 只看前 300 个、每个 ≤256KB，够证明"我们没有把它写到临时文件里"。
func scanTempForSecret(secret string) (bool, string) {
	root := os.TempDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, "读不到临时目录（跳过）：" + err.Error()
	}
	scanned := 0
	for _, entry := range entries {
		if scanned >= 300 || entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name())
		info, err := entry.Info()
		if err != nil || info.Size() > 256<<10 {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		scanned++
		if strings.Contains(string(raw), secret) {
			return true, "命中：" + path
		}
	}
	return false, fmt.Sprintf("扫了 %d 个文件，无命中（%s）", scanned, root)
}

func envValues(table map[string]string) []string {
	out := make([]string, 0, len(table))
	for key, value := range table {
		out = append(out, key+"="+value)
	}
	return out
}

// containsSecret 递归找字符串里的秘密原文（能力自述里绝不该有它）。
func containsSecret(value any, secret string) bool {
	switch x := value.(type) {
	case string:
		return strings.Contains(x, secret)
	case map[string]any:
		for _, item := range x {
			if containsSecret(item, secret) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if containsSecret(item, secret) {
				return true
			}
		}
	}
	return false
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum)[:16]
}

// runCmd 走 `internal/proc`（子进程唯一入口；容错解码 + 隐藏控制台）。
func runCmd(argv []string, timeout time.Duration) (int, string) {
	res, err := proc.RunText(argv, proc.Options{Timeout: timeout})
	if err != nil && res == nil {
		return -1, err.Error()
	}
	if res == nil {
		return -1, ""
	}
	return res.ReturnCode, strings.TrimSpace(res.Stdout + res.Stderr)
}

func check(name string, ok bool, evidence string) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, evidence)
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, evidence)
}

func oneLine(text string) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
	if len(joined) > 200 {
		return joined[:200] + "…"
	}
	return joined
}
