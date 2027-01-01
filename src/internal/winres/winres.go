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
	langNeutral = 0
	// 数据对齐（规范要求资源数据 DWORD 对齐；图标取 8 更保守）。
	resDataAlign = 8
	manifestID   = 1
)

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

func Generate(ico []byte) ([]byte, error) {
	blob, relocs, err := BuildRsrc(ico)
	if err != nil {
		return nil, err
	}
	return COFF(blob, relocs), nil
}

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
		{kind: rtManifest, names: []resName{{id: manifestID, data: ManifestBytes()}}},
	}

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

	binary.LittleEndian.PutUint16(out[0:], 0x8664) // IMAGE_FILE_MACHINE_AMD64
	binary.LittleEndian.PutUint16(out[2:], 1)      // NumberOfSections
	binary.LittleEndian.PutUint32(out[4:], 0)      // TimeDateStamp
	binary.LittleEndian.PutUint32(out[8:], uint32(symbolOffset))
	binary.LittleEndian.PutUint32(out[12:], 2) // NumberOfSymbols
	binary.LittleEndian.PutUint16(out[16:], 0) // SizeOfOptionalHeader
	binary.LittleEndian.PutUint16(out[18:], 0) // Characteristics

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

	copy(out[dataOffset:], blob)

	for index, at := range relocs {
		base := relocOffset + index*relocSize
		binary.LittleEndian.PutUint32(out[base:], uint32(at))
		binary.LittleEndian.PutUint32(out[base+4:], 0) // 段符号 = 符号表第 0 项
		binary.LittleEndian.PutUint16(out[base+8:], 0x0003)
	}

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
	binary.LittleEndian.PutUint32(out[stringOffset:], 4)
	return out
}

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
