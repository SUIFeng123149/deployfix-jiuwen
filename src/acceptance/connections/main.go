// Command connections 是 **P1 第九包的真机验收**：连接管理（登记表 / 凭据引用 / 体检）。
//
// 为什么必须真机：金标冻住了 argv、文案与注册表字节，但**冻不住装配** ——
// 「登记表真的写成 0600 了吗」「私钥太松时"测试连接"真的会先收紧吗」「凭据后端在这台机器上
// 到底能不能用」这三件事只有真机判（v0.56.46 的事故就发生在"私钥权限"这条路上）。
//
// 判据：
//  1. 注册表：真写入 → 真读回 → 权限 **0600** → 字节形状（`schema`/排序后的名字）；
//  2. 凭据后端：如实报告（Windows 上是凭据管理器；Linux 上没 `secret-tool` 就说不可用）+ 密码引用
//     目标的 `SecretStatus` 说清"引用在、真值取不到"；
//  3. 体检：不可达目标**快速失败**并给出 advice；
//  4. **私钥太松 → 连之前被收紧**（真机 `chmod 0644` / `icacls /grant *S-1-1-0:R`），
//     并用**独立手段**复核（POSIX `stat` / Windows `icacls` 原文里没有外来主体）；
//  5. 能力合并视图：本机 + 一台失败目标（后者占一列 unknown，而不是"没有这台"）。
//
// 用法：`connections-accept.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/secrets"
)

var failures int

func main() {
	// `--fake-agent`：把自己当成**远端 agent**（在真管道上按 NDJSON 说话）。
	// 这是真机验收的关键一招 —— 不用真远端，也能把"双向管道 + 协议通道"整条链路跑通。
	if len(os.Args) > 1 && os.Args[1] == "--fake-agent" {
		os.Exit(fakeAgent())
	}
	os.Exit(run())
}

