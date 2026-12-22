// Package winres 把 `.ico` 图标包成 **Go 链接器能吃的 `.syso`**（Windows 可执行文件的
// 资源段：`RT_ICON` + `RT_GROUP_ICON`）。
//
// # 为什么要有它（用户 2026-09-23 报的「windows 端的图标不显示」）
//
// 参考实现的客户端/安装器是 PyInstaller 打的，`client_packaging.py` 会带
// `icon=assets/deployfix.ico` ⇒ 产物有图标；Go 侧 `go build` **默认不带任何资源段**
// （实测：已装的 `DeployFix.exe` 的 PE 数据目录第 3 项 `rva/size = 0/0`）⇒ 桌面/开始菜单
// 那些 `.lnk` 里写的 `IconLocation = "<exe>,0"` 取到的是"什么都没有"，资源管理器只能画一个
// 通用图标。快捷键图标、任务栏图标、文件属性里的图标**都取自这一个资源段**。
//
// # 为什么自己造（而不是引 `rsrc` / `go-winres` / `windres`）
//
// 本机与 CI 都**拉不到新依赖**（`go.mod` 只有 `BurntSushi/toml`；模块缓存里没有这些工具，
// 交叉编译链也没有 mingw 的 `windres`）。资源段的格式是公开且稳定的（PE/COFF 规范），
// 而 Go 链接器**本来就支持** `.rsrc` 段（`cmd/link/internal/loadpe`：
// `if sect.Name == ".rsrc" || strings.HasPrefix(sect.Name, ".rsrc$")` ⇒ 收集成资源段并回填
// `IMAGE_DIRECTORY_ENTRY_RESOURCE`）—— 于是"零新依赖 + 可复核"的路就是：**自己写一个
// 生成器，把产物落成 `.syso` 提交进仓库**（`drift` 守卫再钉住它与 `assets/deployfix.ico`
// 一致：改了图标却没重生成 ⇒ 当场红）。
//
// # 布局（两个"必须"都是实测/规范约束，不是审美）
//
//	① **目录项的偏移是"相对资源目录根"**，而 `IMAGE_RESOURCE_DATA_ENTRY.OffsetToData`
//	   是**绝对 RVA**（拿真实 exe 量过：notepad.exe 的目录项是 0x150/0x390 这种小值，
//	   而 DATA_ENTRY 里是 0x550c8 这种 RVA）⇒ 只有后者需要链接期重定位
//	   （`IMAGE_REL_AMD64_ADDR32NB` 指向 `.rsrc` 段符号，addend = 段内偏移）；
//	② 资源数据按 8 字节对齐（规范要求至少 DWORD 对齐）。
package winres

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// 资源类型（Windows 固定值）。
const (
	rtIcon      = 3  // RT_ICON：一张图像的本体
	rtGroupIcon = 14 // RT_GROUP_ICON：图标"目录"（把若干 RT_ICON 组成一个图标）
	rtManifest  = 24 // RT_MANIFEST：应用清单（DPI 感知、兼容性声明都在里面）
	// 语言：0 = 中性（任何语言环境都能命中 —— `FindResource` 在找不到具体语言时会回落到它）。
	langNeutral = 0
	// 数据对齐（规范要求资源数据 DWORD 对齐；图标取 8 更保守）。
	resDataAlign = 8
	// manifestID 是**可执行文件**的应用清单 id（`CREATEPROCESS_MANIFEST_RESOURCE_ID` 恒为 1；
	// 写成别的值 Windows 就当没这段清单 —— DPI 声明会静默失效）。
	manifestID = 1
)

// GroupIconID 是 `RT_GROUP_ICON` 的资源 id。
//
// **导出是有用的**：`LoadImageW(hinstance, <id>, IMAGE_ICON, …)` 那一侧（内嵌 WebView2 窗口的
// `nativewindow.Options.IconID`）必须与这里**同一个数** —— 两边各写一个字面量就会
// "窗口图标变成系统缺省白纸图标"而且没人报错（第十九条轨道第五批换壳时钉住）。
const GroupIconID = 1

