package main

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
