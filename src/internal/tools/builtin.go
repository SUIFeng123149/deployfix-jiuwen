package tools

import (
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 本文件是**只读工具**：`read_file` / `list_dir` / `search` / `env_info` / `logs_fetch`
// （参考实现 `tools/builtin.py` 的"只读工具"那一节，零审批）。
//
// 它们的共同点：**只碰调用方指过来的项目目录 + 会话目录**，不起子进程（`logs_fetch`
// 的 docker/systemd 两条分支要起，所以走 `Deps.Runner` = 生产原语上的那道闸门）。

// ReadFile 读项目内文件（相对项目根；`offset` 起读、`max_lines` 分段）。
func ReadFile(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	raw := argString(args, "path")
	path, ok := ResolveProjectPath(deps, ctx, raw)
	if !ok {
		// ⑩「会话读不到自己的日志」（v0.56.99，真机 se10b382021）：会话**自己的**目录也是
		// 只读工具的合法范围（详情见 `ResolveSessionPath`）。
		path, ok = ResolveSessionPath(deps, ctx, raw)
	}
	if !ok {
		// ⚠ 这一格**只**代表"越界"：`ResolveProjectPath` 从不检查存在性（见它的注释）。
		// 改前的文案是"路径越界或不存在"，真机上模型据此以为"文件可能存在、只是路径写法不对"，
		// 转头去 shell 里 `type` 了一个根本不存在的文件（同一个路径，`logs_fetch` 那侧说的是
		// "日志文件不存在" ⇒ 两个工具两个错因）。说清**一个**原因，别并列两种。
		return ToolResult{OK: false, Output: "路径越界: " + raw + "（只读工具只碰项目目录与本会话目录）"}
	}
	if !deps.FS.IsFile(path) {
		if !deps.FS.Exists(path) {
			return ToolResult{OK: false, Output: "不存在: " + path}
		}
		return ToolResult{OK: false, Output: "不是文件: " + path}
	}
	data, err := deps.FS.ReadBytes(path)
	if err != nil {
		return ToolResult{OK: false, Output: "不是文件: " + path}
	}
	// 大二进制（截图/数据库）read_text 会输出乱码垃圾 → 明确拒绝并提示
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	if slices.Contains(head, 0x00) {
		return ToolResult{OK: false,
			Output: "疑似二进制文件（含 NUL 字节）: " + raw + "（如需处理请经 exec_command）"}
	}
	text := replaceInvalidUTF8(data)
	lines := pytext.SplitLines(text)
	offset := argInt(args, "offset", 1) // 从第 N 行起（大文件分段读）
	maxLines := argInt(args, "max_lines", 200)
	if offset < 1 {
		return ToolResult{OK: false, Output: "offset 须 ≥ 1"}
	}
	if len(lines) == 0 {
		if offset == 1 {
			return ToolResult{OK: true, Output: "（文件为空，共 0 行）"}
		}
		return ToolResult{OK: false, Output: "offset=" + strconv.Itoa(offset) + " 超出文件行数（共 0 行）"}
	}
	if offset > len(lines) {
		return ToolResult{OK: false, Output: "offset=" + strconv.Itoa(offset) + " 超出文件行数（共 " +
			strconv.Itoa(len(lines)) + " 行，请检查 offset 或改用 search）"}
	}
	end := offset - 1 + maxLines
	if end > len(lines) {
		end = len(lines)
	}
	window := lines[offset-1 : end]
	shown := strings.Join(window, "\n")
	shownEnd := offset - 1 + len(window)
	if shownEnd < len(lines) {
		shown += "\n[... 共 " + strconv.Itoa(len(lines)) + " 行，已显示第 " + strconv.Itoa(offset) +
			"-" + strconv.Itoa(shownEnd) + " 行，未显示尾部 " + strconv.Itoa(len(lines)-shownEnd) +
			" 行——用更大 offset 续读...]"
	}
	// 读文件保留"头部"（从 offset 起的开头），与日志类工具的"取尾部"语义区分
	limit := MaxOutput
	if ctx != nil && ctx.ToolOutputChars > 0 {
		limit = ctx.ToolOutputChars
	}
	shownRunes := []rune(shown)
	if len(shownRunes) > limit {
		shown = string(shownRunes[:limit]) + "\n[截断 后 " + strconv.Itoa(len(shownRunes)-limit) +
			" 字符——增大 offset/max_lines 分段读取，或 search 定位]"
	}
	return ToolResult{OK: true, Output: shown}
}

// ListDir 列**一层**目录内容（不递归）：看项目结构、确认文件/目录到底在不在。
//
// 为什么必须有这个工具（v0.56.108 P1-⑥）：改前只有 `read_file` / `search` 两条只读路，
// 而 `read_file` 对目录只回「不是文件」、`search` 是 rglob 且只返回命中行 ——
// **没有一个工具能让模型看见"目录里到底有什么"**。真机上模型为了列目录只能
// `exec_command` 跑 `ls`/`dir`（要 justification、可能过审批），或者干脆凭印象猜路径。
// 审计里这一条被列为「充足性」的头号硬缺口。
//
// 三块细节值得记：
//   - 目录**空也要如实说**：「Docker 挂载点是个空目录」正是历史真 bug 的形态，
//     而 `AllFiles`（rglob、跳过目录）对空目录完全看不见。
//   - 顺序**自己排**（目录在前、各自字典序）：`os.ReadDir` 的序不是契约。
//   - 不做递归 —— 递归交给 `search`；这里只负责"看这一层的结构"。
func ListDir(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	raw := argString(args, "path")
	path, ok := ResolveProjectPath(deps, ctx, raw)
	root := ""
	if ok {
		root = hostpath.Resolve(ctx.Project.Root)
	} else {
		// 与 `read_file` 同一套两块白名单（项目根 + 本会话目录）。
		path, ok = ResolveSessionPath(deps, ctx, raw)
		if ok {
			root = hostpath.Resolve(ctx.SessionDir)
		}
	}
	if !ok {
		return ToolResult{OK: false, Output: "路径越界: " + raw + "（只读工具只碰项目目录与本会话目录）"}
	}
	if !deps.FS.IsDir(path) {
		if !deps.FS.Exists(path) {
			return ToolResult{OK: false, Output: "不存在: " + path}
		}
		return ToolResult{OK: false, Output: "不是目录: " + path + "（它是文件，用 read_file 读）"}
	}
	entries, err := deps.FS.ReadDir(path)
	if err != nil {
		return ToolResult{OK: false, Output: "无法读取目录: " + path + "（" + err.Error() + "）"}
	}
	// 目录在前、文件在后，各自按名字字典序 —— 让输出可复现（ReadDir 的序不是契约）。
	sort.SliceStable(entries, func(i int, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})
	shown := "."
	if !hostpath.Equal(path, root) {
		shown = hostpath.RelativeTo(path, root)
	}
	shown = strings.ReplaceAll(shown, `\`, "/")
	header := "目录: " + shown + "（" + strconv.Itoa(len(entries)) + " 项）"
	if len(entries) == 0 {
		return ToolResult{OK: true, Output: header + "\n（空目录）"}
	}
	limit := argInt(args, "max_entries", 200)
	if limit <= 0 {
		limit = 200
	}
	use := entries
	truncated := 0
	if len(use) > limit {
		truncated = len(use) - limit
		use = use[:limit]
	}
	lines := make([]string, 0, len(use)+1)
	for _, entry := range use {
		if entry.IsDir {
			lines = append(lines, entry.Name+"/")
		} else {
			lines = append(lines, entry.Name)
		}
	}
	body := header + "\n" + strings.Join(lines, "\n")
	if truncated > 0 {
		body += "\n[截断 后 " + strconv.Itoa(truncated) + " 项——增大 max_entries，或直接 list_dir 子目录分层看]"
	}
	return ToolResult{OK: true, Output: Cap(ctx, body)}
}

// Search 在项目文件里搜文本（错误关键字 / 配置片段）。
func Search(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	pattern := argString(args, "pattern")
	include := argString(args, "include")
	if include == "" {
		include = "*"
	}
	maxResults := argInt(args, "max_results", 50)
	if pattern == "" {
		return ToolResult{OK: false, Output: "pattern 不能为空"}
	}
	hits := []string{}
	root := ctx.Project.Root
	for _, path := range deps.FS.AllFiles(root, include) {
		if !deps.FS.IsFile(path) || skipPart(path) {
			continue
		}
		text, err := deps.FS.ReadText(path)
		if err != nil {
			continue
		}
		for index, line := range pytext.SplitLines(text) {
			if strings.Contains(line, pattern) {
				rel := hostpath.RelativeTo(path, root)
				hits = append(hits, rel+":"+strconv.Itoa(index+1)+": "+
					pytext.TruncateRunes(strings.TrimSpace(line), SearchLineChars))
				if len(hits) >= maxResults {
					break
				}
			}
		}
		if len(hits) >= maxResults {
			break
		}
	}
	if len(hits) == 0 {
		return ToolResult{OK: false, Output: "未匹配到 " + pytext.Repr(pattern) + "（include=" + include + "）"}
	}
	return ToolResult{OK: true, Output: Cap(ctx, strings.Join(hits, "\n"))}
}

// EnvironmentInfo 返回**已采集**的环境指纹（OS/docker/运行时/端口）。
//
// v0.56.108（P1-⑪）：`refresh=true` 时再对当前健康目标端口做一次**即时探测**，
// 把"现在还有没有人在监听"补在输出尾部。默认 false ⇒ 输出**逐字节不变**
// （接入快照就是当时的证据，历史不可改写；但"接入时有 8080 被占、现在没了"
// 这种事模型只能靠重新探一次知道）。
func EnvironmentInfo(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	env := ctx.Env
	lines := []string{
		"OS: " + deref(env.Platform) + " (" + deref(env.System) + "/" + deref(env.Machine) + ")",
		"docker: " + orNone(env.DockerVersion, "未安装") + " | compose: " +
			orNone(env.ComposeVersion, "未安装"),
	}
	for _, key := range sortedKeys(env.Runtimes) {
		value := env.Runtimes[key]
		if value == nil || *value == "" {
			continue
		}
		lines = append(lines, key+": "+*value)
	}
	if len(env.PortsInUse) > 0 {
		ports := make([]string, 0, len(env.PortsInUse))
		for _, port := range env.PortsInUse {
			ports = append(ports, strconv.Itoa(port))
		}
		lines = append(lines, "占用端口: "+strings.Join(ports, ", "))
	}
	if argBool(args, "refresh", false) {
		lines = append(lines, probeLivePorts(deps, ctx)...)
	}
	return ToolResult{OK: true, Output: strings.Join(lines, "\n")}
}

// probeLivePorts 对当前健康目标端口做即时探测，返回要追加的行（可能为空）。
//
// 设计取舍：
//   - **只探健康目标端口**，不扫全表 —— 「哪些端口该有服务」这个知识只在目标里；
//     全表扫描既慢又答非所问（用户要的是"我要用的那个端口现在通不通"）。
//   - **不写回 `ctx.Env.PortsInUse`**：那是接入一刻的快照，是历史证据；改它等于
//     把"接入时被占"和"现在被占"混成一件事（那正是本次审计要修的那种脱节）。
//   - 探测出错（闸门关着 / 原语起不来）**如实说未执行**，不把"没探"说成"没开"。
func probeLivePorts(deps Deps, ctx *ToolContext) []string {
	if ctx == nil {
		return nil
	}
	ports := targetPorts(ctx)
	if len(ports) == 0 {
		return []string{"实时探测: 无观测端口可探（先 wait_service_ready(port=…) 或 verify_probe(port=…) 建立目标）"}
	}
	open := []int{}
	for _, port := range ports {
		ok, err := deps.Verify.PortOpen(port)
		if err != nil {
			// 一次失败就停：闸门关着时后面的端口会给出同样的错误，重复刷屏没有信息量。
			return []string{"实时探测未执行：" + err.Error()}
		}
		if ok {
			open = append(open, port)
		}
	}
	if len(open) == 0 {
		return []string{"实时探测: 端口 " + joinInts(ports) + " 现在都不在监听"}
	}
	closed := []int{}
	for _, port := range ports {
		if !slices.Contains(open, port) {
			closed = append(closed, port)
		}
	}
	line := "实时探测: 端口 " + joinInts(open) + " 在监听"
	if len(closed) > 0 {
		line += "（" + joinInts(closed) + " 不在监听）"
	}
	return []string{line}
}

// targetPorts 收集当前健康目标里的端口（去重、升序）。
func targetPorts(ctx *ToolContext) []int {
	seen := map[int]bool{}
	ports := []int{}
	for _, target := range ctx.Project.HealthTargets {
		if target.Port == nil || *target.Port <= 0 {
			continue
		}
		if seen[*target.Port] {
			continue
		}
		seen[*target.Port] = true
		ports = append(ports, *target.Port)
	}
	sort.Ints(ports)
	return ports
}

func joinInts(items []int) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, strconv.Itoa(item))
	}
	return strings.Join(parts, ", ")
}

// LogsFetch 取部署/服务日志（docker compose / 项目内文件 / journalctl）。
func LogsFetch(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	source := argString(args, "source")
	if source == "" {
		source = "docker"
	}
	tail := argInt(args, "tail", 100)
	grep := argString(args, "grep")
	service := argString(args, "service")
	unit := argString(args, "unit")
	switch source {
	case "docker":
		cmd := append(append([]string{}, deps.Compose(ctx.Config)...),
			"logs", "--no-color", "--tail", strconv.Itoa(tail))
		if service != "" {
			cmd = append(cmd, service)
		}
		result, err := deps.RunText(cmd, ctx.Project.Root, 60)
		if err != nil {
			return runnerFailure(err, "docker compose logs 超时（60s）",
				"docker 未安装或不可用（FileNotFoundError）——请先安装 docker 环境")
		}
		text := result.Output
		rawLines := pytext.SplitLines(text)
		if grep != "" {
			kept := []string{}
			for _, line := range rawLines {
				if strings.Contains(line, grep) {
					kept = append(kept, line)
				}
			}
			text = strings.Join(kept, "\n")
		}
		if strings.TrimSpace(text) == "" {
			if grep != "" && len(rawLines) > 0 {
				// 区分"命令没输出"与"grep 把输出全过滤了"（真机上模型为此多烧了 2 轮）
				return ToolResult{OK: false, Output: "grep 过滤后无匹配：在最近 " +
					strconv.Itoa(len(rawLines)) + " 行里没有包含 " + pytext.Repr(grep) + " 的行（命令 " +
					strings.Join(cmd, " ") + "）\n提示：① 去掉 grep 看原始输出；② 报错可能更早 → 提高 tail 重取；" +
					"③ 已落盘的话用 search 工具按关键字找。"}
			}
			stderr := strings.TrimSpace(result.Stderr)
			if len([]rune(stderr)) > 600 {
				stderr = string([]rune(stderr)[:600])
			}
			if stderr == "" {
				stderr = "（空）"
			}
			return ToolResult{OK: false, Output: "日志命令无输出（exit=" + strconv.Itoa(result.Code) +
				"）：" + strings.Join(cmd, " ") + "\nstderr 原文：" + stderr +
				"\n提示：① 容器名/服务名是否对上（`" + firstOf(deps.Compose(ctx.Config)) + " ps`）；" +
				"② 容器是否真在跑；③ 是否被 grep 过滤掉了（去掉 grep 再看）；" +
				"④ 直接取某个容器日志用 `docker logs <容器名> --tail 200`" +
				"（**必须带 --tail**：大日志不带它会超时）。"}
		}
		return ToolResult{OK: true, Output: Cap(ctx, text)}
	case "container":
		// v0.56.108（P1-⑨）：`docker run` / `docker compose` 之外的容器形态（以及
		// "只看某一个容器"的场景）没有日志通道 —— 改前只能靠 `exec_command docker logs`。
		//
		// `docker logs` 把容器的 stdout 与 stderr **分两条流**返回，很多应用（Java/Node）
		// 的异常栈其实在 stderr 里，只取 stdout 会得到一片"看起来很干净"的日志 ⇒ 两股合流。
		name := argString(args, "container")
		if strings.TrimSpace(name) == "" {
			name = strings.TrimSpace(service) // 容错：模型常把容器名塞进 service
		}
		if name == "" {
			return ToolResult{OK: false, Output: "logs_fetch(source=container) 需要 container 参数" +
				"（容器名或 ID）。不知道名字时先跑 `docker ps`；要按 compose 服务名取用 source=docker。"}
		}
		cmd := []string{"docker", "logs", "--tail", strconv.Itoa(tail), name}
		result, err := deps.RunText(cmd, ctx.Project.Root, 60)
		if err != nil {
			return runnerFailure(err, "docker logs 超时（60s）",
				"docker 未安装或不可用（FileNotFoundError）——请先安装 docker 环境")
		}
		stdout := result.Output
		stderr := result.Stderr
		text := stdout
		if strings.TrimSpace(stderr) != "" {
			if strings.TrimSpace(text) == "" {
				text = stderr
			} else {
				text = stdout + "\n" + stderr
			}
		}
		if grep != "" {
			text = filterLines(text, grep)
		}
		if strings.TrimSpace(text) == "" {
			if grep != "" {
				return ToolResult{OK: false, Output: "grep 过滤后无匹配：容器 " + name +
					" 最近 " + strconv.Itoa(tail) + " 行里没有包含 " + pytext.Repr(grep) +
					" 的行。提示：① 去掉 grep 看原始输出；② 提高 tail 重取（报错可能更早）。"}
			}
			return ToolResult{OK: false, Output: "容器 " + name + " 无日志输出（exit=" +
				strconv.Itoa(result.Code) + "）。提示：① 容器名是否对上（`docker ps -a`）；" +
				"② 容器是否已经退出并被清理（`docker ps -a` 里没有了就取不到了）；" +
				"③ 容器刚创建还没写日志。"}
		}
		return ToolResult{OK: true, Output: Cap(ctx, text)}
	case "file":
		raw := argString(args, "path")
		path, ok := ResolveProjectPath(deps, ctx, raw)
		if !ok {
			// v0.56.157（CURRENT.md 下一轮候选 ②，真机 s6b0cf12492）：会话**自己的**目录也是合法范围。
			// `read_file` / `list_dir` 在 v0.56.99 就把这一格开出来了，`logs_fetch` 漏了一格 ——
			// 模型指自己刚起的进程日志（`sessions/<id>/logs/bg-*.log`，绝对路径），这里回
			// 「日志文件不存在」而文件就躺在那儿，模型只好先 `ls` 再用 exec_command 绕。
			path, ok = ResolveSessionPath(deps, ctx, raw)
		}
		if !ok {
			// 越界与不存在各只说一种原因（同 read_file：并列两种会把模型引到错方向）
			return ToolResult{OK: false, Output: "路径越界: " + raw + "（只读工具只碰项目目录与本会话目录）"}
		}
		if !deps.FS.Exists(path) {
			return ToolResult{OK: false, Output: "日志文件不存在: " + raw}
		}
		// 日志文件可能是 GBK（Windows 应用/中文日志）→ 用容错解码，别丢中文
		data, err := deps.FS.ReadBytes(path)
		if err == nil {
			lines := pytext.SplitLines(decodeOutput(data))
			text := joinTail(lines, tail)
			if grep != "" {
				text = filterLines(text, grep)
			}
			if strings.TrimSpace(text) == "" {
				return ToolResult{OK: false, Output: "日志文件为空或都被 grep 过滤：" + path}
			}
			return ToolResult{OK: true, Output: Cap(ctx, text)}
		}
		text, readErr := deps.FS.ReadText(path)
		if readErr != nil {
			return ToolResult{OK: false, Output: "日志文件不存在: " + argString(args, "path")}
		}
		body := joinTail(pytext.SplitLines(text), tail)
		if grep != "" {
			body = filterLines(body, grep)
		}
		return ToolResult{OK: true, Output: Cap(ctx, body)}
	case "systemd":
		// systemd 部署形态的专用日志通道（journalctl -u <unit>）；宿主无 systemd → 降级提示
		cmd := []string{"journalctl", "--no-pager", "-n", strconv.Itoa(tail)}
		if unit != "" {
			cmd = append(cmd, "-u", unit)
		}
		result, err := deps.RunText(cmd, "", 30)
		if err != nil {
			return runnerFailure(err, "journalctl 查询超时（30s）",
				"journalctl 不可用（宿主未运行 systemd？容器/WSL 环境常见）")
		}
		text := result.Output
		if grep != "" {
			text = filterLines(text, grep)
		}
		if strings.TrimSpace(text) == "" {
			return ToolResult{OK: false, Output: "journalctl 无输出（unit=" + orElse(unit, "(全部)") +
				"——服务可能未启动或日志为空）"}
		}
		return ToolResult{OK: true, Output: Cap(ctx, text)}
	}
	return ToolResult{OK: false, Output: "未知日志源: " + source +
		"（支持 docker | container | file | systemd）"}
}

// runnerFailure 把子进程的失败折成参考实现那两句（`FileNotFoundError` / 超时各有自己的文案）。
func runnerFailure(err error, timeoutText string, missingText string) ToolResult {
	if isTimeout(err) {
		return ToolResult{OK: false, Output: timeoutText}
	}
	if isExecutableNotFound(err) {
		return ToolResult{OK: false, Output: missingText}
	}
	return ToolResult{OK: false, Output: err.Error()}
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func argString(args *pyjson.Object, key string) string {
	if args == nil {
		return ""
	}
	value, ok := args.Get(key)
	if !ok || value == nil {
		return ""
	}
	if text, isText := value.(string); isText {
		return text
	}
	return pyStr(value)
}

// pyStr 复刻 Python 的 `str(x)`：字符串**原样**、`None` → "None"、`True`/`False`、
// 数字按 Python 的 repr。**千万别用 `pyjson.CanonicalString`** —— 它给字符串加引号
// （`str(["cmd"])` 是 `cmd`，不是 `"cmd"`；真机验收里 argv 会因此全带引号、规则一条都不命中）。
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case float64:
		return pyjson.FormatFloat(typed)
	case json.Number:
		return typed.String()
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return pyjson.CanonicalString(value)
	}
}

// orNone 复刻 `value or fallback`（`None` 与空串都算"没有"）。
func orNone(value *string, fallback string) string {
	if value == nil || *value == "" {
		return fallback
	}
	return *value
}

func argInt(args *pyjson.Object, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	value, ok := args.Get(key)
	if !ok || value == nil {
		return fallback
	}
	return asInt(value, fallback)
}

func asInt(value any, fallback int) int {
	if text, isText := value.(string); isText {
		if parsed, err := strconv.Atoi(text); err == nil {
			return parsed
		}
		return fallback
	}
	if parsed, ok := numberFromAny(value); ok {
		return parsed
	}
	return fallback
}

func argBool(args *pyjson.Object, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	value, ok := args.Get(key)
	if !ok || value == nil {
		return fallback
	}
	if flag, isBool := value.(bool); isBool {
		return flag
	}
	return fallback
}

func argFloat(args *pyjson.Object, key string, fallback float64) float64 {
	if args == nil {
		return fallback
	}
	value, ok := args.Get(key)
	if !ok || value == nil {
		return fallback
	}
	return pyFloat(value, fallback)
}

// pyFloat 把 JSON 解出来的数字折成 float64（`json.Number` 也在内）。
func pyFloat(value any, fallback float64) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.ParseFloat(typed, 64); err == nil {
			return parsed
		}
	}
	return fallback
}

// replaceInvalidUTF8 复刻 `bytes.decode("utf-8", errors="replace")`
// （**每个非法字节**一个 U+FFFD，见 docs §12.19 的登记）。
func replaceInvalidUTF8(data []byte) string {
	return decodeUTF8Replace(data)
}

func skipPart(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		for _, skip := range SearchSkipParts {
			if part == skip {
				return true
			}
		}
	}
	return false
}

func joinTail(lines []string, tail int) string {
	if tail >= 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return strings.Join(lines, "\n")
}

func filterLines(text string, grep string) string {
	kept := []string{}
	for _, line := range pytext.SplitLines(text) {
		if strings.Contains(line, grep) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func orElse(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func firstOf(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[0]
}

func deref(value *string) string {
	if value == nil {
		return "None"
	}
	return *value
}

// sortedKeys 按**字典序**给 map 的键。
//
// **登记在案**（docs §12.19）：参考实现的 `env.runtimes` 是 Python dict，**按插入序**打印；
// Go 的 `models.EnvFingerprint.Runtimes` 是 map，没有插入序 → 这里按键排序，
// 让"同一份指纹"在任何进程里给出同一段文本（`env_info_runtimes_map_order` 全量登记差异）。
func sortedKeys(table map[string]*string) []string {
	out := make([]string, 0, len(table))
	for key := range table {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// numberFromAny 把 JSON 解出来的数字折成 int（`json.Number` 也在内）。
func numberFromAny(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed), true
		}
	case float64:
		return int(typed), true
	case int:
		return typed, true
	}
	return 0, false
}
