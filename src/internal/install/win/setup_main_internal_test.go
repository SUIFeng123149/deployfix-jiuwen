package win

import "testing"

func TestFormatMBReproducesPythonFixedFormat(t *testing.T) {
	cases := []struct {
		size int64
		want string
	}{
		{0, "0.0"},
		{7, "0.0"},
		{1048575, "1.0"},
		{1048576, "1.0"},
		{1572864, "1.5"},
		{11534336, "11.0"},
		{11534337, "11.0"},
		{15728640, "15.0"},
	}
	for _, item := range cases {
		if got := formatMB(item.size); got != item.want {
			t.Errorf("formatMB(%d)：want %s，got %s", item.size, item.want, got)
		}
	}
	if got := formatMB(11534336); got != "11.0" {
		t.Errorf("`%%.1f` 必须保留尾零（11.0 不是 11）：%s", got)
	}
}
