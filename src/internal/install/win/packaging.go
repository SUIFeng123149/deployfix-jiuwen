package win

import (
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

const (
	// PackageIdentifier 是 winget 清单里的包标识。
	PackageIdentifier = "DeployFix.DeployFix"
	// Publisher 是 winget 清单里的发布者。
	Publisher = "DeployFix"
	// License 是清单里的许可证标识。
	License          = "MIT"
	ShortDescription = "开源项目部署排障与部署托底（妙手）"
	SetupName        = "DeployFix-Setup.exe"
	// ManifestVersion 是 winget 清单 schema 版本。
	ManifestVersion = "1.10.0"
	EntryModule     = "deployfix.win_setup"
)

type SetupBuildError struct {
	Msg string
}

func (e *SetupBuildError) Error() string { return e.Msg }

func SetupArtifactPath(version string, platform string, root string) (string, error) {
	return artifacts.ArtifactPath("setup", version, platform, "exe", root)
}

func SetupBuildDir(platform string, root string) string {
	return artifacts.BuildPath("setup", platform, root)
}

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
	URL     string
	OutDir  string
	// Identifier / PublisherName 给默认值时就等于那两条常量。
	Identifier    string
	PublisherName string
	// SHA256 不给就现算（`file_sha256(exe)`）。
	SHA256 string
	// SilentSwitch 是静默开关（默认 `/S`）。
	SilentSwitch string
}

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

func expandUserFor(deps Deps, path string) string {
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	return hostpath.AsPosix(hostpath.ExpandUser(strings.TrimSpace(path), home))
}
