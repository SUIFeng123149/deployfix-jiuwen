package panel

import (
	"io/fs"
	"strings"
	"testing"
)

func TestPanelFrontendHasNoFixtureOrQueryInjection(t *testing.T) {
	script, err := fs.ReadFile(Assets(), "panel.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(script)
	for _, forbidden := range []string{"URLSearchParams", "__OJ_W_EVENTS__", "fixture"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("panel.js 仍含事件注入入口 %q", forbidden)
		}
	}
	for _, required := range []string{
		`new EventSource(EVENTS_PATH)`,
		`stream.onmessage`,
		`textContent`,
	} {
		if !strings.Contains(body, required) {
			t.Errorf("panel.js 缺真实 SSE 消费: %q", required)
		}
	}
}
