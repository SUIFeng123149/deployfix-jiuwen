package release

import (
	"os"
	"testing"
)

func TestGzipBytesDump(t *testing.T) {
	target := os.Getenv("GZIP_DUMP")
	if target == "" {
		t.Skip("未设 GZIP_DUMP")
	}
	raw, err := os.ReadFile(os.Getenv("GZIP_INPUT"))
	if err != nil {
		t.Fatalf("读输入失败：%v", err)
	}
	out, err := gzipBytes(raw)
	if err != nil {
		t.Fatalf("压缩失败：%v", err)
	}
	if err := os.WriteFile(target, out, 0o644); err != nil {
		t.Fatalf("写盘失败：%v", err)
	}
	t.Logf("raw=%d bytes → gz=%d bytes", len(raw), len(out))
}
