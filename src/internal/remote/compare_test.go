package remote_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
)

// compareJSON 用**两侧共用的规范化文本**比对（键序无关、数字保字面量）：
// 与其它契约域的守卫同一口径 —— 不一致时打印第一处差异，别让人手工 diff。
func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s\n  第一处差异: %s",
		label, wantText, gotText, firstDiff(gotText, wantText))
}

// firstDiff 指出第一个不同的位置（含前后各 40 个字符的上下文）。
func firstDiff(got, want string) string {
	limit := len(got)
	if len(want) < limit {
		limit = len(want)
	}
	index := 0
	for index < limit && got[index] == want[index] {
		index++
	}
	start := index - 40
	if start < 0 {
		start = 0
	}
	clip := func(text string) string {
		end := index + 40
		if end > len(text) {
			end = len(text)
		}
		if start > len(text) {
			return ""
		}
		return text[start:end]
	}
	return "参考「" + clip(want) + "」/ Go「" + clip(got) + "」"
}

// TestParseTargetFillsDataclassDefaults 金标之外的一条：
// **默认值不是 Go 零值**（§10.4 的"Go 零值 ≠ Python 默认值"）—— 构造一律走 `ParseTarget`。
func TestParseTargetFillsDataclassDefaults(t *testing.T) {
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if target.Root != "~/.deployfix/agent" || target.Python != "python3" {
		t.Fatalf("默认值不对：root=%q python=%q", target.Root, target.Python)
	}
	if got := (remote.Target{Host: "example.com"}).Python; got != "" {
		t.Fatalf("字面量的零值是空串（= 显式空），不该被当成默认值：%q", got)
	}
}

// TestParseTargetRejectsOptionInjection （D1，v0.56.177）：以 `-` 开头的 host 会被 ssh 当成**选项**，
// 于是 `remote add -- '-oProxyCommand=calc.exe'` 变成「在本机执行一条命令」的原语。
// 这一层必须斩断它（目标来自 CLI / Web API 的用户输入）。
func TestParseTargetRejectsOptionInjection(t *testing.T) {
	for _, spec := range []string{
		"-oProxyCommand=calc.exe",
		"root@-oProxyCommand=calc.exe",
		"-oProxyCommand=calc.exe:22",
		"root@example.com\t:22",
		"root name@example.com",
	} {
		if _, err := remote.ParseTarget(spec); err == nil {
			t.Errorf("应当拒绝 %q（ssh 选项注入/空白），但解析成功了", spec)
		} else if !strings.Contains(err.Error(), "目标格式不对") {
			t.Errorf("错误文案应当说「目标格式不对」：%v", err)
		}
	}
	// 反向：合法 host 里的 `-` 不在开头，不该被误伤。
	if _, err := remote.ParseTarget("my-prod.example.com"); err != nil {
		t.Fatalf("合法 host 被误拒：%v", err)
	}
}

// TestParseTargetIPv6AndPortRange （D11，v0.56.177）：`[v6]:port` 要能解析，且 Dest() 把方括号加回来；
// 端口越界**不许**静默降级成 22（那会连到错误端口还看不出原因）。
func TestParseTargetIPv6AndPortRange(t *testing.T) {
	loopback, err := remote.ParseTarget("[::1]:22")
	if err != nil {
		t.Fatalf("[::1]:22 应当能解析：%v", err)
	}
	if loopback.Host != "::1" || loopback.Port != 22 {
		t.Fatalf("解析结果不对：host=%q port=%d", loopback.Host, loopback.Port)
	}
	if got := loopback.Dest(); got != "[::1]" {
		t.Fatalf("Dest 要把方括号加回来（否则 ssh 会把 `::1` 切成三截）：%q", got)
	}
	withUser, err := remote.ParseTarget("root@[2001:db8::1]:2200")
	if err != nil {
		t.Fatalf("root@[2001:db8::1]:2200 应当能解析：%v", err)
	}
	if withUser.Host != "2001:db8::1" || withUser.User != "root" || withUser.Port != 2200 {
		t.Fatalf("解析结果不对：%+v", withUser)
	}
	if got := withUser.Dest(); got != "root@[2001:db8::1]" {
		t.Fatalf("带 user 的 IPv6 Dest 不对：%q", got)
	}
	if _, err := remote.ParseTarget("[::1"); err == nil {
		t.Fatal("缺 `]` 应当报错")
	}
	if _, err := remote.ParseTarget("example.com:70000"); err == nil {
		t.Fatal("端口越界应当报错（不许静默降级成 22）")
	} else if !strings.Contains(err.Error(), "端口超出范围") {
		t.Fatalf("错误文案不对：%v", err)
	}
	// 0 仍按「没给端口」处理（金标 port_zero_text 的口径）。
	if zero, err := remote.ParseTarget("example.com:0"); err != nil || zero.Port != 0 {
		t.Fatalf("`:0` 仍应当是「没给端口」：%v %d", err, zero.Port)
	}
}

