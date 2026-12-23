package win

import (
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

// `win_installer.py` 的**产物面**：winget 三件套清单、微软校验器、引擎分发包定位、
// 以及产出物命名与落点。
//
// **这一层在 Go 版里"不需要"的那几步**（如实登记，见 `notmigrated.go` 的 `NotNeededModules`）：
//
//	find_pyinstaller / render_setup_spec（PyInstaller 的 .spec）/ build_setup 里那次
//	`subprocess.run([pyinstaller, spec, --distpath …])` / onefile 的 `--add-data`
//
// 理由：`DeployFix-Setup.exe` 在 Python 版是 **PyInstaller onefile 把 CPython 解释器 +
// `deployfix` 包 + 产物 zip 一起塞进一个 exe**；Go 版**不需要**这一步 —— `go build`
// 出来的就是原生 exe，"把解释器塞进 exe"这件事**根本不存在**（`go:embed` 只嵌资源）。
// 所以这里**没有**一个"照抄的空壳打包步骤"：留下的只有**产物名与落点**（D18，
// 薄转发 `internal/artifacts`，那是唯一一处定义）。

// winget 清单的口径常量（逐字照 `win_installer.py` 的模块级常量）。
const (
	// PackageIdentifier 是 winget 清单里的包标识。
	PackageIdentifier = "DeployFix.DeployFix"
	// Publisher 是 winget 清单里的发布者。
	Publisher = "DeployFix"
	// License 是清单里的许可证标识。
	License = "MIT"
	// ShortDescription 是清单里的短描述（**中文全角括号是契约**）。
	ShortDescription = "开源项目部署排障与部署托底（妙手）"
	// SetupName 是 PyInstaller 产出的 exe 名（`setup.spec` 里的 `name=`）。
	//
	// **交付物**不叫这个名（那由 `artifacts` 定：`deployfix-setup-windows-x86_64-<版本>.exe`）
	// —— 这个常量只在"中间产物目录里那个 PyInstaller 原始产物"那一层出现，
	// 而 Go 版不需要 PyInstaller，所以它只作为**口径对账**留在常量表里。
	SetupName = "DeployFix-Setup.exe"
	// ManifestVersion 是 winget 清单 schema 版本。
	ManifestVersion = "1.10.0"
	// EntryModule 是 PyInstaller 的入口模块（Go 版不需要，同上：只作口径对账）。
	EntryModule = "deployfix.win_setup"
)

// SetupBuildError 复刻 `win_installer.SetupBuildError`：构建失败（消息可直接展示）。
//
// **文案会原样给用户看**，所以它属于"用户可见文本"那一类常量/契约。
type SetupBuildError struct {
	Msg string
}

func (e *SetupBuildError) Error() string { return e.Msg }

// SetupArtifactPath 是 `DeployFix-Setup.exe` 的**交付物落点**（D18）：
// `<root>/dist/artifacts/deployfix-setup-windows-x86_64-<版本>.exe`。
//
// **薄转发到 `artifacts.ArtifactPath`**（产物命名与落点只有那一处定义）。
// 调用方给 `root`（仓库根）；空串时 `artifacts` 自己按当前工作目录推（与 Python 一致）。
func SetupArtifactPath(version string, platform string, root string) (string, error) {
	return artifacts.ArtifactPath("setup", version, platform, "exe", root)
}

// SetupBuildDir 是**中间产物**目录（D18）：`<root>/dist/build/setup-windows-x86_64/`。
//
// **薄转发到 `artifacts.BuildPath`**。
func SetupBuildDir(platform string, root string) string {
	return artifacts.BuildPath("setup", platform, root)
}

// FindEngineBundle 复刻 `win_installer.find_engine_bundle`：找引擎分发包
// （标准名 `deployfix-engine-<版本>.zip`，**按版本倒序取最新的那个**）。
//
// 搜索顺序（v0.56.44 起）：
//
//  1. 交付物目录里的标准名（`deployfix-engine-*.zip`，同目录或上层）—— 由
//     `FindArtifacts` 给（**薄转发 `internal/artifacts`，本层不自造索引**）；
//  2. 老布局兜底（`dist/engine.zip` / `dist/engine` 目录形态）。
//
// **找不到不是错误**（本地部署/排障用不到它），只是"远程部署首次推送"少了开箱即用的包。
//
// 两个根的顺序是契约：`payload.parent.parent` 先试、再试 `payload.parent.parent.parent`。
func FindEngineBundle(deps Deps, payload string) (string, bool) {
	roots := []string{
		parentOf(parentOf(payload)),
		parentOf(parentOf(parentOf(payload))),
	}
	for _, root := range roots {
		found, err := deps.FindArtifacts("engine", root, "")
		if err == nil && len(found) > 0 {
			return found[0], true
		}
		for _, legacy := range []string{
			joinPath(root, "dist", "engine.zip"),
			joinPath(root, "dist", "engine"),
		} {
			if deps.FS.Exists(legacy) {
				return legacy, true
			}
		}
	}
	return "", false
}

// ── winget 清单（三件套 YAML）────────────────────────────────────────────

// WingetOptions 是 `winget_manifests` 的入参。
type WingetOptions struct {
	// SetupExe 是一键安装器（标准名 exe）。
	SetupExe string
	// Version 是 `PackageVersion`。
	Version string
	// URL 是 `InstallerUrl`（**正式渠道必须 https**；winget 不接受 http 源，
	// 本机验收因此用 `--manifest` + 本地清单）。
	URL string
	// OutDir 是清单输出目录（空 ⇒ `dist/artifacts/winget`）。
	OutDir string
	// Identifier / PublisherName 给默认值时就等于那两条常量。
	Identifier    string
	PublisherName string
	// SHA256 不给就现算（`file_sha256(exe)`）。
	SHA256 string
	// SilentSwitch 是静默开关（默认 `/S`）。
	SilentSwitch string
}

// WingetManifests 复刻 `win_installer.winget_manifests`：生成 winget 三件套 YAML。
//
// **返回 `{种类: 路径}`（保序：version → installer → locale）** —— `main()` 就是按这个
// 顺序打印的。三份 YAML 是**逐字节契约**（`newline="\n"` 写盘），所以金标把三份正文
// 一起冻在 `write_text` 的实参里。
func WingetManifests(deps Deps, opts WingetOptions) (*pyjson.Object, error) {
	identifier := opts.Identifier
	if identifier == "" {
		identifier = PackageIdentifier
	}
	publisher := opts.PublisherName
	if publisher == "" {
		publisher = Publisher
	}
	silentSwitch := opts.SilentSwitch
	if silentSwitch == "" {
		silentSwitch = ARPSilentSwitch
	}
	exe := expandUserFor(deps, opts.SetupExe)
	if !deps.FS.IsFile(exe) {
		return nil, &SetupBuildError{Msg: "安装器不存在：" + exe}
	}
	outDir := opts.OutDir
	if strings.TrimSpace(outDir) == "" {
		outDir = joinPath(artifacts.ArtifactsDirPath(""), "winget")
	}
	out := expandUserFor(deps, outDir)
	if err := deps.FS.MkdirAll(out); err != nil {
		return nil, err
	}
	digest := opts.SHA256
	if digest == "" {
		computed, err := FileSHA256(deps, exe)
		if err != nil {
			return nil, err
		}
		digest = computed
	}

	versionYAML := "# yaml-language-server: $schema=https://aka.ms/winget-manifest.version." +
		ManifestVersion + ".schema.json\n" +
		"# 由 deployfix.win_installer 生成（winget 清单 schema " + ManifestVersion + "）\n" +
		"PackageIdentifier: " + identifier + "\n" +
		"PackageVersion: " + opts.Version + "\n" +
		"DefaultLocale: en-US\n" +
		"ManifestType: version\n" +
		"ManifestVersion: " + ManifestVersion + "\n"

	installerYAML := "# yaml-language-server: $schema=https://aka.ms/winget-manifest.installer." +
		ManifestVersion + ".schema.json\n" +
		"# 由 deployfix.win_installer 生成\n" +
		"PackageIdentifier: " + identifier + "\n" +
		"PackageVersion: " + opts.Version + "\n" +
		"InstallerLocale: en-US\n" +
		"Platform:\n" +
		"  - Windows.Desktop\n" +
		"MinimumOSVersion: 10.0.17763.0\n" +
		"InstallerType: exe\n" +
		"Scope: user\n" +
		"InstallModes:\n" +
		"  - silent\n" +
		"  - silentWithProgress\n" +
		"InstallerSwitches:\n" +
		"  Silent: " + silentSwitch + "\n" +
		"  SilentWithProgress: " + silentSwitch + "\n" +
		"  Upgrade: " + silentSwitch + "\n" +
		"UpgradeBehavior: install\n" +
		"AppsAndFeaturesEntries:\n" +
		"  - DisplayName: " + ARPDisplayName + "\n" +
		"    Publisher: " + publisher + "\n" +
		"    DisplayVersion: " + opts.Version + "\n" +
		"Installers:\n" +
		"  - Architecture: x64\n" +
		"    InstallerUrl: " + opts.URL + "\n" +
		"    InstallerSha256: " + strings.ToUpper(digest) + "\n" +
		"    InstallerSwitches:\n" +
		"      Silent: " + silentSwitch + "\n" +
		"      SilentWithProgress: " + silentSwitch + "\n" +
		"    ProductCode: DeployFix\n" +
		"ManifestType: installer\n" +
		"ManifestVersion: " + ManifestVersion + "\n"

	localeYAML := "# yaml-language-server: $schema=https://aka.ms/winget-manifest.defaultLocale." +
		ManifestVersion + ".schema.json\n" +
		"# 由 deployfix.win_installer 生成\n" +
		"PackageIdentifier: " + identifier + "\n" +
		"PackageVersion: " + opts.Version + "\n" +
		"PackageLocale: en-US\n" +
		"Publisher: " + publisher + "\n" +
		"PublisherUrl: https://github.com/\n" +
		"PublisherSupportUrl: https://github.com/\n" +
		"PackageName: DeployFix\n" +
		"PackageUrl: https://github.com/\n" +
		"License: " + License + "\n" +
		"LicenseUrl: https://opensource.org/licenses/MIT\n" +
		"ShortDescription: " + ShortDescription + "\n" +
		"Description: " + ShortDescription + "。一句话安装到用户目录（免管理员），装完即可双击打开界面。\n" +
		"Tags:\n" +
		"  - deploy\n" +
		"  - devops\n" +
		"  - troubleshooting\n" +
		"ReleaseNotesUrl: https://github.com/\n" +
		"ManifestType: defaultLocale\n" +
		"ManifestVersion: " + ManifestVersion + "\n"

	versionPath := joinPath(out, identifier+".yaml")
	installerPath := joinPath(out, identifier+".installer.yaml")
	localePath := joinPath(out, identifier+".locale.en-US.yaml")
	for _, item := range []struct {
		path string
		text string
	}{
		{versionPath, versionYAML},
		{installerPath, installerYAML},
		{localePath, localeYAML},
	} {
		if err := deps.FS.WriteText(item.path, item.text, "\n"); err != nil {
			return nil, err
		}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("version", versionPath),
		pyjson.F("installer", installerPath),
		pyjson.F("locale", localePath)), nil
}

// ValidateManifest 复刻 `win_installer.validate_manifest`：用**微软自己的校验器**
// 验清单（`winget validate --manifest <dir>`）。
//
// 判定用**退出码 + 输出里没有 warning/error**，不匹配文案：winget 的输出是**本地化**的
// （本机是中文，英文的 `Manifest validation succeeded` 根本不会出现 —— 第一版就是按英文串
// 判的，于是"验证成功"被判成失败）。有 warning 时 winget 会给非 0 退出码，所以退出码够用。
//
// 本机没有 winget（非 Windows）→ `(false, 说明)`，调用方按"没法验"处理，**别当成通过**。
func ValidateManifest(deps Deps, directory string, winget string) (bool, string) {
	name := winget
	if name == "" {
		name = "winget"
	}
	tool := deps.Which(name)
	if tool == "" {
		return false, "本机没有 winget（只有 Windows 才有）—— 没法校验"
	}
	result, err := deps.Run([]string{tool, "validate", "--manifest", directory},
		RunOptions{TimeoutSeconds: 300})
	if err != nil || result == nil {
		return false, ""
	}
	output := strings.TrimSpace(result.Stdout + result.Stderr)
	lower := strings.ToLower(output)
	ok := result.Code == 0 && !strings.Contains(lower, "warning") &&
		!strings.Contains(lower, "error")
	return ok, output
}

// InstallFromManifest 复刻 `win_installer.install_from_manifest`：
// `winget install --manifest <dir>`（本机验收用；正式渠道要 https 的 InstallerUrl）。
//
// **D4**：这一步**代跑**的是 winget 装**我们自己**的包（用户目录、免管理员），
// 不是提权步骤；真正的提权动作（Docker、系统级安装）本层只给命令。
func InstallFromManifest(deps Deps, directory string, winget string, extra []string,
	timeout int) (bool, string) {
	name := winget
	if name == "" {
		name = "winget"
	}
	tool := deps.Which(name)
	if tool == "" {
		return false, "本机没有 winget"
	}
	argv := []string{tool, "install", "--manifest", directory,
		"--accept-package-agreements", "--accept-source-agreements", "--disable-interactivity"}
	argv = append(argv, extra...)
	if timeout == 0 {
		timeout = 900
	}
	result, err := deps.Run(argv, RunOptions{TimeoutSeconds: timeout})
	if err != nil || result == nil {
		return false, ""
	}
	return result.Code == 0, strings.TrimSpace(result.Stdout + result.Stderr)
}

// expandUserFor 复刻 `Path(p).expanduser()`（`~` 用**注入的** home 展开）。
//
// 为什么用注入的 home 而不是 `config.ExpandUser`（那份读本机真 HOME）：展开结果会
// **进契约**（那条 `安装器不存在：<路径>` 的文案、以及清单的落点）—— 与 `internal/install`
// 同一条口径（§10.4 第 123 条）。词法收口在 `internal/hostpath`。
func expandUserFor(deps Deps, path string) string {
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	return hostpath.AsPosix(hostpath.ExpandUser(strings.TrimSpace(path), home))
}