// icoDirEntry 是 `.ico` 里的一条目录项（16 字节）。
type icoDirEntry struct {
	width      uint8
	height     uint8
	colorCount uint8
	planes     uint16
	bitCount   uint16
	bytes      uint32
	offset     uint32
}

// Generate 是这一层唯一的生产入口：`.ico` 字节 → `.syso` 字节。
func Generate(ico []byte) ([]byte, error) {
	blob, relocs, err := BuildRsrc(ico)
	if err != nil {
		return nil, err
	}
	return COFF(blob, relocs), nil
}

// ManifestBytes 是写进 `RT_MANIFEST` 的应用清单。
//
// 两段声明，缺一不可：
//
//   - `dpiAware`（2005 命名空间）`true/pm` —— 老系统（Win7/8.1）认这一句；
//   - `dpiAwareness`（2016 命名空间）`permonitorv2,permonitor` —— Win10 1703+ 认这一句，
//     **PerMonitorV2 是我们要的那一档**（窗口跨屏搬动时按目标屏 DPI 重画，而不是位图拉伸）。
//
// 为什么用清单而不是运行时调 `SetProcessDpiAwarenessContext`：清单在**进程启动那一刻**生效，
// 早于任何窗口/控制台创建（用户实测的糊就是"窗口已经创建了才想起来设 DPI"治不了的那种）；
// 而且它跟着 `.syso` 一起进二进制，不依赖任何一处记得调用。
//
// `supportedOS` 里那条 GUID 是 Win10/11（告诉系统"这个程序认识新系统"，否则会走兼容性垫片）。
func ManifestBytes() []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="DeployFix.Client" version="1.0.0.0" processorArchitecture="*"/>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">permonitorv2,permonitor</dpiAwareness>
    </windowsSettings>
  </application>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
