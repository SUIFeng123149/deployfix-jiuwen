package cli_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/secrets"
)

func trackSEntry(name string, ref string) connections.Entry {
	entry := connections.NewEntry()
	entry.Name = name
	entry.Host = "10.0.0.9"
	entry.User = "dev"
	entry.Port = 22
	entry.Root = "/srv/app"
	entry.Credential.PasswordRef = ref
	return entry
}

// secretStatus 造一份 `secret_status()` 的形状（键序与键名逐字照抄）。
func secretStatus(kind string, stored bool, note string) map[string]any {
	return map[string]any{
		"kind": kind, "ref": "keychain:deployfix/prod", "identity": "",
		"use_agent": false,
		"backend":   map[string]any{"name": "libsecret", "available": true, "detail": "ok"},
		"stored":    stored, "note": note,
	}
}

func remoteSecretDeps(t *testing.T) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.RemoteGet = func(string) (connections.Entry, error) { return trackSEntry("prod", ""), nil }
	deps.RemoteEntries = func() ([]connections.Entry, error) {
		return []connections.Entry{trackSEntry("prod", "keychain:deployfix/prod")}, nil
	}
	deps.RemoteSecretStatus = func(connections.Entry) map[string]any {
		return secretStatus("password-ref", true, "")
	}
	deps.RemoteKeychainPurge = func(string) bool { return false }
	deps.RemoteEnablePasswordCredential = func(name string) (connections.Entry, error) {
		return trackSEntry(name, "keychain:deployfix/"+name), nil
	}
	deps.RemoteSetSecret = func(string, string) (secrets.Backend, error) {
		return secrets.Backend{Name: "libsecret", Available: true}, nil
	}
	deps.EnvValue = func(string) string { return "" }
	deps.ReadStdin = func() string { return "" }
	return deps
}

// TestRemoteSecretStatusRendersRows `status` 那一档：三种"标"的判定 + note 那一行。
func TestRemoteSecretStatusRendersRows(t *testing.T) {
	deps := remoteSecretDeps(t)
	code, out, _ := runCommandForTest(t, deps, "remote", "secret", "status", "prod")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	for _, want := range []string{
		"✓ prod：凭据 password-ref｜后端 libsecret（可用）｜密码在库里：是",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("没有那一行 %q：\n%s", want, out)
		}
	}
	deps.RemoteSecretStatus = func(connections.Entry) map[string]any {
		return secretStatus("key", false, "用私钥/ssh-agent（推荐）：ssh 自己会拿，本程序不碰秘密")
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "secret", "status", "prod")
	if code != cli.ExitOK || !strings.Contains(out, "✓ prod：凭据 key") ||
		!strings.Contains(out, "密码在库里：否") {
		t.Fatalf("key 那一档不对：code=%d out=%q", code, out)
	}
	if !strings.Contains(out, "    用私钥/ssh-agent") {
		t.Errorf("note 那一行没打（缩进四格）：%q", out)
	}
	deps.RemoteSecretStatus = func(connections.Entry) map[string]any {
		return secretStatus("password-ref", false, "凭据库里没有真值")
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "secret", "status", "prod")
	if code != cli.ExitOK || !strings.Contains(out, "× prod：") {
		t.Fatalf("没存那一档应当是 ×：code=%d out=%q", code, out)
	}
	called := false
	deps.RemoteGet = func(string) (connections.Entry, error) {
		called = true
		return trackSEntry("prod", ""), nil
	}
	if code, out, _ := runCommandForTest(t, deps, "remote", "secret", "status"); code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if called {
		t.Error("不给名字时不该只查一台（应当走 list_remotes）")
	}
	deps.RemoteSecretStatus = func(connections.Entry) map[string]any {
		return secretStatus("password-ref", true, "")
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "secret", "status", "prod", "--json")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	order := []string{"\"name\"", "\"kind\"", "\"ref\"", "\"identity\"", "\"use_agent\"",
		"\"backend\"", "\"stored\"", "\"note\""}
	last := -1
	for _, key := range order {
		index := strings.Index(out, key)
		if index < 0 {
			t.Fatalf("--json 里缺 %s：\n%s", key, out)
		}
		if index < last {
			t.Errorf("--json 的键序不对（%s 出现在前一个键之前）：\n%s", key, out)
		}
		last = index
	}
}

