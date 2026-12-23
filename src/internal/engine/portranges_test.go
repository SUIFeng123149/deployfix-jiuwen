package engine_test

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/engine"
)

// netshOutput 是本机真实输出的形状（中文表头 + 右对齐两个整数），
// 单位是**真的**从 `netsh interface ipv4 show excludedportrange protocol=tcp` 抄下来的。
const netshOutput = "已启动端口排除范围\r\n" +
	"\r\n" +
	"----------       -------\r\n" +
	"         8939        9038\r\n" +
	"         9081        9180\r\n" +
	"         9181        9280\r\n" +
	"\r\n"

// TestParseExcludedRangesReadsTheRealShape 认数据行、不认表头（表头随系统语言变）。
func TestParseExcludedRangesReadsTheRealShape(t *testing.T) {
	ranges := engine.ParseExcludedRanges(netshOutput)
	if len(ranges) != 3 {
		t.Fatalf("该认出三段，实际 %d：%v", len(ranges), ranges)
	}
	if ranges[0] != (engine.PortRange{Start: 8939, End: 9038}) {
		t.Errorf("第一段不对：%v", ranges[0])
	}
	if !ranges[0].Covers(8988) || ranges[0].Covers(9039) {
		t.Errorf("Covers 边界不对：%v", ranges[0])
	}
}

// TestParseExcludedRangesIgnoresGarbage 解析不出就回空表 —— 调用方据此退回上一版措辞，
// 不拿空表说「没有任何段被保留」。
func TestParseExcludedRangesIgnoresGarbage(t *testing.T) {
	for _, garbage := range []string{"", "Protocol tcp Port Exclusion Ranges", "1 2 3", "9000", "0 0", "9038 8939"} {
		if got := engine.ParseExcludedRanges(garbage); len(got) != 0 {
			t.Errorf("%q 不该解析出区间，实际 %v", garbage, got)
		}
	}
}

// TestDescribeRangesMergesAdjacent 相邻/重叠的段合并，否则用户会看到一串看不出边界段的数字。
func TestDescribeRangesMergesAdjacent(t *testing.T) {
	got := engine.DescribeRanges([]engine.PortRange{
		{Start: 9181, End: 9280},
		{Start: 9081, End: 9180},
		{Start: 8939, End: 9038},
	}, 4)
	want := "8939-9038、9081-9280"
	if got != want {
		t.Errorf("合并结果应当是 %q，实际 %q", want, got)
	}
	if truncated := engine.DescribeRanges([]engine.PortRange{
		{Start: 1000, End: 1001}, {Start: 2000, End: 2001}, {Start: 3000, End: 3001},
	}, 2); !strings.Contains(truncated, "等 3 段") {
		t.Errorf("截断时要说还剩几段：%q", truncated)
	}
}

// TestSuggestPortOutsideSkipsReservedRanges 候选端口**必须**查过表 —— 硬编码 19188 在别的机器上
// 可能也在保留段里（本机只是恰好不在）。
func TestSuggestPortOutsideSkipsReservedRanges(t *testing.T) {
	port, ok := engine.SuggestPortOutside([]engine.PortRange{{Start: 19000, End: 19500}}, 600)
	if !ok {
		t.Fatal("段外应当能挑出一个")
	}
	if port < 19501 || port > 19599 {
		t.Errorf("该跳过 19000-19500 往后找，实际挑到 %d", port)
	}
	if _, ok := engine.SuggestPortOutside([]engine.PortRange{{Start: 1, End: 65535}}, 100); ok {
		t.Error("整段都被保留时不该假装挑得出来")
	}
}

// TestDeniedMessageListsRangesAndAFreePort 确认版在**读得到区间表**时要把表摊开，
// 并给一个确实在段外的端口；读不到则保持原样（不许多说一句）。
func TestDeniedMessageListsRangesAndAFreePort(t *testing.T) {
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.134",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	system.PortDenied = func(string, int) bool { return true }
	system.PortRanges = func() ([]engine.PortRange, error) {
		return []engine.PortRange{{Start: 8939, End: 9038}}, nil
	}
	_, err := system.PickPort("127.0.0.1", 8988+1000, map[string]any{"home": home})
	if err == nil {
		t.Fatal("闸门关着时不该选出端口")
	}
	message := err.Error()
	for _, want := range []string{"不是有人占用", "系统当前保留的 TCP 段：8939-9038", "--port 19188"} {
		if !strings.Contains(message, want) {
			t.Errorf("报错里缺 %q：\n%s", want, message)
		}
	}
}

// TestDeniedMessageStaysQuietWhenRangesAreUnknown 读不到区间表（命令不存在/非 Windows/出错）时
// **一个字都不许多**：不知道就说不知道，别让用户以为查过。
func TestDeniedMessageStaysQuietWhenRangesAreUnknown(t *testing.T) {
	home := t.TempDir()
	for name, ranges := range map[string]func() ([]engine.PortRange, error){
		"空表":  func() ([]engine.PortRange, error) { return nil, nil },
		"读失败": func() ([]engine.PortRange, error) { return nil, errors.New("netsh: not found") },
	} {
		system := engine.System(engine.SystemOptions{
			Version: "0.56.134",
			GateEnv: func(string) string { return "" },
			AppDir:  func() string { return home },
		})
		system.PortDenied = func(string, int) bool { return true }
		system.PortRanges = ranges
		_, err := system.PickPort("127.0.0.1", 20000, map[string]any{"home": home})
		if err == nil {
			t.Fatalf("%s：闸门关着时不该选出端口", name)
		}
		if strings.Contains(err.Error(), "系统当前保留的 TCP 段") {
			t.Errorf("%s：读不到区间表就不该列段：\n%s", name, err.Error())
		}
	}
}
