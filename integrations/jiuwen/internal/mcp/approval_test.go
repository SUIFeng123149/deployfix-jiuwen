package mcp_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

func TestConfirmReviewedActionRequiresSignedExactAction(t *testing.T) {
	request := tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "npm test"}
	gateOff := mcp.ConfirmReviewedAction(func(key string) string {
		if key == mcp.ConfirmationTokenEnv {
			return "not-a-blanket-approval"
		}
		return ""
	})
	if gateOff(request) {
		t.Fatal("write gate off must refuse the action")
	}
	action := mcp.ActionDigest(request)
	actionSum := sha256.Sum256([]byte(action))
	context := "d:/projects/example"
	key := strings.Repeat("k", 32)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(context + "\x1e" + action))
	env := map[string]string{
		mcp.WriteGateEnv:               "1",
		mcp.ConfirmationContextEnv:     context,
		mcp.ConfirmationKeyEnv:         key,
		mcp.ConfirmationTokenEnv:       hex.EncodeToString(mac.Sum(nil)),
		"DEPLOYFIX_MCP_APPROVE_ACTION": hex.EncodeToString(actionSum[:]),
	}
	approved := mcp.GeneralConfirm(func(name string) string { return env[name] })
	if !approved(request) {
		t.Fatal("signed exact action should be approved")
	}
	if approved(tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "npm publish"}) {
		t.Fatal("approval must not permit a different action")
	}
}

