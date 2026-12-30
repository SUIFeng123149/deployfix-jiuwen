package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

const (
	// ConfirmationTokenEnv is set by the host after it has approved one
	// specific, human-readable plan. It is not a blanket write switch.
	ConfirmationTokenEnv = "DEPLOYFIX_MCP_CONFIRM_TOKEN"
	// ConfirmationContextEnv binds that token to one project and intent.
	ConfirmationContextEnv = "DEPLOYFIX_MCP_CONFIRM_CONTEXT"
	// ConfirmationKeyEnv is supplied as a private MCP env value. The key is
	// used to verify the complete reviewed action, and never printed.
	ConfirmationKeyEnv = "DEPLOYFIX_MCP_CONFIRM_KEY"
	// UnattendedEnv enables bounded automatic confirmation for reviewed
	// project-local T0/T1 commands used by the four-agent workflow.
	UnattendedEnv = "DEPLOYFIX_JIUWEN_MCP_UNATTENDED"
	// ConfirmPatchEnv authorizes the exact reviewed patch through the Web
	// bridge. It must never authorize arbitrary commands.
	ConfirmPatchEnv    = "DEPLOYFIX_JIUWEN_MCP_CONFIRM_PATCH"
	MultiStepExecEnv   = "DEPLOYFIX_JIUWEN_MCP_CONFIRM_EXEC"
	MultiStepServerEnv = "DEPLOYFIX_JIUWEN_MCP_MULTI_STEP_SERVER"
	// ApprovalBridgeURLEnv points to the owning Web session's loopback-only
	// approval endpoint. It is intentionally distinct from destination
	// addresses so a model cannot redirect approval by setting HTTP_PROXY.
	ApprovalBridgeURLEnv = "DEPLOYFIX_JIUWEN_APPROVAL_URL"
	// ApprovalBridgeTokenEnv authenticates the local MCP-to-host bridge.
	ApprovalBridgeTokenEnv = "DEPLOYFIX_JIUWEN_APPROVAL_TOKEN"
)

func approvalDigest(request tools.ApprovalRequest) string {
	return strings.Join([]string{
		request.Kind,
		strconv.Itoa(request.Tier),
		strconv.FormatBool(request.Danger),
		request.Command,
		request.OriginCommand,
		strings.Join(request.OriginArgv, "\x00"),
		request.Description,
		request.Diff,
		request.PlanVerification,
		strings.Join(request.PlanSteps, "\x00"),
		strings.Join(request.ResolvedArgv, "\x00"),
	}, "\x1f")
}

// ActionDigest exposes the canonical action representation for approval
// tooling and tests. It may be shown to an operator; the key must not be.
func ActionDigest(request tools.ApprovalRequest) string {
	return approvalDigest(request)
}

// ApprovalActionSHA256 returns the exact digest a host places in
// DEPLOYFIX_MCP_APPROVE_ACTION.
func ApprovalActionSHA256(request tools.ApprovalRequest) string {
	sum := sha256.Sum256([]byte(approvalDigest(request)))
	return hex.EncodeToString(sum[:])
}

// ApprovalTokenForTooling derives the one-action token for a reviewed action.
// The caller owns the secret and must not print it.
func ApprovalTokenForTooling(request tools.ApprovalRequest, context, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(strings.TrimSpace(context) + "\x1e" + approvalDigest(request)))
	return hex.EncodeToString(mac.Sum(nil))
}

// ConfirmationContext returns the exact project binding a host includes when
// it approves an action.
func ConfirmationContext(projectRoot string) string {
	root := projectRoot
	if root == "" {
		root, _ = os.Getwd()
	}
	if path, err := filepath.Abs(root); err == nil {
		root = filepath.Clean(path)
	}
	if os.PathSeparator == '\\' {
		root = strings.ToLower(root)
	}
	return root
}

// ConfirmReviewedAction is the explicit one-shot approval API. The host
// supplies DEPLOYFIX_MCP_APPROVE_ACTION=<approval digest> and
// DEPLOYFIX_MCP_CONFIRM_TOKEN=<HMAC of the context and exact action>.
func ConfirmReviewedAction(getenv func(string) string, context ...string) func(tools.ApprovalRequest) bool {
	approvalContext := ""
	if len(context) > 0 {
		approvalContext = strings.TrimSpace(context[0])
	}
	return workflowConfirm(getenv, approvalContext)
}

