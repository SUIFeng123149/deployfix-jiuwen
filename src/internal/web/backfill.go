package web

import (
	neturl "net/url"
	"slices"
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

const BackfillInjectionPointCount = 10

const lastMessageRuneLimit = 400

type BackfillDeps struct {
	Home     string
	Register func(opts deployed.RegisterOptions) error
	ForRoot  func(root string, aliveOnly bool) []*registry.Item
	// FactsOf `facts_of(project)`（项目事实快照；键序是契约）。
	FactsOf       func(project *models.ProjectProfile) *pyjson.Object
	FindRunScript func(root string) *string
	Commands      func(sessionID string) ([]*pyjson.Object, error)
	// EnvPatchesFromScripts `env_patches_from_scripts(root)`（项目自带脚本里写死的环境变量）。
	EnvPatchesFromScripts func(root string) []any
	// EnvPatchesFromCommands `env_patches_from_commands(commands)`（Agent 现场试出来的）。
	EnvPatchesFromCommands func(commands []any) []any
	// MergeEnvPatches `merge_env_patches(*groups)`（先出现者优先）。
	MergeEnvPatches func(groups ...[]any) []any
	LoadRows        func() ([]*registry.Item, error)
	Remove          func(id string) bool
	LooksLikeURL    func(text string) bool
}

func (d BackfillDeps) Require() BackfillDeps {
	missing := []string{}
	add := func(name string, absent bool) {
		if absent {
			missing = append(missing, name)
		}
	}
	add("Register", d.Register == nil)
	add("ForRoot", d.ForRoot == nil)
	add("FactsOf", d.FactsOf == nil)
	add("FindRunScript", d.FindRunScript == nil)
	add("EnvPatchesFromScripts", d.EnvPatchesFromScripts == nil)
	add("EnvPatchesFromCommands", d.EnvPatchesFromCommands == nil)
	add("MergeEnvPatches", d.MergeEnvPatches == nil)
	add("LoadRows", d.LoadRows == nil)
	add("Remove", d.Remove == nil)
	add("LooksLikeURL", d.LooksLikeURL == nil)
	if len(missing) > 0 {
		panic("web: BackfillDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Register 这一次回填等于没做、缺 ForRoot 拿不到真实启动命令、" +
			"缺 FactsOf 补不出端口与形态、缺 LoadRows/Remove 清不掉老版本的假登记）")
	}
	return d
}

type BackfillInput struct {
	Project *models.ProjectProfile
	// Profile `prepare_project(...)` 的那一份（只在 `facts` 缺 `root` 时兜底）。
	Profile    *models.ProjectProfile
	State      string
	Incomplete bool
	// Summary 会话结论（进 `last_message`，截断到 400）。
	Summary string
	// SessionID 会话 id（`session_id` / `log_hint` / 会话命令的来源）。
	SessionID    string
	Location     string
	Images       []string
	Components   []*pyjson.Object
	AccessPoints []any
}

func BackfillDeployed(deps BackfillDeps, input BackfillInput) (deployed.RegisterOptions, error) {
	deps = deps.Require()

	facts := deps.FactsOf(input.Project)
	root := factsStr(facts, "root")
	if root == "" && input.Profile != nil {
		root = input.Profile.Root
	}

	sameRoot := []*registry.Item{}
	for _, item := range deps.ForRoot(root, false) {
		if len(item.StrList("argv")) > 0 {
			sameRoot = append(sameRoot, item)
		}
	}
	mine := []*registry.Item{}
	for _, item := range sameRoot {
		if input.SessionID != "" && item.Str("session_id") == input.SessionID {
			mine = append(mine, item)
		}
	}
	aliveOthers := []*registry.Item{}
	for _, item := range deps.ForRoot(root, true) {
		if len(item.StrList("argv")) == 0 || containsItem(mine, item) {
			continue
		}
		aliveOthers = append(aliveOthers, item)
	}
	ordered := append(append([]*registry.Item{}, mine...), aliveOthers...)

	dispatches, owners := componentDispatches(input.Components, ordered, root)
	mainOrdered := ordered
	if owners != nil {
		mainOrdered = make([]*registry.Item, 0, len(ordered))
		for index, item := range ordered {
			if owners[index] >= 0 {
				continue
			}
			mainOrdered = append(mainOrdered, item)
		}
	}

	startCmds := [][]string{}
	for _, item := range mainOrdered {
		argv := item.StrList("argv")
		if len(argv) > 0 && !containsStartCommand(startCmds, argv) {
			startCmds = append(startCmds, argv)
		}
	}
	startCwd := root
	if len(mainOrdered) > 0 {
		startCwd = mainOrdered[0].Str("cwd")
	}

	deployMethod := factsStr(facts, "deploy_method")
	form := registeredForm(deployMethod)
	entry := factsStr(facts, "compose_file")
	if entry == "" {
		if script := deps.FindRunScript(root); script != nil {
			entry = *script
		}
	}

	// ── 端口：项目探测到的全部健康目标端口 + 本次真的起过的服务端口（顺序即优先级）──
	ports := []int{}
	if input.Project != nil {
		for _, target := range input.Project.HealthTargets {
			if target.Port == nil {
				continue
			}
			port := *target.Port
			if port != 0 && !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	for _, item := range mainOrdered {
		port := item.Int("port")
		if port != 0 && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	port := factsInt(facts, "port")
	if input.Project != nil {
		port = intake.EntryPortFor(input.Project.HealthTargets, port)
	}
	if observed := observedEntryPort(input.AccessPoints, healthTargetsOf(input.Project)); observed != 0 &&
		(port == 0 || intake.EntryPortIsInfra(healthTargetsOf(input.Project), port)) {
		port = observed
	}
	if port == 0 && len(ports) > 0 {
		port = ports[0]
	}

	// ── 环境补丁：两个来源都要 ──────────────────────────────────────────────────
	commands := []any{}
	if input.SessionID != "" && deps.Commands != nil {
		if rows, err := deps.Commands(input.SessionID); err == nil {
			for _, row := range rows {
				commands = append(commands, row)
			}
		}
	}
	patches := deps.MergeEnvPatches(
		deps.EnvPatchesFromScripts(root),
		deps.EnvPatchesFromCommands(commands))

	url := ""
	if port != 0 {
		url = "http://localhost:" + itoa(port)
		if len(input.AccessPoints) > 0 {
			for _, raw := range input.AccessPoints {
				point, ok := raw.(*pyjson.Object)
				if !ok || pyIntOrZero(objectField(point, "port")) != port {
					continue
				}
				link := pyStrOr(objectField(point, "url"))
				if parsed, parseErr := neturl.Parse(link); parseErr == nil &&
					strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".localhost") {
					// Keep the path that was actually verified (for example
					// /health); the bare origin would send the card to "/".
					if parsed.Path != "" && parsed.Path != "/" {
						link = parsed.Scheme + "://" + parsed.Host + parsed.Path
					}
					url = link
				}
				break
			}
		}
	}
	logHint := ""
	if input.SessionID != "" {
		logHint = "~/.deployfix/sessions/" + input.SessionID + "/logs"
	}
	lastResult := "failed"
	if input.State == "HARVEST" {
		lastResult = "ok"
		if input.Incomplete {
			lastResult = "partial"
		}
	}
	lastMessage := input.Summary
	if len([]rune(lastMessage)) > lastMessageRuneLimit {
		lastMessage = string([]rune(lastMessage)[:lastMessageRuneLimit])
	}
	opts := deployed.RegisterOptions{
		Root: root, Form: form, Entry: entry,
		Port: port, Ports: ports, URL: url,
		Source: input.Location, Commit: factsStr(facts, "head_commit"),
		SessionID: input.SessionID,
		Images:    input.Images,
		StartCmd:  firstCommand(startCmds),
		StartCmds: startCmds, StartCwd: startCwd,
		LogHint: logHint, EnvPatches: patches,
		LastResult: lastResult, LastMessage: lastMessage,
	}
	if err := deps.Register(opts); err != nil {
		return opts, err
	}

	for _, dispatch := range dispatches {
		componentOpts := deployed.RegisterOptions{
			Root: dispatch.root, Form: "local",
			SessionID: input.SessionID,
			StartCmd:  firstCommand(dispatch.cmds), StartCmds: dispatch.cmds,
			StartCwd: dispatch.cwd,
			Port:     dispatch.port, Ports: dispatch.ports, URL: dispatch.url,
			LogHint:    logHint,
			LastResult: lastResult, LastMessage: lastMessage,
		}
		if err := deps.Register(componentOpts); err != nil {
			continue
		}
	}

	location := input.Location
	if rows, err := deps.LoadRows(); err == nil {
		for _, row := range rows {
			rowRoot := row.Str("root")
			if rowRoot == "" || !deps.LooksLikeURL(rowRoot) {
				continue
			}
			if source := row.Str("source"); source == location || source == rowRoot {
				deps.Remove(row.Str("id"))
			}
		}
	}
	return opts, nil
}

type componentDispatch struct {
	root  string
	cwd   string
	cmds  [][]string
	ports []int
	port  int
	url   string
}

func componentDispatches(components []*pyjson.Object, ordered []*registry.Item,
	mainRoot string) ([]componentDispatch, []int) {
	if len(components) == 0 || len(ordered) == 0 {
		return nil, nil
	}
	roots := make([]string, 0, len(components))
	for _, component := range components {
		root := pyStrOr(objectField(component, "root"))
		if root == "" {
			continue
		}
		root = hostpath.Resolve(root)
		if root == "" || hostpath.Equal(root, hostpath.Resolve(mainRoot)) {
			continue
		}
		duplicate := false
		for _, seen := range roots {
			if hostpath.Equal(seen, root) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		roots = append(roots, root)
	}
	if len(roots) == 0 {
		return nil, nil
	}

	// 逐个进程找它的归属（最深匹配）；同一组件内保序 = `ordered` 的顺序（真实启动顺序）。
	owner := make([]int, len(ordered))
	for index, item := range ordered {
		cwd := item.Str("cwd")
		if cwd == "" {
			cwd = item.Str("root")
		}
		owner[index] = -1
		if cwd == "" {
			continue
		}
		cwd = hostpath.Resolve(cwd)
		best := -1
		for candidate, root := range roots {
			if !hostpath.IsRelativeTo(cwd, root) {
				continue
			}
			if best < 0 || len(root) > len(roots[best]) {
				best = candidate
			}
		}
		owner[index] = best
	}

	out := []componentDispatch{}
	dispatched := make([]int, len(roots))
	anyDispatched := false
	for index := range dispatched {
		dispatched[index] = -1
	}
	for candidate, root := range roots {
		dispatch := componentDispatch{root: root}
		for index, item := range ordered {
			if owner[index] != candidate {
				continue
			}
			argv := item.StrList("argv")
			if len(argv) > 0 && !containsStartCommand(dispatch.cmds, argv) {
				dispatch.cmds = append(dispatch.cmds, argv)
			}
			if dispatch.cwd == "" {
				dispatch.cwd = item.Str("cwd")
			}
			port := item.Int("port")
			if port != 0 && !slices.Contains(dispatch.ports, port) {
				dispatch.ports = append(dispatch.ports, port)
			}
		}
		if len(dispatch.cmds) == 0 {
			continue
		}
		if dispatch.cwd == "" {
			dispatch.cwd = root
		}
		if len(dispatch.ports) > 0 {
			dispatch.port = dispatch.ports[0]
			dispatch.url = "http://localhost:" + itoa(dispatch.port)
		}
		dispatched[candidate] = len(out)
		out = append(out, dispatch)
		anyDispatched = true
	}
	if !anyDispatched {
		return nil, nil
	}

	// `ordered` 那一侧的归属表（值 = 在 `out` 里的下标；`-1` = 留在主根那一行）。
	owners := make([]int, len(ordered))
	for index, candidate := range owner {
		owners[index] = -1
		if candidate >= 0 {
			owners[index] = dispatched[candidate]
		}
	}
	return out, owners
}

var registeredForms = map[string]string{
	"compose": "compose", "dockerfile": "dockerfile", "helm": "helm",
	"k8s": "k8s", "systemd": "systemd", "local": "local",
	"script": "local", "deps": "compose", "container": "compose",
}

func registeredForm(deployMethod string) string {
	if form, ok := registeredForms[deployMethod]; ok {
		return form
	}
	return "local"
}

func containsItem(items []*registry.Item, want *registry.Item) bool {
	key := itemKey(want)
	for _, item := range items {
		if itemKey(item) == key {
			return true
		}
	}
	return false
}

func itemKey(item *registry.Item) string {
	if item == nil {
		return ""
	}
	return pyjson.CanonicalString(item.Dump())
}

// firstCommand `start_cmds[0] if start_cmds else []`。
func firstCommand(cmds [][]string) []string {
	if len(cmds) == 0 {
		return nil
	}
	return cmds[0]
}

func containsStartCommand(cmds [][]string, want []string) bool {
	for _, item := range cmds {
		if len(item) != len(want) {
			continue
		}
		same := true
		for index := range item {
			if item[index] != want[index] {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}

func factsStr(facts *pyjson.Object, key string) string {
	if facts == nil {
		return ""
	}
	value, present := facts.Get(key)
	if !present {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

func healthTargetsOf(project *models.ProjectProfile) []models.HealthTarget {
	if project == nil {
		return nil
	}
	return project.HealthTargets
}

func observedEntryPort(points []any, targets []models.HealthTarget) int {
	best, bestRank := 0, 0
	for _, raw := range points {
		object, ok := raw.(*pyjson.Object)
		if !ok || object == nil {
			continue
		}
		portValue, _ := object.Get("port")
		port := pyIntOrZero(portValue)
		if !validPort(port) {
			continue
		}
		labelValue, _ := object.Get("label")
		kindValue, _ := object.Get("kind")
		rank := accessPointRankOf(port, pyStrOr(kindValue), pyStrOr(labelValue), targets)
		if rank >= 2 {
			continue
		}
		switch {
		case best == 0 || rank < bestRank:
			best, bestRank = port, rank
		case rank == bestRank && rank == 0 && port < best:
			best = port
		}
	}
	return best
}

func accessPointRankOf(port int, kind, label string, targets []models.HealthTarget) int {
	if kind == "frontend" || (kind == "" && frontendPorts[port]) {
		return 0
	}
	if kind == "infra" || IsInfraServiceName(label) || intake.EntryPortIsInfra(targets, port) {
		return 2
	}
	return 1
}

func factsInt(facts *pyjson.Object, key string) int {
	if facts == nil {
		return 0
	}
	value, present := facts.Get(key)
	if !present || !pyTruthy(value) {
		return 0
	}
	return pyIntOrZero(value)
}
