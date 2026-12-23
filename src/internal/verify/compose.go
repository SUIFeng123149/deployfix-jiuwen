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

// compose 验证策略（参考实现 `_compose_healthy` / `_parse_restart_counts` /
// `_restart_counts` / `verify_compose`）。

// ComposeHealthy 复刻 `_compose_healthy`：解析 `docker compose ps --format "{{.Service}} {{.Status}}"`。
//
// 状态列是 "Up 4 seconds" / "Exited (0) ..." / "Restarting" / "Up (unhealthy)" 等：
//   - "Up" / "running" 前缀算健康；
//   - "(unhealthy)" / "(health: starting)" / "(paused)" 超窗未转健康 → 判为不健康
//     （paused 原误判为健康：容器挂起但仍显示 Up 前缀）；
//   - ps 输出为空 → 判为不健康（原逻辑空转健康 → "无容器"场景假通过）。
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

// ParseRestartCounts 复刻 `_parse_restart_counts`：
// 解析 `docker inspect -f '{{.Name}} {{.RestartCount}}'` 输出 → {容器名: 重试次数}（**保序**）。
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

// RestartCounts 是"容器名 → 重启次数"的**保序**表（`baseline={...} now={...}` 那行文案要用）。
type RestartCounts struct {
	Order  []string
	Counts map[string]int
	// DegradedBackend 非空 = **没取**重启计数，原因是本机后端名**认不出来**
	// （值为后端名，例如 "crictl"）。P4（M0）时这一档是「不是 docker」；P4′（M1）之后
	// docker / podman / nerdctl 都真按各自命令执行，只剩「认不出来」才降级。
	//
	// 这时 `Counts` 是空表，但它是 "没查"、不是"查过了都是 0" —— 调用方必须把这件事
	// 写进结论（`DegradedNote`），不许把它当成"重启计数没有增长"的证据。
	DegradedBackend string
}

// Get 复刻 `now_counts.get(k, 0)`。
func (r *RestartCounts) Get(name string) int {
	if r == nil {
		return 0
	}
	return r.Counts[name]
}

// DegradedNote 是「这次没取重启计数」的那句人话（未降级 ⇒ 空串，一个字都不加）。
//
// 措辞照卡：**必须含后端名与「未取」语义**。这里另加一句「不当作 0」—— 因为下游读数的人
// 最容易犯的错正是把空表读成"没有重启"，而那与"没查"是两件完全不同的事（D74/D78 口径）。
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

// Repr 复刻 Python 的 `repr(dict)`（插入序、`{'a': 1}`）。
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

// AnyKey 复刻 `set(baseline) | set(now_counts)` 的遍历（顺序无关，只要覆盖并集）。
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

