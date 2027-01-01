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

func PullImage(d Deps, image string, timeoutSeconds int, proxy string, mirrors []string,
	progress func(string)) (bool, string) {
	container := selfcheckContainer(d)
	if offlineImagesEnabled(d.OfflineImageDir) {
		tarFile, problem, _ := OfflineImageTarFor(d.OfflineImageDir, image)
		switch {
		case problem != "":
			return false, offlineTarProblemError(image, problem)
		case tarFile.Path != "":
			return pullFromOfflineImage(d, image, tarFile.Path, timeoutSeconds, progress)
		}
	}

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
	if credentials.Problem != "" {
		joined = credentials.Problem + "；" + joined
	} else if credentials.Host != "" {
		joined = "已尝试用 config.toml 里 [registry.credentials] 配置的凭据（" +
			credentials.Host + "，令牌经一次性 DOCKER_CONFIG 传入、不进命令行），仍然失败；" + joined
	}
	return false, joined
}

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

func NextFreePort(start int, used map[int]bool) int {
	port := start + 1
	for used[port] && port < 65535 {
		port++
	}
	return port
}

type PortPair struct {
	Old int
	New int
}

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

func selfcheckContainer(d Deps) containercli.Backend {
	if d.Container != nil {
		return *d.Container
	}
	return containercli.Default()
}
