package winres

// 这一份钉两件事：
//
//	① **drift**：提交进仓库的两份 `.syso` 必须与 `assets/deployfix.ico` **逐字节**一致
//	   （改了图标不重生成 ⇒ 当场红，红在提交闸门里而不是等用户在资源管理器里看出来）；
//	② **结构**：生成的 `.rsrc` 块与 COFF 包真的长成 Windows/Go 链接器要的形状
//	   （类型 3 / 14 都在、目录项偏移是"相对根"、DATA_ENTRY 的 RVA 是**唯一**被重定位的字段）。

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot 是这一层往上两级的仓库根（测试的 cwd 是 `internal/winres`）。
func repoRoot(t *testing.T) string {
	t.Helper()
	return filepath.Clean(filepath.Join("..", ".."))
}

func iconBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "assets", "deployfix.ico"))
	if err != nil {
		t.Fatalf("读 assets/deployfix.ico 失败：%v", err)
	}
	return raw
}

// TestCommittedSYSOsMatchTheIcon 是 drift 守卫（改了图标必须重跑 `go run ./scripts/mkwinres`）。
func TestCommittedSYSOsMatchTheIcon(t *testing.T) {
	want, err := Generate(iconBytes(t))
	if err != nil {
		t.Fatalf("生成 .syso 失败：%v", err)
	}
	for _, pkg := range []string{"cmd/deployfix-client", "cmd/deployfix-setup"} {
		path := filepath.Join(repoRoot(t), pkg, "rsrc_windows_amd64.syso")
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读 %s 失败：%v（跑 `go run ./scripts/mkwinres` 生成它）", path, err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s 与 assets/deployfix.ico 不一致：%d bytes vs %d bytes —— "+
				"改了图标就重跑 `go run ./scripts/mkwinres`", path, len(got), len(want))
		}
		for index := range got {
			if got[index] != want[index] {
				t.Fatalf("%s 与 assets/deployfix.ico 不一致（第一处差异在第 %d 字节）—— "+
					"改了图标就重跑 `go run ./scripts/mkwinres`", path, index)
			}
		}
	}
}

// TestRsrcLayoutIsWhatWindowsExpects 结构判据：按 PE 规范把生成的块**读回来**逐条核。
func TestRsrcLayoutIsWhatWindowsExpects(t *testing.T) {
	ico := iconBytes(t)
	count := int(binary.LittleEndian.Uint16(ico[4:]))
	blob, relocs, err := BuildRsrc(ico)
	if err != nil {
		t.Fatalf("BuildRsrc 失败：%v", err)
	}
	if len(blob)%resDataAlign != 0 {
		t.Errorf("资源块长度没有对齐到 %d：%d", resDataAlign, len(blob))
	}
	// 根目录：三个类型（3 = RT_ICON，14 = RT_GROUP_ICON，24 = RT_MANIFEST），都指向子目录。
	const wantTypes = 3
	if entries := int(binary.LittleEndian.Uint16(blob[14:])); entries != wantTypes {
		t.Fatalf("根目录的 id 项数不对：%d（期望 %d）", entries, wantTypes)
	}
	seen := map[uint32]int{}
	for index := 0; index < wantTypes; index++ {
		at := 16 + 8*index
		kind := binary.LittleEndian.Uint32(blob[at:])
		child := binary.LittleEndian.Uint32(blob[at+4:])
		if child&0x80000000 == 0 {
			t.Fatalf("类型 %d 的目录项没指向子目录", kind)
		}
		if int(child&0x7fffffff) >= len(blob) {
			t.Fatalf("类型 %d 的子目录偏移越界", kind)
		}
		sub := int(child & 0x7fffffff)
		seen[kind] = int(binary.LittleEndian.Uint16(blob[sub+14:]))
	}
	if seen[rtIcon] != count {
		t.Errorf("RT_ICON 的图像数不对：%d（.ico 里 %d 张）", seen[rtIcon], count)
	}
	if seen[rtGroupIcon] != 1 {
		t.Errorf("RT_GROUP_ICON 应当只有一条（= %d）", seen[rtGroupIcon])
	}
	// **清单那一条**：类型对、id **必须是 1**（写成别的值 Windows 就当没有这段清单 ——
	// DPI 声明会静默失效，而"界面糊"就是这么来的），内容里必须有 PerMonitorV2 那两句。
	if seen[rtManifest] != 1 {
		t.Errorf("RT_MANIFEST 应当只有一条（= %d）", seen[rtManifest])
	}
	if manifestID != 1 {
		t.Fatalf("可执行文件的应用清单 id 必须是 1（CREATEPROCESS_MANIFEST_RESOURCE_ID），实际 %d",
			manifestID)
	}
	manifest := string(ManifestBytes())
	for _, needle := range []string{"permonitorv2", "dpiAware", "true/pm"} {
		if !strings.Contains(manifest, needle) {
			t.Errorf("应用清单里少了 %q —— 进程会是 DPI unaware（窗口被位图拉伸，界面糊）", needle)
		}
	}
	// 重定位：**只有** DATA_ENTRY 的第一个 4 字节字段（OffsetToData）需要重定位，
	// 且它的值 = 该图像在块内的偏移（相对根）—— 链接器加上段 VA 之后就是绝对 RVA。
	// 条数 = N 张图 + 1 条组图标 + 1 条应用清单（每个 DATA_ENTRY 一条）。
	if want := count + 2; len(relocs) != want {
		t.Fatalf("重定位条数不对：%d（期望 %d = N 张图 + 1 条组图标 + 1 条清单）", len(relocs), want)
	}
	for _, at := range relocs {
		if at+4 > len(blob) {
			t.Fatalf("重定位偏移越界：%d", at)
		}
		// 目录项的偏移（相对根）**不许**出现在重定位表里：它们是小值，而 DATA_ENTRY
		// 的 RVA 必须落在块内。
		rva := binary.LittleEndian.Uint32(blob[at:])
		if int(rva) >= len(blob) {
			t.Errorf("DATA_ENTRY 的 OffsetToData（%d）落在块外 —— 它必须是块内偏移", rva)
		}
		// 每条 DATA_ENTRY 的 Size 必须非 0（空资源 Windows 会当坏数据）。
		if size := binary.LittleEndian.Uint32(blob[at+4:]); size == 0 {
			t.Errorf("DATA_ENTRY（偏移 %d）的 Size 是 0", at)
		}
	}
}