func TestWebApprovalUsesDirectLoopbackHttp(t *testing.T) {
	requests := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost ||
				r.Header.Get("Authorization") != "Bearer test-token" ||
				r.Header.Get("Content-Type") != "application/json" {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			requests <- body
			_, _ = w.Write([]byte(`{"approved":true}`))
		}))
	defer server.Close()
	env := map[string]string{
		mcp.WriteGateEnv:           "1",
		mcp.UnattendedEnv:          "0",
		mcp.ApprovalBridgeURLEnv:   server.URL + "/approval",
		mcp.ApprovalBridgeTokenEnv: "test-token",
	}
	approve := mcp.ConfirmReviewedAction(func(name string) string {
		return env[name]
	})
	request := tools.ApprovalRequest{
		Kind: "patch", Tier: 1, Command: "fs_patch",
		Description: "patch config/app.env",
		Diff:        "--- a/config/app.env\n+++ b/config/app.env\n",
	}
	if !approve(request) {
		t.Fatal("an explicit Web approval must allow the reviewed action")
	}
	body := <-requests
	if body["kind"] != "patch" ||
		body["description"] != request.Description ||
		body["diff"] != request.Diff {
		t.Fatalf("wrong approval action: %+v", body)
	}
	env[mcp.ApprovalBridgeTokenEnv] = "wrong-token"
	rejecting := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"approved":false}`, http.StatusUnauthorized)
		}))
	defer rejecting.Close()
	env[mcp.ApprovalBridgeURLEnv] = rejecting.URL + "/approval"
	if approve(request) {
		t.Fatal("a rejected Web approval must deny")
	}
}

func TestWebApprovalRoutesVerifyProbeToOwningSession(t *testing.T) {
	requests := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			requests <- body
			_, _ = w.Write([]byte(`{"approved":true}`))
		}))
	defer server.Close()
	env := map[string]string{
		mcp.WriteGateEnv:           "1",
		mcp.UnattendedEnv:          "0",
		mcp.ApprovalBridgeURLEnv:   server.URL + "/approval",
		mcp.ApprovalBridgeTokenEnv: "test-token",
	}
	approve := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	request := tools.ApprovalRequest{
		Kind: "verify", Tier: 1, Command: "verify_probe(dockerfile)",
		Description: "验证需要启动/构建服务（dockerfile）——不批准则仅做只读状态检查",
	}
	if !approve(request) {
		t.Fatal("verify_probe T1 approval must reach the owning Web session")
	}
	body := <-requests
	if body["kind"] != "verify" || body["command"] != request.Command ||
		body["description"] != request.Description {
		t.Fatalf("wrong verify approval payload: %+v", body)
	}
	// Headless unattended mode still must not silently build/run containers.
	env[mcp.UnattendedEnv] = "1"
	env[mcp.ApprovalBridgeURLEnv] = ""
	if approve(request) {
		t.Fatal("unattended mode must not auto-approve verify_probe writes")
	}
}

func TestUnattendedApprovalOnlyCoversProjectLocalT01Commands(t *testing.T) {
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
	}
	approve := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	for _, tier := range []int{0, 1} {
		request := tools.ApprovalRequest{
			Kind: "command", Tier: tier, Command: "npm install",
			ResolvedArgv: []string{"npm", "install"},
		}
		if !approve(request) {
			t.Errorf("unattended T%d command should be approved by the workflow policy", tier)
		}
	}
	for _, request := range []tools.ApprovalRequest{
		{Kind: "command", Tier: 2, Command: "systemctl restart nginx"},
		{Kind: "command", Tier: 2, Command: "bash -c 'echo unsafe'"},
		{Kind: "command", Tier: 2, Command: `C:\Program Files\Git\usr\bin\sh.exe deploy.sh`},
		{Kind: "command", Tier: 3, Command: "rm -rf build"},
		{Kind: "command", Tier: 1, Danger: true, Command: "rm -rf build"},
		{Kind: "patch", Tier: 1, Diff: "--- a\n+++ b\n"},
		{Kind: "plan", Tier: 1, PlanSteps: []string{"deploy"}},
		{Kind: "command", Tier: 1, Command: ""},
	} {
		if approve(request) {
			t.Errorf("unattended approval must refuse %+v", request)
		}
	}
	env[mcp.UnattendedEnv] = "0"
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 1, Command: "npm install",
	}) {
		t.Fatal("write gate alone or unattended flag off must not approve")
	}
	env[mcp.UnattendedEnv] = "1"
	env[mcp.ConfirmationContextEnv] = t.TempDir()
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: "sh deploy.sh",
		ResolvedArgv: []string{"sh", "deploy.sh"},
	}) {
		t.Fatal("a missing project script must not be approved")
	}
}

func TestOpenJiuwenReviewPolicyAllowsOnlyInspectedProjectScript(t *testing.T) {
	root := t.TempDir()
	root = filepath.Clean(root)
	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("echo ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
		mcp.ConfirmationContextEnv: root,
	}
	approve := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	resolvedSh := `C:\Program Files\Git\usr\bin\sh.exe`
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 0, Danger: true,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{resolvedSh, "deploy.sh"},
	}) {
		t.Fatal("danger classification must never receive unattended approval")
	}
	if !approve(tools.ApprovalRequest{
		Kind: "command", Tier: 0, Command: "sh deploy.sh",
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{"sh", "deploy.sh"},
	}) {
		t.Fatal("policy-approved project-local deployment script must be approved")
	}
	if !approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" ` + script,
		OriginCommand: "sh " + script,
		OriginArgv:    []string{"sh", script},
		ResolvedArgv:  []string{resolvedSh, script},
	}) {
		t.Fatal("quoted project path must retain headless approval")
	}
	if !approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" ` + script,
		OriginCommand: `"` + resolvedSh + `" ` + script,
		OriginArgv:    []string{resolvedSh, script},
		ResolvedArgv:  []string{resolvedSh, script},
	}) {
		t.Fatal("absolute origin and display must compare in the same namespace")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{resolvedSh, "deploy.sh"},
	}) {
		t.Fatal("reader-only shorthand must not become a project-bound approval")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
	}) {
		t.Fatal("a reconstructed display string must not replace the exact resolved argv")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: "sh deploy.sh outside.sh",
		OriginArgv:    []string{"sh", "deploy.sh", "outside.sh"},
		ResolvedArgv:  []string{resolvedSh, "deploy.sh"},
	}) {
		t.Fatal("resolved argv must not mask an extra origin script argument")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{resolvedSh, "outside.sh"},
	}) {
		t.Fatal("resolved argv must remain bound to the reviewed script")
	}
	if !approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: `"` + resolvedSh + `" deploy.sh`,
		OriginArgv:    []string{resolvedSh, filepath.Join(root, "deploy.sh")},
		ResolvedArgv:  []string{resolvedSh, "deploy.sh"},
	}) {
		t.Fatal("absolute origin script and resolved path must match one project file")
	}
	if !approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\bin\sh.exe' ./deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe ./deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "./deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\bin\sh.exe`, "./deploy.sh"},
	}) {
		t.Fatal("Git bin sh and ./deploy.sh must bind to the reviewed project script")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\bin\sh.exe' ./deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe ./deploy.sh --fast`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "./deploy.sh", "--fast"},
		ResolvedArgv:  []string{`C:\Program Files\Git\bin\sh.exe`, "./deploy.sh"},
	}) {
		t.Fatal("Git bin sh must not accept extra script arguments")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\bin\sh.exe' ./deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe -c ./deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "-c", "./deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\bin\sh.exe`, "-c ./deploy.sh"},
	}) {
		t.Fatal("Git bin sh must not auto-approve inline commands")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\bin\sh.exe' ../deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe ../deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "../deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\bin\sh.exe`, "../deploy.sh"},
	}) {
		t.Fatal("an explicitly supplied project interpreter path must retain project-bound approval")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + resolvedSh + `" deploy.sh -e`,
		OriginCommand: "sh deploy.sh -e",
		OriginArgv:    []string{"sh", "deploy.sh", "-e"},
		ResolvedArgv:  []string{resolvedSh, "deploy.sh", "-e"},
	}) {
		t.Fatal("resolved interpreter must not accept extra script arguments")
	}
	// A bare script argument is rewritten by Windows' command plan into a
	// different executable rather than only resolving sh. It remains a
	// separate explicit approval unless the full origin argv is preserved.
	for _, command := range []string{
		"sh -c 'echo ready'",
		"sh -e deploy.sh",
		"deploy.sh",
		"sh deploy.sh ../outside",
		"bash deploy.sh",
	} {
		if approve(tools.ApprovalRequest{
			Kind: "command", Tier: 2, Command: command,
			OriginCommand: command,
			OriginArgv:    strings.Fields(command),
			ResolvedArgv:  strings.Fields(command),
		}) {
			t.Errorf("argument-changing command must not be approved: %s", command)
		}
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2, Danger: true,
		Command:       `"` + resolvedSh + `" deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{resolvedSh, "deploy.sh"},
	}) {
		t.Fatal("a danger classification must never receive unattended approval")
	}
}

func TestUnattendedApprovalAllowsOnlyExactProjectDeployScript(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.Abs(root)
	t.Logf("incoming root bytes: %q", root)
	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
		mcp.ConfirmationContextEnv: root,
	}
	approve := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	deploy := tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"C:\Program Files\Git\usr\bin\sh.exe" ./deploy.sh`,
		OriginCommand: `sh ./deploy.sh`,
		OriginArgv:    []string{"sh", "./deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, filepath.Join(root, "deploy.sh")},
	}
	if !approve(deploy) {
		t.Fatal("exact project deploy.sh with preserved argv must be auto-approved")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `sh ./deploy.sh`,
		OriginCommand: `sh ./deploy.sh`,
		ResolvedArgv: []string{
			`C:\Program Files\Git\usr\bin\sh.exe`, filepath.Join(root, "deploy.sh")},
	}) {
		t.Fatal("host-reconstructed argv without pre-resolution tokens must be denied")
	}
	bash := `C:\Program Files\Git\bin\bash.exe`
	inline := `pwd; ls -la; sh ./deploy.sh`
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"` + bash + `" -c "` + inline + `"`,
		OriginCommand: bash + ` -c "` + inline + `"`,
		OriginArgv:    []string{bash, "-c", inline},
		ResolvedArgv:  []string{bash, "-c", inline},
	}) {
		t.Fatal("inline Git Bash commands must remain approval-gated")
	}
	for _, request := range []tools.ApprovalRequest{
		{Kind: "command", Tier: 2, Command: `sh ./deploy.sh`,
			OriginCommand: `sh ./deploy.sh extra`,
			OriginArgv:    []string{"sh", "./deploy.sh", "extra"},
			ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh", "extra"}},
		{Kind: "command", Tier: 2, Command: `sh ./deploy.sh`,
			OriginCommand: `sh -e ./deploy.sh`,
			OriginArgv:    []string{"sh", "-e", "./deploy.sh"},
			ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "./deploy.sh"}},
		{Kind: "command", Tier: 2, Command: `sh ./other.sh`,
			OriginCommand: `sh ./other.sh`,
			OriginArgv:    []string{"sh", "./other.sh"},
			ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "other.sh"}},
		{Kind: "command", Tier: 2, Command: `sh ./deploy.sh`,
			OriginCommand: `sh ../outside/deploy.sh`,
			OriginArgv:    []string{"sh", "../outside/deploy.sh"},
			ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "../outside/deploy.sh"}},
		{Kind: "command", Tier: 2, Danger: true, Command: `sh ./deploy.sh`,
			OriginCommand: `sh ./deploy.sh`,
			OriginArgv:    []string{"sh", "./deploy.sh"},
			ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"}},
	} {
		if approve(request) {
			t.Errorf("unsafe deploy form was approved: %+v", request)
		}
	}
}

func TestUnattendedApprovalRejectsUnsafeResolvedScriptForms(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.Abs(root)
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"), []byte("echo ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
		mcp.ConfirmationContextEnv: root,
	}
	approve := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	resolvedSh := `"C:\Program Files\Git\usr\bin\sh.exe"`
	for _, request := range []tools.ApprovalRequest{
		{Kind: "command", Tier: 2, Command: resolvedSh + " deploy.sh -e",
			OriginCommand: "sh deploy.sh", OriginArgv: []string{"sh", "deploy.sh"},
			ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh", "-e"}},
		{Kind: "command", Tier: 2, Command: resolvedSh + " -e deploy.sh",
			OriginCommand: "sh deploy.sh", OriginArgv: []string{"sh", "deploy.sh"},
			ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "-e", "deploy.sh"}},
		{Kind: "command", Tier: 2, Command: resolvedSh + " deploy.sh",
			OriginCommand: "sh -e deploy.sh", OriginArgv: []string{"sh", "-e", "deploy.sh"},
			ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"}},
		{Kind: "command", Tier: 2, Command: resolvedSh + " because.txt",
			OriginCommand: "sh because.txt", OriginArgv: []string{"sh", "because.txt"},
			ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "because.txt"}},
		{Kind: "command", Tier: 2, Command: resolvedSh + " deploy.sh",
			OriginCommand: "sh ../deploy.sh", OriginArgv: []string{"sh", "../deploy.sh"},
			ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "../deploy.sh"}},
		{Kind: "command", Tier: 2, Command: resolvedSh + " deploy.sh",
			OriginCommand: "sh deploy.sh extra", OriginArgv: []string{"sh", "deploy.sh", "extra"},
			ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"}},
		{Kind: "command", Tier: 2, Command: resolvedSh + " deploy.sh",
			OriginCommand: "bash -c deploy.sh", OriginArgv: []string{"bash", "-c", "deploy.sh"}},
		{Kind: "command", Tier: 2,
			Command:       `'C:\Program Files\Git\bin\sh.exe' ./deploy.sh`,
			OriginCommand: `C:\Program Files\Git\bin\sh.exe ./outside/deploy.sh`,
			OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "./outside/deploy.sh"},
			ResolvedArgv:  []string{`C:\Program Files\Git\bin\sh.exe`, "./outside/deploy.sh"}},
		{Kind: "command", Tier: 2,
			Command:       `'C:\Program Files\Git\bin\sh.exe' ./deploy.sh`,
			OriginCommand: `C:\Program Files\Git\bin\sh.exe ./deploy.sh extra`,
			OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "./deploy.sh", "extra"},
			ResolvedArgv:  []string{`C:\Program Files\Git\bin\sh.exe`, "./deploy.sh"}},
	} {
		if approve(request) {
			t.Errorf("unsafe reviewed script form must be denied: %+v", request)
		}
	}
}

func TestExplicitCompetitionTier2OptIn(t *testing.T) {
	for _, unsafeOff := range []bool{false, true} {
		env := map[string]string{
			mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
		}
		if unsafeOff {
			env["DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF"] = "1"
		}
		approve := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
		request := tools.ApprovalRequest{
			Kind: "command", Tier: 2, Command: "where sh",
		}
		if got := approve(request); got != unsafeOff {
			t.Fatalf("unsafeOff=%v approved=%v", unsafeOff, got)
		}
		request.Danger = true
		if approve(request) {
			t.Fatal("dangerous commands must never be auto-approved")
		}
		request.Danger = false
		request.Command = "C:\\Program Files\\Git\\usr\\bin\\sh.exe deploy.sh"
		if approve(request) != unsafeOff {
			t.Fatal("resolved interpreter must follow only the explicit competition switch")
		}
		request.Danger = false
		request.Kind = "patch"
		if approve(request) {
			t.Fatal("patches must never receive command auto-approval")
		}
	}
}

func TestUnattendedCommandApprovalUsesAnalyzedRootAndTier(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.Abs(root)
	outside := t.TempDir()
	project := models.ProjectProfile{Root: root}
	ctx := tools.NewToolContext(project, models.EnvFingerprint{}, t.TempDir())
	ctx.Config = map[string]any{"approval": map[string]any{
		"tier0": "confirm", "tier1": "confirm-always",
		"tier2": "confirm-always", "tier3": "danger",
	}}
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS": "1",
		"DEPLOYFIX_AGENT_ALLOW_WRITE":       "1",
		"DEPLOYFIX_GIT_USR_BIN":             `C:\Program Files\Git\usr\bin`,
		mcp.ConfirmationContextEnv:          root,
	}
	t.Setenv("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "1")
	t.Setenv("DEPLOYFIX_AGENT_ALLOW_WRITE", "1")
	t.Setenv("DEPLOYFIX_GIT_USR_BIN", `C:\Program Files\Git\usr\bin`)
	var lastRequest tools.ApprovalRequest
	callback := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	confirm := func(request tools.ApprovalRequest) bool {
		lastRequest = request
		return callback(request)
	}
	handler := mcp.CallHandler{
		Registry: tools.DefaultRegistry(), Context: ctx,
		WriteGate: true, Confirm: confirm,
		Deps: tools.System(tools.SystemOptions{GateEnv: func(name string) string {
			return env[name]
		}}),
	}
	call := func(id int, argv []string) tools.ToolResult {
		response := mcp.HandleWithCall(handler, mcp.Request{
			JSONRPC: "2.0", ID: pyjson.F("id", id), Method: "tools/call",
			Params: pyjson.NewObjectFrom(
				pyjson.F("name", "exec_command"),
				pyjson.F("arguments", pyjson.NewObjectFrom(
					pyjson.F("argv", stringList(argv)),
					pyjson.F("justification", "真实项目接入与部署验证"),
					pyjson.F("timeout_s", 10),
				)),
			),
		})
		if response.Result == nil {
			t.Fatalf("no result: %+v", response)
		}
		content, _ := response.Result.Get("content")
		items, _ := content.([]any)
		item, _ := items[0].(*pyjson.Object)
		text, _ := item.Get("text")
		isError, _ := response.Result.Get("isError")
		ok, _ := isError.(bool)
		return tools.ToolResult{OK: !ok, Output: text.(string)}
	}

	command := filepath.Join(root, "approved.txt")
	args := []string{"python", "-c", "from pathlib import Path; Path(r'" + command + "').write_text('ok')"}
	if result := call(1, args); result.OK {
		t.Fatalf("inline code must not be auto-approved: %s", result.Output)
	}
	if _, err := os.Stat(command); !os.IsNotExist(err) {
		t.Fatalf("rejected inline code created a file: %v", err)
	}

	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("printf approved > approved.txt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedSh := `C:\Program Files\Git\usr\bin\sh.exe`
	if !confirm(tools.ApprovalRequest{Kind: "command", Tier: 0,
		Command:       `"` + resolvedSh + `" ` + script,
		OriginCommand: resolvedSh + " " + script,
		OriginArgv:    []string{resolvedSh, script},
		ResolvedArgv:  []string{resolvedSh, script}}) {
		t.Fatal("direct project-path callback rejected")
	}
	if !confirm(tools.ApprovalRequest{Kind: "command", Tier: 0,
		Command:       `'` + resolvedSh + `' ` + script,
		OriginCommand: `'` + resolvedSh + `' ` + script,
		OriginArgv:    []string{resolvedSh, script},
		ResolvedArgv:  []string{resolvedSh, script}}) {
		t.Fatal("unquoted Windows interpreter path must be rejoined for approval")
	}
	unquotedResolved := resolvedSh + ` ` + script
	if !confirm(tools.ApprovalRequest{Kind: "command", Tier: 0,
		Command:       `"` + resolvedSh + `" ` + script,
		OriginCommand: unquotedResolved,
		OriginArgv:    []string{resolvedSh, script},
		ResolvedArgv:  []string{resolvedSh, script}}) {
		t.Fatal("unquoted origin interpreter path must bind to the quoted display")
	}
	reject := func(req tools.ApprovalRequest) {
		t.Helper()
		if confirm(req) {
			t.Fatalf("approval callback accepted %+v", req)
		}
	}
	reject(tools.ApprovalRequest{Kind: "command", Tier: 2,
		Command:       `"C:\Program Files\Git\usr\bin\sh.exe" deploy.sh -e`,
		OriginCommand: "sh deploy.sh", OriginArgv: []string{"sh", "deploy.sh"},
		ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh", "-e"}})
	reject(tools.ApprovalRequest{Kind: "command", Tier: 2,
		Command:       `"C:\Program Files\Git\usr\bin\sh.exe" -e deploy.sh`,
		OriginCommand: "sh deploy.sh", OriginArgv: []string{"sh", "deploy.sh"},
		ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "-e", "deploy.sh"}})
	inline := []string{"python", "-c", "from pathlib import Path; Path(r'" + command + "').write_text('ok')"}
	if result := call(2, inline); result.OK {
		t.Fatalf("inline code must not be automatically approved: %s", result.Output)
	}
	if result := call(2, []string{"sh", script}); !result.OK {
		t.Fatalf("reviewed project-local sh script must retain headless approval: %s (context=%q request=%+v)", result.Output, mcp.ConfirmationContext(root), lastRequest)
	}
	if lastRequest.Tier != 2 || len(lastRequest.OriginArgv) != 2 ||
		lastRequest.OriginArgv[1] != script {
		t.Fatalf("approval request lost its reviewed origin argv: %+v", lastRequest)
	}
	if !confirm(tools.ApprovalRequest{Kind: "command", Tier: 2,
		Command:       `"C:\Program Files\Git\usr\bin\sh.exe" deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"}}) {
		t.Fatal("real normalized project script argv must be auto-approved")
	}

	outsideFile := filepath.Join(outside, "outside.json")
	if err := os.WriteFile(outsideFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args = []string{"git", "stash", "pop", "-C", root}
	analysis, err := sandbox.AnalyzeCommandRoots(
		sandbox.AnalyzerDeps{Platform: func() string { return "win32" }}, args, []string{root})
	if err != nil || analysis.Tier != 2 || analysis.Danger {
		t.Fatalf("test premise is invalid: analysis=%+v err=%v", analysis, err)
	}
	if result := call(3, args); result.OK {
		t.Fatalf("T2 command was approved: %s", result.Output)
	}

	env[mcp.UnattendedEnv] = "0"
	if result := call(4, args); result.OK {
		t.Fatalf("unattended flag off was ignored: %s", result.Output)
	}

	args = []string{"rm", "-rf", root}
	analysis, err = sandbox.AnalyzeCommandRoots(
		sandbox.AnalyzerDeps{Platform: func() string { return "win32" }}, args, []string{root})
	if err != nil || analysis.Tier != 3 || !analysis.Danger {
		t.Fatalf("test premise is invalid: analysis=%+v err=%v", analysis, err)
	}
	env[mcp.UnattendedEnv] = "1"
	if result := call(5, args); result.OK {
		t.Fatalf("T3 dangerous command was approved: %s", result.Output)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("T3 rejection still removed its root: %v", err)
	}
}

