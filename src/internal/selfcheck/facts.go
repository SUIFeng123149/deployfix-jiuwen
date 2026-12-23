package selfcheck

import (
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 本文件是三个"纯读"的小面：本地 Ollama 探测、compose 文件事实、是否真的需要容器。
//
// 三者的共同点是**判据本身**就是契约（哪些端口算数、什么算"需要容器"），
// 所以它们各自进金标，而不是埋在 `RunSelfCheck` 里当副作用。

// ProbeOllama 复刻 `_probe_ollama(base_url, timeout=2.0)`：
// 探本地 Ollama 的 OpenAI 兼容 `/v1/models`；不可达返回 `(0, "")`。
//
// `base_url.rstrip("/")` → 本层用 `TrimRight`；URL 在**业务层**拼好之后才交给原语，
// 这样"探了哪个地址"能进契约（与 verify 的 `http_open` 同一手法）。
func ProbeOllama(d Deps, baseURL string, timeoutSeconds float64) (int, string) {
	return d.ProbeLLM(strings.TrimRight(baseURL, "/")+"/models", timeoutSeconds)
}

// ComposeFacts 复刻 `compose_facts(compose_path)`：从 compose 文件提取宿主端口与镜像
// （解析失败返回空，不影响自检继续）。
//
// 逐条照抄的判据：
//
//   - `compose_path` 为空、不是文件、读不了、YAML 坏了、顶层不是映射 → 空；
//   - `data = safe_load(...) or {}`（**假值**都变成空映射）；
//   - `services` 不是映射 → 参考实现会 `AttributeError`（**未捕获**），Go 侧如实返回空
//     （登记在案的有意差异）；
//   - `image` 走**真值判定**（空串不算）；
//   - 端口项的两种写法：映射取 `published`；标量按 `str(x).split(":")` 取**倒数第二段**；
//   - `str(host).isdigit()` 为真且**尚未出现过**才收（保序去重）。
//
// **登记在案**：`isdigit()` 在本实现只认 ASCII 数字（Python 认 Unicode 十进制数字，
// 且 `int()` 也接受它们 —— 同 detect / sandbox / tools 那几批）。
func ComposeFacts(d Deps, composePath string) ([]int, []string) {
	ports := []int{}
	images := []string{}
	if composePath == "" {
		return ports, images
	}
	if !d.FS.IsFile(composePath) {
		return ports, images
	}
	text, err := d.FS.ReadText(composePath)
	if err != nil {
		return ports, images
	}
	loaded, err := d.LoadYAML(text)
	if err != nil {
		return ports, images
	}
	data := loaded
	if isFalsy(data) {
		data = nil
	}
	root, ok := data.(*pyjson.Object)
	if !ok {
		return ports, images
	}
	servicesValue, _ := root.Get("services")
	if isFalsy(servicesValue) {
		servicesValue = nil
	}
	services, ok := servicesValue.(*pyjson.Object)
	if !ok {
		return ports, images
	}
	for _, field := range services.Fields() {
		service, ok := field.Value.(*pyjson.Object)
		if !ok {
			continue
		}
		if image, present := service.Get("image"); present && !isFalsy(image) {
			images = append(images, pyStr(image))
		}
		entriesValue, _ := service.Get("ports")
		if isFalsy(entriesValue) {
			continue
		}
		entries, ok := entriesValue.([]any)
		if !ok {
			continue
		}
		for _, entry := range entries {
			var host any
			if mapping, isMapping := entry.(*pyjson.Object); isMapping {
				if published, present := mapping.Get("published"); present {
					host = published
				}
			} else {
				parts := strings.Split(pyStr(entry), ":")
				if len(parts) >= 2 {
					host = parts[len(parts)-2]
				}
			}
			if host == nil {
				continue
			}
			text := pyStr(host)
			if !pyIsDigit(text) {
				continue
			}
			number, err := strconv.Atoi(text)
			if err != nil || slices.Contains(ports, number) {
				continue
			}
			ports = append(ports, number)
		}
	}
	return ports, images
}

// NeedsLinuxContainers 复刻 `_needs_linux_containers(...)`：
// **只有确凿的容器证据才算"需要"**（宁可放行后由执行阶段自然失败，
// 也不要无脑阻断 —— 后者会让 Windows 上连 local 项目都部署不了）。
//
//  1. 明确的 `deploy_method`：`compose/dockerfile/k8s/helm/deps` ⇒ 需要；
//     `local/script/systemd` 与任何未知值 ⇒ 不需要；
//  2. 没给形态时看证据：`compose_required`、`compose_path` **存在**（目录也算）、`images` 非空 ⇒ 需要；
//  3. 都没有 ⇒ 不需要（local/脚本形态）。
func NeedsLinuxContainers(d Deps, deployMethod string, composeRequired bool,
	composePath string, images []string) bool {
	method := strings.ToLower(pyStrip(deployMethod))
	if method != "" {
		return slices.Contains(ContainerForms, method)
	}
	if composeRequired {
		return true
	}
	if composePath != "" && d.FS.Exists(composePath) {
		return true
	}
	return len(images) > 0
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// pyIsDigit 复刻 `str.isdigit()` 的**ASCII 那一半**（登记在案：Unicode 数字不支持）。
func pyIsDigit(text string) bool {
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