// TestRemoteSecretClearReportsBothBranches `clear`：删掉了 / 本来就没有（都是退出码 0）。
func TestRemoteSecretClearReportsBothBranches(t *testing.T) {
	deps := remoteSecretDeps(t)
	deps.RemoteGet = func(string) (connections.Entry, error) {
		return trackSEntry("prod", "keychain:deployfix/prod"), nil
	}
	seen := ""
	deps.RemoteKeychainPurge = func(ref string) bool { seen = ref; return true }
	code, out, _ := runCommandForTest(t, deps, "remote", "secret", "clear", "prod")
	if code != cli.ExitOK || !strings.Contains(out, "✓ 已从凭据库删除 prod") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if seen != "keychain:deployfix/prod" {
		t.Errorf("purge 的引用没转对：%q", seen)
	}
	deps.RemoteKeychainPurge = func(string) bool { return false }
	code, out, _ = runCommandForTest(t, deps, "remote", "secret", "clear", "prod")
	if code != cli.ExitOK || !strings.Contains(out, "凭据库里没有（或后端不可用） prod") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRemoteSecretSetScriptedChannels(t *testing.T) {
	deps := remoteSecretDeps(t)
	sets := [][2]string{}
	deps.RemoteSetSecret = func(name string, secret string) (secrets.Backend, error) {
		sets = append(sets, [2]string{name, secret})
		return secrets.Backend{Name: "windows-credential-manager", Available: true}, nil
	}
	enabled := 0
	deps.RemoteEnablePasswordCredential = func(name string) (connections.Entry, error) {
		enabled++
		return trackSEntry(name, "keychain:deployfix/"+name), nil
	}
	deps.EnvValue = func(name string) string {
		if name != "DF_PW" {
			t.Errorf("读错了环境变量名：%q", name)
		}
		return "  s3cret  "
	}
	deps.ReadStdin = func() string { return "stdin-pw\n" }

	code, out, _ := runCommandForTest(t, deps, "remote", "secret", "set", "prod", "--from-env", "DF_PW")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if !strings.Contains(out, "✓ 已存入凭据库（windows-credential-manager）：keychain:deployfix/prod") {
		t.Errorf("入库那一行不对：%q", out)
	}
	if !strings.Contains(out, "`deployfix remote secret clear prod` 可删除") {
		t.Errorf("第二句提示没打：%q", out)
	}
	if enabled != 1 {
		t.Errorf("没登记过引用时应当先 `enable_password_credential`（实际 %d 次）", enabled)
	}
	if len(sets) != 1 || sets[0][0] != "prod" || sets[0][1] != "  s3cret  " {
		t.Errorf("`--from-env` 的取值口径不对：%v", sets)
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "secret", "set", "prod", "--stdin")
	if code != cli.ExitOK || len(sets) != 2 || sets[1][1] != "stdin-pw" {
		t.Fatalf("`--stdin` 那一档不对：code=%d sets=%v out=%q", code, sets, out)
	}
	deps.EnvValue = func(string) string { return "" }
	code, out, _ = runCommandForTest(t, deps, "remote", "secret", "set", "prod", "--from-env", "DF_PW")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 环境变量 DF_PW 是空的") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if len(sets) != 2 {
		t.Errorf("空密码不许写库（实际多写了 %d 次）", len(sets)-2)
	}
}

func TestRemoteSecretInteractiveIsLoudAndWritesNothing(t *testing.T) {
	deps := remoteSecretDeps(t)
	deps.RemoteGet = func(string) (connections.Entry, error) {
		return trackSEntry("prod", "keychain:deployfix/prod"), nil
	}
	wrote := false
	deps.RemoteSetSecret = func(string, string) (secrets.Backend, error) {
		wrote = true
		return secrets.Backend{}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "secret", "set", "prod")
	if code != cli.ExitNotMigrated {
		t.Fatalf("缺原语那一档是「这一步没做」⇒ 退出码该是 %d，实际 %d：%q",
			cli.ExitNotMigrated, code, out)
	}
	if !strings.Contains(out, "未执行") || !strings.Contains(out, cli.RemoteSecretHideInputGap) {
		t.Errorf("必须说清缺的是哪块原语（%q）：%q", cli.RemoteSecretHideInputGap, out)
	}
	if !strings.Contains(out, "--stdin") || !strings.Contains(out, "--from-env") {
		t.Errorf("必须给出脚本化替代：%q", out)
	}
	if wrote {
		t.Error("这一档**一个字节都不许写凭据库**")
	}
}

