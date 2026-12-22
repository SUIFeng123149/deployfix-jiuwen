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

// 生产装配 —— 把 `Deps` 的 7 个注入点接上**真实现**。
//
// **为什么单独一层**（§10.4 第 33/43 条）：金标与单测里的注入点**永远是注入的**，于是
// "生产装配漏一处"在它们眼里完全看不见 —— 兜底桩会给出"看着像成功"的假结论
// （缺 `Which` → 恒"没装"、缺 `FS` → 恒"没装过"、缺 `Runner` → 恒"版本未知"），一路到真机才发现。
// 所以：① 装配集中在这一个函数里；② 另有守卫单测 `TestProductionDepsHasEveryInjectionPoint`
// 逐项点名；③ `Require()` 缺哪个 panic 哪个。
//
// # 一条安全闸门（用户明令，违反 = 这一轮白干）
//
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT）：真起子进程做探测这类动作把 DSH Desktop 宿主应用打断过
// 网（§10.4 第 55 条，代价是重启电脑）。所以本层**唯一**会起子进程的那条路（`_probe_version`）
// 挂**显式闸门**，默认关着：
//
//	DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE=1   真跑 `<tool> -v` 之类的探版本命令
//
// 闸门关着时**如实按"没探到版本"上报**（`ProbeVersion` → nil = 参考实现里"探测失败 /
// 输出里认不出"那条**既有**分支），绝不自造"版本未知 = 满足要求"以外的新语义：
// `version_ok` 对空版本本来就是"按满足处理"（宁可放行也不误判），所以 T1 那一步会给出
// 「本机 mvn （版本未知）」（文案里写明了未知），而不是"版本 3.6.3 < 要求 3.8"这种**没探过**的假结论。
//
// `which` / 读文件 / 读表**不挂闸门**：只读机器是允许的，参考实现本来也这么做。

// EnvAllowProbe 闸门：真跑探版本命令（`<tool> -v` / `<tool> --version`）。
const EnvAllowProbe = "DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE"

// ErrProbeGateClosed 是闸门关着时 runner 交回的 error（`ProbeVersion` 把它折成"没探到"）。
var ErrProbeGateClosed = errors.New(
	"工具链版本探测未进行（闸门未开：" + EnvAllowProbe + "=1 —— 这一步真起子进程探版本，" +
		"默认关着是政策（DECISIONS D49/D51），不随网络模式放开；见 docs/go-architecture.md §10.4 第 55 条）")

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Specs 工具链表缓存（`_SPECS`）；nil → **进程级那一份** `SystemSpecsState()`。
	//
	// 显式可注入的理由与参考实现的 `_SPECS` 一样：它是"表只读一次"的缓存，
	// 而"读了几次"是契约（金标 `specs_lazy_twice_reads_once`）；验收程序也用它注入合成表。
	Specs *SpecsState
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// ── 生产装配的"探测原语"接缝 ─────────────────────────────────────────────────
//
// 默认就是**真实现**；单测替换它只为证明一件事：**闸门关着时一次都不跑**
// （真起子进程只要跑一次就能看出来，不替换就没法在单测里把"没跑"与"跑了但失败"分开）。
// 与 regen 侧"换模块级名字"的做法同源（§10.4 第 71 条）。

// probeCommand 真 runner（`subprocess.run`）：走 `internal/proc`（子进程唯一入口；
// 容错解码 + 隐藏控制台 + 超时三件事都长在那里）。
var probeCommand = realProbeCommand

