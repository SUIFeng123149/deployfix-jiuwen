package verify

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

func ComposeHealthy(statusText string) (bool, []string) {
	bad := []string{}
	for _, line := range splitLines(statusText) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		service := fields[0]
		status := strings.ToLower(strings.Join(fields[1:], " "))
		if strings.HasPrefix(status, "up") || strings.HasPrefix(status, "running") {
			if strings.Contains(status, "unhealthy") ||
				strings.Contains(status, "health: starting") ||
				strings.Contains(status, "paused") {
				bad = append(bad, service+" ("+strings.Join(fields[1:], " ")+")")
			}
			continue
		}
		bad = append(bad, service+" ("+strings.Join(fields[1:], " ")+")")
	}
	if strings.TrimSpace(statusText) == "" {
		bad = append(bad, "(无容器运行——compose ps 输出为空)")
	}
	return len(bad) == 0, bad
}

func ParseRestartCounts(text string) *RestartCounts {
	out := &RestartCounts{Counts: map[string]int{}}
	for _, line := range splitLines(text) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && isASCIIDigits(fields[1]) {
			name := strings.TrimLeft(fields[0], "/")
			value, err := strconv.Atoi(fields[1])
			if err != nil {
				continue
			}
			if _, seen := out.Counts[name]; !seen {
				out.Order = append(out.Order, name)
			}
			out.Counts[name] = value
		}
	}
	return out
}

type RestartCounts struct {
	Order           []string
	Counts          map[string]int
	DegradedBackend string
}

func (r *RestartCounts) Get(name string) int {
	if r == nil {
		return 0
	}
	return r.Counts[name]
}

func (r *RestartCounts) DegradedNote() string {
	if r == nil || r.DegradedBackend == "" {
		return ""
	}
	return "重启计数：本机后端是 " + r.DegradedBackend + "，未取重启计数" +
		"（本层认不出该后端的 inspect 写法；这里不把它当作 0）"
}

// ToObject 折成保序对象（`_parse_restart_counts` 的返回值形状）。
func (r *RestartCounts) ToObject() *pyjson.Object {
	out := pyjson.NewObjectFrom()
	if r == nil {
		return out
	}
	for _, name := range r.Order {
		out.Set(name, r.Counts[name])
	}
	return out
}

