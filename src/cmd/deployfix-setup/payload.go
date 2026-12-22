package main

// 内嵌载荷（`go:embed`）—— **"单文件安装器"的那一半**（另一半是 `main.go` 的装配）。
//
// # 打进来的东西
//
//	cmd/deployfix-setup/payload/   ← 这一整个目录被 `go:embed` 打进 exe
//	  deployfix-client-windows-x86_64-<版本>.zip   客户端产物（**安装本体**）
//	  deployfix-engine-<版本>.zip                  引擎分发包（远程部署首次推送用）
//
// 构建时把 zip 拷进 `payload/` 就自动带上（`_scratch/round_batch12/U/build_setup.sh` 的用法）；
// 目录里只有 `README.md` 时编出来的 exe **不含载荷** —— 那是合法的开发产物，但
// `--selftest` 会**响亮**报 `payload.embedded` 这一格（warn），绝不假装装得动。
//
// # 认法照参考实现（那两条判据是踩出来的）
//
// ① 先按**我们的命名**找（`deployfix-client-*.zip` 优先，再退到任意 `*.zip`）；
// ② 再按"里面真有 `DeployFix.exe`"确认（`_looks_like_payload`）。
//
// 参考实现的坑（v0.37.0 真机验收撞出来的）：PyInstaller onefile 解包目录里本来就有它自己的
// `base_library.zip`，按 `*.zip` 排序第一个就是它 —— 拿它去装会得到
// 「`base_library.zip` 里没找到 DeployFix」，报错完全指不到病因（`internal/install/win/payload.go`
// 把这两条判据冻成了金标）。Go 侧同样两条都留着（embed 目录里也可能混进别的 zip）。
//
// # 与参考实现的两处**如实差异**
//
//	① `PayloadDir` 报的是 embed 的目录名 `payload`（参考实现报 PyInstaller 的
//	   `_internal/payload`）—— Go 没有 `_internal/` 这个概念（登记在 docs_section）；
//	② 载荷**不是**摊在 `_MEIPASS` 里，而是"要用的时候摊到临时目录"
//	   （`ExtractEmbeddedFile`；**只在真装那条路上调**，`--selftest`/`--dry-run` 一个字节不写）。

import (
	"archive/zip"
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/setupinstall"
)

//go:embed payload
var payloadFS embed.FS

// payloadDirName 是 embed 的根目录名（`PayloadInfo.PayloadDir` 报的就是它）。
const payloadDirName = "payload"

// PayloadFile 是内嵌目录里的一份文件（`Data` 是它的全部字节 —— 载荷就是几十 MB，
// 但它是"exe 肚子里那一份"，读一次就够）。
type PayloadFile struct {
	Name string
	Size int64
	Data []byte
}

