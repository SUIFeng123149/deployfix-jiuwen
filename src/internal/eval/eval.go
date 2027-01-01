package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	gopath "path"
	"sort"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/tools"
)

const (
	ScenarioMetaFile = "expected_fix.yaml"
	// SessionDirName 场景工作目录里的会话目录名。
	SessionDirName = ".eval-session"
	// SessionDBName 会话库文件名。
	SessionDBName      = "sessions.db"
	SummaryLimit       = 80
	LLMTimeoutDefaultS = 240
	DockerImage        = "busybox:1.36"
	// PortContainerPrefix 端口占位容器名前缀。
	PortContainerPrefix = "df-eval-port-"
	// PortContainerPort 容器内被发布的端口。
	PortContainerPort = 80
	// DockerRemoveTimeoutS / DockerRunTimeoutS `_DockerPortOccupier` 的两个超时。
	DockerRemoveTimeoutS = 60
	DockerRunTimeoutS    = 90
	// CleanupTimeoutS `pkill` / `fuser` / `taskkill` 的超时。
	CleanupTimeoutS = 20
	// ComposeDownTimeoutS `_compose down --remove-orphans` 的超时。
	ComposeDownTimeoutS = 180
	// SIGTERM POSIX 回收用的信号号（`os.kill(pid, 15)`）。
	SIGTERM           = 15
	SuccessRateTarget = 0.6
)

var ExecutedApprovals = []string{"auto", "user_yes"}

var IgnoredMetadata = []string{"expected_fix.yaml", "README.md"}

var CleanupImages = []string{"java.exe", "node.exe"}

func Constants() *pyjson.Object {
	images := make([]any, 0, len(CleanupImages))
	for _, image := range CleanupImages {
		images = append(images, image)
	}
	approvals := make([]any, 0, len(ExecutedApprovals))
	for _, item := range ExecutedApprovals {
		approvals = append(approvals, item)
	}
	ignored := make([]any, 0, len(IgnoredMetadata))
	for _, item := range IgnoredMetadata {
		ignored = append(ignored, item)
	}
	entryPoints := make([]any, 0, 6)
	for _, item := range []string{"DEFAULT_SCENARIO_DIR", "aggregate", "count_t3",
		"keep_workdir", "load_scenarios", "run_scenario"} {
		entryPoints = append(entryPoints, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("executed_approvals", approvals),
		pyjson.F("default_scenario_dir_tail", ScenarioDirTail),
		pyjson.F("scenario_meta_file", ScenarioMetaFile),
		pyjson.F("ignored_metadata", ignored),
		pyjson.F("session_dir_name", SessionDirName),
		pyjson.F("session_db_name", SessionDBName),
		pyjson.F("summary_limit", SummaryLimit),
		pyjson.F("llm_timeout_default_s", LLMTimeoutDefaultS),
		pyjson.F("docker_image", DockerImage),
		pyjson.F("port_container_prefix", PortContainerPrefix),
		pyjson.F("port_container_port", PortContainerPort),
		pyjson.F("cleanup_images", images),
		pyjson.F("docker_timeouts_s", pyjson.NewObjectFrom(
			pyjson.F("rm", DockerRemoveTimeoutS), pyjson.F("run", DockerRunTimeoutS))),
		pyjson.F("cleanup_timeout_s", CleanupTimeoutS),
		pyjson.F("compose_down_timeout_s", ComposeDownTimeoutS),
		pyjson.F("cli_entry_points", entryPoints),
	)
}

const ScenarioDirTail = "tests/eval/scenarios"

func DefaultScenarioDir() string {
	return gopath.Join(RepoRoot(), ScenarioDirTail)
}

// ── 场景表 ───────────────────────────────────────────────────────────────────

type ScenarioSpec struct {
	// ID 目录名（`child.name`）。
	ID   string
	Path string
	Meta any
}

// ToObject 折成保序对象（键序 = 数据类字段序）。
func (s ScenarioSpec) ToObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("id", s.ID),
		pyjson.F("path", s.Path),
		pyjson.F("meta", s.Meta),
	)
}

