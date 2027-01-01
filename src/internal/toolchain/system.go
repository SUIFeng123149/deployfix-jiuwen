package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/winhost"
)

// EnvAllowProbe 闸门：真跑探版本命令（`<tool> -v` / `<tool> --version`）。
const EnvAllowProbe = "DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE"

// ErrProbeGateClosed 是闸门关着时 runner 交回的 error（`ProbeVersion` 把它折成"没探到"）。
var ErrProbeGateClosed = errors.New(
	"工具链版本探测未进行（闸门未开：" + EnvAllowProbe + "=1 —— 这一步真起子进程探版本，" +
		"默认关着是政策（DECISIONS D49/D51），不随网络模式放开；见 docs/go-architecture.md §10.4 第 55 条）")

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Specs   *SpecsState
	GateEnv func(string) string
}

// probeCommand 真 runner（`subprocess.run`）：走 `internal/proc`（子进程唯一入口；
// 容错解码 + 隐藏控制台 + 超时三件事都长在那里）。
var probeCommand = realProbeCommand

func realProbeCommand(argv []string, timeout int) ([]byte, []byte, error) {
	options := proc.Options{}
	if timeout > 0 {
		options.Timeout = time.Duration(timeout) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if result == nil {
		return nil, nil, err
	}
	return []byte(result.Stdout), []byte(result.Stderr), err
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	specs := opts.Specs
	if specs == nil {
		specs = SystemSpecsState()
	}
	winDeps := winhost.System()
	return Deps{
		Which:      shellenv.LookPath,
		FS:         systemFS{},
		WriteFS:    systemWriteFS{},
		ReadBytes:  os.ReadFile,
		ReadText:   realReadText,
		Chmod:      os.Chmod,
		StatMode:   realStatMode,
		Downloader: GatedDownloader(getenv),
		FetchText:  GatedFetchText(getenv),
		Extractor:  GatedExtractor(getenv),
		ExpandUser: config.ExpandUser,
		Platform:   PlatformDeps{System: PythonSystem, Machine: PythonMachine},
		Runner:     GatedRunner(getenv),
		Specs:      specs,
		HostOS:     func() string { return winhost.HostOS(winDeps) },
		CRLF: func(paths []string) []string {
			return winhost.EnableCRLFSafeScripts(winDeps, paths, nil)
		},
		Environ: os.Getenv,
		PathSep: string(os.PathListSeparator),
	}.Require()
}

// systemWriteFS 是"改这台机器"的真实现。
type systemWriteFS struct{}

// MkdirAll 对应 `Path(p).mkdir(parents=True, exist_ok=True)`。
func (systemWriteFS) MkdirAll(path string) error { return os.MkdirAll(path, 0o755) }

// WriteFile 对应 `Path(p).write_text(...)`（模式由调用方给：shim 是 0644 + 单独 chmod）。
func (systemWriteFS) WriteFile(path string, data []byte, mode os.FileMode) error {
	return os.WriteFile(path, data, mode)
}

// RemoveAll 对应 `shutil.rmtree(p, ignore_errors=True)`（调用方忽略返回值）。
func (systemWriteFS) RemoveAll(path string) error { return os.RemoveAll(path) }

// Remove 对应 `Path(p).unlink(missing_ok=True)`（调用方忽略返回值）。
func (systemWriteFS) Remove(path string) error { return os.Remove(path) }

// Rename 对应 `Path(src).rename(dst)`（同一父目录下的原子改名）。
func (systemWriteFS) Rename(oldPath, newPath string) error { return os.Rename(oldPath, newPath) }

// CopyFile 对应 `shutil.copyfile(src, dst)`（离线包走本地路径那条）。
func (systemWriteFS) CopyFile(src, dst string) error {
	source, err := os.Open(src)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(target, source); err != nil {
		target.Close()
		return err
	}
	return target.Close()
}

// Glob 对应 `Path(dir).glob(pattern)`。
func (systemWriteFS) Glob(dir, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return nil
	}
	return matches
}

func (systemWriteFS) ListDir(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, PosixJoin(path, entry.Name()))
	}
	return out
}

// IsDir 对应 `Path(p).is_dir()`。
func (systemWriteFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// realReadText 对应 `Path(p).read_text(encoding="utf-8")`（非法字节走 `errors="replace"`）。
func realReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return decodeUTF8Replace(data), nil
}