// TestExplainSSHFailureHostKeyChanged （D5，v0.56.177）：主机密钥变更以前落进兜底，
// 用户看到的是 **Python 列表 repr**（`['@@@@@@@@…']`）—— 既不可读也不告诉人下一步。
func TestExplainSSHFailureHostKeyChanged(t *testing.T) {
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	output := "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n" +
		"WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!\n" +
		"Host key for example.com has changed\n"
	got := remote.ExplainSSHFailure(255, output, target)
	if !strings.Contains(got, "ssh-keygen -R example.com") {
		t.Fatalf("应当给出 ssh-keygen -R 的修法：%q", got)
	}
	if strings.Contains(got, "[\"") || strings.Contains(got, "['") {
		t.Fatalf("不该落进 Python 列表 repr 兜底：%q", got)
	}
}

// TestSSHArgvKeepsPasswordOutOfArgv 密码**永远不进 argv**（这一层的核心契约之一）。
func TestSSHArgvKeepsPasswordOutOfArgv(t *testing.T) {
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	target.AskpassSecret = "s3cret-pw"
	joined := strings.Join(target.SSHArgv("true"), " ")
	if strings.Contains(joined, "s3cret-pw") {
		t.Fatalf("密码出现在 argv 里：%s", joined)
	}
	if !strings.Contains(joined, "NumberOfPasswordPrompts=1") {
		t.Fatalf("有密码时应当放开密码认证：%s", joined)
	}
	if strings.Contains(joined, "BatchMode=yes") {
		t.Fatalf("有密码时不该留 BatchMode（它会把密码认证一刀切掉）：%s", joined)
	}
}

// TestSSHEnvNilMeansInherit 没有助手时返回 nil（= 继承当前环境），**不是空表**。
func TestSSHEnvNilMeansInherit(t *testing.T) {
	target, err := remote.ParseTarget("example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if got := target.SSHEnv(nil, nil, remote.Env{}); got != nil {
		t.Fatalf("没有助手时应当是 nil（继承）：%v", got)
	}
	helper := map[string]string{"SSH_ASKPASS": "/opt/helper"}
	got := target.SSHEnv(helper, map[string]string{"PATH": "/usr/bin"}, remote.Env{})
	if got["PATH"] != "/usr/bin" || got["SSH_ASKPASS"] != "/opt/helper" {
		t.Fatalf("合并结果不对：%v", got)
	}
}

// TestAskpassScopeExplicitEnvWins 显式给的 `askpass_env` 优先于秘密（与参考实现的判断顺序一致）。
func TestAskpassScopeExplicitEnvWins(t *testing.T) {
	target, err := remote.ParseTarget("example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	target.AskpassSecret = "should-not-be-used"
	target.AskpassEnv = map[string]string{"SSH_ASKPASS": "/opt/helper.exe"}
	called := false
	env := remote.Env{Askpass: func(string) (map[string]string, func(), error) {
		called = true
		return map[string]string{"SSH_ASKPASS": "/tmp/from-secret"}, func() {}, nil
	}}
	helper, closeScope, err := target.AskpassScope(env)
	if err != nil {
		t.Fatalf("打开作用域失败：%v", err)
	}
	defer closeScope()
	if called {
		t.Fatal("显式 askpass_env 在时不该去建秘密助手")
	}
	if helper["SSH_ASKPASS"] != "/opt/helper.exe" {
		t.Fatalf("应当用显式助手：%v", helper)
	}
}

// TestBundleVersionNonStringIsEmpty 登记过的边界：`version` 不是字符串/数字时返回空串
// （参考实现会走 `str(...)` 的 repr 形态，真分发包里 version 永远是字符串 → §11.8 有记录）。
func TestBundleVersionNonStringIsEmpty(t *testing.T) {
	dir := t.TempDir()
	writeText(t, dir+"/bundle.json", `{"version": {"nested": 1}}`)
	if got := remote.BundleVersion(dir); got != "" {
		t.Fatalf("非字符串版本应当给空串：%q", got)
	}
	writeText(t, dir+"/bundle.json", `{"version": 12}`)
	if got := remote.BundleVersion(dir); got != "12" {
		t.Fatalf("数字版本按字面量：%q", got)
	}
	writeText(t, dir+"/bundle.json", `{"version": true}`)
	if got := remote.BundleVersion(dir); got != "True" {
		t.Fatalf("布尔版本按 Python 的 str()：%q", got)
	}
	writeText(t, dir+"/bundle.json", `{"version": false}`)
	if got := remote.BundleVersion(dir); got != "" {
		t.Fatalf("false 是假值 → 空串：%q", got)
	}
}