// RestartCounts 复刻 `_restart_counts(root, compose_file)`（`compose ps -q` → `docker inspect`）。
//
// P4（M0）：那条 `docker inspect` 是 **docker CLI** 的写法。起它之前先问一次「本机 compose
// 后端是什么」（`deps.ContainerBackend`）—— 不是 docker 时**如实降级**：返回一张标着
// `Degraded` 的空表，由调用方把「本机后端是 podman，未取重启计数」写进用户可见的结论，
// **不许静默当 0**（0 是「查过了、没重启」的证据，与「没查」是两件事）。
//
// 缝为空 / 后端 = docker / 认不出来 ⇒ 逐字节走今天的老路（金标 dockerfile 与 compose 域
// 的 `calls` 一个都不变）。
func RestartCountsOf(deps Deps, root string, composeFile *string) (*RestartCounts, error) {
	// 后端判定放在**最前面**：认不出来的后端连 `compose ps -q` 都不必跑 —— 那张表反正取不到。
	//
	// M1 之后的口径：**认得出的后端就真按它执行**（podman ⇒ `podman inspect`，
	// nerdctl ⇒ `nerdctl inspect`）；只有「后端名认不出来」这一档保留 M0 的如实降级
	// （不猜、不静默当 0）。缝为空 / 后端 = docker ⇒ 逐字节走今天的老路。
	backend, known := containerBackend(deps)
	if !known {
		return &RestartCounts{Counts: map[string]int{}, DegradedBackend: backend.Name}, nil
	}
	base := composeArgv(deps, root, composeFile)
	// M2 · A6：多文件工程靠 `COMPOSE_FILE` 生效（**argv 不变**）；单文件 ⇒ env 为空 ⇒ 老原语。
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

// VerifyCompose 复刻 `verify_compose`：`up -d` → 稳定性窗口（全部 Up + 重启计数不增长 +
// 无 unhealthy）→ 端口/HTTP 探测。
//
// `ensure=false`：不执行 `up -d`（验证审批未获批准的只读降级），仅检查当前状态；
// 容器未启动时如实报 CLOSED，而不是假装部署成功。
func VerifyCompose(deps Deps, root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	lines := []string{}
	// M2 · A5/A6：**这三条 compose 命令共用同一份 argv 与同一份 env**（up / ps / ps -q），
	// 都由 `compose.Invocation` 这一个纯函数算出来 —— 卡上那句「部署与验证必须用同一份 argv」
	// 的落点就在这里：只要它们出自同一个 `Invocation`，就不可能出现"启动带了 profile、
	// 验证没带"（那是现场最常见的假红）。
	base := composeArgv(deps, root, composeFile)
	env := composeEnv(deps, root, composeFile)
	if ensure {
		// v0.56.116（候选②）：**验证不该代跑一次发布语义的拉取**。
		//
		// 现场 se12c916940：项目 compose 把 pull_policy 钉成 always，于是 verify_probe 的
		// "up -d" 每次都重拉一遍（直连 ghcr 914s + 第一次 verify_probe 878s），而它要证明的
		// 只是"这个项目能不能起来"。--pull missing 覆盖掉文件里的 always：本地有的不重拉，
		// 缺的照样拉（冷机器上验证仍然能跑起来）。
		//
		// 老 compose（< v2.15）不认这个 flag：那是"验证器多说了一句话"，不该把部署判死 ⇒
		// 认出 unknown flag 就退回默认策略重跑一次，并把这件事写进 lines（用户看得见）。
		// 候选①：**在 up 之前**先说"会不会撞名字"（撞完再说就是候选②的后半，已经来不及）。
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
				return false, lines, err // 起不来（ENOENT 等）：参考实现也不吞
			}
			// 原裸抛 → registry 兜底成"工具执行异常"无证据；超时是慢构建常态，应明确提示
			return false, append(lines,
				"compose up 超时（300s）——慢构建/网络拉取常见，"+
					"请先 exec_command 手动 build 检查日志，再重试验证"), nil
		}
		lines = append(lines, "compose up: exit="+strconv.Itoa(up.Code))
		if up.Code != 0 {
			lines = append(lines, pytext.TruncateRunes(orEmpty(up.Stderr, up.Stdout), 2000))
			// 候选②的后半：**部署形态与项目 compose 形态不一致时，说清楚**。
			// 现场第一次 mark_done 就是撞在这上面（compose.yaml 写死 container_name，
			// 而实际是 docker run --name 起的）—— 引擎只回一行 "Conflict"，用户只能自己猜。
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
	// P4（M0）：非 docker 后端上重启计数取不到 —— **如实说一句**，不许静默当 0。
	// 金标环境（docker 分支）走不到这里 ⇒ compose 域 `calls` / `lines` 逐字节不变。
	if note := baseline.DegradedNote(); note != "" {
		lines = append(lines, note)
	}
	var statusText string
	for {
		ps, runErr := runCompose(deps, root,
			append(append([]string{}, base...), "ps", "--format", "{{.Service}} {{.Status}}"),
			env, 60)
		if runErr != nil {
			// **参考实现这里不吞异常**（`subprocess.run` 裸调）→ 我们也上抛
			// （闸门关着时更是必须上抛：那是"没执行"，不是"没容器"）。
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

	// 端口/HTTP 探测：宿主映射端口（origin=ports）一律探测——"容器 Up 但端口未服务"是真实
	// 部署失败；expose 仅容器内连通，不探；use_healthcheck/http_path 目标无条件探测。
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
			lines = append(lines, "HTTP http://127.0.0.1:"+strconv.Itoa(port)+*target.HTTPPath+
				" -> "+status)
		}
	}
	return true, lines, nil
}

// pullFlagUnsupported 认"这个 docker compose 不认 --pull"（< v2.15）。
//
// 只认**unknown flag** 这一族：别的失败（镜像拉不到、YAML 错、端口占用）都不该被吞成"退回重跑"。
func pullFlagUnsupported(result *RunResult) bool {
	text := strings.ToLower(orEmpty(result.Stderr, result.Stdout))
	if !strings.Contains(text, "unknown flag") && !strings.Contains(text, "unknown shorthand flag") {
		return false
	}
	return strings.Contains(text, "pull")
}

// composeNameConflictHint 是"容器重名"那一条的**人话**（没命中就回空串，一个字都不加）。
//
// 为什么要单独提示：`compose up` 在这种场景只回一句 "Conflict. The container name
// \"/deeptutor\" is already in use"，而真正的原因是「这次部署不是用项目 compose 起的」。
// 不点破的话，模型（和用户）会把它读成"服务起不来"，然后去改 compose 文件。
func composeNameConflictHint(result *RunResult) string {
	text := strings.ToLower(orEmpty(result.Stderr, result.Stdout))
	if !strings.Contains(text, "already in use") {
		return ""
	}
	return "提示：现场已经有同名容器 —— 这次部署很可能**不是**用项目 compose 起的" +
		"（手工 docker run --name 就会这样），而 verify_probe 只认 compose 形态。" +
		"先删掉同名容器再验证，或改用 compose 部署；别把「容器重名」读成「服务起不来」。"
}

// composeFormPreflight 在真正 `up` **之前**先看一眼「现场的容器是不是 compose 起的」。
//
// 为什么要在 up 之前（v0.56.117 候选①，v0.56.116 只做了「撞完之后说人话」）：现场 se12c916940
// 里实际是用 `docker run --name deeptutor` 起的，而项目 compose.yaml 写死了同一个
// container_name，于是每次 verify_probe 的 up 都撞名字（Conflict）—— 而引擎只在撞完才说话，
// 那时模型已经在收工了。这里提前说：验证还在跑，用户还有机会删容器 / 换形态。
//
// 两条判据都不出网、不改现场：
//  1. `docker compose config --format json` 拿到服务声明的 container_name（一个都没声明就不判）；
//  2. `docker ps -a` 拿现存容器名 + compose 项目标签（空标签 = 不是 compose 起的）。
//
// 任一条跑不起来（老 compose、docker 不在、输出怪）⇒ **静默跳过**，绝不让验证因此失败。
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
	// v0.56.118（候选①的下一半）：**没写 container_name 的服务也要算** —— compose 给它们起的是
	// 默认名 `<project>-<service>-1`，撞起名字来一模一样。
	//
	// v0.56.119（候选①）：项目名要按**这次 up 真正用的那个**取，优先级 ——
	//   ① `base` 里的 `-p` / `--project-name`（我们这次真要传给 compose 的，最权威）；
	//   ② `config --format json` 的 `name`（compose 自己算过一遍：文件里的 `name:`、
	//      `COMPOSE_PROJECT_NAME` 环境变量都在里面体现）；
	//   ③ 部署目录名（compose 的默认规矩）。
	// ② 之前的实现只认 ② 和 ③，而 `-p` 恰好是最容易被忽略的一档 —— 命令行给了项目名，
	// 校验却按目录名去比，比出来的名字当然对不上。
	project := projectNameFromArgs(base)
	if project == "" && deps.Getenv != nil {
		// 第二档：`COMPOSE_PROJECT_NAME`（compose 的规矩是 `-p` > 环境变量 > 文件里的 name: > 目录名）。
		// 新一点的 CLI 会把算好的项目名放进 `config` 的 `name` 里，但老 CLI 不给 ⇒ 这一档不能省。
		project = normalizeComposeName(deps.Getenv("COMPOSE_PROJECT_NAME"))
	}
	if project == "" {
		project = normalizeComposeName(conf.Name)
	}
	if project == "" {
		project = normalizeComposeName(baseName(root))
	}
	// 候选名分两类：**显式写死的**（契约精确）与**按默认名推的**（有猜测成分）。
	// 这个区别后面判「要不要报警」时要用：默认名猜错了不该去吓人。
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
	// 第三个字段是 compose 文件清单（`com.docker.compose.project.config_files`）：
	// 用来回答「同名容器是不是本项目、但被**另一份** compose 文件起的」（候选②）。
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
			// 本项目自己的容器：同一个项目名下由 compose 管着，**不是**「名字被别人占了」。
			// 但「同一个项目名、另一份 compose 文件」值得说一句（两个目录共用一个项目名时就是这样）：
			// 这次 up 要么按我们这份文件把它重建、要么直接报配置不一致 —— 无论哪种，先知道
			// 「它是另一份文件起的」，比看见一句没头没脑的失败强。**是提示不是告警**。
			if ours != "" && hit.configFiles != "" && !strings.Contains(hit.configFiles, ours) {
				out = append(out, "提示：同名容器 "+want.name+" 属于本项目，但它是从**另一份** compose 文件起的"+
					"（"+hit.configFiles+"），而这次验证用的是 "+ours+" —— 接下来这次 up 是按"+
					"哪份文件重建它，别被结果吓到（这不是「名字被别人占了」）。")
			}
			continue
		}
		if !want.explicit {
			// 默认名是**按项目名推**出来的：项目名若取自目录名/文件里的 name，与现场那个项目名不一致时，
			// 这次 up 根本不会用到这个名字 ⇒ 报了就是假警报。所以只对「显式写死的名字」下结论。
			continue
		}
		out = append(out, "⚠ 现场已有同名容器 "+want.name+"，但它属于另一个 compose 项目（"+hit.owner+"）—— 接下来这次 up 会撞名字："+
			"先删掉它，或给本项目的 compose project name 换一个。")
	}
	return out
}

