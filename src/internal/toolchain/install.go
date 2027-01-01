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

const InstallTimeoutS = 180

const ChecksumTimeoutS = 30

// EnvAllowInstall 闸门：真出网下载 / 真解包 / 真写盘装工具链。
const EnvAllowInstall = "DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL"

var ErrInstallGateClosed = errors.New(
	"工具链自动安装未进行（闸门未开：" + EnvAllowInstall + "=1 —— 这一步真出网下载/解包，" +
		"默认关着是政策（DECISIONS D49/D51），不随网络模式放开；见 docs/go-architecture.md §10.4 第 55 条）")

const ExcMask = "<EXC>"

func ExcText(err error) string { return ExcMask + ": " + err.Error() }

func VerifyEnabled(config map[string]any) bool {
	section := sectionOf(config, "toolchain")
	value, ok := section["verify"]
	if !ok {
		return true
	}
	return truthyOf(value)
}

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
	Progress   func(message string)
	Downloader Downloader
	Timeout    int
	// Version = 装哪个版本（多版本工具如 JDK：`tools/java-17` 与 `tools/java-8` 共存）。
	Version string
	GateEnv func(string) string
}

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
	_ = deps.WriteFS.Remove(tmpArchive)
	_ = deps.WriteFS.RemoveAll(tmpDir)
	return "", fmt.Errorf("%s 安装失败（已尝试 %d 个源）：%s",
		spec.Title, len(urls), strings.Join(failures, "；"))
}

func installFrom(deps Deps, spec *Spec, config map[string]any, say func(string),
	download Downloader, timeout int, version, url, tmpArchive, tmpDir, dest string) error {
	say("下载 " + spec.Title + " " + spec.Version + "：" + url)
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

func PrepareUserTool(deps Deps, spec *Spec, config map[string]any, opts InstallOptions) (string, error) {
	opts.Version = ""
	return Install(deps, spec, config, opts)
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func orEmpty(value any) string {
	if !truthyOf(value) {
		return ""
	}
	return pyStr(value)
}

func orDefault2(primary, fallback string) string {
	if primary == "" {
		return fallback
	}
	return primary
}