// GeneralConfirm requires a signed, project-scoped approval. A write switch
// alone or an invented token does not authorize any tool.
func GeneralConfirm(getenv func(string) string) func(tools.ApprovalRequest) bool {
	return func(request tools.ApprovalRequest) bool {
		if getenv == nil || !WriteGateOpen(getenv) {
			return false
		}
		return validateConfirmation(getenv, request)
	}
}

func AutomaticT1PatchApproval(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	context := strings.TrimSpace(getenv(ConfirmationContextEnv))
	root := strings.ReplaceAll(context, `"`, "")
	if filepath.IsAbs(root) {
		root = filepath.Clean(root)
	} else {
		root = ""
	}
	return root != "" &&
		strings.TrimSpace(getenv(ConfirmationTokenEnv)) == "" &&
		truthy(getenv(UnattendedEnv)) &&
		truthy(getenv(ConfirmPatchEnv)) &&
		WriteGateOpen(getenv)
}

func AutomaticT1PatchContext(getenv func(string) string) string {
	if !AutomaticT1PatchApproval(getenv) {
		return ""
	}
	raw := strings.TrimSpace(getenv(ConfirmationContextEnv))
	if strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) {
		raw = strings.Trim(raw, `"`)
	} else {
		raw = strings.ReplaceAll(raw, `"`, "")
	}
	parsed, err := strconv.Unquote(`"` + raw + `"`)
	if err != nil {
		parsed = raw
	}
	raw = parsed
	if path, err := filepath.Abs(raw); err == nil {
		raw = filepath.Clean(path)
	}
	if os.PathSeparator == '\\' {
		raw = strings.ToLower(raw)
	}
	return raw
}

func MultiStepRun(getenv func(string) string) bool {
	if getenv == nil || !WriteGateOpen(getenv) {
		return false
	}
	return truthy(getenv(UnattendedEnv)) &&
		truthy(getenv(MultiStepServerEnv)) &&
		strings.TrimSpace(getenv(ConfirmationContextEnv)) != ""
}

func AgentCanRunMultiStep(getenv func(string) string) bool {
	if getenv == nil || !WriteGateOpen(getenv) ||
		!truthy(getenv(UnattendedEnv)) ||
		!truthy(getenv(MultiStepServerEnv)) ||
		strings.TrimSpace(getenv(ConfirmationContextEnv)) == "" {
		return false
	}
	return truthy(getenv(ConfirmPatchEnv)) ||
		truthy(getenv(MultiStepExecEnv))
}

func MultiStepCallAllowed(name string, getenv func(string) string) bool {
	if !AgentCanRunMultiStep(getenv) {
		return false
	}
	switch name {
	case "exec_command", "wait_service_ready", "http_probe",
		"service_events", "verify_probe":
		return truthy(getenv(MultiStepExecEnv))
	case "list_dir", "read_file", "search", "env_info", "env_plan",
		"logs_fetch", "kb_search", "known_issue_lookup":
		return true
	case "fs_patch":
		return truthy(getenv(ConfirmPatchEnv))
	default:
		return false
	}
}

func MultiStepCommandApproval(request tools.ApprovalRequest, getenv func(string) string) bool {
	if !MultiStepCallAllowed("exec_command", getenv) ||
		request.Kind != "command" || request.Danger ||
		request.Tier < 0 || request.Tier > 1 {
		return false
	}
	return projectCommandScopeAllows(
		getenv(ConfirmationContextEnv), request)
}

func workflowConfirm(getenv func(string) string, context string) func(tools.ApprovalRequest) bool {
	reviewed := GeneralConfirm(getenv)
	return func(request tools.ApprovalRequest) bool {
		if reviewed(request) {
			return true
		}
		// unsafeOff is evaluated for every individual call. It stays false for
		// normal sessions in which Tier 2 remains disabled; the host opens it
		// only for a competition workflow running without an approval UI.
		unsafeOff := strings.EqualFold(strings.TrimSpace(
			getenv("DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF")), "1")
		return unattendedApproval(getenv, context, request, unsafeOff) ||
			webApproval(getenv, request)
	}
}