</assembly>
`)
}

// BuildRsrc 造资源块本体，并回**需要重定位的 4 字节字段在块内的偏移**。
//
// 返回的 `relocs` 就是"哪些位置写的是绝对 RVA"：目录项里的偏移是相对的（不重定位），
// `IMAGE_RESOURCE_DATA_ENTRY.OffsetToData` 是绝对的（重定位）—— 见包注释 ①。
func BuildRsrc(ico []byte) ([]byte, []int, error) {
	images, err := parseICO(ico)
	if err != nil {
		return nil, nil, err
	}
	if len(images) == 0 {
		return nil, nil, errors.New("winres: .ico 里一张图都没有")
	}

	// 每个类型下面挂的名字（id）与语言：本层只有"中性语言"一条。
	type resName struct {
		id   uint32
		data []byte
	}
	type resType struct {
		kind  uint32
		names []resName
	}
	icons := make([]resName, 0, len(images))
	for index, image := range images {
		icons = append(icons, resName{id: uint32(index + 1), data: image})
	}
	group := groupIconData(ico, images)
	types := []resType{
		{kind: rtIcon, names: icons},
		{kind: rtGroupIcon, names: []resName{{id: GroupIconID, data: group}}},
		// **应用清单**（RT_MANIFEST，id 必须 = 1）：里面声明 **PerMonitorV2 DPI 感知**。
		// 不加这一段会发生什么（用户 2026-09-24 报的「界面内容特别糊，分辨率感觉特别低」）：
		// 进程是 DPI **unaware** ⇒ 在 125% 缩放的屏幕上 Windows 把**整个窗口位图拉伸 1.25×**
		// （实测：屏幕物理 2560x1440、进程看到 2048x1152、窗口 1280x720 被拉成 1600x900）
		// ⇒ 字全是软的。Edge 应用模式那一档没这问题，只因为 `msedge.exe` 自己声明了 DPI 感知。
		{kind: rtManifest, names: []resName{{id: manifestID, data: ManifestBytes()}}},
	}

	// ── 第一遍：算偏移 ────────────────────────────────────────────────────────
	rootDir := 0
	offset := 16 + 8*len(types)
	typeDirs := make([]int, len(types))
	nameDirs := make([][]int, len(types))
	for typeIndex, item := range types {
		typeDirs[typeIndex] = offset
		offset += 16 + 8*len(item.names)
	}
	for typeIndex, item := range types {
		nameDirs[typeIndex] = make([]int, len(item.names))
		for nameIndex := range item.names {
			nameDirs[typeIndex][nameIndex] = offset
			offset += 16 + 8 // 一个名字下面只有一条语言项
		}
	}
	dataEntries := make([][]int, len(types))
	for typeIndex, item := range types {
		dataEntries[typeIndex] = make([]int, len(item.names))
		for nameIndex := range item.names {
			dataEntries[typeIndex][nameIndex] = offset
			offset += 16 // IMAGE_RESOURCE_DATA_ENTRY
		}
	}
	rawOffsets := make([][]int, len(types))
	for typeIndex, item := range types {
		rawOffsets[typeIndex] = make([]int, len(item.names))
		for nameIndex, name := range item.names {
			offset = align(offset, resDataAlign)
			rawOffsets[typeIndex][nameIndex] = offset
			offset += len(name.data)
		}
	}
	// 块尾也要对齐（链接器会按段大小收进 `.rsrc` 段，尾对齐让重定位与数据边界干净）。
	blob := make([]byte, align(offset, resDataAlign))

	// ── 第二遍：写字节 ────────────────────────────────────────────────────────
	putDirectory(blob, rootDir, len(types))
	for typeIndex, item := range types {
		writeDirEntry(blob, rootDir, typeIndex, item.kind, uint32(typeDirs[typeIndex])|0x80000000)
		putDirectory(blob, typeDirs[typeIndex], len(item.names))
		for nameIndex, name := range item.names {
			writeDirEntry(blob, typeDirs[typeIndex], nameIndex, name.id,
				uint32(nameDirs[typeIndex][nameIndex])|0x80000000)
			putDirectory(blob, nameDirs[typeIndex][nameIndex], 1)
			writeDirEntry(blob, nameDirs[typeIndex][nameIndex], 0, langNeutral,
				uint32(dataEntries[typeIndex][nameIndex]))
		}
	}
	relocs := []int{}
	for typeIndex, item := range types {
		for nameIndex, name := range item.names {
			entry := dataEntries[typeIndex][nameIndex]
			// OffsetToData：**绝对 RVA**（链接期用段 VA + 这个段内偏移填上）⇒ 要重定位。
			relocs = append(relocs, entry)
			binary.LittleEndian.PutUint32(blob[entry+0:], uint32(rawOffsets[typeIndex][nameIndex]))
			binary.LittleEndian.PutUint32(blob[entry+4:], uint32(len(name.data)))
			binary.LittleEndian.PutUint32(blob[entry+8:], 0) // CodePage
			binary.LittleEndian.PutUint32(blob[entry+12:], 0)
			copy(blob[rawOffsets[typeIndex][nameIndex]:], name.data)
		}
	}
	return blob, relocs, nil
}

// COFF 把资源块包成一个 COFF 目标文件（`.syso`）：
//
//	[20B 文件头][40B 段头(.rsrc)][资源数据][重定位表][符号表(.rsrc + 辅助记录)][字符串表]
//
// 段特性 = `IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ`（Go 的 PE 加载器按这两个
// 位把它认成 `.rdata` 族的只读数据；段名 `.rsrc` 让它进资源段）。
func COFF(blob []byte, relocs []int) []byte {
	const (
		fileHeaderSize = 20
		sectionSize    = 40
		relocSize      = 10
		symbolSize     = 18
	)
	dataOffset := fileHeaderSize + sectionSize
	relocOffset := dataOffset + len(blob)
	symbolOffset := relocOffset + relocSize*len(relocs)
	stringOffset := symbolOffset + 2*symbolSize
	out := make([]byte, stringOffset+4)

	// ① 文件头
	binary.LittleEndian.PutUint16(out[0:], 0x8664) // IMAGE_FILE_MACHINE_AMD64
	binary.LittleEndian.PutUint16(out[2:], 1)      // NumberOfSections
	binary.LittleEndian.PutUint32(out[4:], 0)      // TimeDateStamp
	binary.LittleEndian.PutUint32(out[8:], uint32(symbolOffset))
	binary.LittleEndian.PutUint32(out[12:], 2) // NumberOfSymbols
	binary.LittleEndian.PutUint16(out[16:], 0) // SizeOfOptionalHeader
	binary.LittleEndian.PutUint16(out[18:], 0) // Characteristics

	// ② 段头
	copy(out[fileHeaderSize:fileHeaderSize+8], ".rsrc\x00\x00\x00")
	binary.LittleEndian.PutUint32(out[fileHeaderSize+8:], uint32(len(blob)))  // VirtualSize
	binary.LittleEndian.PutUint32(out[fileHeaderSize+12:], 0)                 // VirtualAddress
	binary.LittleEndian.PutUint32(out[fileHeaderSize+16:], uint32(len(blob))) // SizeOfRawData
	binary.LittleEndian.PutUint32(out[fileHeaderSize+20:], uint32(dataOffset))
	binary.LittleEndian.PutUint32(out[fileHeaderSize+24:], uint32(relocOffset))
	binary.LittleEndian.PutUint32(out[fileHeaderSize+28:], 0) // PointerToLinenumbers
	binary.LittleEndian.PutUint16(out[fileHeaderSize+32:], uint16(len(relocs)))
	binary.LittleEndian.PutUint16(out[fileHeaderSize+34:], 0)          // NumberOfLinenumbers
	binary.LittleEndian.PutUint32(out[fileHeaderSize+36:], 0x40000040) // CNT_INITIALIZED_DATA|MEM_READ

	// ③ 资源数据
	copy(out[dataOffset:], blob)

	// ④ 重定位表：`IMAGE_REL_AMD64_ADDR32NB`（0x0003）指向段符号（符号 0）。
	//
	// 为什么是 ADDR32NB 而不是 ADDR32：Go 的 PE 加载器把 ADDR32NB 折成 `R_PEIMAGEOFF`
	// （"段内偏移 + 段 VA"），正是资源里要的"镜像相对地址"；ADD32 会要求一个绝对地址。
	for index, at := range relocs {
		base := relocOffset + index*relocSize
		binary.LittleEndian.PutUint32(out[base:], uint32(at))
		binary.LittleEndian.PutUint32(out[base+4:], 0) // 段符号 = 符号表第 0 项
		binary.LittleEndian.PutUint16(out[base+8:], 0x0003)
	}

	// ⑤ 符号表：`.rsrc` 段符号（StorageClass = STATIC，Type = 0，名字以 `.` 开头
	// —— 这三条正是 Go 的 `issect()` 判"这是段符号"的条件）+ 一条辅助段记录。
	copy(out[symbolOffset:symbolOffset+8], ".rsrc\x00\x00\x00")
	binary.LittleEndian.PutUint32(out[symbolOffset+8:], 0)  // Value
	binary.LittleEndian.PutUint16(out[symbolOffset+12:], 1) // SectionNumber
	binary.LittleEndian.PutUint16(out[symbolOffset+14:], 0) // Type
	out[symbolOffset+16] = 3                                // IMAGE_SYM_CLASS_STATIC
	out[symbolOffset+17] = 1                                // NumberOfAuxSymbols
	aux := symbolOffset + symbolSize
	binary.LittleEndian.PutUint32(out[aux+0:], uint32(len(blob))) // Length
	binary.LittleEndian.PutUint16(out[aux+4:], uint16(len(relocs)))
	binary.LittleEndian.PutUint16(out[aux+6:], 0)  // NumberOfLinenumbers
	binary.LittleEndian.PutUint32(out[aux+8:], 0)  // CheckSum
	binary.LittleEndian.PutUint16(out[aux+12:], 1) // Number
	out[aux+14] = 0                                // Selection
	// ⑥ 字符串表（只有长度头 —— 符号名都在 8 字节内联区里）
	binary.LittleEndian.PutUint32(out[stringOffset:], 4)
	return out
}

// parseICO 解析 `.ico`：只做"切开"（不解码像素）—— RT_ICON 里放的就是原始图像字节。
func parseICO(ico []byte) ([][]byte, error) {
	if len(ico) < 6 {
		return nil, errors.New("winres: .ico 太短")
	}
	if reserved := binary.LittleEndian.Uint16(ico[0:]); reserved != 0 {
		return nil, fmt.Errorf("winres: .ico 的 idReserved 不是 0（=%d）", reserved)
	}
	if kind := binary.LittleEndian.Uint16(ico[2:]); kind != 1 {
		return nil, fmt.Errorf("winres: 这不是图标（idType=%d，期望 1）", kind)
	}
	count := int(binary.LittleEndian.Uint16(ico[4:]))
	if count == 0 {
		return nil, errors.New("winres: .ico 里一张图都没有")
	}
	if len(ico) < 6+16*count {
		return nil, errors.New("winres: .ico 目录被截断")
	}
	out := make([][]byte, 0, count)
	for index := 0; index < count; index++ {
		entry := readICODirEntry(ico[6+16*index:])
		end := int(entry.offset) + int(entry.bytes)
		if entry.bytes == 0 || end > len(ico) || int(entry.offset) > len(ico) {
			return nil, fmt.Errorf("winres: 第 %d 张图的区间越界（offset=%d bytes=%d 总长=%d）",
				index, entry.offset, entry.bytes, len(ico))
		}
		image := make([]byte, entry.bytes)
		copy(image, ico[entry.offset:end])
		out = append(out, image)
	}
	return out, nil
}

func readICODirEntry(raw []byte) icoDirEntry {
	return icoDirEntry{
		width:      raw[0],
		height:     raw[1],
		colorCount: raw[2],
		planes:     binary.LittleEndian.Uint16(raw[4:]),
		bitCount:   binary.LittleEndian.Uint16(raw[6:]),
		bytes:      binary.LittleEndian.Uint32(raw[8:]),
		offset:     binary.LittleEndian.Uint32(raw[12:]),
	}
}

// groupIconData 造 `RT_GROUP_ICON` 的数据（`GRPICONDIR` + 每条 14 字节的目录项）。
//
// 目录项里的 `id` 必须与 RT_ICON 那几条的 id 对得上（本层是 1..N，按 `.ico` 里的顺序）。
func groupIconData(ico []byte, images [][]byte) []byte {
	count := len(images)
	out := make([]byte, 6+14*count)
	binary.LittleEndian.PutUint16(out[0:], 0) // idReserved
	binary.LittleEndian.PutUint16(out[2:], 1) // idType = icon
	binary.LittleEndian.PutUint16(out[4:], uint16(count))
	for index := range images {
		entry := readICODirEntry(ico[6+16*index:])
		base := 6 + 14*index
		out[base+0] = entry.width
		out[base+1] = entry.height
		out[base+2] = entry.colorCount
		out[base+3] = 0 // reserved
		binary.LittleEndian.PutUint16(out[base+4:], entry.planes)
		binary.LittleEndian.PutUint16(out[base+6:], entry.bitCount)
		binary.LittleEndian.PutUint32(out[base+8:], uint32(len(images[index])))
		binary.LittleEndian.PutUint16(out[base+12:], uint16(index+1))
	}
	return out
}

// putDirectory 写一个目录头（`IMAGE_RESOURCE_DIRECTORY`）。
func putDirectory(blob []byte, at int, entries int) {
	binary.LittleEndian.PutUint32(blob[at+0:], 0)  // Characteristics
	binary.LittleEndian.PutUint32(blob[at+4:], 0)  // TimeDateStamp
	binary.LittleEndian.PutUint16(blob[at+8:], 0)  // MajorVersion
	binary.LittleEndian.PutUint16(blob[at+10:], 0) // MinorVersion
	binary.LittleEndian.PutUint16(blob[at+12:], 0) // NumberOfNamedEntries
	binary.LittleEndian.PutUint16(blob[at+14:], uint16(entries))
}

// writeDirEntry 写一条目录项（`IMAGE_RESOURCE_DIRECTORY_ENTRY`，8 字节）：
// `nameOrID` + `offset`（高位置 1 = 指向子目录）。
func writeDirEntry(blob []byte, dir int, index int, nameOrID uint32, offset uint32) {
	at := dir + 16 + 8*index
	binary.LittleEndian.PutUint32(blob[at+0:], nameOrID)
	binary.LittleEndian.PutUint32(blob[at+4:], offset)
}

func align(value int, boundary int) int {
	if remainder := value % boundary; remainder != 0 {
		return value + boundary - remainder
	}
	return value
}