// realStatMode 对应 `Path(p).stat().st_mode`。
func realStatMode(path string) (os.FileMode, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return info.Mode(), true
}

type systemExtractor struct{ write WriteFS }

func archiveMagic(head []byte) string {
	if len(head) >= 2 {
		if head[0] == 'P' && head[1] == 'K' {
			return "zip"
		}
		if head[0] == 0x1f && head[1] == 0x8b {
			return "gzip"
		}
	}
	if len(head) >= 6 && head[0] == 0xfd && head[1] == '7' && head[2] == 'z' &&
		head[3] == 'X' && head[4] == 'Z' && head[5] == 0x00 {
		return "xz"
	}
	if len(head) >= 4 && head[0] == 0x28 && head[1] == 0xb5 && head[2] == 0x2f && head[3] == 0xfd {
		return "zstd"
	}
	// 原始 tar：偏移 257 处的 ustar 魔数（老式 v7 tar 没有，就当认不出）。
	if len(head) >= 262 && string(head[257:262]) == "ustar" {
		return "tar"
	}
	return ""
}

// archiveMagicOfFile 是 `archiveMagic` 的"自己开文件"版本（给 zip 那条路判"其实是 tar"）。
func archiveMagicOfFile(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(file, head)
	return archiveMagic(head[:n])
}

// unsupportedCompression 说清"认出来了但解不了"，措辞与 `archiveMagic` 的返回值对得上。
func unsupportedCompression(magic string) error {
	return errors.New("不支持的压缩格式：" + magic + "（本工具链只认 tar / tar.gz / zip）")
}

func (e systemExtractor) ExtractTar(archive, dest string, strip int) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	buffered := bufio.NewReader(file)
	head, _ := buffered.Peek(512)
	magic := archiveMagic(head)
	switch magic {
	case "zip":
		return ErrArchiveMismatch{Actual: "zip"}
	case "xz", "zstd":
		return unsupportedCompression(magic)
	}
	var body io.Reader = buffered
	if magic == "gzip" {
		decompressed, err := gzip.NewReader(buffered)
		if err != nil {
			return err
		}
		defer decompressed.Close()
		body = decompressed
	}
	reader := tar.NewReader(body)
	entries := []ArchiveEntry{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		entries = append(entries, ArchiveEntry{
			Name: header.Name, Data: data, Dir: header.FileInfo().IsDir()})
	}
	return extractPlan(e.write, entries, dest, strip)
}

func (e systemExtractor) ExtractZip(archive, dest string, strip int) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		// 打不开先别急着报错：很可能它根本不是 zip（go / dotnet 的 Linux 包就是 tar.gz），
		// 把「其实是 tar」这个事实交回给 `installFrom` 按实际类型再解一次。
		if magic := archiveMagicOfFile(archive); magic == "gzip" || magic == "tar" {
			return ErrArchiveMismatch{Actual: "tar"}
		}
		return err
	}
	defer reader.Close()
	entries := []ArchiveEntry{}
	for _, item := range reader.File {
		if item.FileInfo().IsDir() {
			entries = append(entries, ArchiveEntry{Name: item.Name, Dir: true})
			continue
		}
		handle, err := item.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(handle)
		handle.Close()
		if err != nil {
			return err
		}
		entries = append(entries, ArchiveEntry{Name: item.Name, Data: data})
	}
	return extractPlan(e.write, entries, dest, strip)
}

