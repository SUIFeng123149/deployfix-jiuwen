package toolchain

import (
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pytext"
)

// 用户级安装（T2）—— `install` / `_sha512` / `_archive_name` / `prepare_user_tool`。
//
// # 这一层是**唯一**会出网、会写盘装东西的地方（用户明令的安全铁律）
//
// 参考实现里 `install()` 直接 `urllib.request.urlopen` 下载、`tarfile`/`zipfile` 真解包、
// `shutil.rmtree` + `rename` 真改盘。Go 侧把这些**每一个**都收在注入点里
// （`Downloader` / `FetchText` / `Extractor` / `WriteFS` / `Chmod` / `StatMode`），
// 生产装配给它们**统一挂一道默认关着的闸门**：
//
//	DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL=1    真出网下载 / 真解包 / 真写盘
//
// 闸门关着时 `Install` 在**进门第一步**就点名闸门返回 —— 不下载、不解包、不写盘，
// 也不返回"已尝试 N 个源"那种**看起来像失败过**的假形状（§10.4 第 72 条的同族：
// "闸门关着"不许伪装成任何一种业务结论）。金标冻的是**闸门开着**时的行为（= 参考实现的行为，
// 下载器/解包器被换成假件）；闸门关着的那条路由单测 + 真机验收的落痕哨兵钉住。

// InstallTimeoutS 是下载超时（`_fetch` 的 `timeout=180`；进金标 constants）。
const InstallTimeoutS = 180

// ChecksumTimeoutS 是取 `.sha512` 侧车的超时（`_fetch_text` 的 `timeout=30`；进金标 constants）。
const ChecksumTimeoutS = 30

// EnvAllowInstall 闸门：真出网下载 / 真解包 / 真写盘装工具链。
const EnvAllowInstall = "DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL"

// ErrInstallGateClosed 是闸门关着时 `Install` 交回的 error（**点名闸门**，且不伪装成源失败）。
var ErrInstallGateClosed = errors.New(
	"工具链自动安装未进行（闸门未开：" + EnvAllowInstall + "=1 —— 这一步真出网下载/解包，" +
		"默认关着是政策（DECISIONS D49/D51），不随网络模式放开；见 docs/go-architecture.md §10.4 第 55 条）")

// ExcMask 是 Python 异常**类名**的掩码记号（docs §10.2：两侧异常体系不同，类名属实现细节，
// 消息正文才是给用户看的）。
//
// 参考实现有三处把 `type(exc).__name__` 拼进用户可见的文案里 ——
// `install` 的"✗ 源失败，换下一个：…"、"…安装失败（已尝试 N 个源）：<url> → …"，
// 以及 `_install_face` 记录的 error。Go 侧一律用这个记号顶上，于是两侧**逐字一致**
// （`testdata/golden/toolchain/regen.py` 用 `mask_exc()` 做同一件事）。
const ExcMask = "<EXC>"

// ExcText 把一条 error 折成参考实现里 `f"{type(exc).__name__}: {exc}"` 的**掩码形态**。
func ExcText(err error) string { return ExcMask + ": " + err.Error() }

// VerifyEnabled 复刻 `verify_enabled(config)`：`bool(cfg.get("verify", True))`。
//
// 只在 `spec.sha512` 为空时才有意义（有内置校验和就不去问侧车）。
func VerifyEnabled(config map[string]any) bool {
	section := sectionOf(config, "toolchain")
	value, ok := section["verify"]
	if !ok {
		return true
	}
	return truthyOf(value)
}

// ArchName 复刻 `_archive_name(url)`：`url.rstrip("/").rsplit("/", 1)[-1] or "archive"`。
//
// 用途：离线目录里**优先按官方归档名**找同名文件（找不到再退回 `*<key>*<ver>*` 通配）。
//
// 注意"没有斜杠"的那种输入（`"a.tgz"`）—— `rsplit` 给的是整串，**不是** `archive`。
func ArchName(url string) string {
	trimmed := strings.TrimRight(url, "/")
	name := trimmed
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		name = trimmed[index+1:]
	}
	if name == "" {
		return "archive"
	}
	return name
}

// SHA512 复刻 `_sha512(path)`：把整个文件喂给 sha512，回**小写十六进制**。
//
// 读面走注入的 `ReadBytes`（= `path.open("rb")` + 分块读；分块粒度是内部实现，
// "打开了哪个文件"进了金标的 `open` 记录）。
func SHA512(deps Deps, path string) (string, error) {
	deps.Require()
	data, err := deps.ReadBytes(path)
	if err != nil {
		return "", err
	}
	sum := sha512.Sum512(data)
	return hex.EncodeToString(sum[:]), nil
}