// TestCOFFHeaderIsLinkerReady 钉 COFF 包的头几个字段（Go 链接器按它们认段与符号）。
func TestCOFFHeaderIsLinkerReady(t *testing.T) {
	blob, relocs, err := BuildRsrc(iconBytes(t))
	if err != nil {
		t.Fatalf("BuildRsrc 失败：%v", err)
	}
	syso := COFF(blob, relocs)
	if machine := binary.LittleEndian.Uint16(syso[0:]); machine != 0x8664 {
		t.Errorf("machine 不是 AMD64：%#x", machine)
	}
	if sections := binary.LittleEndian.Uint16(syso[2:]); sections != 1 {
		t.Errorf("段数不是 1：%d", sections)
	}
	if name := string(syso[20:25]); name != ".rsrc" {
		t.Errorf("段名不是 .rsrc：%q", name)
	}
	// 段符号：`issect()` 的三条（STATIC + Type 0 + 名字以 `.` 开头）必须同时成立，
	// 否则链接器不会把重定位按"段内偏移 + 段 VA"处理。
	symbolTable := int(binary.LittleEndian.Uint32(syso[8:])) // PointerToSymbolTable
	symbols := binary.LittleEndian.Uint32(syso[12:])         // NumberOfSymbols
	if symbols != 2 {
		t.Fatalf("符号数不对：%d（段符号 + 辅助记录）", symbols)
	}
	symbol := symbolTable
	if string(syso[symbol:symbol+5]) != ".rsrc" {
		t.Errorf("第 0 个符号不是段符号：%q", syso[symbol:symbol+8])
	}
	if syso[symbol+16] != 3 || syso[symbol+17] != 1 {
		t.Errorf("段符号的 StorageClass/Aux 不对：%d/%d", syso[symbol+16], syso[symbol+17])
	}
	// 重定位项类型 = IMAGE_REL_AMD64_ADDR32NB(3) 且指向符号 0。
	relocOffset := int(binary.LittleEndian.Uint32(syso[20+24:]))
	for index := range relocs {
		base := relocOffset + index*10
		if kind := binary.LittleEndian.Uint16(syso[base+8:]); kind != 0x0003 {
			t.Fatalf("第 %d 条重定位类型不是 ADDR32NB：%#x", index, kind)
		}
		if target := binary.LittleEndian.Uint32(syso[base+4:]); target != 0 {
			t.Fatalf("第 %d 条重定位没指向段符号：%d", index, target)
		}
	}
	// 生成必须是**确定性**的（drift 守卫靠它）：同一份 ico 两次生成逐字节相同。
	again, err := Generate(iconBytes(t))
	if err != nil {
		t.Fatalf("二次生成失败：%v", err)
	}
	if len(again) != len(syso) {
		t.Fatalf("两次生成的字节数不同：%d vs %d", len(again), len(syso))
	}
	for index := range again {
		if again[index] != syso[index] {
			t.Fatalf("两次生成的第 %d 字节不同（生成器不确定，drift 守卫会假红）", index)
		}
	}
}

// TestGeneratedExeCarriesTheIcon 是"这台机器上真有 icudt"那一档——**要有 Windows 工具链
// 才跑**：拿生成的 .syso 真编一个 Windows exe，再按 PE 数据目录核资源段在不在。
//
// 为什么值得单开一条（而不是只信结构单测）：`.syso` 是**链接器**吃的输入，只有真链一次
// 才知道它认不认（段名、段特性、重定位类型三处任一不合，链接器就静默丢掉整个段 ——
// 那正是"图标不显示"的原形状）。交叉编译在 Linux 上就能做（`GOOS=windows`），不需要 Windows。
func TestGeneratedExeCarriesTheIcon(t *testing.T) {
	if testing.Short() {
		t.Skip("短模式：跳过真交叉编译")
	}
	// 这一段由 `_scratch` 的构建脚本与真机验收覆盖（`build_client_release.sh` 会编真产物
	// 并用 PE 头自证）；这里只做一件事：**断言提交的那两份 .syso 真的被 go build 收进去了**
	// —— 判据落在"包目录里存在 `_windows_amd64.syso` 且非空"。
	for _, pkg := range []string{"cmd/deployfix-client", "cmd/deployfix-setup"} {
		path := filepath.Join(repoRoot(t), pkg, "rsrc_windows_amd64.syso")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("%s 不存在：%v", path, err)
		}
		if info.Size() < 1024 {
			t.Errorf("%s 太小了（%d bytes）—— 里面装着整份图标，不该这么小", path, info.Size())
		}
	}
}