// realProbeCommand 跑一条探版本命令，返回**原始字节**（解码是 `ProbeVersion` 的事）。
//
// 与参考实现的一处**登记在案的差异**：`proc.RunText` 交回的是**已经解码**的文本
// （多编码兜底：UTF-8 → GBK → …），这里再按 UTF-8 变成字节；参考实现拿到的是子进程的原始字节、
// 只按 `utf-8/replace` 解一次。探版本输出基本是 ASCII，两侧结论一致；差异只在"探版本输出含
// 非 UTF-8 字节"时出现（真机上是中文 Windows 的 GBK 输出）。
func realProbeCommand(argv []string, timeout int) ([]byte, []byte, error) {
	options := proc.Options{}
	if timeout > 0 {
		options.Timeout = time.Duration(timeout) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if result == nil {
		return nil, nil, err
	}
	// 非零退出**不是** error（参考实现的 `check=False`）：注释里那条"起不来/超时"才算。
	return []byte(result.Stdout), []byte(result.Stderr), err
}

// System 是**生产用**的 `Deps`（对应上面列的那些注入点）。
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

// ── 生产装配的"写盘 / 解包"实现 ───────────────────────────────────────────────
//
// 与读侧分开（见 `WriteFS` 的注释）。**全部挂在安装闸门后面**（`Gated*`），
// 闸门关着时连 `os.Open` 都不会发生。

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

// ListDir 对应 `Path(dir).iterdir()`（返回**完整路径**，顺序按目录读到的次序）。
//
// **用本层统一的 POSIX 词法拼**（`PosixJoin`，不是 `filepath.Join`）：这个结果会喂给
// `pytext.PathName`（= `PurePosixPath.name`，**只按 `/` 切**）去认 `java-17` / `node-20` 这类
// 版本目录。Windows 上 `filepath.Join` 给的是反斜杠形式 → `name` 变成整串 → **版本化安装
// 一个都找不到**（真机验收 7.6c 抓到的正是这一处：`JAVA_HOME` 整个不见了）。
// 参考实现在 Windows 上用 `WindowsPath.iterdir()`，`child.name` 本来就是"最后一段"。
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

// systemExtractor 是解包的真实现：读归档条目 → `SafePlan` 裁决 → 落盘。
//
// **登记在案的差异**：参考实现是"边判边解"（`tar.extract(member, dest)` 逐条落盘），
// 这里先读完整份条目再统一落盘。差别只在"中途遇到非法路径"时：
// 参考实现已经把前面的条目写进了临时目录，而这里一条都不写 —— 临时目录随后整个被丢弃，
// 用户与后续行为都看不到差别。另一处：条目内容进内存（JDK 那种 200MB 的归档会占内存），
// 参考实现是流式的。
type systemExtractor struct{ write WriteFS }

// archiveMagic 认文件头（zip / gzip / xz / zstd / 原始 tar，认不出 → 空串）。
//
// 为什么要认 xz / zstd：node 的 Linux 包与 rust 的 tar.xz 都是这种形态，我们没有对应的
// 解压器 —— 认出来才能说清「不支持的压缩格式：xz」，而不是把 `archive/tar: invalid tar
// header` 原样丢给用户（v0.56.168）。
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
	// 先看文件头：`.tar.gz` 不能直接喂 `tar.NewReader`（会报 `invalid tar header`），
	// 而同一个 spec 的 URL 在不同平台回的格式还可能不同 —— 判据只能是文件本身。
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

// GateClosedProbe 如实回答"探版本闸门是不是关着"（真机验收用它说明结论来源）。
func GateClosedProbe(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowProbe)
}

// GateClosedInstall 如实回答"安装闸门是不是关着"（真机验收用它说明结论来源）。
func GateClosedInstall(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowInstall)
}

// GatedRunner 生产 runner：闸门关着时**一个子进程都不起**，如实回 ErrProbeGateClosed。
func GatedRunner(getenv func(string) string) Runner {
	return func(argv []string, timeout int) ([]byte, []byte, error) {
		if !gateenv.On(getenv, EnvAllowProbe) {
			return nil, nil, ErrProbeGateClosed
		}
		return probeCommand(argv, timeout)
	}
}

// GatedDownloader 生产下载器：闸门关着时**一次连接都不发**。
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

// GatedExtractor 生产解包器：闸门关着时**一个字节都不落盘**。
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

// ── 真下载 / 真取侧车（**只在闸门开着时才可能被调到**）────────────────────────
//
// 两条通道：`http(s)://` 走 `net/http`；`file://` 直接读本地文件 —— 后者不是"顺手加的"：
// `install` 的离线目录分支把本地包折成 `file://` URI 之后再交给下载器
// （参考实现靠 Python 的 urlopen 认识 file://，这里必须等价，否则离线安装会静默失效）。

// downloadTimeout 把秒折成 context 用的 Duration（<=0 → 默认 180s）。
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

// realFetchText 取一小段文本（`<url>.sha512` 侧车；参考实现只读 4096 字节）。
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

// fileURLPath 认出 `file://` 并把百分号转义解回来（不是 file:// → ok=false）。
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

// systemFS 是"读这台机器"的真实现（只用到两种问法，见 `FS` 的注释）。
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

// PythonSystem 对应 `platform.system()`（"Linux" / "Windows" / "Darwin"）。
//
// 它是"Python 口径的宿主平台"，与 `runtime.GOOS` 不是同一个值 —— 所以既留给本包的
// `PlatformDeps`，也给 `internal/capabilities` 的 `Host.Platform` 用（那边原来有一份**同样的**
// 私有实现，两份会各自漂移，故合并到这一处）。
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

// PythonMachine 对应 `platform.machine()`（口径按 Python 在各平台上的实际输出对齐）。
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