func TestRemoteSecretUnknownActionIsUsageError(t *testing.T) {
	deps := remoteSecretDeps(t)
	code, out, _ := runCommandForTest(t, deps, "remote", "secret", "nope", "prod")
	if code != cli.ExitUsage || !strings.Contains(out, "✗ 不认识的动作：nope（用 set / clear / status）") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRemoteSecretRegistryErrorIsBusinessFailure(t *testing.T) {
	deps := remoteSecretDeps(t)
	deps.RemoteGet = func(string) (connections.Entry, error) {
		return connections.Entry{}, &connections.Error{Message: "没有这个目标：prod"}
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "secret", "status", "prod")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 没有这个目标：prod") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// ── `remote doctor` ─────────────────────────────────────────────────────────

func remoteDoctorDeps(t *testing.T) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.WhichCommand = func(name string) string { return "/usr/bin/" + name }
	// 用 Go 形态的真实落点做夹具（2026-10-08：原先是 Python 时代的 `dist/build/engine`）。
	deps.EngineBundlePath = func() (string, bool) {
		return "dist/gobuild/deployfix-engine-0.56.85.zip", true
	}
	deps.RemoteKeychain = func() secrets.KeychainEnv {
		return secrets.KeychainEnv{
			Which:  func(name string) string { return "/usr/bin/" + name },
			Run:    func([]string, string) (int, string) { return 0, "OpenSSH_9.5p1" },
			Getenv: func(string) string { return "" },
		}
	}
	deps.RemoteEntries = func() ([]connections.Entry, error) { return nil, nil }
	deps.RemoteGet = func(name string) (connections.Entry, error) { return trackSEntry(name, ""), nil }
	deps.RemoteSecretStatus = func(connections.Entry) map[string]any {
		return secretStatus("key", false, "")
	}
	return deps
}

// TestRemoteDoctorRendersEveryCheckAndTarget 五项自检 + 目标那一行 + JSON 键序。
func TestRemoteDoctorRendersEveryCheckAndTarget(t *testing.T) {
	deps := remoteDoctorDeps(t)
	deps.RemoteKeychain = func() secrets.KeychainEnv {
		return secrets.KeychainEnv{Frozen: true,
			Which:  func(name string) string { return "/usr/bin/" + name },
			Run:    func([]string, string) (int, string) { return 0, "OpenSSH_9.5p1" },
			Getenv: func(string) string { return "" }}
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "doctor")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	for _, want := range []string{
		"远程部署就绪自检（本机侧）：",
		"  ✓ ssh 客户端：/usr/bin/ssh",
		"  ✓ ssh 密码交付能力（SSH_ASKPASS_REQUIRE）：支持｜OpenSSH_9.5p1",
		"  ✓ 凭据库（OS keychain）：",
		"  ✓ askpass 助手（密码交付）：可用（打包版产物自身）",
		"  ✓ 引擎分发包（bootstrap 用）：dist/gobuild/deployfix-engine-0.56.85.zip",
		"还没有登记目标：`deployfix remote add user@host --name prod`",
		"真机验收清单见 docs/remote/remote-accept.md（一条命令跑完全链路）",
		"就绪",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("没有 %q：\n%s", want, out)
		}
	}
	// 有目标时：一行 + 凭据 + 上次可达 + 下一步。
	deps.RemoteEntries = func() ([]connections.Entry, error) {
		return []connections.Entry{trackSEntry("prod", "")}, nil
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "doctor")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if !strings.Contains(out, "目标（真机验收就绪度）") ||
		!strings.Contains(out, "prod（dev@10.0.0.9:22）") ||
		!strings.Contains(out, "凭据 agent｜上次可达 否/未体检") {
		t.Errorf("目标那一行不对：\n%s", out)
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "doctor", "--json")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	readyAt, checksAt, targetsAt := strings.Index(out, "\"ready\""),
		strings.Index(out, "\"checks\""), strings.Index(out, "\"targets\"")
	if readyAt < 0 || checksAt < readyAt || targetsAt < checksAt {
		t.Errorf("--json 的顶层键序应当是 ready/checks/targets：\n%s", out)
	}
	if !strings.Contains(out, "\"last_reachable\": null") {
		t.Errorf("从未体检应当是 null（不是 false）：\n%s", out)
	}
}

