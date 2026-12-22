package panel_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/panel"
)

func TestParseServeArgsKeepsSourceExplicit(t *testing.T) {
	options, err := panel.ParseServeArgs([]string{
		"--listen", "127.0.0.1:0",
		"--events", "recorded/run.json",
		"--open",
	})
	if err != nil {
		t.Fatal(err)
	}
	if options.Listen != "127.0.0.1:0" || options.Events != "recorded/run.json" || !options.Open {
		t.Fatalf("options = %#v", options)
	}
	if _, err := panel.ParseServeArgs([]string{"--events", "x", "--events", "y"}); err == nil {
		t.Fatal("重复来源应被拒绝")
	}
}

func TestDefaultListenAvoidsReservedPanelPort(t *testing.T) {
	options, err := panel.ParseServeArgs([]string{"--events", "recorded/run.json"})
	if err != nil {
		t.Fatal(err)
	}
	if options.Listen != "127.0.0.1:0" {
		t.Fatalf("默认端口应为系统分配的临时端口，got %q", options.Listen)
	}
}

func TestServeStartsAndStopsOnContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var logs bytes.Buffer
	err := panel.Serve(ctx, panel.ServeOptions{
		Listen: "127.0.0.1:0",
		Events: filepath.Join(t.TempDir(), "missing.json"),
	}, &logs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "panel=LISTENING") ||
		!strings.Contains(logs.String(), "source=error") ||
		!strings.Contains(logs.String(), "events=0") {
		t.Fatalf("服务没有如实报告来源错误: %s", logs.String())
	}
}

func TestUsageDocumentsNoDataInjection(t *testing.T) {
	usage := panel.Usage()
	if !strings.Contains(usage, "--events") || strings.Contains(usage, "events=") {
		t.Fatalf("usage 没明确文件来源: %s", usage)
	}
}
