package web

import (
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

var requiredServicesLandingMarkers = []string{
	"package.json", "pom.xml", "build.gradle", "build.gradle.kts", "go.mod",
	"requirements.txt", "pyproject.toml", "setup.py", "composer.json", "Cargo.toml",
}

func requiredServicesLanded(detectFS intake.DetectFS, root string) bool {
	if detectFS == nil || root == "" {
		return false
	}
	bases := append([]string{root}, subdirPaths(root, intake.LocalSubdirs)...)
	for _, base := range bases {
		for _, marker := range requiredServicesLandingMarkers {
			if detectFS.IsFile(hostpath.Concat(base, marker)) {
				return true
			}
		}
	}
	return false
}

func subdirPaths(root string, names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, hostpath.Concat(root, name))
	}
	return out
}

func CollectRequiredServices(root string, intakeOps intake.Deps, depsOps deps.Deps) []any {
	detected := []agent.DetectedService{}
	for _, item := range deps.ProbeServices(depsOps, root) {
		detected = append(detected, agent.DetectedService{Kind: item.Kind, Port: item.Port,
			Database: item.Database, Source: item.Source})
	}
	backend := backendHintOf(intakeOps, root)
	capabilities := []agent.CapabilityHint{}
	for _, hint := range intakeOps.CapabilityEvidence(root) {
		port := 0
		if row, present := deps.DepKindOf(hint.Kind); present {
			port = row.Port
		}
		capabilities = append(capabilities, agent.CapabilityHint{Kind: hint.Kind, Port: port,
			Source: hint.Source, Evidence: hint.Evidence, Note: hint.Note})
	}
	return agent.RequiredServices(detected, backend, capabilities)
}

func backendHintOf(intakeOps intake.Deps, root string) *agent.BackendHint {
	for _, target := range intakeOps.ProxyTargets(root) {
		if target.Port <= 0 {
			continue
		}
		return &agent.BackendHint{Host: target.Host, Port: target.Port,
			Source: target.Source, Evidence: target.Evidence}
	}
	return nil
}

// requiredServicesObjects 把台账折成 `[]*pyjson.Object`（观察者探针与
// `agent.Context.RequiredServices` 用的是同一份形状）。
func requiredServicesObjects(items []any) []*pyjson.Object {
	out := []*pyjson.Object{}
	for _, item := range items {
		if object, ok := item.(*pyjson.Object); ok {
			out = append(out, object)
		}
	}
	return out
}

func requiredServicesMessage(items []*pyjson.Object) string {
	lines := []string{"（系统）**探测到本工程还需要这些外部服务**（源码就位后重新扫出来的，" +
		itoa(len(items)) + " 项）——"}
	for _, item := range items {
		lines = append(lines, "  "+requiredServiceLine(item))
	}
	lines = append(lines,
		"它们**也是本次交付的一部分**：只起了前端 / 只起了服务、中间件一个都没配，**不算部署完成**。",
		"⚠ `mark_done` 之前请逐条交代下场（起了 / 没起 + 原因）。"+
			"「另需 MySQL」「需另行部署后端」这类说法出现在总结里，就说明**没做完**。")
	return strings.Join(lines, "\n")
}

// requiredServiceLine 把一条台账渲染成一行（与 `llm.prompts` 的 `required_services` 段同形）。
func requiredServiceLine(item *pyjson.Object) string {
	entry := ""
	if kind, present := item.Get("kind"); present {
		entry = pyStrOr(kind)
	}
	if port, present := item.Get("port"); present {
		if text := pyStrOr(port); text != "" && text != "0" {
			entry += "（端口 " + text + "）"
		}
	}
	if database, present := item.Get("database"); present {
		if text := pyStrOr(database); text != "" {
			entry += " 库名: " + text
		}
	}
	if source, present := item.Get("source"); present {
		if text := pyStrOr(source); text != "" {
			entry += " 证据: " + text
		}
	}
	if evidence, present := item.Get("evidence"); present {
		if text := pyStrOr(evidence); text != "" {
			entry += "（" + text + "）"
		}
	}
	return entry
}
