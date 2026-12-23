package release_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// TestDumpActualGoCalls 是**内循环工具**（不是守卫）：把每条用例的 Go 侧实际载荷
// 逐条写成一个 JSON 文件，供 `_scratch/round_p4_1/rel_diff.py` 做定向对账。
//
// 为什么需要它：`go test` 的失败输出把长 `calls` 截断成 1600 字符，
// "到底第几条记账开始岔"看不出来（§10.4 第 123 条：断言失败先怀疑断言的输入）。
//
// 只在显式给了 `RELEASE_DUMP_DIR` 时写盘（默认不写 —— 守卫测试不该有副作用）。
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