func TestRemoteDoctorMissingSSHIsHonest(t *testing.T) {
	deps := remoteDoctorDeps(t)
	deps.WhichCommand = func(string) string { return "" }
	deps.EngineBundlePath = func() (string, bool) { return "", false }
	code, out, _ := runCommandForTest(t, deps, "remote", "doctor")
	if code != cli.ExitBusiness {
		t.Fatalf("有缺项时应当是业务失败（ExitBusiness），code=%d", code)
	}
	if !strings.Contains(out, "  ! ssh 客户端：未找到") ||
		!strings.Contains(out, "下一步：装 OpenSSH 客户端") {
		t.Errorf("ssh 缺失那一项不对：\n%s", out)
	}
	if !strings.Contains(out, "无法判断") {
		t.Errorf("没有 ssh 时 askpass 能力应当是「无法判断」（Python 的 None）：\n%s", out)
	}
	if !strings.Contains(out, "有缺项") {
		t.Errorf("总判定应当是「有缺项」：\n%s", out)
	}
	if !strings.Contains(out, "引擎分发包（bootstrap 用）：未找到") {
		t.Errorf("引擎分发包那一项不对：\n%s", out)
	}
	if !strings.Contains(out, "build_engine_release.sh") {
		t.Errorf("引擎分发包那一项的「下一步」应当给出 Go 形态的构建命令：\n%s", out)
	}
}

func TestRemoteDoctorUnknownTargetIsBusinessFailure(t *testing.T) {
	deps := remoteDoctorDeps(t)
	deps.RemoteGet = func(string) (connections.Entry, error) {
		return connections.Entry{}, &connections.Error{Message: "没有这个目标：nope"}
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "doctor", "nope")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 没有这个目标：nope") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// ── `remote deploy` ─────────────────────────────────────────────────────────

func remoteDeployDeps(t *testing.T) (cli.Deps, *connections.DeployOptions) {
	t.Helper()
	deps := systemForTest(t)
	captured := &connections.DeployOptions{}
	deps.RemoteGet = func(name string) (connections.Entry, error) { return trackSEntry(name, ""), nil }
	deps.RemoteDeploy = func(_ connections.Entry,
		options connections.DeployOptions) connections.RemoteDeployResult {
		*captured = options
		return connections.RemoteDeployResult{Name: "prod", SessionID: "s1", State: "DONE",
			Events: []map[string]any{}, Approvals: []map[string]any{},
			Bootstrap: map[string]any{}, Replayable: true}
	}
	return deps, captured
}

func TestRemoteDeployYesOnlyAutoAllowsTier0(t *testing.T) {
	deps, captured := remoteDeployDeps(t)
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod", "/srv/app", "--yes")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if !captured.AutoAllowTier0 || captured.Decide != nil {
		t.Errorf("`--yes` 的口径不对：AutoAllowTier0=%v Decide!=nil=%v",
			captured.AutoAllowTier0, captured.Decide != nil)
	}
	if captured.Mission != "bringup" || captured.AutoDeploy == nil || !*captured.AutoDeploy {
		t.Errorf("mission/auto_deploy 的默认值不对：%+v", captured)
	}
	if !strings.Contains(out, "✓ prod 会话 s1 → DONE") {
		t.Errorf("结果那一行没打：%q", out)
	}
}

// TestRemoteDeployOptionsAndEventRendering 每个 flag 的去向 + 直播那一行的形状 + 审批/回放/错误三段。
func TestRemoteDeployOptionsAndEventRendering(t *testing.T) {
	deps, captured := remoteDeployDeps(t)
	rendered := []string{}
	deps.RemoteDeploy = func(_ connections.Entry,
		options connections.DeployOptions) connections.RemoteDeployResult {
		*captured = options
		options.Say("远端会话已开始：s1")
		options.OnEvent(map[string]any{"seq": 7, "type": "tool",
			"payload": map[string]any{"message": "docker compose up -d"}})
		options.OnEvent(map[string]any{"approval": true, "seq": 8,
			"payload": map[string]any{"tool": "write_file"}})
		options.OnEvent(map[string]any{"seq": 9, "payload": map[string]any{"text": strings.Repeat("x", 200)}})
		return connections.RemoteDeployResult{Name: "prod", SessionID: "s1", State: "FAILED",
			Events: []map[string]any{}, Replayable: false, Error: "远端会话以非 DONE 状态结束",
			Approvals: []map[string]any{{"allow": true}, {"allow": false}},
			Bootstrap: map[string]any{}}
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod", "/srv/app",
		"--mission", "", "--bootstrap", "--bundle", "/tmp/engine.zip", "--idle-timeout", "45", "--yes")
	if code != cli.ExitBusiness {
		t.Fatalf("`ok` 为假 ⇒ 退出码 1：code=%d out=%q", code, out)
	}
	if captured.Mission != "" || captured.AutoDeploy == nil || *captured.AutoDeploy {
		t.Errorf("`--mission \"\"` ⇒ auto_deploy=False：%+v", captured)
	}
	if !captured.Bootstrap || captured.Bundle != "/tmp/engine.zip" || captured.ReadTimeoutS != 45 {
		t.Errorf("bootstrap/bundle/idle-timeout 没转对：%+v", captured)
	}
	// 直播三行：`#seq kind detail`（detail 的三个来源各一档，末行按 120 码点截断）。
	rendered = append(rendered, out)
	if !strings.Contains(out, "#7 tool docker compose up -d") {
		t.Errorf("`payload.message` 那一档不对：\n%s", out)
	}
	if !strings.Contains(out, "#8 approval_request write_file") {
		t.Errorf("`payload.tool` 那一档不对：\n%s", out)
	}
	if strings.Count(out, "x") != 120 {
		t.Errorf("`str(detail)[:120]` 应当正好 120 个码点（控制台会按宽度折行）：实际 %d\n%s",
			strings.Count(out, "x"), out)
	}
	if !strings.Contains(out, "远端会话已开始：s1") {
		t.Errorf("`say` 没转发到控制台：%q", out)
	}
	if !strings.Contains(out, "审批 2 次：允许、拒绝") {
		t.Errorf("审批汇总那一行不对：%q", out)
	}
	if !strings.Contains(out, "远端事件缓冲已失效：完整历史请走 transcript 回放") {
		t.Errorf("`replayable=false` 那一行没打：%q", out)
	}
	if !strings.Contains(out, "✗ 远端会话以非 DONE 状态结束") {
		t.Errorf("错误那一行没打：%q", out)
	}
}