// InstallOptions 是 `install()` 的四个关键字入参。
type InstallOptions struct {
	// Progress = `progress` 回调（用户可见的进度文案；nil → 什么都不做）。
	Progress func(message string)
	// Downloader = `fetcher`（nil → `deps.Downloader`）。
	Downloader Downloader
	// Timeout = 下载超时秒（0 → `InstallTimeoutS`）。
	Timeout int
	// Version = 装哪个版本（多版本工具如 JDK：`tools/java-17` 与 `tools/java-8` 共存）。
	Version string
	// GateEnv 读安装闸门（nil → `os.Getenv`）。**金标/单测显式传"全开"或"全关"**：
	// 生产默认关着（`os.Getenv` 读不到就是关）。
	GateEnv func(string) string
}

// Install 复刻 `install(spec, config, *, progress, fetcher, timeout, version)`：
// 下载 → 校验 → 解包到 `<tools_dir>/<key>-<ver>`（幂等）。
//
// 步骤与文案**逐条照抄**（用户看得见的东西一个都不许改）：
//
//  1. 已装（`<bin>/<executable>` 存在）→ 直接说"已就绪"并返回；
//  2. 多版本工具要校验 `version` 在 `[<key>.versions]` 里，否则点名支持列表报错；
//  3. `urls_for` 取地址；空 → 报错点名 `services/toolchains.toml`；
//  4. 配了 `[toolchain].offline_dir` → 先按官方归档名、再按 `*<key>*<ver>*` 找本地包，
//     找到就把它**折成 `file://` URI** 插到最前（照抄：URI 不满足 `Path(url).is_file()`，
//     所以后续仍走下载器 —— Python 的 urlopen 认识 `file://`）；
//  5. 逐个源重试：下载 → 校验（内置 sha512 → 否则问 `<url>.sha512` 侧车 → 都没有就跳过并提示）
//     → 解包 → 找可执行文件 → 补可执行位 → 删旧目录 → **原子改名** → 删临时归档；
//  6. 全失败 → 汇总每个源的 `url → <EXC>: <消息>`（用户照着能看出是网络还是校验问题）。
func Install(deps Deps, spec *Spec, config map[string]any, opts InstallOptions) (string, error) {
	deps.Require()
	say := opts.Progress
	if say == nil {
		say = func(string) {}
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = InstallTimeoutS
	}
	gateEnv := opts.GateEnv
	if gateEnv == nil {
		gateEnv = os.Getenv
	}
	if !gateenv.On(gateEnv, EnvAllowInstall) {
		return "", ErrInstallGateClosed
	}
	version := strings.TrimSpace(opts.Version)

	var dest string
	if version != "" && len(spec.VersionURLs) > 0 {
		supported := SupportedVersions(spec)
		if !slices.Contains(supported, version) {
			return "", fmt.Errorf("%s 不支持版本 %s（支持：%s）",
				spec.Title, version, strings.Join(supported, "、"))
		}
		dest = PosixJoin(ToolsDir(deps, config), spec.Key+"-"+version)
	} else {
		dest = InstallDir(deps, spec, config)
	}
	exe := PosixJoin(dest, spec.Bin, spec.Executable)
	if deps.FS.Exists(exe) {
		say(spec.Title + " " + orDefault2(version, spec.Version) + " 已就绪（" + dest + "）")
		return dest, nil
	}

	offline := orEmpty(sectionOf(config, "toolchain")["offline_dir"])
	urls := append([]string{}, URLsFor(deps, spec, version, "")...)
	if len(urls) == 0 {
		return "", fmt.Errorf("%s 没有可下载的 URL（检查 services/toolchains.toml）", spec.Title)
	}
	if offline != "" {
		base := PosixJoin(deps.ExpandUser(offline))
		candidates := []string{PosixJoin(base, ArchName(urls[0]))}
		candidates = append(candidates, deps.WriteFS.Glob(base, "*"+spec.Key+"*"+spec.Version+"*")...)
		for _, candidate := range candidates {
			if deps.FS.IsFile(candidate) {
				uri, err := AsURI(candidate)
				if err != nil {
					return "", err
				}
				urls = append([]string{uri}, urls...)
				break
			}
		}
	}

	download := opts.Downloader
	if download == nil {
		download = deps.Downloader
	}
	parent := posixParent(dest)
	if err := deps.WriteFS.MkdirAll(parent); err != nil {
		return "", err
	}
	tag := version
	if tag == "" {
		tag = spec.Version
	}
	tmpArchive := PosixJoin(parent, "."+spec.Key+"-"+tag+".download")
	tmpDir := PosixJoin(parent, "."+spec.Key+"-"+tag+".unpack")

	failures := []string{}
	for _, url := range urls {
		err := installFrom(deps, spec, config, say, download, timeout, tag, url, tmpArchive, tmpDir, dest)
		if err == nil {
			return dest, nil
		}
		failures = append(failures, url+" → "+ExcText(err))
		say("✗ 源失败，换下一个：" + ExcText(err))
	}
	// 全都失败：清掉临时归档与临时目录，再汇总（顺序与参考实现一致）。
	_ = deps.WriteFS.Remove(tmpArchive)
	_ = deps.WriteFS.RemoveAll(tmpDir)
	return "", fmt.Errorf("%s 安装失败（已尝试 %d 个源）：%s",
		spec.Title, len(urls), strings.Join(failures, "；"))
}

