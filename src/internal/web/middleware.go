package web

import (
	"path/filepath"
	"strings"
	"sync"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

const MiddlewareFile = "middleware.json"

const MiddlewareScriptName = "start-middleware.cmd"

// middlewareDirName 项目内的部署辅助目录（与 agent 写 `start-server.cmd` 的约定一致）。
const middlewareDirName = ".deployfix"

func isInfraOnlyServices(services []string) bool {
	if len(services) == 0 {
		return false
	}
	for _, name := range services {
		if !IsInfraServiceName(name) {
			return false
		}
	}
	return true
}

type middlewareSpec struct {
	argv       []string
	cwd        string
	services   []string
	tool       string
	containers []string
}

type middlewareCollector struct {
	mu    sync.Mutex
	specs []middlewareSpec
	root  string
}

// seenSpec 这条命令是不是已经收过了（调用方持锁）。
func (c *middlewareCollector) seenSpec(argv []string, cwd string) bool {
	for _, spec := range c.specs {
		if spec.cwd != cwd || len(spec.argv) != len(argv) {
			continue
		}
		same := true
		for index := range argv {
			if spec.argv[index] != argv[index] {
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

func (c *middlewareCollector) appendContainers(spec middlewareSpec) {
	for index := range c.specs {
		if len(c.specs[index].argv) > 0 || c.specs[index].tool != spec.tool {
			continue
		}
		for _, name := range spec.containers {
			if !middlewareHasString(c.specs[index].containers, name) {
				c.specs[index].containers = append(c.specs[index].containers, name)
			}
		}
		for _, service := range spec.services {
			if !middlewareHasString(c.specs[index].services, service) {
				c.specs[index].services = append(c.specs[index].services, service)
			}
		}
		return
	}
	c.specs = append(c.specs, spec)
}

// middlewareHasString 一个字符串在不在列表里（`internal/web` 里没有现成的同义工具）。
func middlewareHasString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func (c *middlewareCollector) observe(name string, args *pyjson.Object, result tools.ToolResult) {
	if c == nil || !result.OK || args == nil || name != "exec_command" {
		return
	}
	argv := argvOfArgs(args)
	if len(argv) == 0 {
		return
	}
	spec, ok := parseMiddlewareStart(argv)
	if !ok {
		return
	}
	spec.cwd = pyStrOr(objectField(args, "cwd"))
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(spec.containers) > 0 && len(spec.argv) == 0 {
		c.appendContainers(spec)
		return
	}
	if c.seenSpec(spec.argv, spec.cwd) {
		return
	}
	c.specs = append(c.specs, spec)
}

func argvOfArgs(args *pyjson.Object) []string {
	if raw, ok := args.Get("argv"); ok {
		if items, isList := raw.([]any); isList {
			out := make([]string, 0, len(items))
			for _, item := range items {
				out = append(out, pyStrOr(item))
			}
			return out
		}
	}
	if raw, ok := args.Get("command"); ok {
		if text := pyStrOr(raw); text != "" {
			return nil
		}
	}
	return nil
}

var middlewareFlagsTakingValue = map[string]bool{
	"-f": true, "--file": true, "--env-file": true, "--project-name": true, "-p": true,
	"--profile": true, "--project-directory": true, "--ansi": true, "--parallel": true,
}

func parseMiddlewareStart(argv []string) (middlewareSpec, bool) {
	if spec, ok := parseMiddlewareComposeUp(argv); ok {
		return spec, true
	}
	return parseMiddlewareDockerRun(argv)
}

func parseMiddlewareComposeUp(argv []string) (middlewareSpec, bool) {
	base, rest, ok := splitComposeCommand(argv)
	if !ok {
		return middlewareSpec{}, false
	}
	_, services, upDetached := composeUpArgs(rest)
	if !upDetached || len(services) == 0 || !isInfraOnlyServices(services) {
		return middlewareSpec{}, false
	}
	return middlewareSpec{
		argv:     append([]string{}, argv...),
		services: services,
		tool:     base,
	}, true
}

func parseMiddlewareDockerRun(argv []string) (middlewareSpec, bool) {
	if len(argv) < 3 {
		return middlewareSpec{}, false
	}
	head := strings.ToLower(filepath.Base(argv[0]))
	switch head {
	case "docker", "podman", "nerdctl":
	default:
		return middlewareSpec{}, false
	}
	if !strings.EqualFold(argv[1], "run") {
		return middlewareSpec{}, false
	}
	name := ""
	image := ""
	index := 2
	for index < len(argv) {
		token := argv[index]
		if token == "--name" {
			if index+1 < len(argv) {
				name = argv[index+1]
				index += 2
				continue
			}
			return middlewareSpec{}, false
		}
		if strings.HasPrefix(token, "--name=") {
			name = strings.TrimPrefix(token, "--name=")
			index++
			continue
		}
		if strings.HasPrefix(token, "-") {
			// 带值的选项（`-p 13306:3306` / `-e K=V` / `-v host:container`）要把值一起跳过，
			// 否则 `13306:3306` 会被当成镜像名。
			if !strings.Contains(token, "=") && dockerRunFlagTakesValue[token] {
				index += 2
				continue
			}
			index++
			continue
		}
		image = token
		break
	}
	if name == "" || image == "" || !intake.IsInfraService(image) {
		return middlewareSpec{}, false
	}
	return middlewareSpec{
		containers: []string{name},
		services:   []string{inferServiceFromImage(image)},
		tool:       head + " run",
	}, true
}

// dockerRunFlagTakesValue 是 `docker run` 里"后面跟一个值"的短选项（长选项一律带 `=`）。
var dockerRunFlagTakesValue = map[string]bool{
	"-p": true, "-e": true, "-v": true, "-w": true, "-u": true, "-m": true, "-l": true,
}

func inferServiceFromImage(image string) string {
	text := strings.TrimSpace(image)
	if slash := strings.LastIndex(text, "/"); slash >= 0 {
		text = text[slash+1:]
	}
	if colon := strings.Index(text, ":"); colon >= 0 {
		text = text[:colon]
	}
	return text
}

func splitComposeCommand(argv []string) (string, []string, bool) {
	if len(argv) == 0 {
		return "", nil, false
	}
	head := strings.ToLower(filepath.Base(argv[0]))
	switch head {
	case "docker", "podman", "nerdctl":
		if len(argv) < 2 || strings.ToLower(argv[1]) != "compose" {
			return "", nil, false
		}
		return head + " compose", argv[2:], true
	case "docker-compose":
		return "docker-compose", argv[1:], true
	}
	return "", nil, false
}

func composeUpArgs(args []string) ([]string, []string, bool) {
	sub := ""
	index := 0
	for index < len(args) {
		token := args[index]
		if strings.HasPrefix(token, "-") {
			if !strings.Contains(token, "=") && middlewareFlagsTakingValue[token] {
				index += 2 // 连值一起跳过
				continue
			}
			index++
			continue
		}
		sub = token
		index++
		break
	}
	if sub != "up" {
		return args, nil, false
	}
	detached := false
	services := []string{}
	for index < len(args) {
		token := args[index]
		if strings.HasPrefix(token, "-") {
			if token == "-d" || token == "--detach" {
				detached = true
			}
			if !strings.Contains(token, "=") && middlewareFlagsTakingValue[token] {
				index += 2
				continue
			}
			index++
			continue
		}
		services = append(services, token)
		index++
	}
	return args, services, detached
}

// ── 会话级状态（`LiveSession` 上那一格，与 `portObserved` 并列）──────────────

func (s *LiveSession) middlewareCollectorHandle() *middlewareCollector {
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	return s.middlewareObserved
}

// ensureMiddlewareCollector 建/取本会话的中间件采集器（幂等）。
func (s *LiveSession) ensureMiddlewareCollector() *middlewareCollector {
	s.mwMu.Lock()
	defer s.mwMu.Unlock()
	if s.middlewareObserved == nil {
		s.middlewareObserved = &middlewareCollector{}
	}
	return s.middlewareObserved
}

func (s *LiveSession) seedMiddlewareRoot(root string) {
	if root == "" {
		return
	}
	collector := s.ensureMiddlewareCollector()
	collector.mu.Lock()
	collector.root = root
	collector.mu.Unlock()
}

func (s *LiveSession) observeMiddleware(name string, args *pyjson.Object, result tools.ToolResult) {
	collector := s.ensureMiddlewareCollector()
	collector.observe(name, args, result)
}

func (s *LiveSession) middlewareOrNil() []any {
	collector := s.middlewareCollectorHandle()
	if collector == nil {
		return nil
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(collector.specs) == 0 {
		return nil
	}
	out := make([]any, 0, len(collector.specs))
	for _, spec := range collector.specs {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("argv", pyjson.AsList(spec.argv)),
			pyjson.F("cwd", spec.cwd),
			pyjson.F("services", pyjson.AsList(spec.services)),
			pyjson.F("containers", pyjson.AsList(spec.containers)),
			pyjson.F("tool", spec.tool),
		))
	}
	return out
}

func middlewaresOfRows(rows []any) []middlewareSpec {
	out := make([]middlewareSpec, 0, len(rows))
	for _, raw := range rows {
		object, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		argv := stringListOf(objectField(object, "argv"))
		if len(argv) == 0 {
			continue
		}
		out = append(out, middlewareSpec{
			argv:       argv,
			cwd:        pyStrOr(objectField(object, "cwd")),
			services:   stringListOf(objectField(object, "services")),
			containers: stringListOf(objectField(object, "containers")),
			tool:       pyStrOr(objectField(object, "tool")),
		})
	}
	return out
}

func stringListOf(value any) []string {
	items, ok := value.([]any)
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

// middlewareScriptPath 项目内那份启动脚本的路径（`<root>/.deployfix/start-middleware.cmd`）。
func middlewareScriptPath(root string) string {
	return filepath.Join(root, middlewareDirName, MiddlewareScriptName)
}

func middlewareScriptText(specs []middlewareSpec, fallbackRoot, project string) string {
	lines := []string{
		"@echo off",
		"rem 由妙手（DeployFix）生成：本次部署用到的中间件（Docker 容器）。",
		"rem 「启动」先跑它、「停止」按同一批服务收（compose stop / docker stop，绝不 down）—— 见 v0.56.82。",
		"rem v0.56.83：compose 命令一律带显式项目名 `-p " + project + "` —— " +
			"同一个项目的容器靠它才稳定地归到一个组（不靠当前目录名）。",
	}
	for index, spec := range specs {
		if index > 0 {
			lines = append(lines, "rem ---")
		}
		if len(spec.containers) > 0 && len(spec.argv) == 0 {
			// `docker run` 起的那几条：没有 compose 命令行可写（重放 `docker run --name`
			// 会撞名字），只能记 `docker start <容器名>`。
			lines = append(lines, "docker start "+strings.Join(spec.containers, " ")+" || exit /b 1")
			continue
		}
		lines = append(lines, "cd /d "+quoteCmdArg(middlewareCwd(spec, fallbackRoot)))
		lines = append(lines, composeCommandLine(
			deployed.WithComposeProject(spec.argv, project))+" || exit /b 1")
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

func middlewareCwd(spec middlewareSpec, fallbackRoot string) string {
	if strings.TrimSpace(spec.cwd) != "" {
		return spec.cwd
	}
	if strings.TrimSpace(fallbackRoot) != "" {
		return fallbackRoot
	}
	return "."
}

func composeCommandLine(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, item := range argv {
		parts = append(parts, quoteCmdArg(item))
	}
	return strings.Join(parts, " ")
}

// quoteCmdArg 只在必要时给一个 argv 元素加双引号（含空格 / 元字符的路径）。
func quoteCmdArg(text string) string {
	if text == "" {
		return `""`
	}
	if !strings.ContainsAny(text, " \t\"&|<>()^") {
		return text
	}
	return `"` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

func (s *LiveSession) publishMiddlewareSidecar(sessionDir string,
	writeFile func(path string, text string) error) {
	if writeFile == nil {
		writeFile = osWriteFile
	}
	collector := s.middlewareCollectorHandle()
	if collector == nil {
		return
	}
	collector.mu.Lock()
	specs := append([]middlewareSpec{}, collector.specs...)
	root := collector.root
	collector.mu.Unlock()
	if len(specs) == 0 {
		return
	}
	if sessionDir != "" {
		if text := sidecarText(s.middlewareOrNil()); text != "" {
			_ = writeFile(hostpath.Concat(sessionDir, MiddlewareFile), text)
		}
	}
	if root != "" {
		argvs := make([][]string, 0, len(specs))
		for _, spec := range specs {
			if len(spec.argv) > 0 {
				argvs = append(argvs, spec.argv)
			}
		}
		project := deployed.MiddlewareProjectNameForCommands("", root, argvs)
		_ = writeFile(middlewareScriptPath(root), middlewareScriptText(specs, root, project))
		if text := sidecarText(s.middlewareOrNil()); text != "" {
			_ = writeFile(deployed.MiddlewareJSONPath(root), text)
		}
	}
}