// extractPlan 把 `SafePlan` 的裁决落到盘上。
func extractPlan(write WriteFS, entries []ArchiveEntry, dest string, strip int) error {
	plan, err := SafePlan(entries, strip)
	if err != nil {
		return err
	}
	for _, entry := range plan {
		target := PosixJoin(dest, entry.Name)
		if entry.Dir || strings.HasSuffix(entry.Name, "/") {
			if err := write.MkdirAll(target); err != nil {
				return err
			}
			continue
		}
		if err := write.MkdirAll(posixParent(target)); err != nil {
			return err
		}
		if err := write.WriteFile(target, entry.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func GateClosedProbe(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowProbe)
}

func GateClosedInstall(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowInstall)
}

func GatedRunner(getenv func(string) string) Runner {
	return func(argv []string, timeout int) ([]byte, []byte, error) {
		if !gateenv.On(getenv, EnvAllowProbe) {
			return nil, nil, ErrProbeGateClosed
		}
		return probeCommand(argv, timeout)
	}
}

func GatedDownloader(getenv func(string) string) Downloader {
	return func(url, dest string, timeout int) error {
		if !gateenv.On(getenv, EnvAllowInstall) {
			return ErrInstallGateClosed
		}
		return realDownload(url, dest, timeout)
	}
}

// GatedFetchText 生产 `<url>.sha512` 取法：同样是闸门后面的真连接。
func GatedFetchText(getenv func(string) string) FetchText {
	return func(url string, timeout int) (string, error) {
		if !gateenv.On(getenv, EnvAllowInstall) {
			return "", ErrInstallGateClosed
		}
		return realFetchText(url, timeout)
	}
}

func GatedExtractor(getenv func(string) string) Extractor {
	return gatedExtractor{getenv: getenv, real: systemExtractor{write: systemWriteFS{}}}
}

type gatedExtractor struct {
	getenv func(string) string
	real   Extractor
}

func (g gatedExtractor) ExtractTar(archive, dest string, strip int) error {
	if !gateenv.On(g.getenv, EnvAllowInstall) {
		return ErrInstallGateClosed
	}
	return g.real.ExtractTar(archive, dest, strip)
}

func (g gatedExtractor) ExtractZip(archive, dest string, strip int) error {
	if !gateenv.On(g.getenv, EnvAllowInstall) {
		return ErrInstallGateClosed
	}
	return g.real.ExtractZip(archive, dest, strip)
}

func downloadTimeout(timeout int) time.Duration {
	if timeout <= 0 {
		timeout = InstallTimeoutS
	}
	return time.Duration(timeout) * time.Second
}

// realDownload 把一个 URL 落到 `dest`。
func realDownload(url, dest string, timeout int) error {
	if local, ok, err := fileURLPath(url); err != nil {
		return err
	} else if ok {
		return systemWriteFS{}.CopyFile(local, dest)
	}
	client := &http.Client{Timeout: downloadTimeout(timeout)}
	response, err := client.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return errors.New("HTTP " + strconv.Itoa(response.StatusCode) + " " + url)
	}
	target, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(target, response.Body); err != nil {
		target.Close()
		return err
	}
	return target.Close()
}

func realFetchText(url string, timeout int) (string, error) {
	if local, ok, err := fileURLPath(url); err != nil {
		return "", err
	} else if ok {
		data, err := os.ReadFile(local)
		if err != nil {
			return "", err
		}
		return decodeUTF8Replace(truncateBytes(data, 4096)), nil
	}
	client := &http.Client{Timeout: downloadTimeout(timeout)}
	response, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", errors.New("HTTP " + strconv.Itoa(response.StatusCode) + " " + url)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return "", err
	}
	return decodeUTF8Replace(data), nil
}

func fileURLPath(raw string) (string, bool, error) {
	if !strings.HasPrefix(raw, "file://") {
		return "", false, nil
	}
	path := raw[len("file://"):]
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return "", false, err
	}
	return decoded, true, nil
}

func truncateBytes(data []byte, limit int) []byte {
	if len(data) > limit {
		return data[:limit]
	}
	return data
}

// ── 真文件系统 ───────────────────────────────────────────────────────────────

type systemFS struct{}

// IsFile 对应 `Path(p).is_file()`。
func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Exists 对应 `Path(p).exists()`（目录也算存在）。
func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ── 平台事实（`platform.system()` / `platform.machine()`）────────────────────

func PythonSystem() string {
	switch runtime.GOOS {
	case "windows":
		return "Windows"
	case "darwin":
		return "Darwin"
	case "linux":
		return "Linux"
	}
	return strings.ToUpper(runtime.GOOS[:1]) + runtime.GOOS[1:]
}

func PythonMachine() string {
	switch runtime.GOARCH {
	case "amd64":
		if runtime.GOOS == "windows" {
			return "AMD64" // Windows 上 Python 给的是 "AMD64"
		}
		return "x86_64"
	case "386":
		if runtime.GOOS == "windows" {
			return "x86"
		}
		return "i686"
	case "arm64":
		if runtime.GOOS == "linux" {
			return "aarch64"
		}
		return "arm64"
	case "arm":
		return "armv7l"
	}
	return runtime.GOARCH
}
