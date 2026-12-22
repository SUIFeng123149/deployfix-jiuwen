package connections

import "sort"

// Dimensions 多目标能力视图里的维度（顺序即展示顺序，与参考实现一字不差）。
var Dimensions = []string{"os", "python", "container", "compose", "systemd", "k8s",
	"toolchain", "kb"}

// CapabilityDimensions 从一份能力表里抽出"能不能干这件事"的维度（值：`yes`/`no`/`unknown`）。
func CapabilityDimensions(caps map[string]any) map[string]string {
	host := asMap(caps["host"])
	container := asMap(caps["container"])
	forms := asMap(caps["forms"])
	services := asMap(caps["services"])
	toolchains := asMap(caps["toolchains"])
	kb := asMap(caps["kb"])

	yn := func(value any) string {
		if value == nil {
			return "unknown"
		}
		if truthy(value) {
			return "yes"
		}
		return "no"
	}
	// anyTrue 把同一件事的多个证据合成三态：任一为真 ⇒ yes；全是假 ⇒ no；
	// **一个证据都没有 ⇒ nil（unknown，不猜）**。
	//
	// 为什么是“或”而不是“取第一个”：这两格问的都是“有没有这种能力”，证据可能分散在
	// 多处 —— Windows 的服务管理器在 services.windows_scm、Linux 的在 services.systemd；
	// 生产能力表里 capabilities.Host() 从不发 systemd / kubectl，它们分别在顶层
	// services 与 forms。老形状（host.systemd / host.kubectl）只作历史兜底，
	// 但**不许让兜底的 false 盖掉真证据 true**。
	anyTrue := func(values ...any) any {
		seen := false
		for _, value := range values {
			if value == nil {
				continue
			}
			seen = true
			if truthy(value) {
				return true
			}
		}
		if !seen {
			return nil
		}
		return false
	}

	compose := container["compose"]
	if compose == nil {
		compose = forms["compose"]
	}
	osName := asString(host["os"])
	if osName == "" {
		osName = asString(host["platform"])
	}
	if osName == "" {
		osName = "unknown"
	}
	python := asString(host["python"])
	if python == "" {
		python = "unknown"
	}
	kbMode := asString(kb["mode"])
	if kbMode == "" {
		kbMode = "unknown"
	}
	return map[string]string{
		"os":        osName,
		"python":    python,
		"container": yn(container["daemon"]),
		"compose":   yn(compose),
		// systemd 维度问的是“这台机器有没有服务管理器”：Linux 是 systemd、Windows 是 SCM。
		// 以前只读 host["systemd"]（生产表里根本没有这个键）⇒ 永远回落 forms.systemd，
		// Windows 那台明明有 SCM 也报 no（审查 §7.1 连带项，P1b）。
		"systemd": yn(anyTrue(services["systemd"], services["windows_scm"],
			host["systemd"], forms["systemd"])),
		// k8s 维度以前读的是 forms["helm"] ——“装了 helm 就算能 k8s”是错语义（P1b）。
		// 真值是 forms.k8s（PATH 上有 kubectl）；host["kubectl"] 只作历史兜底。
		"k8s":       yn(anyTrue(forms["k8s"], host["kubectl"])),
		"toolchain": ToolchainCell(toolchains),
		"kb":        kbMode,
	}
}

