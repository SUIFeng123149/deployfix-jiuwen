package deployed

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// middlewareDirName 项目内的部署辅助目录（与 agent 写 `start-server.cmd` 的约定一致）。
const middlewareDirName = ".deployfix"

// middlewareJSONName 项目内那份中间件面（由 `internal/web` 的会话收尾写）。
const middlewareJSONName = "middleware.json"

// middlewareScriptName 项目内那份中间件启动脚本（同上，收尾一起生成）。
const middlewareScriptName = "start-middleware.cmd"

const middlewareWaitSeconds = 20.0

// middlewareDeps 描述一份中间件面里"拿来判就绪/拼停止命令"的那几格。
type middlewareDeps struct {
	argv       []string
	cwd        string
	services   []string
	tool       string
	project    string
	containers []string
}

func MiddlewareJSONPath(root string) string {
	return filepath.Join(root, middlewareDirName, middlewareJSONName)
}

func MiddlewareScriptPath(root string) string {
	return filepath.Join(root, middlewareDirName, middlewareScriptName)
}

func middlewaresOf(item *registry.Item) []middlewareDeps {
	if item == nil {
		return nil
	}
	root := item.Str("root")
	if root == "" {
		return nil
	}
	raw, err := os.ReadFile(MiddlewareJSONPath(root))
	if err != nil {
		return nil
	}
	parsed, err := pyjson.Decode(raw)
	if err != nil {
		return nil
	}
	rows, ok := parsed.([]any)
	if !ok {
		if object, isObject := parsed.(*pyjson.Object); isObject {
			if inner, present := object.Get("middleware"); present {
				rows, ok = inner.([]any)
			}
		}
	}
	if !ok {
		return nil
	}
	out := []middlewareDeps{}
	for _, entry := range rows {
		object, isObject := entry.(*pyjson.Object)
		if !isObject {
			continue
		}
		argv := middlewareStringList(object, "argv")
		containers := middlewareStringList(object, "containers")
		if len(argv) == 0 && len(containers) == 0 {
			continue
		}
		out = append(out, middlewareDeps{
			argv:       argv,
			cwd:        strOf(middlewareField(object, "cwd")),
			services:   middlewareStringList(object, "services"),
			tool:       strOf(middlewareField(object, "tool")),
			containers: containers,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// middlewareField 取保序对象里的一格（`pyjson.Object` 没有直接给 `any` 的取值口）。
func middlewareField(object *pyjson.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

func middlewareStringList(object *pyjson.Object, key string) []string {
	items, ok := middlewareField(object, key).([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, isText := item.(string)
		if !isText {
			return nil
		}
		out = append(out, text)
	}
	return out
}

func middlewareRunCwd(spec middlewareDeps, root string) string {
	if strings.TrimSpace(spec.cwd) != "" && isDir(spec.cwd) {
		return spec.cwd
	}
	if strings.TrimSpace(root) != "" {
		return root
	}
	return spec.cwd
}

func (e Env) ensureMiddlewareScript(item *registry.Item, specs []middlewareDeps) {
	root := item.Str("root")
	if root == "" {
		return
	}
	path := MiddlewareScriptPath(root)
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	lines := []string{
		"@echo off",
		"rem 由妙手（DeployFix）生成：本次部署用到的中间件（Docker 容器）。",
		"rem 「启动」先跑它、「停止」按同一批服务收（compose stop，绝不 down）—— 见 v0.56.82。",
	}
	for index, spec := range specs {
		if index > 0 {
			lines = append(lines, "rem ---")
		}
		if len(spec.containers) > 0 && len(spec.argv) == 0 {
			// `docker run` 起的那几条：没有 compose 命令行可写，只有容器名。
			lines = append(lines, middlewareCommandLine(middlewareContainerArgv("start",
				sortedUnique(spec.containers)))+" || exit /b 1")
			continue
		}
		lines = append(lines, "cd /d "+middlewareQuote(middlewareScriptCwd(spec, root)))
		lines = append(lines, middlewareCommandLine(WithComposeProject(spec.argv, spec.project))+" || exit /b 1")
	}
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644)
}

// middlewareScriptCwd 取一条中间件命令该在哪个目录下跑（显式记到的优先，否则项目根）。
func middlewareScriptCwd(spec middlewareDeps, root string) string {
	if strings.TrimSpace(spec.cwd) != "" {
		return spec.cwd
	}
	if strings.TrimSpace(root) != "" {
		return root
	}
	return "."
}

// middlewareCommandLine 把一条 argv 拼成 cmd 能直接跑的一行（按需加引号）。
func middlewareCommandLine(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, token := range argv {
		parts = append(parts, middlewareQuote(token))
	}
	return strings.Join(parts, " ")
}

// middlewareQuote 只在必要时给一个 argv 元素加双引号（含空格 / 元字符的路径）。
func middlewareQuote(text string) string {
	if text == "" {
		return `""`
	}
	if !strings.ContainsAny(text, " \t\"&|<>()^") {
		return text
	}
	return `"` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

func middlewareStopArgv(spec middlewareDeps) []string {
	base := middlewareComposeBase(spec)
	return append(base, append([]string{middlewareStopSubcommand}, spec.services...)...)
}

const middlewareStopSubcommand = "stop"

const (
	middlewareStopTimeout  = 120 * time.Second
	middlewareStartTimeout = 600 * time.Second
)

// middlewareStep 是"停止/启动"对中间件要做的一步。
type middlewareStep struct {
	argv []string
	cwd  string
}

// middlewarePlan 一次「停止」/「启动」对中间件要做的全部动作。
type middlewarePlan struct {
	project string
	found   []MiddlewareContainer
	steps   []middlewareStep
	notes   []string
}

// MiddlewareProjectForTest 暴露"这次会用的 compose 项目名"（判据指认它，不必手抄推导）。
func (e Env) MiddlewareProjectForTest(item *registry.Item) string {
	return e.planMiddleware(item, "stop").project
}

func MiddlewareProjectNameForCommands(name, root string, commands [][]string) string {
	specs := make([]middlewareDeps, 0, len(commands))
	for _, argv := range commands {
		specs = append(specs, middlewareDeps{argv: argv, cwd: root})
	}
	return MiddlewareProjectName(name, root, specs, nil)
}

// planMiddleware 造出一次「停止」/「启动」的中间件动作表（纯计算，不执行）。
func (e Env) planMiddleware(item *registry.Item, action string) middlewarePlan {
	plan := middlewarePlan{}
	if item == nil {
		return plan
	}
	root := item.Str("root")
	specs := middlewaresOf(item)

	if e.Deps.MiddlewareScan != nil {
		found, err := e.Deps.MiddlewareScan(root, item.Str("name"), composeProjectHint(specs, root))
		plan.found = found
		if err != nil {
			plan.notes = append(plan.notes, fmt.Sprintf(
				"⚠ 没能问 Docker「哪些容器属于这个部署」（%s）—— 中间件这一步**没做**，"+
					"别当成已经停/起干净了。", oneLine(err.Error(), 200)))
		}
	}

	plan.project = MiddlewareProjectName(item.Str("name"), root, specs, plan.found)
	for index := range specs {
		specs[index].project = plan.project
	}

	covered := map[string]bool{}
	for _, spec := range specs {
		if len(spec.containers) > 0 {
			names := sortedUnique(spec.containers)
			plan.steps = append(plan.steps, middlewareStep{argv: middlewareContainerArgv(action, names)})
			for _, name := range names {
				covered[name] = true
			}
			continue
		}
		if action == "stop" {
			plan.steps = append(plan.steps, middlewareStep{
				argv: middlewareStopArgv(spec), cwd: middlewareRunCwd(spec, root)})
		} else {
			plan.steps = append(plan.steps, middlewareStep{
				argv: WithComposeProject(spec.argv, plan.project), cwd: middlewareRunCwd(spec, root)})
		}
		covered["project:"+plan.project] = true
	}

	for _, group := range middlewareComposeGroups(plan.found) {
		if covered["project:"+group.project] {
			continue
		}
		plan.steps = append(plan.steps, middlewareStep{
			argv: group.argv(action, e.ComposeCommand("")), cwd: group.cwd})
		for _, name := range group.names {
			covered[name] = true
		}
		covered["project:"+group.project] = true
	}

	loose := []string{}
	for _, row := range plan.found {
		if row.Project == "" && !covered[row.Name] {
			loose = append(loose, row.Name)
		}
	}
	if len(loose) > 0 {
		plan.steps = append(plan.steps, middlewareStep{
			argv: middlewareContainerArgv(action, sortedUnique(loose))})
	}

	plan.notes = append(plan.notes, e.middlewareNotes(item, plan)...)
	return plan
}

func (e Env) middlewareNotes(item *registry.Item, plan middlewarePlan) []string {
	notes := []string{}
	root := item.Str("root")
	if len(plan.steps) == 0 {
		if files := middlewareInfraComposeFiles(root); len(files) > 0 {
			notes = append(notes, fmt.Sprintf("⚠ 项目里有中间件声明（%s），但我在 Docker 里"+
				"**没找到属于这个部署的容器** —— 中间件这一步没做（这不是「已经没问题了」）。",
				strings.Join(files, "、")))
		}
		return notes
	}
	if loose := middlewareLooseContainers(plan.found); len(loose) > 0 {
		notes = append(notes, middlewareGroupingNote(plan.project, loose))
	}
	return notes
}

// middlewareLooseContainers 挑出"不属于任何 compose 项目"的那些（它们就是分组问题的成因）。
func middlewareLooseContainers(found []MiddlewareContainer) []MiddlewareContainer {
	out := []MiddlewareContainer{}
	for _, row := range found {
		if row.Project == "" {
			out = append(out, row)
		}
	}
	return out
}

func middlewareGroupingNote(project string, loose []MiddlewareContainer) string {
	names := make([]string, 0, len(loose))
	volumes := []string{}
	for _, row := range loose {
		names = append(names, row.Name)
		volumes = append(volumes, row.Volumes...)
	}
	sort.Strings(names)
	volumes = sortedUnique(volumes)
	volumeText := "（没查到卷）"
	if len(volumes) > 0 {
		volumeText = strings.Join(volumes, "、")
	}
	return fmt.Sprintf("⚠ 这套中间件（%s）是 `docker run` 起的、**不属于任何 compose 项目** ⇒ "+
		"Docker Desktop 里不会跟项目应用显示成一组。\n"+
		"  历史那个组名是 `%s`（`docker compose ls -a` 里曾经能看到的那个）；要把它找回来，"+
		"得让中间件改由 compose 起：\n"+
		"    docker compose -p %s -f <项目自带的 compose 文件> up -d mysql redis\n"+
		"  ⚠ 但 compose 会按它自己声明的卷名新建**空卷**，你现在这套容器里的数据在卷 %s 里 —— "+
		"所以我**不代做**这一步（会看起来像数据丢了）。要迁的话说一声，我先把那个卷挂给 compose 再换。",
		strings.Join(names, "、"), project, project, volumeText)
}

// middlewareComposeGroup 是"发现到的一个 compose 项目"（按标签还原出整组命令要用的东西）。
type middlewareComposeGroup struct {
	project  string
	files    []string
	services []string
	names    []string
	cwd      string
}

func (group middlewareComposeGroup) argv(action string, base []string) []string {
	argv := append([]string{}, base...)
	argv = append(argv, "-p", group.project)
	for _, file := range group.files {
		argv = append(argv, "-f", file)
	}
	if action == "stop" {
		argv = append(argv, middlewareStopSubcommand)
	} else {
		argv = append(argv, "up", "-d")
	}
	return append(argv, group.services...)
}

func middlewareComposeGroups(found []MiddlewareContainer) []middlewareComposeGroup {
	byProject := map[string]*middlewareComposeGroup{}
	order := []string{}
	for _, row := range found {
		if row.Project == "" || !intake.IsInfraService(row.Service) {
			continue
		}
		group, present := byProject[row.Project]
		if !present {
			group = &middlewareComposeGroup{project: row.Project}
			byProject[row.Project] = group
			order = append(order, row.Project)
		}
		group.files = append(group.files, row.ConfigFiles...)
		group.services = append(group.services, row.Service)
		group.names = append(group.names, row.Name)
		if group.cwd == "" {
			group.cwd = row.WorkingDir
		}
	}
	sort.Strings(order)
	out := []middlewareComposeGroup{}
	for _, project := range order {
		group := byProject[project]
		group.files = sortedUnique(group.files)
		group.services = sortedUnique(group.services)
		group.names = sortedUnique(group.names)
		out = append(out, *group)
	}
	return out
}

func middlewareContainerArgv(action string, names []string) []string {
	sub := middlewareStopSubcommand
	if action == "start" {
		sub = "start"
	}
	return append([]string{"docker", sub}, names...)
}

func composeProjectHint(specs []middlewareDeps, root string) string {
	for _, spec := range specs {
		if project := composeProjectOption(spec.argv); project != "" {
			return project
		}
	}
	for _, spec := range specs {
		if project := composeNameFromArgv(spec.argv, middlewareRunCwd(spec, root)); project != "" {
			return project
		}
	}
	return ""
}

func middlewareInfraComposeFiles(root string) []string {
	out := []string{}
	for _, path := range middlewareComposeFiles(root) {
		header, ok := ReadComposeHeader(path)
		if !ok {
			continue
		}
		for _, service := range header.Services {
			if intake.IsInfraService(service) {
				out = append(out, path)
				break
			}
		}
	}
	return out
}

func (e Env) runMiddlewareSteps(item *registry.Item, plan middlewarePlan) ([]any, []any, string) {
	if len(plan.steps) == 0 {
		return nil, nil, strings.Join(plan.notes, "\n")
	}
	starts := []any{}
	failed := []any{}
	for _, step := range plan.steps {
		code, out := e.runner()(step.argv, step.cwd, middlewareStartTimeout)
		entry := map[string]any{"argv": pyjson.AsList(step.argv), "ok": code == 0}
		if code != 0 {
			entry["message"] = fmt.Sprintf("退出码 %d：%s", code, oneLine(out, 200))
			failed = append(failed, entry)
			continue
		}
		starts = append(starts, entry)
	}
	if len(failed) == 0 {
		e.waitMiddleware(middlewareTrackedPorts(item), middlewareWaitSeconds)
	}
	return starts, failed, strings.Join(plan.notes, "\n")
}

func (e Env) reportMiddlewareSteps(item *registry.Item, plan middlewarePlan) string {
	if len(plan.steps) == 0 {
		return strings.Join(plan.notes, "\n")
	}
	lines := []string{fmt.Sprintf("中间件（本部署的 Docker 容器，%d 条命令；用 stop / 只停容器"+
		"⇒ 容器与卷都留着，绝不 down）：", len(plan.steps))}
	for _, step := range plan.steps {
		code, out := e.runner()(step.argv, step.cwd, middlewareStopTimeout)
		flag := "✓"
		if code != 0 {
			flag = "✗"
		}
		line := fmt.Sprintf("  %s %s", flag, strings.Join(step.argv, " "))
		if code != 0 {
			line += fmt.Sprintf("（退出码 %d：%s）", code, oneLine(out, 200))
		}
		lines = append(lines, line)
	}
	lines = append(lines, plan.notes...)
	return strings.Join(lines, "\n")
}

func middlewareComposeBase(spec middlewareDeps) []string {
	base := middlewareCommandBase(spec.tool)
	options, ok := middlewareGlobalOptions(spec.argv)
	if !ok {
		return WithComposeProject(base, spec.project)
	}
	return WithComposeProject(append(base, options...), spec.project)
}

// middlewareCommandBase 把 sidecar 里记的 `tool` 还原成 argv 前缀。
func middlewareCommandBase(tool string) []string {
	switch strings.ToLower(tool) {
	case "docker-compose":
		return []string{"docker-compose"}
	case "podman compose":
		return []string{"podman", "compose"}
	case "nerdctl compose":
		return []string{"nerdctl", "compose"}
	case "", "docker compose":
		return []string{"docker", "compose"}
	}
	return strings.Fields(tool)
}

func middlewareGlobalOptions(argv []string) ([]string, bool) {
	if len(argv) == 0 {
		return nil, false
	}
	// 先跳到命令本体之后：`docker compose …` 是 2 项，`docker-compose …` 是 1 项。
	start := 1
	if len(argv) >= 2 && strings.EqualFold(argv[1], "compose") {
		start = 2
	}
	options := []string{}
	index := start
	for index < len(argv) {
		token := argv[index]
		if !strings.HasPrefix(token, "-") {
			return options, true
		}
		options = append(options, token)
		if !strings.Contains(token, "=") && middlewareOptionTakesValue(token) {
			if index+1 < len(argv) {
				options = append(options, argv[index+1])
				index += 2
				continue
			}
		}
		index++
	}
	return options, false
}

func middlewareOptionTakesValue(token string) bool {
	switch token {
	case "-f", "--file", "--env-file", "--project-name", "-p",
		"--profile", "--project-directory", "--ansi", "--parallel":
		return true
	}
	return false
}

func (e Env) waitMiddleware(ports []int, deadline float64) {
	if len(ports) == 0 || e.Sleep == nil {
		return
	}
	start := e.now()
	for {
		ready := false
		for _, port := range ports {
			if e.portOpen(port) {
				ready = true
				break
			}
		}
		if ready || e.now()-start > deadline {
			return
		}
		e.Sleep(0.3)
	}
}

func middlewareTrackedPorts(item *registry.Item) []int {
	return registry.KnownPorts(item)
}

// now 取单调时钟（照 `actions.go:201` 那条注入链；没接就退回 `time.Now`）。
func (e Env) now() float64 {
	if e.Monotonic != nil {
		return e.Monotonic()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

func (e Env) portOpen(port int) bool {
	if e.Deps.PortOpen != nil {
		return e.Deps.PortOpen(port)
	}
	return PortOpen(port)
}
