package selfcheck

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/containercli"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 本文件是**自动修复**那一半（参考实现的"能修就修"）：
// 起 Docker Desktop / 拉镜像 / 改 compose 端口 / 同步 meta。
//
// ⚠ 每一个动作都要么走**闸门关着的生产原语**（子进程），要么被调用方在**进门第一步**
// 拦下（`GateClosedSubprocess` / `GateClosedWrite`）—— 关着时如实回"闸门未开 + 点名环境变量"，
// **不返回**参考实现里"试过了、但修复失败"那个形状（docs §10.4 第 55 / 72 条）。

// StartDocker 复刻 `_start_docker(run, wait_s, sleeper, progress)`：
// 启动 Docker Desktop 并等待守护进程就绪。
//
// v0.45.0 起"先确认它**装了**再启"：启动这件事统一走 `container_env.launch_desktop()`，
// **只用探测到的真实 exe**，拿不到就什么都不启动、只返回人话步骤（别名兜底全部删除）。
//
// 轮询是契约的一部分：`time.time()` 与 `sleeper(5)` 都进 `calls`（假时钟把
// "等了几轮、每轮 5 秒"冻住）。
func StartDocker(d Deps, waitSeconds int, progress func(string)) (bool, string) {
	run := simpleRunFunc(d)
	env := d.ProbeContainers(run)
	started, why := d.LaunchDesktop(env, run)
	if !started {
		return false, why
	}
	wait := waitSeconds
	if wait < 0 {
		wait = 0
	}
	deadline := d.Now() + float64(wait)
	message := "等待 Docker 守护进程就绪（最多 " + strconv.Itoa(waitSeconds) + "s）…"
	for {
		code, out := Run(d, selfcheckContainer(d).Command("info", "--format", "{{.ServerVersion}}"),
			20, nil, false)
		if code == 0 {
			return true, out
		}
		if d.Now() >= deadline {
			return false, strconv.Itoa(waitSeconds) + "s 内守护进程仍未就绪（" + why + "）"
		}
		if progress != nil {
			progress(message)
		}
		d.Sleep(5)
	}
}

// MirrorRef 复刻 `_mirror_ref(image, mirror)`：
// 官方镜像引用映射到加速源下的完整引用（`flink:1.20` → `<源>/library/flink:1.20`）。
func MirrorRef(image string, mirror string) string {
	raw := strings.TrimRight(pyStrip(mirror), "/")
	host := raw
	if index := strings.Index(raw, "://"); index >= 0 {
		host = raw[index+3:]
	}
	if host == "" {
		return image
	}
	name := image
	if index := strings.Index(image, "@"); index >= 0 {
		name = image[:index]
	}
	lastSegment := name
	if index := strings.LastIndex(name, "/"); index >= 0 {
		lastSegment = name[index+1:]
	}
	base := name
	if strings.Contains(lastSegment, ":") {
		if index := strings.LastIndex(name, ":"); index >= 0 {
			base = name[:index]
		}
	}
	path := image
	if !strings.Contains(base, "/") {
		path = "library/" + image
	}
	return host + "/" + path
}