// projectNameFromArgs 从 compose 命令行里取 `-p` / `--project-name`（**这次 up 真会用的那个**）。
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

// baseName 取路径的最后一段（**不引 path/filepath**：这条路在 Windows 上也要跑，
// 而 compose 的部署目录可能是 `/proj` 这种 POSIX 形状的字符串 —— 让 filepath 去猜分隔符反而会切错）。
func baseName(root string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(root), "/\\")
	if i := strings.LastIndexAny(trimmed, "/\\"); i >= 0 {
		return trimmed[i+1:]
	}
	return trimmed
}

// normalizeComposeName 按 compose 自己的规矩折项目名：**小写、只留 `[a-z0-9_-]`、首字符必须是字母数字**。
//
// 为什么要折：默认容器名是 `<project>-<service>-1`，而 project 在 compose 里已经过这道处理
// （`My_App` ⇒ `my_app`，`proj.1` ⇒ `proj1`）。不折的话，从目录名推出来的候选名会一个都对不上。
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

// splitLines 复刻 `str.splitlines()`（Python 的分行比 Go 宽：`\v` / `\f` / `\x1c`-`\x1e` /
// `\x85` / `\u2028` / `\u2029` 都算 —— 这里只实现前六个 ASCII 档，与既有域同口径）。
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
