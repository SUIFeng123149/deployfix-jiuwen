package release_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

func TestDumpActualGoCalls(t *testing.T) {
	dir := os.Getenv("RELEASE_DUMP_DIR")
	if dir == "" {
		t.Skip("未设 RELEASE_DUMP_DIR，跳过（内循环工具）")
	}
	cases, _, err := golden.Load("release")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = expandReleaseCase(cases)
	table := pyjson.NewObject()
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		table.Set(id, maskReleaseResult(runReleaseCase(t, c)))
	}
	text, err := pyjson.Indent(table, "  ")
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "actual_go.json"), []byte(text+"\n"), 0o644); err != nil {
		t.Fatalf("写盘失败：%v", err)
	}
}