func TestRemoteDeployDecideIsFailSafeAndNeedsDanger(t *testing.T) {
	deps, captured := remoteDeployDeps(t)
	answers := []string{}
	prompts := []string{}
	deps.SetupPrompt = func(prompt string, _ io.Writer) string {
		prompts = append(prompts, prompt)
		if len(answers) == 0 {
			return ""
		}
		answer := answers[0]
		answers = answers[1:]
		return answer
	}
	results := []bool{}
	deps.RemoteDeploy = func(_ connections.Entry,
		options connections.DeployOptions) connections.RemoteDeployResult {
		*captured = options
		if options.Decide == nil {
			t.Fatal("不给 --yes 时必须有本地审批闭包")
		}
		for _, params := range []map[string]any{
			{"tier": 0, "command": "ls -la"},
			{"tier": 1, "command": "docker compose up -d"},
			{"tier": 3, "command": "rm -rf /srv/app"},
			{"danger": true, "tier": 1, "command": "chmod 777 /etc"},
		} {
			results = append(results, options.Decide(params))
		}
		return connections.RemoteDeployResult{Name: "prod", SessionID: "s1", State: "DONE",
			Events: []map[string]any{}, Approvals: []map[string]any{},
			Bootstrap: map[string]any{}, Replayable: true}
	}
	answers = []string{"", "yes", "yes", "danger"}
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod", "/srv/app")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	want := []bool{false, true, false, true}
	for index, expected := range want {
		if index >= len(results) || results[index] != expected {
			t.Fatalf("第 %d 次审批应当是 %v，实际 %v（全部 %v）", index+1, expected, results, results)
		}
	}
	if len(prompts) != 4 || prompts[0] != "放行？(y/N)" || prompts[2] != "确认执行？输入 danger 才放行" {
		t.Errorf("提示语不对：%v", prompts)
	}
	if !strings.Contains(out, "审批请求（tier 0）：ls -la") ||
		!strings.Contains(out, "审批请求（tier 3）：rm -rf /srv/app") {
		t.Errorf("审批请求那一行不对：\n%s", out)
	}
}

func TestRemoteDeployJSONAndRegistryError(t *testing.T) {
	deps, _ := remoteDeployDeps(t)
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod", "/srv/app", "--yes", "--json")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	for _, key := range []string{"\"name\"", "\"session_id\"", "\"state\"", "\"event_count\"",
		"\"last_seq\"", "\"approvals\"", "\"replayable\"", "\"ok\""} {
		if !strings.Contains(out, key) {
			t.Errorf("--json 里缺 %s：\n%s", key, out)
		}
	}
	deps.RemoteGet = func(string) (connections.Entry, error) {
		return connections.Entry{}, errors.New("没有这个目标：prod")
	}
	code, out, _ = runCommandForTest(t, deps, "remote", "deploy", "prod", "/srv/app")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 没有这个目标：prod") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}
