package nativewindow_test

// `internal/nativewindow` 的**平台无关判据**（Linux CI 上必须全绿）。
//
// 这一层最容易写错的两件事，各有一条判据：
//   ① **数据目录**：WebView2 的 profile 必须在**数据目录**下（安装根只读/会被更新覆盖）；
//   ② **非 Windows 必须"这一档不存在"**（`ErrUnsupported`）—— 这条正是 Linux CI 能跑
//      "试原生档失败 ⇒ 落回 Edge 档"那条判据的前提（`DECISIONS` D45 约束 4）。
//
// Windows 专有的部分（真起窗口、类图标、尺寸）在 `_scratch/round_shell/` 的真机探针里
// （`SHELL_WV2=PASS` 10/10），也进 `acceptance` 的 Windows 那一趟 —— 单测里**绝不真弹窗**
// （`go-lessons.md` 第 55 条那一族）。

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/nativewindow"
)

func TestDataPathLivesUnderTheDataHome(t *testing.T) {
	home := filepath.Join("C:", "Users", "someone", ".deployfix")
	got := nativewindow.DataPathFor(home)
	if got != filepath.Join(home, "webview2") {
		t.Errorf("WebView2 profile 应当在数据目录下：got %q", got)
	}
	// 空 home 也不能回空串（空串会让 WebView2 写进 exe 旁边 = 安装根）。
	if empty := nativewindow.DataPathFor(""); empty == "" {
		t.Error("空数据目录时也要给一个相对落点，绝不回空串")
	}
}

func TestPhysicalSizeScalesWithDPI(t *testing.T) {
	// 逻辑 1280×720（与 `clientshell.AppWindowWidth/Height` 同一份口径）在各档缩放下的物理像素。
	for _, test := range []struct {
		name  string
		dpi   uint
		wantW int
		wantH int
	}{
		{"100%", 96, 1280, 720},
		{"125%（本机实测的那一档）", 120, 1600, 900},
		{"150%", 144, 1920, 1080},
		{"200%", 192, 2560, 1440},
		{"dpi=0 ⇒ 按基准算", 0, 1280, 720},
	} {
		t.Run(test.name, func(t *testing.T) {
			w, h := nativewindow.PhysicalSize(1280, 720, test.dpi)
			if w != test.wantW || h != test.wantH {
				t.Errorf("PhysicalSize(1280,720,%d) = %dx%d，期望 %dx%d",
					test.dpi, w, h, test.wantW, test.wantH)
			}
			// 16:9 在缩放之后必须保持（用户 2026-09-23 报的"默认比例应该是 16:9"）。
			if h != 0 && w*9 != h*16 {
				t.Errorf("%dx%d 不再是 16:9（缩放把比例改掉了）", w, h)
			}
		})
	}
	// 非法输入不许 panic 也不许回负数（调用方可能给 0）。
	if w, h := nativewindow.PhysicalSize(0, -5, 120); w != 0 || h != 0 {
		t.Errorf("0/负数尺寸应当回 0（不是负数）：%d,%d", w, h)
	}
}

func TestUnsupportedPlatformSaysSo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("这一条判的是非 Windows 的 stub")
	}
	if nativewindow.Supported() {
		t.Error("非 Windows 上 `Supported()` 必须是 false")
	}
	window, err := nativewindow.Start(nativewindow.Options{Title: "x"})
	if !errors.Is(err, nativewindow.ErrUnsupported) {
		t.Fatalf("非 Windows 上 `Start` 必须回 ErrUnsupported（降级链的挂点），实际 %v", err)
	}
	if window != nil {
		t.Error("失败时不许回一个半成品窗口")
	}
	// 日志文案要说清"是平台没有"（而不是"这台机器缺运行时"）—— 两者处置相同但话不同。
	if text := nativewindow.Describe(err); !strings.Contains(text, "只有 Windows") {
		t.Errorf("Describe(err) 没点名原因：%q", text)
	}
	if text := nativewindow.Describe(nativewindow.ErrRuntimeMissing); !strings.Contains(text, "WebView2 Runtime") {
		t.Errorf("Describe(ErrRuntimeMissing) 没点名原因：%q", text)
	}
}
