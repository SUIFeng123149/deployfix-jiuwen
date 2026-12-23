// Command probe 是 `internal/diag` **回环 token 脱敏**的**判别性探针**（只问一件事）。
//
// **为什么需要它**：`acceptance/diag` 的第 2.2 条断言"包内文本里不许出现 `?token=<hex>` 的明文"。
// 但"因为 Go 真的抹了"和"因为这个 fixture 根本没造出那一段"**在断言层面长得一样** ——
// 所以本探针把现场做得跟 `acceptance/diag` **逐字相同**（同样的日志内容、同样真读真写），
// 并且**两侧都量**：
//
//	① **未脱敏**：真读的现场里那段明文**必须真的在**（证明判据不是空转）；
//	② **已脱敏**：走真 `diag.Redact` 之后**必须没了**，且 `token=***` 可见；
//	③ `diag.Redact` 是 `Collect` 的 `scrub` 走的**同一个函数**（`diag.go` 的 `scrubValues`
//	   由 `Redact`/`RedactTomlText`/`Collect.scrub` 三处共用）⇒ ②③ 一起构成"规则若被摘掉，
//	   ①②会同时红"的闭环（`probe_diag_hard.sh` 在沙盒副本上真跑这条）。
//
// 用法（判别性）：规则在位 → `PROBE_RESULT=NO_LEAK`（rc=0）；把 `tokenQueryValueRe` 那一层
// 摘掉/改回原样 → `PROBE_RESULT=LEAK`（rc=1）。
//
// **不碰真机状态**：全程在临时目录里（`os.MkdirTemp` + `defer RemoveAll`），不起引擎、
// 不写 `~/.deployfix`、不联网。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/diag"
)

// 与 `acceptance/diag` 的 fixture **逐字相同**的形态。
const (
	// loopbackToken 32 位纯 hex（`secrets.token_hex(16)` 的真形态；值是刻意明显的假值）。
	loopbackToken = "1144778899aabbccddeeff0011223344"
	engineToken   = "engine-token-must-never-leak"
	secretKey     = "sk-accept0123456789abcdef"
)

func main() { os.Exit(run()) }

func run() int {
	root, err := os.MkdirTemp("", "df-probe-diag-")
	if err != nil {
		fmt.Println("FAIL  建临时目录失败:", err)
		return 2
	}
	defer os.RemoveAll(root)

	home := filepath.Join(root, "home")
	logPath := filepath.Join(home, "engine.log")
	configPath := filepath.Join(home, "config.toml")
	if err := os.MkdirAll(home, 0o777); err != nil {
		fmt.Println("FAIL  建目录失败:", err)
		return 2
	}
	// 与 `acceptance/diag/fixture()` 同形的日志：键名式 token + 两条 `?token=<32hex>`
	// + 一条 `&token=<hex>` + 一条**不该被误伤**的短非 hex 值。
	logText := strings.Repeat("noise-line\n", 40) + "engine token=" + engineToken + "\n" +
		`INFO:     127.0.0.1:5765 - "GET /?token=` + loopbackToken + ` HTTP/1.1" 200 OK` + "\n" +
		`INFO:     127.0.0.1:6001 - "GET /api/v1/remote/sessions/b1/events?token=` +
		loopbackToken + ` HTTP/1.1" 200 OK` + "\n" +
		`INFO:     127.0.0.1:6002 - "GET /x?a=1&token=` + loopbackToken + ` HTTP/1.1" 200 OK` + "\n" +
		"note: token=abc 是不该被误伤的普通文本\n" +
		"bad\xff\xfebytes\n" + "tail-marker\n"
	if err := os.WriteFile(logPath, []byte(logText), 0o600); err != nil {
		fmt.Println("FAIL  写日志失败:", err)
		return 2
	}
	if err := os.WriteFile(configPath, []byte("[llm]\napi_key = \""+secretKey+"\"\n"), 0o600); err != nil {
		fmt.Println("FAIL  写配置失败:", err)
		return 2
	}

	deps := diag.System()
	deps.Environ = func() map[string]string { return map[string]string{"DEPLOYFIX_HOME": home} }
	deps.AppDir = func() string { return home }
	deps.ConfigPath = func() string { return configPath }
	deps.EngineLogPath = func() string { return logPath }
	deps.EngineInfo = nil
	deps.BuildCaps = nil
	deps.ListToolchains = nil
	deps.RunSelfcheck = nil
	deps.ListSessions = func(int) (any, error) { return []any{}, nil }

	bundle := deps.Collect(diag.CollectOptions{Config: map[string]any{"port": 8760},
		Sessions: 20, LogTailBytes: 2000})

	// ── ① 未脱敏的真现场：明文必须真的在（否则"没命中"可能只是没造出来）──
	raw, err := os.ReadFile(logPath)
	if err != nil {
		fmt.Println("FAIL  读回真日志失败:", err)
		return 2
	}
	rawText := string(raw)
	rawHasToken := strings.Contains(rawText, loopbackToken)
	rawHasAccessLine := strings.Contains(rawText, `GET /?token=`)

	log := string(bundle.Files["engine.log"])
	if log == "" {
		fmt.Println("FAIL  engine.log 没进包 —— 现场没造出来，判据空转")
		return 2
	}
	// ② 包内（真 Collect，走 scrub）里的明文
	leaked := strings.Contains(log, loopbackToken)
	masked := strings.Contains(log, "token=***")

	// ③ 同一个规则函数（`Collect` 的 scrub 与 `diag.Redact` 共用 `scrubValues`）
	redacted, _ := diag.Redact(rawText).(string)
	ruleHasToken := strings.Contains(redacted, loopbackToken)
	ruleMasked := strings.Contains(redacted, "token=***")
	// 保守性：短的非 hex 值不许被误伤
	shortSafe := strings.Contains(redacted, "token=abc")

	fmt.Printf("  真读真写：包内 engine.log %d 字节\n", len(log))
	fmt.Printf("  ① 真现场里明文在？ %v   有 access 行？ %v\n", rawHasToken, rawHasAccessLine)
	fmt.Printf("  ② 包内（真 Collect）明文还在？ %v；`token=***` 在？ %v\n", leaked, masked)
	fmt.Printf("  ③ 同一规则跑原文：明文还在？ %v；`token=***` 在？ %v；`token=abc` 未被误伤？ %v\n",
		ruleHasToken, ruleMasked, shortSafe)
	fmt.Printf("  · 键名式 `engine token=<值>`（不在本轨防线内，两侧一致保留）？ %v\n",
		strings.Contains(log, "engine token="+engineToken))

	switch {
	case !rawHasToken || !rawHasAccessLine:
		fmt.Println("FAIL  现场里就没有那段明文 —— 判据会空转（fixture 得先造出来）")
		return 2
	case leaked || ruleHasToken:
		fmt.Println("PROBE_RESULT=LEAK（回环 token 明文进了包 / 规则没生效 —— 加固规则被摘掉时就是这条红）")
		return 1
	case !masked || !ruleMasked:
		fmt.Println("PROBE_RESULT=NO_MASK（明文没了但看不到 `token=***` —— 不是被这条规则抹的）")
		return 1
	case !shortSafe:
		fmt.Println("PROBE_RESULT=OVERREACH（普通文本 `token=abc` 被误伤 —— 规则不够保守）")
		return 1
	}
	fmt.Println("PROBE_RESULT=NO_LEAK")
	return 0
}