// EmbeddedPayloadFiles 列出内嵌目录里的文件名（排序；诊断用）。
func EmbeddedPayloadFiles() []string {
	names := []string{}
	entries, err := fs.ReadDir(payloadFS, payloadDirName)
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

// FindEmbeddedClient 找**客户端产物**（安装本体）。
//
// 两轮：先 `deployfix-client-*.zip`（我们的命名），再退到任意 `*.zip`；
// 每一轮里按文件名排序、逐个过 `looksLikeClientPayload`（zip 里有 `DeployFix.exe`）。
// 找不到 ⇒ `(nil, false)`（调用方据此回**响亮**的"这个 exe 里没有内嵌安装包"）。
func FindEmbeddedClient() (*PayloadFile, bool) {
	for _, pattern := range []string{"deployfix-client-*.zip", "*.zip"} {
		for _, name := range globSorted(pattern) {
			file, err := readEmbedded(name)
			if err != nil {
				continue
			}
			if looksLikeClientPayload(file.Data) {
				return file, true
			}
		}
	}
	return nil, false
}

// FindEmbeddedEngine 找**引擎分发包**（`deployfix-engine-*.zip` + 老布局兜底名），
// 按版本号倒序取最大的那个（与 `win.BundledEngineZip` 同一条排序键）。
func FindEmbeddedEngine() (*PayloadFile, bool) {
	candidates := []string{}
	for _, name := range globSorted("deployfix-engine-*.zip") {
		candidates = append(candidates, name)
	}
	for _, legacy := range []string{"engine.zip", "deployfix-engine.zip"} {
		if _, err := fs.Stat(payloadFS, path.Join(payloadDirName, legacy)); err == nil {
			candidates = append(candidates, legacy)
		}
	}
	if len(candidates) == 0 {
		return nil, false
	}
	sort.SliceStable(candidates, func(left int, right int) bool {
		leftKey, rightKey := versionKey(candidates[left]), versionKey(candidates[right])
		for index := 0; index < len(leftKey) && index < len(rightKey); index++ {
			if leftKey[index] != rightKey[index] {
				return leftKey[index] < rightKey[index]
			}
		}
		if len(leftKey) != len(rightKey) {
			return len(leftKey) < len(rightKey)
		}
		return candidates[left] < candidates[right]
	})
	file, err := readEmbedded(candidates[len(candidates)-1])
	if err != nil {
		return nil, false
	}
	return file, true
}

// EmbeddedPayloadInfo 是安装计划里的那一格（`--dry-run` 与 `setupinstall.RealOptions.Info`）。
//
// **名字一律填**（哪怕文件不在）：用户/验收看得见"这个 exe 名字上会去找什么"；
// 真实有没有由 `FindEmbeddedClient` 决定（`--selftest` 的 `payload.embedded` 那一格）。
func EmbeddedPayloadInfo(version string) setupinstall.PayloadInfo {
	info := setupinstall.PayloadInfo{
		Version:    version,
		EngineZip:  "deployfix-engine-" + version + ".zip",
		ClientZip:  "deployfix-client-windows-x86_64-" + version + ".zip",
		PayloadDir: payloadDirName,
	}
	if client, ok := FindEmbeddedClient(); ok {
		info.ClientZip = client.Name
	}
	if engine, ok := FindEmbeddedEngine(); ok {
		info.EngineZip = engine.Name
	}
	return info
}

// ExtractEmbeddedFile 把一份内嵌文件摊到目录，返回落地的**真实路径**。
//
// **只有产品路径（真装）才调它**：`--selftest` / `--dry-run` 一个字节都不写
// （它们的判据在"零落痕"上）。落点是安装器自己的临时目录（不是用户的安装位置）。
func ExtractEmbeddedFile(file *PayloadFile, dir string) (string, error) {
	if file == nil {
		return "", fmt.Errorf("没有可摊开的内嵌文件")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("建临时目录失败：%w", err)
	}
	target := filepath.Join(dir, filepath.Base(file.Name))
	if err := os.WriteFile(target, file.Data, 0o644); err != nil {
		return "", fmt.Errorf("摊开内嵌载荷失败：%w", err)
	}
	return target, nil
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// readEmbedded 读内嵌目录里的一份文件。
func readEmbedded(name string) (*PayloadFile, error) {
	data, err := payloadFS.ReadFile(path.Join(payloadDirName, name))
	if err != nil {
		return nil, err
	}
	return &PayloadFile{Name: name, Size: int64(len(data)), Data: data}, nil
}

// globSorted 按 glob 列出内嵌目录里的文件名（排序；glob 坏了就当没匹配）。
func globSorted(pattern string) []string {
	names, err := fs.Glob(payloadFS, path.Join(payloadDirName, pattern))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(names))
	for _, match := range names {
		out = append(out, path.Base(match))
	}
	sort.Strings(out)
	return out
}

// looksLikeClientPayload 复刻 `_looks_like_payload`：zip 里有没有 `DeployFix.exe`。
//
// 任何读包错误都回 `false`（与参考实现吞掉 `zipfile.BadZipFile` 同口径：
// "不是我们的产物"比"读不开"更接近调用方的用法）。
func looksLikeClientPayload(data []byte) bool {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return false
	}
	for _, entry := range reader.File {
		if strings.HasSuffix(entry.Name, "DeployFix.exe") {
			return true
		}
	}
	return false
}

// versionKey 复刻 `win_installer._version_key`：文件名（**stem**）里的数字序列；
// 一个数字都没有 ⇒ `(0,)`（`or (0,)` 那一句）。
var versionDigits = regexp.MustCompile(`\d+`)

func versionKey(name string) []int {
	stem := strings.TrimSuffix(path.Base(name), path.Ext(name))
	found := versionDigits.FindAllString(stem, -1)
	if len(found) == 0 {
		return []int{0}
	}
	out := make([]int, 0, len(found))
	for _, item := range found {
		value, err := strconv.Atoi(item)
		if err != nil {
			value = 0
		}
		out = append(out, value)
	}
	return out
}