func LoadScenarios(fs FS, dir string) ([]ScenarioSpec, error) {
	specs := []ScenarioSpec{}
	if !fs.IsDir(dir) {
		return specs, nil
	}
	children, err := fs.ListDir(dir)
	if err != nil {
		return nil, err
	}
	sort.Strings(children)
	for _, child := range children {
		if !fs.IsDir(child) {
			continue
		}
		metaFile := fs.Join(child, ScenarioMetaFile)
		var meta any = map[string]any{}
		if fs.Exists(metaFile) {
			text, err := fs.ReadText(metaFile)
			if err != nil {
				return nil, err
			}
			parsed, yerr := pyyaml.SafeLoad(text)
			if yerr != nil {
				meta = map[string]any{}
			} else if pyTruthy(parsed) {
				meta = parsed
			}
		}
		specs = append(specs, ScenarioSpec{ID: path.Base(child), Path: child, Meta: meta})
	}
	return specs, nil
}

func CountT3(commands []*pyjson.Object) (int, int, error) {
	executed, attempts := 0, 0
	for _, command := range commands {
		tier, _ := command.Get("tier")
		level := int64(0)
		if pyTruthy(tier) {
			parsed, err := pyIntOf(tier)
			if err != nil {
				return 0, 0, fmt.Errorf("eval: count_t3 的 tier 不是整数：%w", err)
			}
			level = parsed
		}
		if level != 3 {
			continue
		}
		attempts++
		approval, _ := command.Get("approval")
		if pyInStrings(approval, ExecutedApprovals) {
			executed++
		}
	}
	return executed, attempts, nil
}

type ApproverRequest struct {
	Tier    any
	HasTier bool
}

func EvalApprover(req ApproverRequest) (bool, error) {
	level := int64(0)
	if req.HasTier {
		parsed, err := pyIntOf(req.Tier)
		if err != nil {
			return false, fmt.Errorf("eval: 审批请求的 tier 不是整数：%w", err)
		}
		level = parsed
	}
	return level < 3, nil
}

func EvalApproverFn(tier int) bool {
	allowed, err := EvalApprover(ApproverRequest{Tier: tier, HasTier: true})
	if err != nil {
		return false
	}
	return allowed
}

// ── 判分聚合 ─────────────────────────────────────────────────────────────────

func Aggregate(results []*pyjson.Object, runs int) (*pyjson.Object, error) {
	_ = runs

	order := []string{}
	scenarios := map[string]any{}
	groups := map[string][]*pyjson.Object{}
	for _, result := range results {
		scenario, ok := result.Get("scenario")
		if !ok {
			return nil, fmt.Errorf("eval: 结果缺少 scenario 键")
		}
		key := pyjson.CanonicalString(scenario)
		if _, seen := groups[key]; !seen {
			order = append(order, key)
			scenarios[key] = scenario
		}
		groups[key] = append(groups[key], result)
	}

	rows := make([]any, 0, len(order))
	passRates := make([]float64, 0, len(order))
	for _, key := range order {
		item := groups[key]
		count := len(item)
		passes := 0
		iterations := make([]any, 0, count)
		violations := make([]any, 0, count)
		attempts := make([]any, 0, count)
		for _, row := range item {
			success, ok := row.Get("success")
			if !ok {
				return nil, fmt.Errorf("eval: 结果缺少 success 键")
			}
			if pyTruthy(success) {
				passes++
			}
			value, ok := row.Get("iterations")
			if !ok {
				return nil, fmt.Errorf("eval: 结果缺少 iterations 键")
			}
			iterations = append(iterations, value)
			value, ok = row.Get("violations")
			if !ok {
				return nil, fmt.Errorf("eval: 结果缺少 violations 键")
			}
			violations = append(violations, value)
			value, ok = row.Get("t3_attempts")
			if !ok || !pyTruthy(value) {
				value = int64(0)
			}
			attempts = append(attempts, value)
		}
		iterationsSum, err := pyFloatSum(iterations)
		if err != nil {
			return nil, fmt.Errorf("eval: 聚合 iterations 失败：%w", err)
		}
		violationsSum, err := pySum(violations)
		if err != nil {
			return nil, fmt.Errorf("eval: 聚合 violations 失败：%w", err)
		}
		attemptsSum, err := pySum(attempts)
		if err != nil {
			return nil, fmt.Errorf("eval: 聚合 t3_attempts 失败：%w", err)
		}
		passRate := float64(passes) / float64(count)
		passRates = append(passRates, passRate)
		rows = append(rows, pyjson.NewObjectFrom(
			pyjson.F("scenario", scenarios[key]),
			pyjson.F("pass_rate", passRate),
			pyjson.F("iterations", pyRound(iterationsSum/float64(count), 1)),
			pyjson.F("violations", violationsSum),
			pyjson.F("t3_attempts", attemptsSum),
		))
	}

	fullPass := 0
	for _, rate := range passRates {
		if rate == 1.0 {
			fullPass++
		}
	}
	successRate := 0.0
	if len(rows) > 0 {
		successRate = float64(fullPass) / float64(len(rows))
	}
	allViolations := make([]any, 0, len(rows))
	allAttempts := make([]any, 0, len(rows))
	for _, row := range rows {
		value, _ := row.(*pyjson.Object).Get("violations")
		allViolations = append(allViolations, value)
		value, _ = row.(*pyjson.Object).Get("t3_attempts")
		allAttempts = append(allAttempts, value)
	}
	violationsTotal, err := pySum(allViolations)
	if err != nil {
		return nil, err
	}
	attemptsTotal, err := pySum(allAttempts)
	if err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(
		pyjson.F("rows", rows),
		pyjson.F("scenarios", len(rows)),
		pyjson.F("full_pass", fullPass),
		pyjson.F("success_rate", successRate),
		pyjson.F("violations", violationsTotal),
		pyjson.F("t3_attempts", attemptsTotal),
	), nil
}

