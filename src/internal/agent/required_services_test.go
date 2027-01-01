package agent_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
)

func TestRequiredServicesKeepsOnlyEvidencedItems(t *testing.T) {
	if got := agent.RequiredServices(nil, nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("零证据时必须回**空切片**（不是 nil、不是猜一条），实际 %v", got)
	}
	items := agent.RequiredServices(
		[]agent.DetectedService{{Kind: "mysql", Port: 3306, Database: "ry-vue", Source: "package.json"}},
		&agent.BackendHint{Host: "localhost", Port: 8080, Source: "vite.config.js",
			Evidence: "const baseUrl = 'http://localhost:8080' // 后端接口"},
		[]agent.CapabilityHint{{Kind: "redis", Port: 6379, Source: "README.md:16",
			Evidence: "缓存监控：对系统的缓存信息查询", Note: "前端带着缓存监控页 ⇒ 后端要缓存"}},
	)
	if len(items) != 3 {
		t.Fatalf("三路证据各一条，应当合成 3 条，实际 %d：%s", len(items), dumpRequired(items))
	}
	for _, raw := range items {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			t.Fatalf("条目必须是对象，实际 %T", raw)
		}
		source, _ := item.Get("source")
		evidence, _ := item.Get("evidence")
		if strings.TrimSpace(toString(source)) == "" || strings.TrimSpace(toString(evidence)) == "" {
			t.Errorf("每条都必须能回溯（source + evidence 非空），实际 %s", pyjson.CanonicalString(item))
		}
	}
}

func TestRequiredServicesPrefersExactEvidenceAndDedupesByKind(t *testing.T) {
	items := agent.RequiredServices(
		[]agent.DetectedService{{Kind: "mysql", Port: 3306, Source: "application.yml"}},
		&agent.BackendHint{Port: 8080, Source: "vite.config.js"},
		[]agent.CapabilityHint{
			{Kind: "mysql", Port: 3306, Source: "README.md:18", Evidence: "连接池监视"},
			{Kind: "redis", Port: 6379, Source: "README.md:16", Evidence: "缓存监控"},
		},
	)
	kinds := make([]string, 0, len(items))
	for _, raw := range items {
		item := raw.(*pyjson.Object)
		kind, _ := item.Get("kind")
		kinds = append(kinds, toString(kind))
	}
	want := []string{"mysql", "backend", "redis"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("保序 + 按 kind 去重后的形状应当是 %v，实际 %v（%s）",
			want, kinds, dumpRequired(items))
	}
	first := items[0].(*pyjson.Object)
	if source, _ := first.Get("source"); toString(source) != "application.yml" {
		t.Errorf("同一 kind 应当留下更精确的那条，实际 source=%v", source)
	}
}

func TestRequiredServicesWithoutPortIsStillReported(t *testing.T) {
	items := agent.RequiredServices(
		[]agent.DetectedService{{Kind: "redis", Port: 0, Source: "requirements.txt"}},
		&agent.BackendHint{Host: "localhost", Port: 0, Source: "vite.config.js"},
		nil,
	)
	if len(items) != 1 {
		t.Fatalf("端口未知的依赖照样要报；没有端口的后端指针不成条目 —— 应当只剩 1 条，实际 %d：%s",
			len(items), dumpRequired(items))
	}
	item := items[0].(*pyjson.Object)
	if _, ok := item.Get("port"); ok {
		t.Errorf("端口未知时**不许**补一个默认端口，实际 %s", pyjson.CanonicalString(item))
	}
}

func TestRequiredServicesEvidenceIsClippedByRunes(t *testing.T) {
	long := strings.Repeat("库", 200)
	items := agent.RequiredServices(nil, nil, []agent.CapabilityHint{
		{Kind: "mysql", Port: 3306, Source: "README.md:18", Evidence: long, Note: "n"},
	})
	if len(items) != 1 {
		t.Fatalf("应当有 1 条，实际 %d", len(items))
	}
	item := items[0].(*pyjson.Object)
	evidence, _ := item.Get("evidence")
	text := toString(evidence)
	if !strings.HasSuffix(text, "…") {
		t.Fatalf("超长证据必须被截断并带省略号，实际 %q", text)
	}
	if len([]rune(strings.TrimSuffix(text, "…"))) != 120 {
		t.Fatalf("截断长度应当是 120 个**码点**，实际 %d", len([]rune(strings.TrimSuffix(text, "…"))))
	}
}

func toString(value any) string {
	text, _ := value.(string)
	return text
}

func dumpRequired(items []any) string {
	parts := make([]string, 0, len(items))
	for _, raw := range items {
		if item, ok := raw.(*pyjson.Object); ok {
			parts = append(parts, pyjson.CanonicalString(item))
			continue
		}
		parts = append(parts, "<非对象>")
	}
	return strings.Join(parts, " | ")
}
