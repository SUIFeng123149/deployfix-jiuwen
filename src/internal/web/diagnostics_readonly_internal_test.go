package web

// v0.56.71（用户第 4 条 · §5 Q20）：「一键体检」承诺**绝不改文件** —— 这一条钉的是它的落点。
//
// 背景：脱敏诊断包那一档的自检原来写死 `AutoFix: true`，而 `internal/selfcheck/fix.go` 的
// auto_remap_ports 会**重写 compose 并留 `.bak`** ⇒ "拉一份诊断包"这个只读动作其实能改工程文件。
// 「一键体检」走的正是这条只读面，所以这里必须是 `false`（真机判据：工程目录 sha256 前后逐字节相同）。
//
// 反证：把 `Config: cfg, AutoFix: false,` 改回 `true` ⇒ 本文件必红
// （`_scratch/round_p3/p4_falsify_go.sh` 就是那么做的）。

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
