package web

import (
	"os"
	"strings"
	"testing"
)

func TestDiagnosticsSelfcheckIsReadOnly(t *testing.T) {
	raw, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatalf("读 web.go 失败：%v", err)
	}
	source := string(raw)
	if !strings.Contains(source, "Config: cfg, AutoFix: false,") {
		t.Error("脱敏诊断包那一档的自检必须是**只读**的（`AutoFix: false`）—— " +
			"否则「一键体检」会改工程文件（自检的 auto_remap_ports 会重写 compose 并留 .bak）")
	}
	if strings.Contains(source, "Config: cfg, AutoFix: true,") {
		t.Error("诊断包那一档不许再出现 `AutoFix: true`")
	}
}