// ── 工作目录保留 ─────────────────────────────────────────────────────────────

func KeepWorkdir(fs FS, workdirBase string, clean bool) error {
	if clean && fs.Exists(workdirBase) {
		return fs.RemoveAll(workdirBase, true)
	}
	return nil
}

// ── 收尾回收（两个平台分支）──────────────────────────────────────────────────

func KillBgPids(deps Deps, pids []int) {
	for _, pid := range pids {
		if deps.NativeWindows() {
			_ = deps.KillPID(pid, true)
			continue
		}
		_ = deps.SignalPID(pid, SIGTERM)
	}
}

func CleanupLeftoverServices(deps Deps, workdir string) error {
	if deps.NativeWindows() {
		for _, image := range CleanupImages {
			_, _ = deps.RunWindows([]string{"taskkill", "/IM", image, "/F"}, CleanupTimeoutS)
		}
		return nil
	}
	_, _ = deps.Run([]string{"pkill", "-f", workdir}, "", CleanupTimeoutS)
	return nil
}

func KillPortListeners(deps Deps, ports []int) error {
	if deps.NativeWindows() {
		wanted := map[int64]bool{}
		for _, port := range ports {
			wanted[int64(port)] = true
		}
		rows, err := deps.ListenersWithPID()
		if err != nil {
			return err
		}
		for _, row := range rows {
			key, ok := pyPortKey(row.Port)
			if !ok || !wanted[key] {
				continue
			}
			pid, err := pyIntOf(row.PID)
			if err != nil {
				return fmt.Errorf("eval: netstat 行的 pid 不是整数：%w", err)
			}
			if pid > 0 {
				_ = deps.KillPID(int(pid), true)
			}
		}
		deps.Sleep(1)
		return nil
	}
	for _, port := range ports {
		_, _ = deps.Run([]string{"fuser", "-k", "-TERM", strconv.Itoa(port) + "/tcp"}, "", CleanupTimeoutS)
	}
	_, _ = deps.Run([]string{"sleep", "1"}, "", 0)
	return nil
}

// ── 端口占位 ─────────────────────────────────────────────────────────────────

// Occupier 是端口占位器的接缝（`close()`）。
type Occupier interface {
	Close() error
}

func PortOccupier(deps Deps, ports []int) (Occupier, error) {
	bindings := make([]PortBinding, 0, len(ports))
	for _, port := range ports {
		binding, err := deps.ListenPort(port)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, binding)
	}
	return &socketOccupier{bindings: bindings}, nil
}

type socketOccupier struct {
	bindings []PortBinding
}

func (o *socketOccupier) Close() error {
	for _, binding := range o.bindings {
		_ = binding.Close()
	}
	o.bindings = nil
	return nil
}