func TestConfirmedEntryPersistsProjectScriptReceipt(t *testing.T) {
	root := t.TempDir()
	storage := filepath.Join(t.TempDir(), "receipt-probe")
	nonce := "entry-receipt-123"
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("echo receipt-ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
		mcp.ConfirmationContextEnv:          root,
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS": "1",
		"DEPLOYFIX_AGENT_ALLOW_WRITE":       "1",
		"DEPLOYFIX_GIT_USR_BIN":             `C:\Program Files\Git\usr\bin`,
	}
	t.Setenv("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "1")
	t.Setenv("DEPLOYFIX_AGENT_ALLOW_WRITE", "1")
	t.Setenv("DEPLOYFIX_GIT_USR_BIN", `C:\Program Files\Git\usr\bin`)
	ctx := tools.NewToolContext(models.ProjectProfile{
		Root: root, DeployMethod: "script",
	}, models.EnvFingerprint{}, t.TempDir())
	ctx.SessionID = "entry-session"
	ctx.Config = map[string]any{"approval": map[string]any{
		"tier0": "confirm", "tier1": "confirm-always",
		"tier2": "confirm-always", "tier3": "danger",
	}}
	handler := mcp.CallHandler{
		Registry: tools.DefaultRegistry(), Context: ctx, WriteGate: true,
		Confirm: mcp.ConfirmReviewedAction(
			func(name string) string { return env[name] }, root),
		Deps: tools.System(tools.SystemOptions{
			GateEnv: func(name string) string { return env[name] },
		}),
		ProjectRoot: root, ScriptReceiptRoot: storage,
		ScriptReceiptNonce: nonce,
	}
	response := mcp.HandleWithCall(handler, mcp.Request{
		JSONRPC: "2.0", ID: pyjson.F("id", 1), Method: "tools/call",
		Params: pyjson.NewObjectFrom(
			pyjson.F("name", "exec_command"),
			pyjson.F("arguments", pyjson.NewObjectFrom(
				pyjson.F("argv", stringList([]string{"sh", "deploy.sh"})),
				pyjson.F("justification", "执行项目部署脚本"),
				pyjson.F("timeout_s", 10),
			)),
		),
	})
	if response.Result == nil {
		t.Fatal("exec_command returned no result")
	}
	isError, _ := response.Result.Get("isError")
	if isError == true {
		t.Fatalf("project script execution failed: %s", textOf(t, response))
	}
	receiptPath := filepath.Join(storage, "receipts", "receipt-"+nonce+".json")
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatalf("entry did not persist the script receipt: %v", err)
	}
	var receipt struct {
		Root     string `json:"root"`
		Path     string `json:"path"`
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(receipt.Root, root) ||
		!strings.EqualFold(receipt.Path, filepath.Join(root, "deploy.sh")) ||
		receipt.ExitCode != 0 || !strings.Contains(receipt.Stdout, "receipt-ok") {
		t.Fatalf("invalid persisted receipt: %+v", receipt)
	}
}

func stringList(values []string) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

func TestMultiStepAuthorizationRequiresExecOptIn(t *testing.T) {
	env := map[string]string{
		mcp.WriteGateEnv:           "1",
		mcp.UnattendedEnv:          "1",
		mcp.MultiStepServerEnv:     "1",
		mcp.ConfirmationContextEnv: t.TempDir(),
	}
	getenv := func(name string) string { return env[name] }
	if mcp.AgentCanRunMultiStep(getenv) {
		t.Fatal("multi-step must need an explicit tool-family grant")
	}
	if mcp.MultiStepCallAllowed("exec_command", getenv) {
		t.Fatal("exec must remain denied without its family grant")
	}
	env[mcp.ConfirmPatchEnv] = "1"
	if !mcp.AgentCanRunMultiStep(getenv) ||
		mcp.MultiStepCallAllowed("exec_command", getenv) ||
		!mcp.MultiStepCallAllowed("fs_patch", getenv) {
		t.Fatal("patch grant must not authorize exec")
	}
	env[mcp.MultiStepExecEnv] = "1"
	if !mcp.MultiStepCallAllowed("exec_command", getenv) ||
		!mcp.MultiStepCallAllowed("verify_probe", getenv) ||
		mcp.MultiStepCommandApproval(tools.ApprovalRequest{
			Kind: "command", Tier: 2, Command: "npm install",
		}, getenv) {
		t.Fatal("exec grant must stay bounded to T0/T1 commands")
	}
	for _, request := range []tools.ApprovalRequest{
		{Kind: "command", Tier: 1, Command: "npm install",
			ResolvedArgv: []string{"npm", "install"}},
		{Kind: "command", Tier: 0,
			Command:      "git clone https://example.test/repo",
			ResolvedArgv: []string{"git", "clone", "https://example.test/repo"}},
	} {
		if !mcp.MultiStepCommandApproval(request, getenv) {
			t.Errorf("expected T0/T1 command approval: %+v", request)
		}
	}
	for _, request := range []tools.ApprovalRequest{
		{
			Kind: "command", Tier: 1, Command: `cmd /c dir 'D:\'`,
			OriginCommand: `cmd /c dir 'D:\'`,
			ResolvedArgv:  []string{"cmd", "/c", "dir", `D:\`},
		},
		{
			Kind: "command", Tier: 1, Command: `Get-ChildItem -Path D:\ -Recurse`,
			OriginCommand: `Get-ChildItem -Path D:\ -Recurse`,
			ResolvedArgv: []string{
				"powershell", "-Command", `Get-ChildItem -Path D:\ -Recurse`,
			},
		},
		{
			Kind: "command", Tier: 1, Command: "dir /s /b D:\\",
			OriginCommand: "dir /s /b D:\\",
			ResolvedArgv:  []string{"cmd", "/c", "dir", "/s", "/b", `D:\`},
		},
		{
			Kind: "command", Tier: 1,
			Command:       "python -c \"open('x','w')\" > result.txt",
			OriginCommand: "python -c \"open('x','w')\" > result.txt",
			ResolvedArgv: []string{"python", "-c", "open('x','w')", ">",
				"result.txt"},
		},
	} {
		if mcp.MultiStepCommandApproval(request, getenv) {
			t.Errorf("outside-root or shell-wrapped scan must stay denied: %+v",
				request)
		}
	}
	env[mcp.ConfirmPatchEnv] = ""
	if mcp.MultiStepCallAllowed("fs_patch", getenv) {
		t.Fatal("exec grant must not authorize patches")
	}
	env[mcp.UnattendedEnv] = "0"
	if mcp.AgentCanRunMultiStep(getenv) {
		t.Fatal("unattended off must disable every multi-step grant")
	}
}

func TestHeadlessT1CopyPassesApprovalPolicy(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"recovery-install.sh", "deploy.sh"} {
		if err := os.WriteFile(filepath.Join(root, name),
			[]byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{
		mcp.WriteGateEnv:                    "1",
		mcp.UnattendedEnv:                   "1",
		mcp.MultiStepServerEnv:              "1",
		mcp.MultiStepExecEnv:                "1",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS": "1",
		mcp.ConfirmationContextEnv:          root,
	}
	t.Setenv("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "1")
	getenv := func(name string) string { return env[name] }
	project := models.ProjectProfile{Root: root}
	ctx := tools.NewToolContext(project, models.EnvFingerprint{}, t.TempDir())
	ctx.Config = map[string]any{"approval": map[string]any{
		"tier0": "confirm", "tier1": "confirm-always",
		"tier2": "confirm-always", "tier3": "danger",
	}}
	var seen tools.ApprovalRequest
	handler := mcp.CallHandler{
		Registry: tools.DefaultRegistry(), Context: ctx,
		WriteGate: true, RuntimeEnv: getenv,
		Confirm: func(request tools.ApprovalRequest) bool {
			seen = request
			if request.Tier == 1 {
				return mcp.MultiStepCallAllowed("exec_command", getenv) &&
					!request.Danger
			}
			if !mcp.MultiStepCallAllowed("exec_command", getenv) {
				return false
			}
			// A reviewed recovery copy is a project-local file mutation despite
			// the generic cp analyzer's conservative T2 classification.
			return request.Kind == "command" && !request.Danger
		},
		ProjectRoot: root,
	}
	response := mcp.HandleWithCall(handler, mcp.Request{
		JSONRPC: "2.0", ID: pyjson.F("id", 1), Method: "tools/call",
		Params: pyjson.NewObjectFrom(
			pyjson.F("name", "exec_command"),
			pyjson.F("arguments", pyjson.NewObjectFrom(
				pyjson.F("argv", stringList([]string{
					`C:\Program Files\Git\usr\bin\cp.exe`,
					"recovery-install.sh", "deploy.sh",
				})),
				pyjson.F("justification", "修复项目内损坏的部署入口"),
				pyjson.F("timeout_s", 10),
			)),
		),
	})
	if response.Result == nil {
		t.Fatalf("exec_command returned no result: %+v", response)
	}
	isError, _ := response.Result.Get("isError")
	if isError != false {
		content, _ := response.Result.Get("content")
		rows, _ := content.([]any)
		item, _ := rows[0].(*pyjson.Object)
		text, _ := item.Get("text")
		t.Fatalf("project-local recovery copy failed: %+v seen=%+v",
			text, seen)
	}
	got, err := os.ReadFile(filepath.Join(root, "deploy.sh"))
	if err != nil || string(got) != "#!/bin/sh\nexit 0\n" {
		t.Fatalf("recovery did not replace deploy.sh: %q err=%v", got, err)
	}
}
