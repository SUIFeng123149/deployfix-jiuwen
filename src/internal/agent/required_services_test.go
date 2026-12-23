package agent_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
)

// TestRequiredServicesKeepsOnlyEvidencedItems 钉住「认不出就不猜」这条纪律：
//
//	① 三路证据一条都没有 ⇒ **空切片**（不是 nil、更不是一个硬编的 mysql）；
//	② 每一条都带 `source` + `evidence`（说不出"我是从哪儿看出来的"的条目就是假警报）。
//
// 这条是 P0-① 的反面判据：零证据的项目（静态站 / 纯 HTML）必须一条都不出。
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

// TestRequiredServicesPrefersExactEvidenceAndDedupesByKind 钉住两条合成语义：
//
//	① **保序**：依赖探测（精确）在前，后端指针次之，能力页最后；
//	② **按 kind 去重**：依赖探测已经探到 mysql 时，能力页那条更弱的 mysql 不再出现
//	   （它已经被更精确的证据覆盖了，再列一遍就是噪声）。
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
	// 判别性：能力页那条 mysql 被丢掉后，留下的那条必须是**精确**那一路的（source=application.yml）。
	first := items[0].(*pyjson.Object)
	if source, _ := first.Get("source"); toString(source) != "application.yml" {
		t.Errorf("同一 kind 应当留下更精确的那条，实际 source=%v", source)
	}
}

// TestRequiredServicesWithoutPortIsStillReported 端口未知（0）时**照样**报这条，
// 只是不写 `port` 键 —— 不补默认值（补默认值就是猜）。后端指针没有端口 ⇒ 不成条目
// （一条"后端在哪"的猜测没有可行动的落点）。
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

// TestRequiredServicesEvidenceIsClippedByRunes 证据原文按**码点**截断
// （README 的证据行是中文，按字节切会切碎最后一个字）。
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