// installFrom 是"一个源"的完整尝试（参考实现 `install` 循环体的忠实翻译）。
func installFrom(deps Deps, spec *Spec, config map[string]any, say func(string),
	download Downloader, timeout int, version, url, tmpArchive, tmpDir, dest string) error {
	say("下载 " + spec.Title + " " + spec.Version + "：" + url)
	// `Path(url).is_file()` —— 注意这里要过一遍 `PurePosixPath` 的词法归一：
	// `https://x/y` 变成 `https:/x/y`（空分量丢掉），于是**永远不成立**，
	// 走下载器那条路。金标 `calls` 里那条 `file: "https:/mirrors…"` 钉的就是它。
	if deps.FS.IsFile(PosixJoin(url)) { // 本地路径（离线包）
		if err := deps.WriteFS.CopyFile(url, tmpArchive); err != nil {
			return err
		}
	} else if err := download(url, tmpArchive, timeout); err != nil {
		return err
	}

	expect := strings.TrimSpace(spec.SHA512)
	if expect == "" && VerifyEnabled(config) {
		text, err := deps.FetchText(url+".sha512", ChecksumTimeoutS)
		fields := strings.Fields(text)
		if err != nil || len(fields) == 0 {
			say("⚠ 无法获取 " + spec.Title + " 的校验和（" + url + ".sha512）——跳过校验")
		} else {
			expect = fields[0]
		}
	}
	if expect != "" {
		actual, err := SHA512(deps, tmpArchive)
		if err != nil {
			return err
		}
		if !strings.EqualFold(actual, expect) {
			return errors.New("校验失败：期望 " + pytext.TruncateRunes(expect, 16) +
				"…，实际 " + pytext.TruncateRunes(actual, 16) + "…")
		}
		say("✔ 校验通过（sha512 " + pytext.TruncateRunes(actual, 12) + "…）")
	}

	_ = deps.WriteFS.RemoveAll(tmpDir)
	if err := deps.WriteFS.MkdirAll(tmpDir); err != nil {
		return err
	}
	// 解压方式按**这一份 URL** 定，不按 spec 定（v0.56.168）：同一个 spec 里 go 是
	// Windows `.zip` + Linux `.tar.gz`，dotnet 一样，Adoptium 的直链连扩展名都没有 ——
	// 一个 `spec.Archive` 表达不了。
	kind := archiveKindFor(spec, version, url)
	extract := func(kind string) error {
		if kind == "zip" {
			return deps.Extractor.ExtractZip(tmpArchive, tmpDir, spec.StripComponents)
		}
		return deps.Extractor.ExtractTar(tmpArchive, tmpDir, spec.StripComponents)
	}
	err := extract(kind)
	var mismatch ErrArchiveMismatch
	if errors.As(err, &mismatch) {
		// 声明 / 后缀都把格式说错了，但文件本身认得出来：按实际类型再解一次。
		// 只在解包器**开文件就发现不对**时发生（条目还没落盘），重试是安全的。
		other := "tar"
		if kind == "zip" {
			other = "zip"
		}
		say("⚠ 归档实际是 " + mismatch.Actual + "，与声明的「" + kind + "」不符 —— 按实际类型再解一次")
		err = extract(other)
	}
	if err != nil {
		return err
	}
	exeTmp := PosixJoin(tmpDir, spec.Bin, spec.Executable)
	if !deps.FS.Exists(exeTmp) {
		// 照抄参考实现的字面量拼接：`bin = ""`（Python embeddable）时这句话是「…未找到 /python」。
		return errors.New("解包后未找到 " + spec.Bin + "/" + spec.Executable)
	}
	mode, _ := deps.StatMode(exeTmp)
	if err := deps.Chmod(exeTmp, mode|0o755); err != nil {
		return err
	}
	_ = deps.WriteFS.RemoveAll(dest)
	if err := deps.WriteFS.Rename(tmpDir, dest); err != nil {
		return err
	}
	_ = deps.WriteFS.Remove(tmpArchive)
	say("✔ 已安装到 " + dest)
	return nil
}

// PrepareUserTool 复刻 `prepare_user_tool(spec, config, *, progress, fetcher, timeout)`：
// 装到用户级目录并让 `mvn` 这个名字可用（PATH 注入即可，无需 shim）。
//
// **`opts.Version` 被忽略**：参考实现的这个函数**没有** `version` 入参（装的是 spec 的默认版本）。
func PrepareUserTool(deps Deps, spec *Spec, config map[string]any, opts InstallOptions) (string, error) {
	opts.Version = ""
	return Install(deps, spec, config, opts)
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// orEmpty 复刻 `str(x or "")`（配置段里的标量）。
func orEmpty(value any) string {
	if !truthyOf(value) {
		return ""
	}
	return pyStr(value)
}

// orDefault2 复刻 `a or b`（两个都是字符串）。
func orDefault2(primary, fallback string) string {
	if primary == "" {
		return fallback
	}
	return primary
}