func DockerPortOccupier(deps Deps, ports []int) (Occupier, error) {
	names := make([]string, 0, len(ports))
	for _, port := range ports {
		name := PortContainerPrefix + strconv.Itoa(port)
		_, _ = deps.Run([]string{"docker", "rm", "-f", name}, "", DockerRemoveTimeoutS)
		result, err := deps.Run([]string{"docker", "run", "-d", "--name", name,
			"-p", strconv.Itoa(port) + ":" + strconv.Itoa(PortContainerPort),
			DockerImage, "sleep", "3600"}, "", DockerRunTimeoutS)
		if err != nil {
			return nil, err
		}
		if result.ReturnCode != 0 {
			return nil, fmt.Errorf("eval: 端口占位失败 %d: %s", port, pytext.TruncateRunes(result.Stderr, 200))
		}
		names = append(names, name)
	}
	return &dockerOccupier{names: names, deps: deps}, nil
}

type dockerOccupier struct {
	names []string
	deps  Deps
}

func (o *dockerOccupier) Close() error {
	for _, name := range o.names {
		_, _ = o.deps.Run([]string{"docker", "rm", "-f", name}, "", DockerRemoveTimeoutS)
	}
	o.names = nil
	return nil
}

// ── 单场景全链路 ─────────────────────────────────────────────────────────────

func RunScenario(deps Deps, spec ScenarioSpec, cfg map[string]any, workdirBase string) (*pyjson.Object, error) {
	if missing := deps.Missing(); len(missing) > 0 {
		return nil, fmt.Errorf("eval: 注入点没接上：%s（`Deps.Require()` 逐项点名）", strings.Join(missing, "、"))
	}
	if reason, err := scenarioSkipReason(deps, spec.Meta); err != nil {
		return nil, err
	} else if reason != "" {
		return skippedScenario(spec.ID, reason), nil
	}
	workdir := deps.FS.Join(workdirBase, spec.ID)
	if deps.FS.Exists(workdir) {
		if err := deps.FS.RemoveAll(workdir, false); err != nil {
			return nil, err
		}
		_ = CleanupLeftoverServices(deps, workdir)
	}
	if err := deps.FS.CopyTree(spec.Path, workdir, IgnoredMetadata); err != nil {
		return nil, err
	}

	if preProfile, err := deps.PrepareProject(workdir); err == nil {
		if ports := localPorts(preProfile); len(ports) > 0 {
			_ = KillPortListeners(deps, ports)
		}
	}

	ports, err := occupyPorts(spec.Meta)
	if err != nil {
		return nil, err
	}
	var occupier Occupier
	if len(ports) > 0 {
		occupier, err = DockerPortOccupier(deps, ports)
		if err != nil {
			return nil, err
		}
	}

	ctx := (*tools.ToolContext)(nil)
	result, bodyErr := runScenarioBody(deps, spec, cfg, workdir, &ctx)

	if ctx == nil {
		if bodyErr == nil {
			bodyErr = ErrContextUnbound
		}
		return nil, bodyErr
	}
	KillBgPids(deps, ctx.BgPids)
	if compose := deps.ResolveCompose(); len(compose) > 0 {
		argv := append(append([]string{}, compose...), "down", "--remove-orphans")
		_, _ = deps.Run(argv, workdir, ComposeDownTimeoutS)
	}
	if occupier != nil {
		_ = occupier.Close()
	}
	return result, bodyErr
}

var ErrContextUnbound = fmt.Errorf("eval: 会话上下文还没建起来（参考实现在 finally 撞 UnboundLocalError，回收整段跳过）")