// RegistryCandidates 复刻 `registry_candidates(image, mirrors)`：
// 候选引用**加速源优先（按配置顺序）**，原始引用兜底。
//
// 为什么要自己做：Docker 的 `registry-mirrors` **只在失败时切换，卡住时不会换源**。
func RegistryCandidates(image string, mirrors []string) []string {
	refs := []string{}
	for _, mirror := range mirrors {
		ref := MirrorRef(image, mirror)
		if ref != image && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	if !slices.Contains(refs, image) {
		refs = append(refs, image)
	}
	return refs
}

// PullImage 复刻 `_pull_image(run, image, timeout, proxy, mirrors, progress)`：
// 逐个候选引用尝试（**各自独立超时**），走加速源成功时打回原始标签。
//
// 失败且检测到 shell 代理时，再用 `NO_PROXY=*` 重试一次原始引用。
// 失败原因取**前 3 条**用 `；` 连接（多到第 4 条就不显示了 —— 照抄）。
//
// **已登记差异（v0.56.139，Go 侧新增）**：所有候选都失败、且失败原因是**连不上源**
// （`RegistryUnreachable`）时，再看本地有没有加速源名字下的那份镜像 —— 有就打回原始标签直接用。
// 参考实现没有这一段（它假设「拉不下来」就是没有）；2026-10-25 真机复测里镜像源飘到全连不上，
// 而本机早就有那份镜像，部署却因为这一步中止了。
func PullImage(d Deps, image string, timeoutSeconds int, proxy string, mirrors []string,
	progress func(string)) (bool, string) {
	// P4′（M1）：这些 argv 经**容器后端**造（podman / nerdctl 机器上 docker 拉不动）。
	// 缝为空 ⇒ `containercli.Default()` = 改造前的 `docker …` 字面量（逐字节相同）。
	container := selfcheckContainer(d)
	// ⓪ 离线镜像包（M1 · E2）：配了目录就先看本地包 —— 命中就 load + tag，**不联网**。
	//
	// 可空缝：目录为空 ⇒ 整段不做（一个 docker load 都不多起，argv/env 与老路径逐字节相同）。
	// 坏包的判据是"找到了文件但不可用"或 docker load 自己失败 —— 两档都**如实报错**，
	// 不许静默回落到联网（离线环境里"偷偷联网"会把坏包伪装成网络问题）。
	if offlineImagesEnabled(d.OfflineImageDir) {
		tarFile, problem, _ := OfflineImageTarFor(d.OfflineImageDir, image)
		switch {
		case problem != "":
			return false, offlineTarProblemError(image, problem)
		case tarFile.Path != "":
			return pullFromOfflineImage(d, image, tarFile.Path, timeoutSeconds, progress)
		}
	}

	// ① 私有仓库凭据（M1 · E1）：镜像 host 在 [registry.credentials] 里就摊成一次性
	// DOCKER_CONFIG（0700 目录 + 0600 config.json），**令牌不进 argv、不进 env 的值、不进日志**。
	//
	// 可空缝：d.RegistryCreds 为 nil ⇒ 不解析引用、不建临时目录、env 仍是 nil
	// （老路径逐字节不变；金标假件不设这一格）。
	credentials := pullCredentialsFor(d, image)
	if credentials.Cleanup != nil {
		// 一次调用后删除：令牌在盘上只活这一次 PullImage。
		defer credentials.Cleanup()
	}

	refs := RegistryCandidates(image, mirrors)
	perAttempt := timeoutSeconds / max(len(refs), 1)
	if perAttempt < 60 {
		perAttempt = 60
	}
	errors := []string{}
	unreachable := false
	for _, ref := range refs {
		if progress != nil {
			progress("拉取 " + ref + "（单次上限 " + strconv.Itoa(perAttempt) + "s，Ctrl-C 可中断）")
		}
		code, out := Run(d, container.PullImage(ref), perAttempt, credentials.Env, true)
		out = maskPullOutput(out, credentials.Token)
		if code == 0 {
			if ref != image {
				Run(d, container.Tag(ref, image), 30, nil, false)
				head := ref
				if index := strings.Index(ref, "/"); index >= 0 {
					head = ref[:index]
				}
				return true, "已拉取（走加速源 " + head + "，已打回 " + image + "）"
			}
			return true, "已拉取"
		}
		if RegistryUnreachable(out) {
			unreachable = true
		}
		errors = append(errors, ref+": "+out)
	}
	if proxy != "" {
		if progress != nil {
			progress("直连失败，带 NO_PROXY 重试 " + image)
		}
		merged := map[string]string{}
		for key, value := range d.Environ() {
			merged[key] = value
		}
		// 凭据环境要一起带上（否则 NO_PROXY 重试会退回"无凭据"那条路）。
		for key, value := range credentials.Env {
			merged[key] = value
		}
		merged["NO_PROXY"] = "*"
		merged["no_proxy"] = "*"
		code, out := Run(d, container.PullImage(image), perAttempt, merged, true)
		out = maskPullOutput(out, credentials.Token)
		if code == 0 {
			return true, "已拉取（绕过 shell 代理）"
		}
		if RegistryUnreachable(out) {
			unreachable = true
		}
		errors = append(errors, image+"(NO_PROXY): "+out)
	}
	if unreachable {
		if ok, why := localImageFallback(d, container, refs, image, progress); ok {
			return true, why
		}
	}
	if len(errors) > 3 {
		errors = errors[:3]
	}
	joined := strings.Join(errors, "；")
	// 「配了凭据但这次用不上」与「配了凭据仍然失败」都要**明确说出来**：用户看到
	// 「docker login」时才会知道产品到底有没有读他配的东西。
	if credentials.Problem != "" {
		joined = credentials.Problem + "；" + joined
	} else if credentials.Host != "" {
		joined = "已尝试用 config.toml 里 [registry.credentials] 配置的凭据（" +
			credentials.Host + "，令牌经一次性 DOCKER_CONFIG 传入、不进命令行），仍然失败；" + joined
	}
	return false, joined
}

// localImageFallback 在所有源都连不上时，退一步用**本地已有的**那份镜像
// （加速源名字下的那份），打回原始标签让 compose 能按原名字找到它。
//
// 只在 `RegistryUnreachable` 为真时才会走到这里 —— 判据是「源连不上」，不是「拉取失败」：
// 源是通的但没这个标签（manifest unknown / not found）不该拿本地旧镜像顶上。
func localImageFallback(d Deps, container containercli.Backend, refs []string, image string,
	progress func(string)) (bool, string) {
	for _, ref := range refs {
		if ref == image {
			continue
		}
		if code, _ := Run(d, container.ImageInspect(ref), 20, nil, false); code != 0 {
			continue
		}
		if progress != nil {
			progress("源连不上，但本地已有 " + ref + "：打回 " + image + " 直接用")
		}
		Run(d, container.Tag(ref, image), 30, nil, false)
		return true, "本地已有 " + ref + "（源连不上，没联网），已打回 " + image + "（可能不是最新）"
	}
	return false, ""
}

// RemapComposePort 复刻 `_remap_compose_port(compose_path, old, new)`：
// 把 compose 里宿主端口 `old` 改成 `new`（**逐行替换，保留注释与格式**）；改前先备份。
//
// 三条逐字照抄的细节（都会进用户可见结果）：
//
//  1. 注释行（`stripped.startswith("#")`）原样跳过；
//  2. `published:` 那一行用 `re.subn(rf'{old}(\s*)$', new, line, count=1)` ——
//     因为 `\s*` 是**贪婪**的、`$` 又能匹配串尾，所以它连**行尾换行一起吃掉**：
//     改写后的那一行**没有换行符**（参考实现就是这个行为，照抄，不许"顺手修好"）；
//  3. `- <old>:` 那一行用 `(?<![\d]){old}(?=:)`（前一位不是数字、后一位是冒号）
//     —— RE2 没有后向断言，本层用显式扫描复刻。
func RemapComposePort(d Deps, composePath string, oldPort int, newPort int) bool {
	original, err := d.FS.ReadText(composePath)
	if err != nil {
		return false
	}
	publishedPattern := regexp.MustCompile(`published:\s*["']?` + strconv.Itoa(oldPort) +
		`["']?\s*$`)
	oldText := strconv.Itoa(oldPort)
	needle := oldText + ":"
	changed := false
	lines := []string{}
	for _, line := range pytext.SplitLinesKeepEnds(original) {
		stripped := pyStrip(line)
		if strings.HasPrefix(stripped, "#") {
			lines = append(lines, line)
			continue
		}
		var replacement string
		var count int
		switch {
		case publishedPattern.MatchString(stripped):
			replacement, count = subnPublished(line, oldText, strconv.Itoa(newPort))
		case strings.HasPrefix(stripped, "-") && strings.Contains(stripped, needle):
			replacement, count = subnHostPort(line, oldText, strconv.Itoa(newPort))
		default:
			lines = append(lines, line)
			continue
		}
		if count > 0 {
			changed = true
			lines = append(lines, replacement)
		} else {
			lines = append(lines, line)
		}
	}
	if !changed {
		return false
	}
	backup := hostpath.Join(hostpath.Parent(composePath), hostpath.Name(composePath)+".bak")
	if err := d.FS.WriteText(backup, original); err != nil {
		return false
	}
	return d.FS.WriteText(composePath, strings.Join(lines, "")) == nil
}

// NextFreePort 复刻 `_next_free_port(start, used)`：从 `start + 1` 往上找第一个没被占的。
//
// **边界照抄**：循环条件是 `port in used and port < 65535` —— 所以 65535 本身不会
// 因为"在 used 里"而继续加（返回 65535）。
func NextFreePort(start int, used map[int]bool) int {
	port := start + 1
	for used[port] && port < 65535 {
		port++
	}
	return port
}

// PortPair 是一次端口映射（`dict[int, int]` 的一项，**顺序 = 插入序**）。
type PortPair struct {
	Old int
	New int
}

// SyncMetaPorts 复刻 `_sync_meta_ports(project_root, mapping)`：
// 端口改了以后同步 `.deployfix-scaffold.json`（自检与验证的事实来源）。
//
// 细节：`ports` 按映射表逐项翻译；`health_url` 存在时把 `:old` 换成 `:new`；
// 写盘用 `json.dumps(..., ensure_ascii=False, indent=2) + "\n"`。
//
// **登记在案**：参考实现只捕 `(OSError, ValueError)`，所以"meta 是 JSON 数组"
// （`TypeError`）与"ports 里有 null"（`TypeError`）会**崩**；Go 侧如实返回、不写盘。
func SyncMetaPorts(d Deps, projectRoot string, mapping []PortPair) {
	path := hostpath.Concat(projectRoot, intake.META_NAME)
	if !d.FS.IsFile(path) {
		return
	}
	text, err := d.FS.ReadText(path)
	if err != nil {
		return
	}
	decoded, err := pyjson.DecodeObject([]byte(text))
	if err != nil || decoded == nil {
		return
	}
	translated := []any{}
	if portsValue, present := decoded.Get("ports"); present && !isFalsy(portsValue) {
		// 参考实现是列表推导，**任何可迭代对象**都吃得下 —— 所以 `"ports": "80"`
		// 会被**逐字符**翻译成 `[8, 0]`（照抄这个怪癖，别"顺手修好"）。
		items := []any{}
		switch typed := portsValue.(type) {
		case []any:
			items = typed
		case string:
			for _, char := range typed {
				items = append(items, string(char))
			}
		default:
			return
		}
		for _, item := range items {
			number, ok := intOf(item)
			if !ok {
				return
			}
			mapped := number
			for _, pair := range mapping {
				if pair.Old == number {
					mapped = pair.New
				}
			}
			translated = append(translated, mapped)
		}
	}
	decoded.Set("ports", translated)
	if healthValue, present := decoded.Get("health_url"); present && !isFalsy(healthValue) {
		text := pyStr(healthValue)
		for _, pair := range mapping {
			text = strings.ReplaceAll(text, ":"+strconv.Itoa(pair.Old),
				":"+strconv.Itoa(pair.New))
		}
		decoded.Set("health_url", text)
	}
	rendered, err := pyjson.Indent(decoded, "  ")
	if err != nil {
		return
	}
	_ = d.FS.WriteText(path, rendered+"\n")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// simpleRunFunc 把本层的 `Run` 折成"只给 argv 与超时"的两参形式
// （`container_env` / `compose` / `launch_desktop` 三处接缝的形状）。
func simpleRunFunc(d Deps) SimpleRunFunc {
	return func(argv []string, timeoutSeconds int) (int, string) {
		return SimpleRun(d, argv, timeoutSeconds)
	}
}

// subnPublished 复刻 `re.subn(rf'{old}(\s*)$', new, line, count=1)` 的**第一处**匹配。
//
// 判据：找到第一个 `old` 字面量，且它**后面全是空白**（这样 `\s*` 才能一路吃到串尾、
// 让 `$` 成立）—— 命中时把 `old` 到串尾整段替换成 `new`（**换行因此被吃掉**，照抄）。
func subnPublished(line string, oldText string, newText string) (string, int) {
	searchFrom := 0
	for {
		relative := strings.Index(line[searchFrom:], oldText)
		if relative < 0 {
			return line, 0
		}
		index := searchFrom + relative
		if allPySpace(line[index+len(oldText):]) {
			return line[:index] + newText, 1
		}
		searchFrom = index + 1
	}
}

// subnHostPort 复刻 `re.subn(rf'(?<![\d]){old}(?=:)', new, line, count=1)` 的**第一处**匹配。
//
// RE2 没有后向断言，所以显式扫描：前一位不能是数字、后一位必须是冒号。
func subnHostPort(line string, oldText string, newText string) (string, int) {
	needle := oldText + ":"
	for index := 0; index+len(needle) <= len(line); index++ {
		if !strings.HasPrefix(line[index:], needle) {
			continue
		}
		if index > 0 && isASCIIDigit(line[index-1]) {
			continue
		}
		return line[:index] + newText + line[index+len(oldText):], 1
	}
	return line, 0
}

// allPySpace 复刻 `\s*$` 里 `\s` 能吃下的那一段（Python 的 `\s` 含 Unicode 空白；
// **登记在案**：本层只认常见的那批）。
func allPySpace(text string) bool {
	for _, char := range text {
		if !isPySpace(char) {
			return false
		}
	}
	return true
}

// isPySpace 是 Python `\s` 的常见码位。
func isPySpace(char rune) bool {
	switch char {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x1f,
		0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return char >= 0x2000 && char <= 0x200a
}

// isASCIIDigit 是"这一位是不是 ASCII 数字"（`(?<![\d])` 的 ASCII 那一半）。
func isASCIIDigit(char byte) bool { return char >= '0' && char <= '9' }

// intOf 把 JSON 值折成 int（`int(p)`）；不是整数就回 `(0, false)`。
//
// **`json.Number` 是主力**：`pyjson.Decode` 为保精度把数字一律解成 `json.Number`
// （§10.4 第 3 条），漏了它等于整段"端口翻译"静默不生效（本轮踩到）。
func intOf(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed == float64(int(typed)) {
			return int(typed), true
		}
	case json.Number:
		number, err := typed.Int64()
		if err == nil {
			return int(number), true
		}
	case string:
		number, err := strconv.Atoi(typed)
		if err == nil {
			return number, true
		}
	}
	return 0, false
}

// selfcheckContainer 取「这次要跟哪个容器后端说话」（P4′ · M1 的唯一取值点）。
//
// 缝为空 ⇒ `containercli.Default()` = 改造前的 `docker …` 字面量：argv 与调用序列
// **逐字节相同**（金标假件不设这一缝）。生产装配（`System`）接真实后端，
// 纯 podman / nerdctl 机器上拉镜像 / 起 Docker 才走得通。
func selfcheckContainer(d Deps) containercli.Backend {
	if d.Container != nil {
		return *d.Container
	}
	return containercli.Default()
}
