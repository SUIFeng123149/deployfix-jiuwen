package win

import "testing"

// `formatMB` 的逐档对账（**包内**测试：这个助手是私有的，不进公开面）。
//
// 复刻的是 f-string 的 `{size / 1048576:.1f}`：把**精确二进制值**按定长一位小数格式化
// （CPython 与 Go 的 `strconv.FormatFloat(…, 'f', 1, 64)` 都做正确舍入、半偶）。
// 期望值逐个来自 **CPython 实算**（`python -c "print(f'{n/1048576:.1f}')"`），不是估的：
//
//	0 → 0.0    7 → 0.0    1048576 → 1.0    1572864 → 1.5
//	11534336 → 11.0   11534337 → 11.0   15728640 → 15.0   1048575 → 1.0
//
// **为什么不能用 `pySizeMB`**（`round(x, 1)` 那个）：`round` 先把值舍到一位小数再 `repr`
// （末尾零会被丢掉：`1.0` → `1.0` 但 `round(1.04,1)` → `1.0` 而 `f"{1.04:.1f}"` → `1.0`，
// 看着一样，可 `round(11.0,1)` → `11.0` 而 `f"{11.0:.1f}"` → `11.0`）——
// 真正的差别在 `%.1f` **保一位小数**（`11.0` 而不是 `11`），而 `str(round(...))` 会丢尾零。
// 这一条属于"用户可见文本"（安装器打给用户看的那一行）。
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
	// 与 `pySizeMB` 的分工：它保的是"一位小数的**文本**"，不是"舍到一位小数的 float"。
	if got := formatMB(11534336); got != "11.0" {
		t.Errorf("`%%.1f` 必须保留尾零（11.0 不是 11）：%s", got)
	}
}