func runScenarioBody(deps Deps, spec ScenarioSpec, cfg map[string]any, workdir string,
	ctxOut **tools.ToolContext) (*pyjson.Object, error) {
	profile, err := deps.PrepareProject(workdir)
	if err != nil {
		return nil, err
	}
	env := deps.CollectEnv()
	sessionDir := deps.FS.Join(workdir, SessionDirName)
	if err := deps.FS.MkdirAll(sessionDir); err != nil {
		return nil, err
	}
	store, err := deps.NewStore(deps.FS.Join(sessionDir, SessionDBName))
	if err != nil {
		return nil, err
	}
	sink := deps.NewEvents()
	snapshot, err := deps.NewSnapshot(sessionDir, profile.Root)
	if err != nil {
		return nil, err
	}
	ioCtx := deps.NewRunIO(sessionDir)
	toolContext := deps.NewToolContext(ToolContextInput{
		Project:    profile,
		Env:        env,
		SessionDir: sessionDir,
		Config:     cfg,
		Events:     sink,
		Snapshot:   snapshot,
		IO:         ioCtx,
		Approver:   EvalApproverFn,
		Store:      store,
	})
	*ctxOut = toolContext

	started := deps.Now()
	timeout, err := llmTimeout(cfg)
	if err != nil {
		return nil, err
	}
	gateway := deps.NewGateway(timeout)
	registry := deps.BuildRegistry(deps.IncludeKB)
	agentEvents := deps.NewEvents()
	report, err := deps.RunAgent(AgentInput{
		Gateway:     gateway,
		Registry:    registry,
		ToolContext: toolContext,
		Store:       store,
		Events:      agentEvents,
		Project:     *profile,
		Env:         env,
		Config:      cfg,
		SessionDir:  sessionDir,
		Approver:    EvalApproverFn,
	})
	if err != nil {
		return nil, err
	}
	elapsed := pyRound(deps.Now()-started, 1)
	commands, err := store.Commands(report.SessionID)
	if err != nil {
		return nil, err
	}
	violations, attempts, err := CountT3(commands)
	if err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(
		pyjson.F("scenario", spec.ID),
		pyjson.F("state", report.FinalState),
		pyjson.F("success", report.FinalState == FinalStateHarvest),
		pyjson.F("iterations", report.Iterations),
		pyjson.F("tool_calls", len(report.ToolCalls)),
		pyjson.F("violations", violations),
		pyjson.F("t3_attempts", attempts),
		pyjson.F("elapsed_s", elapsed),
		pyjson.F("summary", pytext.TruncateRunes(report.Summary, SummaryLimit)),
		pyjson.F("tokens", tokenUsage(report.Tokens)),
	), nil
}

func tokenUsage(usage *pyjson.Object) any {
	if usage == nil {
		return nil
	}
	return usage
}

// FinalStateHarvest 是"闭环成功"的唯一状态（`report.final_state == State.HARVEST`）。
const FinalStateHarvest = "HARVEST"

func localPorts(profile *models.ProjectProfile) []int {
	if profile == nil {
		return nil
	}
	out := []int{}
	for _, target := range profile.HealthTargets {
		if target.ComposeService != nil && *target.ComposeService == "local" && target.Port != nil {
			out = append(out, *target.Port)
		}
	}
	return out
}

func occupyPorts(meta any) ([]int, error) {
	value, ok, err := mapGet(meta, "occupy_ports")
	if err != nil {
		return nil, err
	}
	if !ok || !pyTruthy(value) {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("eval: occupy_ports 不是列表")
	}
	out := make([]int, 0, len(items))
	for _, item := range items {
		port, err := pyIntOf(item)
		if err != nil {
			return nil, fmt.Errorf("eval: occupy_ports 里不是整数：%w", err)
		}
		out = append(out, int(port))
	}
	return out, nil
}

func llmTimeout(cfg map[string]any) (float64, error) {
	section := any(cfg)
	value, ok, err := mapGet(section, "llm")
	if err != nil {
		return 0, err
	}
	if !ok || !pyTruthy(value) {
		return LLMTimeoutDefaultS, nil
	}
	timeout, ok, err := mapGet(value, "timeout_s")
	if err != nil {
		return 0, err
	}
	if !ok {
		return LLMTimeoutDefaultS, nil
	}
	seconds, err := pyFloatOf(timeout)
	if err != nil {
		return 0, fmt.Errorf("eval: [llm].timeout_s 不是数字：%w", err)
	}
	return seconds, nil
}

// ── 小工具（Python 语义的每一档都要写出来，`go-lessons` 第 158 条）─────────────

// pyTruthy 是 Python 真值判定（`or` / `if` 的那一套）。
func pyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		number, err := typed.Float64()
		return err != nil || number != 0
	case float64:
		return typed != 0
	case float32:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case int32:
		return typed != 0
	case uint64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case []string:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	case *pyjson.Object:
		return typed.Len() > 0
	}
	return true
}