// ToolchainCell 工具链维度：`maven:ready` / `maven:install` …
//
// 真实能力表里 `toolchains.<tool>` 是 `{kind, detail, installable}`（**没有 path 字段**）：
// `kind=local|bundled` = 本机就有/项目自带；`kind=install` = 缺但能自动装（免 root）；
// 其它/没探到 = unknown（不猜）。
func ToolchainCell(toolchains map[string]any) string {
	parts := []string{}
	for _, tool := range []string{"maven", "gradle"} {
		raw, ok := toolchains[tool]
		if !ok {
			continue
		}
		// 嵌套值可能是保序对象也可能是普通 map（金标装载给的是前者）→ 统一折成 map 再看。
		spec := asMap(raw)
		if len(spec) == 0 {
			continue
		}
		kind := asString(spec["kind"])
		kind = lower(kind)
		switch {
		case kind == "local" || kind == "bundled" || kind == "tools" || kind == "shim":
			parts = append(parts, tool+":ready")
		case kind == "install":
			installable, has := spec["installable"]
			if !has || truthy(installable) {
				parts = append(parts, tool+":install")
			} else {
				parts = append(parts, tool+":"+kind)
			}
		default:
			label := kind
			if label == "" {
				label = "unknown"
			}
			parts = append(parts, tool+":"+label)
		}
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return joinDun(parts)
}

// MergedCapabilities 多目标能力视图：`ByRemote` 是原始能力表，`Dimensions` 是按维度对齐的矩阵。
type MergedCapabilities struct {
	ByRemote   map[string]map[string]any
	Dimensions map[string]map[string]string
	Errors     map[string]string
}

// NewMergedCapabilities 造一个空视图。
func NewMergedCapabilities() MergedCapabilities {
	return MergedCapabilities{ByRemote: map[string]map[string]any{},
		Dimensions: map[string]map[string]string{}, Errors: map[string]string{}}
}

// Names 参与合并的连接名（排序）。
func (m MergedCapabilities) Names() []string {
	names := make([]string, 0, len(m.ByRemote))
	for name := range m.ByRemote {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Row 某个维度上"每台目标各是什么"（缺的算 `unknown`）。
func (m MergedCapabilities) Row(dimension string) map[string]string {
	out := map[string]string{}
	for _, name := range m.Names() {
		value := "unknown"
		if cell, ok := m.Dimensions[name][dimension]; ok && cell != "" {
			value = cell
		}
		out[name] = value
	}
	return out
}

// ToDict 外部视图（键名与参考实现的 `to_dict()` 一致）。
func (m MergedCapabilities) ToDict() map[string]any {
	names := make([]any, 0, len(m.Names()))
	for _, name := range m.Names() {
		names = append(names, name)
	}
	dimensions := map[string]any{}
	for name, cells := range m.Dimensions {
		row := map[string]any{}
		for key, value := range cells {
			row[key] = value
		}
		dimensions[name] = row
	}
	byRemote := map[string]any{}
	for name, caps := range m.ByRemote {
		byRemote[name] = copyMap(caps)
	}
	errors := map[string]any{}
	for name, message := range m.Errors {
		errors[name] = message
	}
	return map[string]any{"names": names, "dimensions": dimensions,
		"by_remote": byRemote, "errors": errors}
}

// MergeCapabilities 把 `{连接名: 能力表}` 合并成维度视图（值为 nil/缺省 → `unknown`，不猜）。
func MergeCapabilities(sources map[string]map[string]any) MergedCapabilities {
	merged := NewMergedCapabilities()
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		caps := sources[name]
		if len(caps) == 0 {
			merged.Errors[name] = "未取到能力表（连接失败或未探测）"
			// 失败的目标也要在矩阵里占一列（值为 unknown）——否则 UI 会把"连不上"画成"没有这台"
			row := map[string]string{}
			for _, dimension := range Dimensions {
				row[dimension] = "unknown"
			}
			merged.Dimensions[name] = row
			if _, ok := merged.ByRemote[name]; !ok {
				merged.ByRemote[name] = map[string]any{}
			}
			continue
		}
		merged.ByRemote[name] = copyMap(caps)
		merged.Dimensions[name] = CapabilityDimensions(caps)
	}
	return merged
}

// lower 只对 ASCII 做小写（Python 的 `str.lower()` 是 Unicode，但 `kind` 全是 ASCII 词）。
func lower(text string) string {
	out := []rune(text)
	for index, char := range out {
		if char >= 'A' && char <= 'Z' {
			out[index] = char + ('a' - 'A')
		}
	}
	return string(out)
}

// joinDun 用 `、` 连接（参考实现用中文顿号）。
func joinDun(parts []string) string {
	out := ""
	for index, part := range parts {
		if index > 0 {
			out += "、"
		}
		out += part
	}
	return out
}

func sortStrings(items []string) { sort.Strings(items) }
