package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

const requiredEvidenceRunes = 120

type DetectedService struct {
	// Kind 依赖类型（`mysql` / `redis` / …，取值域 = `internal/services` 的 `DepKeys`）。
	Kind string
	Port int
	// Database 库名（仅精确项会给；没有就空）。
	Database string
	Source   string
}

type BackendHint struct {
	// Host 后端主机（`localhost` / `127.0.0.1` / …）。
	Host string
	Port int
	// Source 哪个文件写的（`vite.config.js` / `.env.development` …）。
	Source string
	// Evidence 那一行原文（截断）。
	Evidence string
}

type CapabilityHint struct {
	// Kind 中间件类型（`redis` / `mysql` / …）。
	Kind string
	// Port 该类型的默认端口（0 = 未知；由调用方从 `internal/services` 取值，本包不猜）。
	Port   int
	Source string
	// Evidence 那一行原文（截断）。
	Evidence string
	Note     string
}

func RequiredServices(detected []DetectedService, backend *BackendHint, capabilities []CapabilityHint) []any {
	out := make([]any, 0, len(detected)+len(capabilities)+1)
	seen := map[string]bool{}
	add := func(item *pyjson.Object, kind string) {
		if kind == "" || seen[kind] {
			return
		}
		seen[kind] = true
		out = append(out, item)
	}
	for _, item := range detected {
		kind := strings.TrimSpace(item.Kind)
		if kind == "" {
			continue
		}
		fields := []pyjson.Field{pyjson.F("kind", kind)}
		if item.Port > 0 {
			fields = append(fields, pyjson.F("port", item.Port))
		}
		if database := strings.TrimSpace(item.Database); database != "" {
			fields = append(fields, pyjson.F("database", database))
		}
		fields = append(fields,
			pyjson.F("source", strings.TrimSpace(item.Source)),
			pyjson.F("evidence", clipRequiredEvidence("读项目清单/配置探测到 "+kind+"（"+item.Source+"）")),
			pyjson.F("note", "这是**最精确**的一路证据：项目自己的清单或配置里直接写了它。"))
		add(pyjson.NewObjectFrom(fields...), kind)
	}
	if backend != nil && backend.Port > 0 {
		host := strings.TrimSpace(backend.Host)
		if host == "" {
			host = "localhost"
		}
		evidence := strings.TrimSpace(backend.Evidence)
		if evidence == "" {
			evidence = "本项目假定后端在 " + host + ":" + itoa(backend.Port)
		}
		add(pyjson.NewObjectFrom(
			pyjson.F("kind", "backend"),
			pyjson.F("port", backend.Port),
			pyjson.F("source", strings.TrimSpace(backend.Source)),
			pyjson.F("evidence", clipRequiredEvidence(evidence)),
			pyjson.F("note", "**后端的源码不在本仓库里**：它要部署就得先拿到源码"+
				"（地址见「交付范围」段），拿到之后它需要哪些中间件由它自己的配置说了算。"),
		), "backend")
	}
	for _, item := range capabilities {
		kind := strings.TrimSpace(item.Kind)
		if kind == "" {
			continue
		}
		fields := []pyjson.Field{pyjson.F("kind", kind)}
		if item.Port > 0 {
			fields = append(fields, pyjson.F("port", item.Port))
		}
		fields = append(fields,
			pyjson.F("source", strings.TrimSpace(item.Source)),
			pyjson.F("evidence", clipRequiredEvidence(item.Evidence)),
			pyjson.F("note", item.Note))
		add(pyjson.NewObjectFrom(fields...), kind)
	}
	return out
}

func clipRequiredEvidence(text string) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= requiredEvidenceRunes {
		return text
	}
	return string(runes[:requiredEvidenceRunes]) + "…"
}