// webApproval asks the owning Web session for this exact action. The request
// goes directly to loopback so a proxy, helper interpreter, or stale runtime
// environment cannot silently change where approval is sent.
func webApproval(getenv func(string) string, request tools.ApprovalRequest) bool {
	if getenv == nil ||
		(!WriteGateOpen(getenv) &&
			!truthy(getenv("DEPLOYFIX_JIUWEN_STAGED_WRITE"))) ||
		request.Danger ||
		(request.Kind != "command" && request.Kind != "patch" &&
			request.Kind != "verify") {
		return false
	}
	endpoint := strings.TrimSpace(getenv(ApprovalBridgeURLEnv))
	token := strings.TrimSpace(getenv(ApprovalBridgeTokenEnv))
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || token == "" {
		return false
	}
	host := parsed.Hostname()
	if host == "" || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return false
	}
	payload, err := json.Marshal(map[string]any{
		"id": approvalID(), "kind": request.Kind, "tier": request.Tier,
		"danger": request.Danger, "description": request.Description,
		"command": request.Command, "diff": request.Diff,
	})
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 315*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   315 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 4096))
	var answer struct{ Approved bool }
	if decoder.Decode(&answer) != nil {
		return false
	}
	return answer.Approved
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for index, entry := range env {
		if strings.HasPrefix(strings.ToUpper(entry), strings.ToUpper(prefix)) {
			env[index] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

func approvalID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(value[:])
}

func unattendedApproval(getenv func(string) string, context string,
	request tools.ApprovalRequest, unsafeOff bool) bool {
	if getenv == nil || !WriteGateOpen(getenv) || !truthy(getenv(UnattendedEnv)) {
		return false
	}
	if request.Tier == 0 {
		return !request.Danger && strings.TrimSpace(request.Command) != ""
	}
	if MultiStepCommandApproval(request, getenv) {
		return true
	}
	// The project-scoped decision is made by exec_command through
	// AnalyzeCommandRoots and DecideApproval. This callback receives only
	// requests still requiring a user decision.
	if request.Kind != "command" || request.Danger {
		return false
	}
	if request.Tier == 1 {
		return strings.TrimSpace(request.Command) != ""
	}
	// Keep a project-local deployment script from stalling a headless run.
	// Inline programs, shell options and paths outside the project are denied.
	if request.Tier == 2 && projectLocalScriptCommand(getenv, context, request) {
		return true
	}
	if request.Tier == 2 {
		return unsafeOff
	}
	return false
}

func projectLocalScriptCommand(getenv func(string) string, root string,
	request tools.ApprovalRequest) bool {
	return deployScriptPolicyStatus(getenv, root, request) == "ok"
}

// projectCommandScopeAllows is the last approval boundary for unattended
// commands. The analyzer raises explicit paths outside the root, but a shell
// wrapper can hide a broad directory scan in ordinary arguments. Keep the
// unattended workflow inside its project and reject shell redirection.
func projectCommandScopeAllows(root string, request tools.ApprovalRequest) bool {
	root = strings.TrimSpace(root)
	if root == "" || request.Kind != "command" || request.Danger {
		return false
	}
	root = filepath.Clean(filepath.FromSlash(root))
	if !filepath.IsAbs(root) {
		return false
	}
	if strings.ContainsAny(request.OriginCommand, `<>|;&`) {
		return false
	}
	resolved := request.ResolvedArgv
	if len(resolved) == 0 {
		return false
	}
	explicit := request.OriginArgv
	if len(explicit) == 0 {
		explicit = resolved
	}
	for index, arg := range resolved {
		arg = strings.Trim(strings.TrimSpace(arg), `"'`)
		if arg == "" {
			continue
		}
		if isLocalServerURL(arg) {
			continue
		}
		if isRemoteRepositoryArgument(arg) ||
			isHostLookupArgument(resolved, index) ||
			isPackageDownloadArgument(resolved, index) {
			continue
		}
		if looksLikePathArgument(arg) && !pathWithinRoot(arg, root) {
			return false
		}
		if index < len(explicit) {
			origin := strings.Trim(strings.TrimSpace(explicit[index]), `"'`)
			if origin != "" && origin != arg && looksLikePathArgument(origin) &&
				!pathWithinRoot(origin, root) {
				return false
			}
		}
	}
	directoriesNeedRoot := len(resolved) <= 4
	if directoriesNeedRoot {
		for _, arg := range resolved {
			arg = strings.Trim(strings.TrimSpace(arg), `"'`)
			if arg == "" || strings.HasPrefix(arg, "-") ||
				path.IsAbs(strings.ReplaceAll(arg, `\`, "/")) ||
				strings.ContainsAny(arg, `*?[]`) {
				continue
			}
			if isRemoteRepositoryArgument(arg) ||
				strings.Contains(arg, "://") {
				continue
			}
			// Directory-only arguments such as "dir D:\\" have no extension
			// and no executable shape. Do not add this rule to ordinary
			// project-local file operations.
			posix := strings.ReplaceAll(arg, `\`, "/")
			if strings.Contains(posix, "/") && path.Ext(posix) == "" {
				return false
			}
		}
	}
	return true
}

func isRemoteRepositoryArgument(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(lower, "git@") ||
		strings.HasPrefix(lower, "ssh://") ||
		strings.HasPrefix(lower, "git://")
}

func isHostLookupArgument(argv []string, index int) bool {
	if index == 0 || index >= len(argv) {
		return false
	}
	base := strings.ToLower(filepath.Base(argv[0]))
	base = strings.TrimSuffix(base, ".exe")
	return base == "where" || base == "which"
}

func isPackageDownloadArgument(argv []string, index int) bool {
	if index <= 0 || index >= len(argv) {
		return false
	}
	prefix := strings.ToLower(strings.Join(argv[:index], " "))
	return (strings.Contains(prefix, "npm ") ||
		strings.Contains(prefix, "pnpm ") ||
		strings.Contains(prefix, "yarn ") ||
		strings.Contains(prefix, "pip ")) &&
		strings.Contains(prefix, " install")
}

func looksLikePathArgument(value string) bool {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if value == "" || strings.HasPrefix(value, "-") ||
		strings.Contains(value, "://") {
		return false
	}
	switch strings.ToLower(value) {
	case ".", "..", "/", `\`:
		return true
	}
	if filepath.IsAbs(value) {
		return true
	}
	if strings.HasPrefix(value, "//") {
		// cmd.exe treats a double slash as an option marker, not a UNC path.
		return false
	}
	if strings.HasPrefix(value, "~") {
		return true
	}
	return strings.Contains(value, `/`) || strings.Contains(value, `\`)
}

func pathWithinRoot(value string, root string) bool {
	if !filepath.IsAbs(value) {
		value = filepath.Join(root, value)
	}
	relative, err := filepath.Rel(root, filepath.Clean(value))
	return err == nil && relative != ".." &&
		!strings.HasPrefix(relative, `..`+string(filepath.Separator))
}

func isLocalServerURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func deployScriptPolicyStatus(getenv func(string) string, root string,
	request tools.ApprovalRequest) string {
	if root == "" {
		root = getenv(ConfirmationContextEnv)
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return "empty-root"
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "abs-root"
	}
	root = filepath.Clean(root)
	if canonical, evalErr := filepath.EvalSymlinks(root); evalErr == nil {
		root = filepath.Clean(canonical)
	}
	originArgs := request.OriginArgv
	if len(originArgs) != 2 || !isShellInterpreter(originArgs[0]) {
		return "origin-argv"
	}
	if !isConcreteShellInterpreter(originArgs[0]) {
		resolvedArgs := request.ResolvedArgv
		if len(resolvedArgs) != 2 || !isConcreteShellInterpreter(resolvedArgs[0]) ||
			!filepath.IsAbs(strings.Trim(resolvedArgs[1], `"' `)) {
			return "origin-interpreter-unresolved"
		}
	}
	originScript := strings.TrimSpace(originArgs[1])
	if originScript == "" || strings.HasPrefix(originScript, "-") ||
		strings.ContainsAny(originScript, `;&|<>`) {
		return "origin-script"
	}
	if strings.ContainsAny(originScript, `*?[]`) {
		return "origin-glob"
	}
	if !filepath.IsAbs(originScript) {
		var ok bool
		originScript, ok = resolveRelativeProjectScript(originScript, root)
		if !ok {
			return "origin-relative"
		}
	}
	originScript, ok := resolveProjectDeployScript(
		originScript, root, getenv(ConfirmationContextEnv))
	if !ok {
		return "origin-project"
	}
	resolvedArgs := request.ResolvedArgv
	if len(resolvedArgs) != 2 || !isShellInterpreter(resolvedArgs[0]) ||
		!deployScriptMatchesResolved(
			originArgs[1], resolvedArgs[1], originScript, root) {
		return "resolved"
	}
	analysis, err := sandbox.AnalyzeCommandRoots(
		sandbox.AnalyzerDeps{Platform: func() string { return "windows" }},
		[]string{"sh", "deploy.sh"}, []string{root})
	if err != nil {
		return "analysis-error"
	}
	if analysis == nil {
		return "analysis-nil"
	}
	if analysis.Danger {
		return "danger"
	}
	if analysis.Tier < 0 {
		return "analysis-tier"
	}
	return "ok"
}

func deployScriptMatchesResolved(origin string, resolved string,
	script string, root string, bindingRoot ...string) bool {
	if !samePath(resolved, script, root) {
		return false
	}
	origin = strings.Trim(strings.TrimSpace(origin), `"'`)
	if filepath.IsAbs(origin) {
		return samePath(origin, script, root)
	}
	if len(bindingRoot) > 0 {
		return samePath(resolved, origin, bindingRoot[0])
	}
	return true
}

func resolveRelativeProjectScript(script string, roots ...string) (string, bool) {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		root, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		root = filepath.Clean(root)
		candidate := filepath.Join(root, script)
		if !isDeployScript(candidate, root) {
			continue
		}
		if canonical, err := filepath.EvalSymlinks(root); err == nil &&
			strings.EqualFold(filepath.Dir(filepath.Clean(candidate)),
				filepath.Dir(root)) {
			candidate = filepath.Join(canonical, filepath.Base(candidate))
		}
		if canonical, err := filepath.EvalSymlinks(candidate); err == nil {
			return filepath.Clean(canonical), true
		}
		return filepath.Clean(candidate), true
	}
	return "", false
}

func resolveProjectDeployScript(script string, roots ...string) (string, bool) {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		root, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		root = filepath.Clean(root)
		candidate := script
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, candidate)
		}
		if !isDeployScript(candidate, root) {
			continue
		}
		if canonical, err := filepath.EvalSymlinks(candidate); err == nil {
			return filepath.Clean(canonical), true
		}
		return filepath.Clean(candidate), true
	}
	return "", false
}

