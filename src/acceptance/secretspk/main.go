// Command secretspk 是 **P1 第六包的真机验收**：私钥权限收紧（`internal/secrets`）。
//
// 为什么必须真机：这一层修过的两条事故都只在真实系统上现形 ——
//   - **v0.49.1**：Windows 上先 `/inheritance:r` 再授权，把**用户自己**也锁在外面
//     （自家脚本都读不回文件）；
//   - **v0.56.46**：`USERNAME` 为空时 `icacls … ":F"` **静默成功**，却把完全控制授给了伪主体
//     `BUILTIN\BUILTIN`（S-1-5-32）→ OpenSSH 认定"这把私钥别人也能读"而**拒用私钥**
//     （用户报的「原来用私钥能连的机器突然连不上」）。
//
// 判据（在**真 Windows** 上逐条跑，也在 POSIX 上跑同一套逻辑）：
//  1. 先故意把权限**放宽**（Windows: `icacls … /grant *S-1-1-0:R`（Everyone）；POSIX: chmod 0644）
//     → `PrivateKeyIsLoose` 必须是 **true**（先证明"能看出松"）；
//  2. `EnsurePrivateKey` → `ok:true`、`changed:true`；
//  3. 收紧后再判 → 必须是 **false**（不假装成功）；
//  4. **独立复核**（不看函数返回值）：Windows 上直接看 `icacls` 原文里还有没有
//     `Everyone`/`BUILTIN\BUILTIN`；POSIX 上看 `stat` 的权限位；
//  5. **自己还读得回文件内容**（v0.49.1 的教训：不能收紧到连自己都读不了）。
//
// 用法：`secretspk.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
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
	env := secrets.System()
	fmt.Println("== internal/secrets · 私钥权限收紧（真机验收）==")
	fmt.Printf("  平台    : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("  Windows : %v（Python 的 `os.name == \"nt\"`）\n", env.Windows)
	fmt.Printf("  当前用户: %q\n\n", currentPrincipal(env))

	dir, err := os.MkdirTemp("", "df-accept-pk-")
	if err != nil {
		fmt.Println("FAIL  建临时目录失败:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "id_ed25519")
	content := "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-for-acceptance\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Println("FAIL  写假私钥失败:", err)
		return 1
	}

	// ① 先放宽（证明"能看出松"）
	looseEvidence := loosen(path, env)
	check("1.1 放宽权限的步骤成功", looseEvidence != "", looseEvidence)
	loose, known := secrets.PrivateKeyIsLoose(path, env)
	check("1.2 放宽后 PrivateKeyIsLoose 判成「松」", known && loose,
		fmt.Sprintf("loose=%v known=%v", loose, known))

	// ② 收紧
	result := secrets.EnsurePrivateKey(path, env)
	check("2.1 EnsurePrivateKey 报成功", result["ok"] == true, fmt.Sprintf("%v", result["message"]))
	check("2.2 EnsurePrivateKey 报「改动过」", result["changed"] == true,
		fmt.Sprintf("changed=%v mode=%v", result["changed"], result["mode"]))

	// ③ 收紧后再判
	tight, known := secrets.PrivateKeyIsLoose(path, env)
	check("3.1 收紧后 PrivateKeyIsLoose 判成「紧」", known && !tight,
		fmt.Sprintf("loose=%v known=%v", tight, known))

	// ④ 独立复核（不看函数返回值）
	if env.Windows {
		raw := icaclsText(path)
		bad := []string{}
		for _, name := range []string{"Everyone", `BUILTIN\BUILTIN`, `BUILTIN\Users`,
			"Authenticated Users"} {
			if strings.Contains(strings.ToLower(raw), strings.ToLower(name)) {
				bad = append(bad, name)
			}
		}
		check("4.1 icacls 原文里没有其它主体（Everyone/BUILTIN\\BUILTIN/BUILTIN\\Users/…）",
			len(bad) == 0,
			fmt.Sprintf("仍在的主体=%v｜icacls 原文=%s", bad, rawLines(raw)))
		check("4.2 原文里「本人」那一行被认出来了（拿得到域名限定名）",
			!strings.Contains(strings.ToLower(raw), "<unknown>"),
			fmt.Sprintf("whoami=%s", rawLines(whoamiRaw())))
	} else {
		info, err := os.Stat(path)
		perm := os.FileMode(0)
		if err == nil {
			perm = info.Mode().Perm()
		}
		check("4.1 stat 权限位是 0600", perm == 0o600, fmt.Sprintf("mode=%#o", perm))
	}

	// ⑤ 自己还读得回（v0.49.1 的教训）
	back, err := os.ReadFile(path)
	check("5.1 收紧后自己仍然读得回文件内容", err == nil && string(back) == content,
		fmt.Sprintf("err=%v 长度=%d（期望 %d）", err, len(back), len(content)))

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// loosen 故意把权限放宽（Windows: Everyone 可读；POSIX: 0644）。
func loosen(path string, env secrets.Env) string {
	if env.Windows {
		code, out := runCmd([]string{"icacls", path, "/grant", "*S-1-1-0:R"}, 20*time.Second)
		return fmt.Sprintf("icacls /grant *S-1-1-0:R → rc=%d %s", code, oneLine(out))
	}
	if err := os.Chmod(path, 0o644); err != nil {
		return "chmod 0644 失败: " + err.Error()
	}
	return "chmod 0644 → 已放宽（同组/其它用户可读）"
}

func icaclsText(path string) string {
	_, out := runCmd([]string{"icacls", path}, 20*time.Second)
	return out
}

func whoamiRaw() string {
	_, out := runCmd([]string{"whoami", "/user", "/fo", "csv", "/nh"}, 20*time.Second)
	return out
}

// rawLines 保留换行（诊断用：解析器看到的就是这些行）。
func rawLines(text string) string {
	lines := []string{}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		lines = append(lines, strings.TrimRight(line, "\r"))
	}
	return strings.Join(lines, "⏎")
}

func currentPrincipal(env secrets.Env) string {
	if !env.Windows {
		return "(POSIX：按权限位判)"
	}
	// 复用产品逻辑的口径：先 whoami 拿 SID/名字
	_, sid := whoami()
	if sid != "" {
		return "*" + sid
	}
	return ""
}

func whoami() (string, string) {
	code, out := runCmd([]string{"whoami", "/user", "/fo", "csv", "/nh"}, 20*time.Second)
	if code != 0 {
		return "", ""
	}
	text := strings.TrimSpace(out)
	head := strings.Trim(strings.TrimSpace(strings.Split(text, ",")[0]), `"`)
	sid := ""
	if index := strings.Index(text, "S-1-5-21"); index >= 0 {
		sid = strings.Trim(strings.TrimSpace(strings.Split(text[index:], ",")[0]), `"`)
	}
	return head, sid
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