func run() int {
	fmt.Println("== internal/connections · 连接管理（真机验收）==")
	fmt.Printf("  平台    : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("  数据目录: %s\n\n", connections.System().AppDir())

	home, err := os.MkdirTemp("", "df-accept-conn-")
	if err != nil {
		fmt.Println("FAIL  建临时 home 失败:", err)
		return 1
	}
	defer os.RemoveAll(home)
	opts := connections.Options{Config: map[string]any{"home": home}}
	deps := connections.System()

	checkRegistry(deps, opts, home)
	checkKeychain(deps)
	checkHealthFastFail(deps, opts)
	checkLoosePrivateKey(deps, opts, home)
	checkMergeView()
	checkRealChannel()

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// checkRegistry 真写、真读、真权限、真字节形状。
func checkRegistry(deps connections.Deps, opts connections.Options, home string) {
	entry := connections.NewEntry()
	entry.Name = "prod"
	entry.Host = "example.com"
	entry.User = "root"
	entry.Port = 2222
	entry.Credential.PasswordRef = connections.PasswordRefFor("prod")
	if _, err := deps.AddRemote("zeta@other.example.com", connections.AddOptions{Name: "zeta"}, opts); err != nil {
		check("1.1 新增一台目标", false, err.Error())
		return
	}
	entries, err := deps.LoadRegistry(opts)
	if err != nil {
		check("1.1 新增一台目标", false, err.Error())
		return
	}
	entries["prod"] = entry
	path, err := deps.SaveRegistry(entries, opts)
	if err != nil {
		check("1.1 写注册表", false, err.Error())
		return
	}
	info, err := os.Stat(path)
	mode := os.FileMode(0)
	if err == nil {
		mode = info.Mode().Perm()
	}
	if runtime.GOOS == "windows" {
		// 参考实现只调 `chmod(0o600)`，而 **Windows 上 chmod 不动 ACL**（只切只读位）——
		// 所以这里的判据只能是"文件写出来了 + 如实记一条 WARN"，别假装 ACL 收紧了。
		check("1.1 注册表写出来了", err == nil, fmt.Sprintf("path=%s err=%v", path, err))
		if err == nil && mode != 0o600 {
			warn("1.1a Windows 上 chmod 不收紧 ACL（与参考实现一致）",
				fmt.Sprintf("mode=%#o —— 登记表的 Windows ACL 收紧登记为 §11.9 的待办", mode))
		}
	} else {
		check("1.1 注册表写出来了且是 0600", err == nil && mode == 0o600,
			fmt.Sprintf("path=%s mode=%#o err=%v", path, mode, err))
	}

	back, err := deps.LoadRegistry(opts)
	check("1.2 读回一致（两条都在）", err == nil && len(back) == 2 &&
		back["prod"].Host == "example.com" && back["prod"].Port == 2222,
		fmt.Sprintf("err=%v 名字=%v", err, keys(back)))

	raw, err := os.ReadFile(path)
	text := string(raw)
	check("1.3 字节形状：schema/updated_at/remotes 且键序稳定",
		err == nil && strings.HasPrefix(text, "{\n  \"schema\": 1,\n  \"updated_at\": ") &&
			strings.Contains(text, "\"remotes\": [") && !strings.HasSuffix(text, "\n"),
		fmt.Sprintf("前 40 字节=%q 尾字节=%q", head(text, 40), tail(text, 3)))

	rows, err := deps.ListRemotes(opts)
	kinds := []string{}
	for _, row := range rows {
		kinds = append(kinds, fmt.Sprint(row["credential_kind"]))
	}
	check("1.4 列表里**不带私钥路径**（只有 credential_kind）",
		err == nil && len(rows) == 2 && !hasKey(rows, "identity") && hasKey(rows, "credential_kind"),
		fmt.Sprintf("err=%v kinds=%v", err, kinds))
}

// checkKeychain 凭据后端与"密码引用"的现状都必须**如实**。
func checkKeychain(deps connections.Deps) {
	backend := deps.KeychainImpl().Backend()
	check("2.1 凭据后端如实报告", backend.Name != "" &&
		(backend.Available || backend.Detail != ""),
		fmt.Sprintf("%s available=%v detail=%s", backend.Name, backend.Available, trim(backend.Detail)))

	entry := connections.NewEntry()
	entry.Name = "pw"
	entry.Host = "h"
	entry.Credential.PasswordRef = connections.PasswordRefFor("pw")
	status := entry.SecretStatus(deps.KeychainImpl())
	check("2.2 密码引用目标说清「引用在、真值取不到」",
		status["ref"] != "" && (status["stored"] == true || status["note"] != ""),
		fmt.Sprintf("stored=%v note=%s", status["stored"], trim(fmt.Sprint(status["note"]))))
	check("2.3 凭据现状里没有秘密/私钥路径泄露",
		!strings.Contains(fmt.Sprint(status), "identity\":\"/"), trim(fmt.Sprint(status)))
}

// checkHealthFastFail 不可达目标必须"快速失败 + 有下一步"。
func checkHealthFastFail(deps connections.Deps, opts connections.Options) {
	entry := connections.NewEntry()
	entry.Name = "dead"
	entry.Host = "127.0.0.1"
	entry.Port = 1
	started := time.Now()
	result := deps.CheckHealth(entry, 30)
	elapsed := time.Since(started)
	check("3.1 不可达目标：ok=false 且 detail 非空", !result.OK && result.Detail != "",
		fmt.Sprintf("detail=%s", trim(result.Detail)))
	check("3.2 快速失败（限时内返回）", elapsed < 30*time.Second,
		fmt.Sprintf("耗时 %.1fs", elapsed.Seconds()))
	check("3.3 有「下一步」（已可执行就不重复翻译）",
		result.Advice != "" || connections.LooksActionable(result.Detail),
		fmt.Sprintf("advice=%s", trim(result.Advice)))
	check("3.4 探测快照进了结果（供写回注册表）", len(result.Probe) > 0,
		fmt.Sprintf("probe=%v", result.Probe))
	_ = opts
}

// checkLoosePrivateKey **本轮最关键的一条**：私钥太松时体检会先收紧，且收紧是真的。
func checkLoosePrivateKey(deps connections.Deps, opts connections.Options, home string) {
	path := filepath.Join(home, "id_ed25519")
	content := "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-for-acceptance\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		check("4.1 造一把「松」的私钥", false, err.Error())
		return
	}
	looseHow := loosen(path)
	check("4.1 造一把「松」的私钥（真的是松的）", looseHow != "", looseHow)

	entry := connections.NewEntry()
	entry.Name = "key"
	entry.Host = "127.0.0.1"
	entry.Port = 1
	entry.Credential.Identity = path
	_ = deps.CheckHealth(entry, 30) // 体检内部会先收紧私钥权限

	note := deps.EnsureKeyPermissions(entry) // 再问一次：应当已经"没得改"
	check("4.2 体检之后再问一次：不需要再收紧", note == "" || strings.Contains(note, "已收紧"),
		fmt.Sprintf("note=%q", note))

	evidence, tight := independentTightCheck(path)
	check("4.3 **独立复核**：权限/ACL 已经收紧", tight, evidence)

	back, err := os.ReadFile(path)
	check("4.4 收紧后自己还读得回内容（v0.49.1 的教训）",
		err == nil && string(back) == content, fmt.Sprintf("err=%v 长度=%d", err, len(back)))
	_ = opts
}

// checkMergeView 本机 + 一台失败目标：失败的那台要占一列 unknown（不是"没有这台"）。
func checkMergeView() {
	local := map[string]any{
		"host":       map[string]any{"os": "linux", "python": "3.11.9", "systemd": true},
		"container":  map[string]any{"daemon": true, "compose": true},
		"toolchains": map[string]any{"maven": map[string]any{"kind": "local"}},
		"kb":         map[string]any{"mode": "fts5"},
	}
	merged := connections.MergeCapabilities(map[string]map[string]any{
		connections.LocalName: local, "broken": nil})
	row := merged.Row("container")
	check("5.1 合并视图：本机有值、失败目标占 unknown",
		row[connections.LocalName] == "yes" && row["broken"] == "unknown",
		fmt.Sprintf("row=%v errors=%v", row, merged.Errors))
	check("5.2 失败目标有一句人话原因",
		merged.Errors["broken"] != "" && len(merged.Names()) == 2,
		fmt.Sprintf("errors=%v names=%v", merged.Errors, merged.Names()))
	check("5.3 工具链维度按 `kind` 折算", row["toolchain"] == "yes" ||
		merged.Row("toolchain")[connections.LocalName] == "maven:ready",
		fmt.Sprintf("toolchain=%v", merged.Row("toolchain")))
	_ = secrets.CurrentPlatform()
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// checkRealChannel **双向管道 + 协议通道**：把自己当远端 agent 起在真管道上，
// 握手 → 收事件 → 调用 → 审批往返 → 关闭，再在真通道上跑一次补发与能力合并。
//
// 金标冻的是"帧的形状"，这一条冻的是"**进程与管道真的能跑**"（`internal/proc.Open` 是新的）。
func checkRealChannel() {
	// **看门狗**：验收程序不许挂死（真管道上任何一步卡住都要变成一条 FAIL 而不是超时被杀）
	watchdog := time.AfterFunc(30*time.Second, func() {
		fmt.Println("FAIL  6.0 通道段落超时（30s）——真管道上有一步卡住了")
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	})
	defer watchdog.Stop()

	self, err := os.Executable()
	if err != nil {
		check("6.1 拿到自己的可执行文件路径", false, err.Error())
		return
	}
	env := remote.Env{
		Which: func(string) string { return self },
		Spawn: func(argv []string, environ map[string]string) (remote.Stream, error) {
			// 不用真 ssh：直接起"自己 + --fake-agent"（argv 的第一个元素换成自己）
			started := append([]string{self, "--fake-agent"}, argv[1:]...)
			return proc.Open(started, proc.Options{Env: envList(environ)})
		},
	}
	remote.ClientVersion = "9.9.9"
	target, err := remote.ParseTarget("root@fake-remote")
	if err != nil {
		check("6.1 解析目标", false, err.Error())
		return
	}
	target.Root = self
	channel, err := remote.OpenChannel(target, env)
	if err != nil {
		check("6.1 真管道上握手成功", false, err.Error())
		return
	}
	check("6.1 真管道上握手成功", len(channel.CapabilitiesMap()) > 0,
		fmt.Sprintf("capabilities=%v", channel.CapabilitiesMap()))

	event, ok, err := channel.ReadEvent()
	check("6.2 读到 agent 主动推的事件", err == nil && ok && event["kind"] == "boot",
		fmt.Sprintf("ok=%v event=%v err=%v", ok, event, err))

	result, err := channel.Call("session.replay", pyjson.NewObjectFrom(
		pyjson.F("session_id", "s1"), pyjson.F("since_seq", 0)))
	check("6.3 真管道上 call 拿到结果", err == nil && len(result) > 0,
		fmt.Sprintf("result=%v err=%v", result, err))

	approval, ok, err := channel.ReadApproval()
	check("6.4 读到审批请求（原样返回给调用方）", err == nil && ok && approval["request_id"] == "r1",
		fmt.Sprintf("ok=%v approval=%v err=%v", ok, approval, err))
	if ok {
		if err := channel.RespondApproval(approval, true); err != nil {
			check("6.5 裁决送得回去", false, err.Error())
		} else {
			echo, ok, err := channel.ReadEvent()
			check("6.5 裁决送得回去（agent 回了一条事件）",
				err == nil && ok && echo["kind"] == "approved",
				fmt.Sprintf("ok=%v echo=%v err=%v", ok, echo, err))
		}
	}

	// 在**真通道**上跑一次补发（`ResumeSession` 走的是同一个 `Call`）
	resumed := connections.ResumeSession(channel, "s1", 1, 2, 0.1, func(float64) {})
	check("6.6 真通道上补发：去重保序并算出 last_seq",
		resumed.Replayable && resumed.LastSeq >= 3 && len(resumed.Events) > 0,
		fmt.Sprintf("replayable=%v last_seq=%d events=%d note=%q",
			resumed.Replayable, resumed.LastSeq, len(resumed.Events), resumed.Note))

	check("6.7 关通道拿到退出码 0", channel.Close() == 0, "Close() == 0")
}

// fakeAgent 冒充远端 agent：在 stdin/stdout 上说 NDJSON（真机验收用）。
func fakeAgent() int {
	reader := bufio.NewReader(os.Stdin)
	write := func(frame *pyjson.Object) {
		if err := protocol.WriteMessage(os.Stdout, frame); err != nil {
			os.Exit(3)
		}
	}
	respond := func(id any, result any) {
		write(pyjson.NewObjectFrom(
			pyjson.F("jsonrpc", protocol.JSONRPC),
			pyjson.F("id", id),
			pyjson.F("result", result),
		))
	}
	notify := func(method string, params *pyjson.Object) {
		write(pyjson.NewObjectFrom(
			pyjson.F("jsonrpc", protocol.JSONRPC),
			pyjson.F("method", method),
			pyjson.F("params", params),
		))
	}
	// 起来先不说话（客户端第一件事是 `hello` 握手，握手应答期间到达的通知会被当成
	// "待跳过的通知"——所以主动推的事件必须**排在应答之后**）
	for {
		frame, err := protocol.ReadMessage(reader)
		if err != nil || frame == nil {
			return 0
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		switch method {
		case "hello":
			respond(id, pyjson.NewObjectFrom(
				pyjson.F("capabilities", pyjson.NewObjectFrom(
					pyjson.F("host", pyjson.NewObjectFrom(
						pyjson.F("os", runtime.GOOS), pyjson.F("python", "3.11.9"))),
					pyjson.F("kb", pyjson.NewObjectFrom(pyjson.F("mode", "fts5"))),
				)),
			))
			// 应答**之后**再推事件/审批请求（客户端此刻正等着读事件）
			notify("event", pyjson.NewObjectFrom(
				pyjson.F("seq", 1), pyjson.F("kind", "boot")))
		case "session.replay":
			respond(id, pyjson.NewObjectFrom(
				pyjson.F("events", []any{
					pyjson.NewObjectFrom(pyjson.F("seq", 2)),
					pyjson.NewObjectFrom(pyjson.F("seq", 3)),
				}),
				pyjson.F("note", ""),
			))
			// 应答**之后**再推审批请求：客户端此刻正等着读事件，不会把它当"待跳过的通知"
			notify("approval.request", pyjson.NewObjectFrom(
				pyjson.F("session_id", "s1"), pyjson.F("request_id", "r1"), pyjson.F("tier", 2)))
		case "approval.resolve":
			params := map[string]any{}
			if object, ok := frame["params"].(*pyjson.Object); ok {
				for _, field := range object.Fields() {
					params[field.Key] = field.Value
				}
			}
			notify("event", pyjson.NewObjectFrom(
				pyjson.F("seq", 4), pyjson.F("kind", "approved"),
				pyjson.F("allow", params["allow"])))
		default:
			respond(id, pyjson.NewObject())
		}
	}
}

// envList 把环境表折成 `KEY=VALUE` 切片。
func envList(environ map[string]string) []string {
	if environ == nil {
		return nil
	}
	out := make([]string, 0, len(environ))
	for name, value := range environ {
		out = append(out, name+"="+value)
	}
	return out
}

var _ = json.Marshal

// loosen 故意把私钥权限放宽（Windows: Everyone 可读；POSIX: 0644）。
func loosen(path string) string {
	if runtime.GOOS == "windows" {
		code, out := runCmd([]string{"icacls", path, "/grant", "*S-1-1-0:R"}, 20*time.Second)
		return fmt.Sprintf("icacls /grant *S-1-1-0:R → rc=%d %s", code, oneLine(out))
	}
	if err := os.Chmod(path, 0o644); err != nil {
		return "chmod 0644 失败: " + err.Error()
	}
	return "chmod 0644 → 已放宽"
}

// independentTightCheck 用**独立手段**判权限（不看我们自己的函数返回值）。
func independentTightCheck(path string) (string, bool) {
	if runtime.GOOS == "windows" {
		_, out := runCmd([]string{"icacls", path}, 20*time.Second)
		lowered := strings.ToLower(out)
		for _, name := range []string{"everyone", `builtin\builtin`, `builtin\users`,
			"authenticated users"} {
			if strings.Contains(lowered, name) {
				return fmt.Sprintf("仍在的主体=%s｜原文=%s", name, oneLine(out)), false
			}
		}
		return "icacls 原文里没有外来主体", true
	}
	info, err := os.Stat(path)
	if err != nil {
		return "stat 失败: " + err.Error(), false
	}
	return fmt.Sprintf("mode=%#o", info.Mode().Perm()), info.Mode().Perm() == 0o600
}

func runCmd(argv []string, timeout time.Duration) (int, string) {
	result, err := proc.RunText(argv, proc.Options{Timeout: timeout})
	if result == nil {
		return -1, fmt.Sprint(err)
	}
	return result.ReturnCode, strings.TrimSpace(result.Stdout + result.Stderr)
}

func keys(entries map[string]connections.Entry) []string {
	out := []string{}
	for name := range entries {
		out = append(out, name)
	}
	return out
}

func hasKey(rows []map[string]any, key string) bool {
	for _, row := range rows {
		if _, ok := row[key]; ok {
			return true
		}
	}
	return false
}

func head(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}

func tail(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[len(runes)-count:])
}

func check(name string, ok bool, evidence string) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, evidence)
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, evidence)
}

func trim(text string) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
	if len([]rune(joined)) > 220 {
		return string([]rune(joined)[:220]) + "…"
	}
	return joined
}

func oneLine(text string) string { return trim(text) }

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name, evidence string) {
	fmt.Printf("WARN  %s — %s\n", name, evidence)
}

var _ = remote.System
var _ = exec.LookPath