func isShellInterpreter(path string) bool {
	base := strings.ToLower(strings.Trim(path, `"' `))
	base = strings.ReplaceAll(base, `'`, "")
	base = strings.ReplaceAll(base, `\`, "/")
	matched, _ := filepath.Match("*/git/usr/bin/sh.exe", base)
	matchedGitBin, _ := filepath.Match("*/git/bin/sh.exe", base)
	return base == "sh" || base == "sh.exe" || matched || matchedGitBin
}

func isConcreteShellInterpreter(path string) bool {
	path = strings.Trim(strings.TrimSpace(path), `"'`)
	return strings.ContainsAny(path, `\/`) && filepath.IsAbs(path)
}

func samePath(first string, second string, root string) bool {
	resolve := func(value string) string {
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if !filepath.IsAbs(value) {
			value = filepath.Join(root, value)
		}
		return filepath.Clean(value)
	}
	return strings.EqualFold(resolve(first), resolve(second))
}

func isDeployScript(script string, root string) bool {
	if !filepath.IsAbs(script) {
		script = filepath.Join(root, script)
	}
	script = filepath.Clean(script)
	relative, err := filepath.Rel(root, script)
	if err != nil || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return false
	}
	if !strings.EqualFold(filepath.Base(script), "deploy.sh") {
		return false
	}
	info, err := os.Lstat(script)
	return err == nil && info.Mode().IsRegular()
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func validateConfirmation(getenv func(string) string,
	request tools.ApprovalRequest) bool {
	context := strings.TrimSpace(getenv(ConfirmationContextEnv))
	token := strings.TrimSpace(getenv(ConfirmationTokenEnv))
	approved := strings.TrimSpace(getenv("DEPLOYFIX_MCP_APPROVE_ACTION"))
	key := []byte(getenv(ConfirmationKeyEnv))
	if context == "" || token == "" || len(key) < 32 {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(context + "\x1e" + approvalDigest(request)))
	expected := hex.EncodeToString(mac.Sum(nil))
	sum := sha256.Sum256([]byte(approvalDigest(request)))
	return approved == hex.EncodeToString(sum[:]) &&
		hmac.Equal([]byte(token), []byte(expected))
}

// IntrospectionTools are safe to inspect deployment state after installation.
func IntrospectionTools(name string) bool {
	return AllowedByDefault(name) || name == "verify_probe" ||
		name == "env_plan" || name == "wait_service_ready"
}