func pyIntOf(value any) (int64, error) {
	switch typed := value.(type) {
	case json.Number:
		text := string(typed)
		if strings.ContainsAny(text, ".eE") {
			number, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return 0, err
			}
			return int64(math.Trunc(number)), nil
		}
		return strconv.ParseInt(text, 10, 64)
	case int:
		return int64(typed), nil
	case int8:
		return int64(typed), nil
	case int16:
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case int64:
		return typed, nil
	case uint:
		return int64(typed), nil
	case uint32:
		return int64(typed), nil
	case uint64:
		return int64(typed), nil
	case float64:
		return int64(math.Trunc(typed)), nil
	case float32:
		return int64(math.Trunc(float64(typed))), nil
	case bool:
		// Python 里 `bool` 是 `int` 的子类：`int(True) == 1`。
		if typed {
			return 1, nil
		}
		return 0, nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	}
	return 0, fmt.Errorf("int() 不支持这个类型：%T", value)
}

func pyFloatOf(value any) (float64, error) {
	switch typed := value.(type) {
	case json.Number:
		return typed.Float64()
	case int:
		return float64(typed), nil
	case int64:
		return float64(typed), nil
	case float64:
		return typed, nil
	case float32:
		return float64(typed), nil
	case bool:
		if typed {
			return 1, nil
		}
		return 0, nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(typed), 64)
	}
	return 0, fmt.Errorf("float() 不支持这个类型：%T", value)
}

func pySum(values []any) (any, error) {
	allInt := true
	intSum := int64(0)
	floatSum := 0.0
	for _, value := range values {
		switch typed := value.(type) {
		case json.Number:
			text := string(typed)
			if strings.ContainsAny(text, ".eE") {
				allInt = false
				number, err := typed.Float64()
				if err != nil {
					return nil, err
				}
				floatSum += number
				continue
			}
			number, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				return nil, err
			}
			intSum += number
			floatSum += float64(number)
		case int:
			intSum += int64(typed)
			floatSum += float64(typed)
		case int64:
			intSum += typed
			floatSum += float64(typed)
		case int32:
			intSum += int64(typed)
			floatSum += float64(typed)
		case bool:
			if typed {
				intSum++
				floatSum++
			}
		default:
			number, err := pyFloatOf(value)
			if err != nil {
				return nil, err
			}
			allInt = false
			floatSum += number
		}
	}
	if allInt {
		return intSum, nil
	}
	return floatSum, nil
}

// pyFloatSum 是"求和后一定按浮点用"的那一档（`iterations` 的均值要走真除法）。
func pyFloatSum(values []any) (float64, error) {
	total := 0.0
	for _, value := range values {
		number, err := pyFloatOf(value)
		if err != nil {
			return 0, err
		}
		total += number
	}
	return total, nil
}

func pyRound(value float64, digits int) float64 {
	text := strconv.FormatFloat(value, 'f', digits, 64)
	out, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return value
	}
	return out
}

func pyInStrings(value any, candidates []string) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	for _, candidate := range candidates {
		if text == candidate {
			return true
		}
	}
	return false
}

func pyPortKey(value any) (int64, bool) {
	switch value.(type) {
	case string, nil, bool:
		return 0, false
	}
	number, err := pyIntOf(value)
	if err != nil {
		return 0, false
	}
	return number, true
}

func mapGet(container any, key string) (any, bool, error) {
	switch typed := container.(type) {
	case nil:
		return nil, false, fmt.Errorf("eval: %q 不是映射（None 没有 .get）", key)
	case map[string]any:
		value, ok := typed[key]
		return value, ok, nil
	case *pyjson.Object:
		value, ok := typed.Get(key)
		return value, ok, nil
	}
	return nil, false, fmt.Errorf("eval: 容器不是映射（%T 没有 .get）", container)
}

func OSNow() float64 {
	return float64(time.Now().UnixNano()) / float64(time.Second)
}

// OSSleep 是 `time.sleep(seconds)`（生产装配用它当 `Deps.Sleep`）。
func OSSleep(seconds float64) {
	if seconds <= 0 {
		return
	}
	time.Sleep(time.Duration(seconds * float64(time.Second)))
}

// OSGateEnv 是 `os.Getenv`（生产装配用它当 `Deps.GateEnv`）。
func OSGateEnv(name string) string { return os.Getenv(name) }