func (r *RestartCounts) Repr() string {
	if r == nil || len(r.Order) == 0 {
		return "{}"
	}
	parts := make([]string, 0, len(r.Order))
	for _, name := range r.Order {
		parts = append(parts, "'"+name+"': "+strconv.Itoa(r.Counts[name]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func (r *RestartCounts) AnyKey(other *RestartCounts) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(table *RestartCounts) {
		if table == nil {
			return
		}
		for _, name := range table.Order {
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	add(r)
	add(other)
	return out
}

func RestartCountsOf(deps Deps, root string, composeFile *string) (*RestartCounts, error) {
	backend, known := containerBackend(deps)
	if !known {
		return &RestartCounts{Counts: map[string]int{}, DegradedBackend: backend.Name}, nil
	}
	base := composeArgv(deps, root, composeFile)
	env := composeEnv(deps, root, composeFile)
	idResult, err := runCompose(deps, root, append(append([]string{}, base...), "ps", "-q"), env, 30)
	if err != nil {
		if isGateClosed(err) {
			return nil, err
		}
		return &RestartCounts{Counts: map[string]int{}}, nil
	}
	ids := strings.Fields(idResult.Stdout)
	if len(ids) == 0 {
		return &RestartCounts{Counts: map[string]int{}}, nil
	}
	argv := backend.InspectFormatMany("{{.Name}} {{.RestartCount}}", ids)
	inspect, err := deps.Run(argv, "", 60)
	if err != nil {
		if isGateClosed(err) {
			return nil, err
		}
		return &RestartCounts{Counts: map[string]int{}}, nil
	}
	return ParseRestartCounts(inspect.Stdout), nil
}

func VerifyCompose(deps Deps, root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	lines := []string{}
	base := composeArgv(deps, root, composeFile)
	env := composeEnv(deps, root, composeFile)
	if ensure {
		if extra := composeFormPreflight(deps, base, root); len(extra) > 0 {
			lines = append(lines, extra...)
		}
		up, err := runCompose(deps, root, append(append([]string{}, base...), "up", "-d", "--pull", "missing"), env, 300)
		if err == nil && up != nil && up.Code != 0 && pullFlagUnsupported(up) {
			up, err = runCompose(deps, root, append(append([]string{}, base...), "up", "-d"), env, 300)
			if err == nil && up != nil && up.Code == 0 {
				lines = append(lines, "（这个 docker compose 不认 --pull：本次 up 退回默认拉取策略——"+
					"若项目把 pull_policy 钉成 always，就会在这里多拉一次）")
			}
		}
		if err != nil {
			if isGateClosed(err) {
				return false, lines, err
			}
			if !errors.Is(err, ErrRunTimeout) {
				return false, lines, err
			}
			return false, append(lines,
				"compose up 超时（300s）——慢构建/网络拉取常见，"+
					"请先 exec_command 手动 build 检查日志，再重试验证"), nil
		}
		lines = append(lines, "compose up: exit="+strconv.Itoa(up.Code))
		if up.Code != 0 {
			lines = append(lines, pytext.TruncateRunes(orEmpty(up.Stderr, up.Stdout), 2000))
			if hint := composeNameConflictHint(up); hint != "" {
				lines = append(lines, hint)
			}
			return false, lines, nil
		}
	} else {
		lines = append(lines, "（未执行 compose up——验证通道未获批准，仅检查当前状态）")
	}

	window := WaitWindow(cfg)
	deadline := deps.Monotonic() + float64(window)
	baseline, err := RestartCountsOf(deps, root, composeFile)
	if err != nil {
		return false, lines, err
	}
	if note := baseline.DegradedNote(); note != "" {
		lines = append(lines, note)
	}
	var statusText string
	for {
		ps, runErr := runCompose(deps, root,
			append(append([]string{}, base...), "ps", "--format", "{{.Service}} {{.Status}}"),
			env, 60)
		if runErr != nil {
			return false, lines, runErr
		}
		statusText = strings.TrimSpace(ps.Stdout)
		healthy, bad := ComposeHealthy(statusText)
		nowCounts, countErr := RestartCountsOf(deps, root, composeFile)
		if countErr != nil {
			return false, lines, countErr
		}
		restartGrowth := false
		for _, name := range baseline.AnyKey(nowCounts) {
			if nowCounts.Get(name) > baseline.Get(name) {
				restartGrowth = true
				break
			}
		}
		if healthy && !restartGrowth {
			break
		}
		if deps.Monotonic() >= deadline {
			lines = append(lines, "compose ps:\n"+orEmpty(statusText, "(无输出)"))
			if len(bad) > 0 {
				lines = append(lines, "存在未运行的服务: "+strings.Join(bad, "; "))
			}
			if restartGrowth {
				lines = append(lines, "检测到容器重启增长: baseline="+baseline.Repr()+
					" now="+nowCounts.Repr())
			}
			return false, lines, nil
		}
		deps.Sleep(2)
	}

	lines = append(lines, "compose ps（稳定 "+strconv.Itoa(window)+"s）:\n"+statusText)

	for _, target := range targets {
		if target.Port == nil || *target.Port == 0 {
			continue
		}
		if !(target.UseHealthcheck || target.HTTPPath != nil || target.Origin == "ports") {
			continue
		}
		port := *target.Port
		reachable, err := PortReachable(deps, port, "127.0.0.1", 3.0)
		if err != nil {
			return false, lines, err
		}
		lines = append(lines, "端口 "+strconv.Itoa(port)+"（"+pyStrPtr(target.ComposeService)+"）: "+
			openClosed(reachable))
		if !reachable {
			return false, lines, nil
		}
		if target.HTTPPath != nil {
			status, err := HTTPStatus(deps, port, *target.HTTPPath, 5.0)
			if err != nil {
				return false, lines, err
			}
			if strings.HasPrefix(status, "失败") {
				if deps.DialRaw != nil {
					if banner, probeErr := ProbeProtocol(deps, port, 3.0); probeErr == nil && banner.Responded {
						lines = append(lines, "HTTP http://127.0.0.1:"+strconv.Itoa(port)+*target.HTTPPath+
							" -> "+status+"（非 HTTP 协议：对端以自有协议应答 "+banner.Banner+"）")
						continue
					}
				}
				lines = append(lines, "HTTP http://127.0.0.1:"+strconv.Itoa(port)+*target.HTTPPath+
					" -> "+status)
				return false, lines, nil
			}
			lines = append(lines, "HTTP http://127.0.0.1:"+strconv.Itoa(port)+*target.HTTPPath+
				" -> "+status)
		}
	}
	return true, lines, nil
}

func pullFlagUnsupported(result *RunResult) bool {
	text := strings.ToLower(orEmpty(result.Stderr, result.Stdout))
	if !strings.Contains(text, "unknown flag") && !strings.Contains(text, "unknown shorthand flag") {
		return false
	}
	return strings.Contains(text, "pull")
}

func composeNameConflictHint(result *RunResult) string {
	text := strings.ToLower(orEmpty(result.Stderr, result.Stdout))
	if !strings.Contains(text, "already in use") {
		return ""
	}
	return "提示：现场已经有同名容器 —— 这次部署很可能**不是**用项目 compose 起的" +
		"（手工 docker run --name 就会这样），而 verify_probe 只认 compose 形态。" +
		"先删掉同名容器再验证，或改用 compose 部署；别把「容器重名」读成「服务起不来」。"
}

func composeFormPreflight(deps Deps, base []string, root string) []string {
	cfg, err := deps.Run(append(append([]string{}, base...), "config", "--format", "json"), root, 60)
	if err != nil || cfg == nil || cfg.Code != 0 {
		return nil
	}
	var conf struct {
		Name     string `json:"name"`
		Services map[string]struct {
			ContainerName string `json:"container_name"`
		} `json:"services"`
	}
	if json.Unmarshal([]byte(cfg.Stdout), &conf) != nil || len(conf.Services) == 0 {
		return nil
	}
	project := projectNameFromArgs(base)
	if project == "" && deps.Getenv != nil {
		project = normalizeComposeName(deps.Getenv("COMPOSE_PROJECT_NAME"))
	}
	if project == "" {
		project = normalizeComposeName(conf.Name)
	}
	if project == "" {
		project = normalizeComposeName(baseName(root))
	}
	type candidate struct {
		name     string
		explicit bool
	}
	wanted := []candidate{}
	for service, spec := range conf.Services {
		if name := strings.TrimSpace(spec.ContainerName); name != "" {
			wanted = append(wanted, candidate{name: name, explicit: true})
			continue
		}
		if project != "" {
			if service = strings.TrimSpace(service); service != "" {
				wanted = append(wanted, candidate{name: project + "-" + service + "-1"})
			}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	sort.Slice(wanted, func(i, j int) bool { return wanted[i].name < wanted[j].name })
	dockerCLI := "docker"
	if len(base) > 0 {
		dockerCLI = base[0]
	}
	ps, err := deps.Run([]string{dockerCLI, "ps", "-a", "--format",
		`{{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`},
		root, 60)
	if err != nil || ps == nil || ps.Code != 0 {
		return nil
	}
	type existing struct {
		owner       string
		configFiles string
	}
	owners := map[string]existing{}
	for _, line := range splitLines(ps.Stdout) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, rest, _ := strings.Cut(line, "|")
		owner, configFiles, _ := strings.Cut(rest, "|")
		owners[strings.TrimSpace(name)] = existing{
			owner:       strings.TrimSpace(owner),
			configFiles: strings.TrimSpace(configFiles),
		}
	}
	ours := composeFileFromArgs(base)
	out := []string{}
	for _, want := range wanted {
		hit, present := owners[want.name]
		if !present {
			continue
		}
		if hit.owner == "" {
			out = append(out, "⚠ 现场已有同名容器 "+want.name+"，而它**不是** compose 起的（没有 com.docker.compose.project 标签）——"+
				"这很可能就是本次部署的形态（docker run --name）。接下来这次 up 会撞名字："+
				"先删掉同名容器再验证，或改用 compose 部署。")
			continue
		}
		if project != "" && hit.owner == project {
			if ours != "" && hit.configFiles != "" && !strings.Contains(hit.configFiles, ours) {
				out = append(out, "提示：同名容器 "+want.name+" 属于本项目，但它是从**另一份** compose 文件起的"+
					"（"+hit.configFiles+"），而这次验证用的是 "+ours+" —— 接下来这次 up 是按"+
					"哪份文件重建它，别被结果吓到（这不是「名字被别人占了」）。")
			}
			continue
		}
		if !want.explicit {
			continue
		}
		out = append(out, "⚠ 现场已有同名容器 "+want.name+"，但它属于另一个 compose 项目（"+hit.owner+"）—— 接下来这次 up 会撞名字："+
			"先删掉它，或给本项目的 compose project name 换一个。")
	}
	return out
}

func projectNameFromArgs(base []string) string {
	for i := 0; i < len(base); i++ {
		arg := strings.TrimSpace(base[i])
		switch {
		case arg == "-p" || arg == "--project-name":
			if i+1 < len(base) {
				return normalizeComposeName(base[i+1])
			}
		case strings.HasPrefix(arg, "--project-name="):
			return normalizeComposeName(strings.TrimPrefix(arg, "--project-name="))
		case strings.HasPrefix(arg, "-p="):
			return normalizeComposeName(strings.TrimPrefix(arg, "-p="))
		}
	}
	return ""
}

// composeFileFromArgs 从 compose 命令行里取 `-f` / `--file`（没有就回空串）。
func composeFileFromArgs(base []string) string {
	for i := 0; i < len(base); i++ {
		arg := strings.TrimSpace(base[i])
		switch {
		case arg == "-f" || arg == "--file":
			if i+1 < len(base) {
				return strings.TrimSpace(base[i+1])
			}
		case strings.HasPrefix(arg, "--file="):
			return strings.TrimSpace(strings.TrimPrefix(arg, "--file="))
		}
	}
	return ""
}

func baseName(root string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(root), "/\\")
	if i := strings.LastIndexAny(trimmed, "/\\"); i >= 0 {
		return trimmed[i+1:]
	}
	return trimmed
}

func normalizeComposeName(name string) string {
	var b strings.Builder
	for _, char := range strings.ToLower(strings.TrimSpace(name)) {
		valid := char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '_' || char == '-'
		if !valid {
			continue
		}
		if b.Len() == 0 && (char == '_' || char == '-') {
			continue
		}
		b.WriteRune(char)
	}
	return b.String()
}

func openClosed(reachable bool) string {
	if reachable {
		return "OPEN"
	}
	return "CLOSED"
}

func isASCIIDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func splitLines(text string) []string {
	out := []string{}
	current := strings.Builder{}
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch char {
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\x85', '\u2028', '\u2029':
			out = append(out, current.String())
			current.Reset()
		case '\r':
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
			}
			out = append(out, current.String())
			current.Reset()
		default:
			current.WriteRune(char)
		}
	}
	if current.Len() > 0 {
		out = append(out, current.String())
	}
	return out
}
