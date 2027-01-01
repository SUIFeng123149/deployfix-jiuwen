package linux

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type TreeEntry struct {
	Target string
	Source string // 空串 = 内容是 Text
	Text   string
	Mode   int
}

// Tree 是保序的条目表。
type Tree []TreeEntry

type DebResult struct {
	Path      string
	Version   string
	Arch      string
	Files     int
	PayloadMB float64
	DebMB     float64
	Steps     []string
}

func (r *DebResult) ToDict(d Deps) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("package", PackageName),
		pyjson.F("path", r.Path),
		pyjson.F("version", r.Version),
		pyjson.F("arch", r.Arch),
		pyjson.F("files", r.Files),
		pyjson.F("payload_mb", pyRound(r.PayloadMB, 1)),
		pyjson.F("deb_mb", pyRound(r.DebMB, 1)),
		pyjson.F("ok", r.OK(d)),
	)
}

func (r *DebResult) OK(d Deps) bool { return d.FS.IsFile(r.Path) && r.Files > 0 }

func (d Deps) DebArch(machine string) string {
	mach := machine
	if mach == "" {
		mach = d.Platform.Machine()
	}
	mach = strings.ToLower(mach)
	if mapped, ok := debArchAliases[mach]; ok {
		return mapped
	}
	return mach
}

// DebVersion 是包版本号（Debian 不允许某些字符；`0.32.0` 本来合规，这里只做兜底清理）。
func (d Deps) DebVersion(version string) string {
	text := strings.TrimSpace(version)
	if text == "" {
		text = "0.0.0"
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "_", "-"), " ", "")
}

// Controller 是生成 `DEBIAN/control` 的输入。
type Controller struct {
	Version     string
	Arch        string
	InstalledKB int
	Maintainer  string
	Description string
}

func (d Deps) ControlText(opts Controller) string {
	desc := opts.Description
	if desc == "" {
		desc = DefaultDescription
	}
	lines := pySplitLines(desc)
	installed := opts.InstalledKB
	if installed < 0 {
		installed = 0
	}
	out := []string{
		"Package: " + PackageName,
		"Version: " + d.DebVersion(opts.Version),
		"Section: utils",
		"Priority: optional",
		"Architecture: " + opts.Arch,
		"Maintainer: " + opts.Maintainer,
		"Installed-Size: " + strconv.Itoa(installed),
		// 依赖刻意留空：产物自带 CPython 与全部 Python 依赖
		"Depends:",
		"Suggests: " + Suggests,
	}
	if len(lines) == 0 {
		out = append(out, "Description: ")
	} else {
		out = append(out, "Description: "+lines[0])
		for _, line := range lines[1:] {
			out = append(out, " "+line)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// LauncherText 是 `/usr/bin/deployfix`：薄包装（参数原样转发；退出码透传）。
func LauncherText() string {
	return "#!/bin/sh\n" +
		"# DeployFix 启动器（由 deployfix.linux_package 生成）\n" +
		"exec \"" + PayloadDir + "/" + ExeName + "\" \"$@\"\n"
}

// DesktopText 是桌面入口（`/usr/share/applications/deployfix.desktop`）：双击即开界面。
func DesktopText(version string) string {
	tail := "X-DeployFix-Package=deb"
	if version != "" {
		tail = "X-DeployFix-Version=" + version
	}
	return strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=妙手（DeployFix）",
		"Name[en]=DeployFix",
		"Comment=开源项目部署排障与部署托底",
		"Exec=" + LauncherName,
		"Terminal=false",
		"Categories=Development;Utility;",
		"Keywords=deploy;docker;devops;部署;排障;",
		tail,
		"",
	}, "\n")
}

func ReadmeText(version string) string {
	return "DeployFix（妙手）v" + version + " —— 系统级安装（.deb）\n" +
		strings.Repeat("=", 48) + "\n" +
		"\n" +
		"程序位置：" + PayloadDir + "/\n" +
		"命令行：  " + LauncherName + "（即 " + BinDir + "/" + LauncherName + "）\n" +
		"桌面入口：" + DesktopDir + "/" + PackageName + ".desktop（应用菜单里搜「妙手」）\n" +
		"数据目录：~/.deployfix（配置/会话/知识库，**每用户各自一份**；卸载不动它）\n" +
		"\n" +
		"用法\n" +
		strings.Repeat("-", 4) + "\n" +
		LauncherName + "                 # 起引擎 + 打开界面\n" +
		LauncherName + " up <项目目录>    # 部署托底：预检 → 部署 → 验证运行\n" +
		LauncherName + " doctor          # LLM 连通性体检\n" +
		LauncherName + " --help          # 全部命令\n" +
		"\n" +
		"可选件（本包刻意**不自动安装**）\n" +
		strings.Repeat("-", 32) + "\n" +
		"- 原生窗口需要 GTK 的 Python 绑定：apt install " + Suggests + "\n" +
		"  （没装也能用：界面退到系统浏览器 / 打印地址）\n" +
		"- 容器化部署需要容器后端：自行按发行版安装 docker 或 podman（本项目不代装，理由见 ADR-3）\n" +
		"\n" +
		"卸载\n" +
		strings.Repeat("-", 4) + "\n" +
		"sudo apt remove " + PackageName + "     # 只删程序与桌面入口\n" +
		"（数据目录 ~/.deployfix 需要你自己删）\n"
}

func pySplitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

func (d Deps) StagingTree(artifactDir string, opts StagingOptions) (Tree, error) {
	artifact := artifactDir
	exe := hostpath.Join(artifact, ExeName)
	if !d.FS.IsFile(exe) {
		return nil, packageErrorf("%s 里没有 %s：这不像 client_packaging 的产物", artifact, ExeName)
	}
	installedKB := 0
	if opts.InstalledKB != nil {
		installedKB = *opts.InstalledKB
	} else {
		total := int64(0)
		files, err := d.IterFiles(artifact)
		if err != nil {
			return nil, err
		}
		for _, item := range files {
			stat, err := d.FS.Stat(item)
			if err != nil {
				return nil, err
			}
			total += stat.Size
		}
		installedKB = int((total + 1023) / 1024) // KiB，向上取整（0 不是合法的 Installed-Size）
	}
	maintainer := opts.Maintainer
	if maintainer == "" {
		maintainer = DefaultMaintainer
	}
	return Tree{
		{Target: PayloadDir, Source: artifact},
		{Target: BinDir + "/" + LauncherName, Text: LauncherText(), Mode: LauncherMode},
		{Target: DesktopDir + "/" + PackageName + ".desktop", Text: DesktopText(opts.Version)},
		{Target: DocDir + "/README.txt", Text: ReadmeText(opts.Version)},
		{Target: "DEBIAN/control", Text: d.ControlText(Controller{
			Version: opts.Version, Arch: opts.Arch, InstalledKB: installedKB,
			Maintainer: maintainer,
		})},
	}, nil
}

// StagingOptions 是 `staging_tree(...)` 的可选参数。
type StagingOptions struct {
	Version     string
	Arch        string
	InstalledKB *int
	Maintainer  string
}

func (d Deps) Populate(staging string, tree Tree) (int, error) {
	files := 0
	for _, entry := range tree {
		dest := joinPath(staging, strings.TrimLeft(entry.Target, "/"))
		if entry.Source != "" {
			src := entry.Source
			if d.FS.IsFile(src) {
				if err := d.FS.MkdirAll(hostpath.Parent(dest)); err != nil {
					return files, err
				}
				if err := d.Shutil.Copy2(src, dest); err != nil {
					return files, err
				}
				files++
				continue
			}
			if err := d.FS.MkdirAll(dest); err != nil {
				return files, err
			}
			items := d.FS.Rglob(src, "*")
			sort.Strings(items)
			for _, item := range items {
				rel := relativeTo(item, src)
				out := joinPath(dest, rel)
				if d.FS.IsDir(item) {
					if err := d.FS.MkdirAll(out); err != nil {
						return files, err
					}
					continue
				}
				if err := d.FS.MkdirAll(hostpath.Parent(out)); err != nil {
					return files, err
				}
				if err := d.Shutil.Copy2(item, out); err != nil {
					return files, err
				}
				files++
			}
			continue
		}
		if err := d.FS.MkdirAll(hostpath.Parent(dest)); err != nil {
			return files, err
		}
		if err := d.FS.WriteText(dest, entry.Text, "\n"); err != nil {
			return files, err
		}
		if entry.Mode != 0 {
			if err := d.FS.Chmod(dest, entry.Mode); err != nil {
				return files, err
			}
		}
		files++
	}
	return files, nil
}

func (d Deps) ArtifactVersion(artifactDir string, timeout int) (string, error) {
	artifact := d.FS.ExpandUser(artifactDir)
	for _, candidate := range []string{
		joinPath(artifact, "client-bundle.json"),
		joinPath(artifact, "bundle.json"),
		joinPath(artifact, "_internal", "client-bundle.json"),
		joinPath(artifact, "_internal", "bundle.json"),
	} {
		if !d.FS.IsFile(candidate) {
			continue
		}
		text, err := d.FS.ReadText(candidate)
		if err != nil {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(text), &payload); err != nil {
			continue
		}
		found, _ := payload["version"].(string)
		if found != "" {
			return d.DebVersion(found), nil
		}
	}
	exe := joinPath(artifact, ExeName)
	if !d.FS.IsFile(exe) {
		return "", nil
	}
	argv := []string{exe, "version"}
	seconds := timeout
	result, err := d.Run(argv, RunOptions{TimeoutSeconds: &seconds})
	if err != nil {
		return "", err
	}
	matches := versionPattern.FindAllString(result.Stdout+result.Stderr, -1)
	if len(matches) == 0 {
		return "", nil
	}
	return d.DebVersion(matches[len(matches)-1]), nil
}

var versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)*`)

func (d Deps) AssertSanePermissions(controlDir string) error {
	if !d.FS.Exists(controlDir) {
		return nil
	}
	stat, err := d.FS.Stat(controlDir)
	if err != nil {
		return err
	}
	mode := stat.Mode & 0o7777
	if !(mode >= 0o755 && mode <= 0o775) {
		return packageErrorf(
			"打包工作目录权限不可控（%s 是 %o，dpkg-deb 要求 0755..0775）：\n"+
				"  常见原因：工作目录在 Windows 挂载盘（`/mnt/c`、`/mnt/d`…）上 —— 那里 chmod 无效。\n"+
				"  解决：不要传 --work-dir（默认走系统临时目录），或把它指到 ext4 上的目录。",
			controlDir, mode)
	}
	return nil
}

// FindDpkgDeb 找 `dpkg-deb`（Debian 系打包工具）。
func (d Deps) FindDpkgDeb() (string, error) {
	found := d.Shutil.Which("dpkg-deb")
	if found == "" {
		return "", packageErrorf("找不到 dpkg-deb：这是 Debian 系打包工具（apt install dpkg）")
	}
	return found, nil
}

// DebOptions 是 `build_deb(...)` 的关键字参数。
type DebOptions struct {
	OutDir     string
	Version    string
	Maintainer string
	WorkDir    *string
}

func (d Deps) BuildDeb(artifactDir string, opts DebOptions) (*DebResult, error) {
	if GateClosedSubprocess(d.GateEnv) {
		return nil, GateClosedError{Env: EnvAllowSubprocess, What: "打包（.deb）"}
	}
	if GateClosedWrite(d.GateEnv) {
		return nil, GateClosedError{Env: EnvAllowWrite, What: "打包（.deb）"}
	}
	dpkg, err := d.FindDpkgDeb()
	if err != nil {
		return nil, err
	}
	artifact := d.FS.Resolve(d.FS.ExpandUser(artifactDir))
	version := opts.Version
	if version == "" {
		version, err = d.ArtifactVersion(artifact, 120)
		if err != nil {
			return nil, err
		}
	}
	version = d.DebVersion(version)
	if version == "" {
		version = "0.0.0"
	}
	arch := d.DebArch("")

	debPath := ""
	out := ""
	if strings.TrimSpace(opts.OutDir) != "" {
		out = d.FS.ExpandUser(opts.OutDir)
		debPath = joinPath(out, PackageName+"_"+version+"_"+arch+".deb")
	} else {
		platform := artifacts.PlatformKey(d.Platform.System(), d.Platform.Machine())
		debPath, err = artifacts.ArtifactPath("client", version, platform, "deb", d.FS.Cwd())
		if err != nil {
			return nil, err
		}
		out = hostpath.Parent(debPath)
	}
	if err := d.FS.MkdirAll(out); err != nil {
		return nil, err
	}

	work := ""
	if opts.WorkDir == nil {
		work = d.TempDir("deployfix-deb-")
	} else {
		work = d.FS.ExpandUser(*opts.WorkDir)
		if d.FS.Exists(work) {
			if err := d.Shutil.Rmtree(work, false); err != nil {
				return nil, err
			}
		}
		if err := d.FS.MkdirAll(work); err != nil {
			return nil, err
		}
	}
	staging := joinPath(work, PackageName+"_"+version+"_"+arch)
	if err := d.FS.MkdirAll(staging); err != nil {
		return nil, err
	}

	tree, err := d.StagingTree(artifact, StagingOptions{
		Version: version, Arch: arch, Maintainer: opts.Maintainer})
	if err != nil {
		return nil, err
	}
	files, err := d.Populate(staging, tree)
	if err != nil {
		return nil, err
	}
	controlDir := joinPath(staging, "DEBIAN")
	_ = d.FS.Chmod(controlDir, 0o755)
	if err := d.AssertSanePermissions(controlDir); err != nil {
		return nil, err
	}
	payloadBytes := int64(0)
	staged, err := d.IterFiles(staging)
	if err != nil {
		return nil, err
	}
	for _, item := range staged {
		stat, err := d.FS.Stat(item)
		if err != nil {
			return nil, err
		}
		payloadBytes += stat.Size
	}

	built := joinPath(work, hostpath.Name(debPath)) // 先在工作目录（POSIX 权限）里产出
	argv := []string{dpkg, "--build", "--root-owner-group", "-Zxz", staging, built}
	run, err := d.Run(argv, RunOptions{})
	if err != nil {
		return nil, err
	}
	code := run.Code
	output := run.Stdout + run.Stderr
	if code != 0 {
		return nil, packageErrorf("dpkg-deb 构建失败（退出码 %d）：%s", code, pytext.TruncateRunes(strings.TrimSpace(output), 400))
	}
	if built != debPath { // 成品拷回 out_dir（跨文件系统也要能拷）
		if err := d.Shutil.Copy2(built, debPath); err != nil {
			return nil, err
		}
	}
	if err := d.Shutil.Rmtree(work, true); err != nil { // staging 不留（成品已经拷出来了）
		return nil, err
	}

	debMB := 0.0
	if d.FS.IsFile(debPath) {
		stat, err := d.FS.Stat(debPath)
		if err != nil {
			return nil, err
		}
		debMB = float64(stat.Size) / 1048576
	}
	result := &DebResult{
		Path: debPath, Version: version, Arch: arch, Files: files,
		PayloadMB: float64(payloadBytes) / 1048576, DebMB: debMB,
	}
	result.Steps = []string{
		"staging: " + staging + "（POSIX 权限目录）",
		"dpkg-deb: " + strings.Join(argv, " "),
		"payload 文件数：" + strconv.Itoa(files),
		"成品复制到：" + debPath,
	}
	return result, nil
}

func (d Deps) InspectDeb(path string) (*pyjson.Object, error) {
	dpkg, err := d.FindDpkgDeb()
	if err != nil {
		return nil, err
	}
	deb := path
	out := pyjson.NewObjectFrom(
		pyjson.F("path", deb),
		pyjson.F("exists", d.FS.IsFile(deb)),
	)
	if !d.FS.IsFile(deb) {
		return out, nil
	}
	run := func(argv []string) (string, error) {
		result, err := d.Run(argv, RunOptions{})
		if err != nil {
			return "", err
		}
		return result.Stdout + result.Stderr, nil
	}
	info, err := run([]string{dpkg, "--info", deb})
	if err != nil {
		return nil, err
	}
	listing, err := run([]string{dpkg, "--contents", deb})
	if err != nil {
		return nil, err
	}
	out.Set("control", info)
	files := []any{}
	for _, line := range pySplitLines(listing) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		files = append(files, parts[len(parts)-1])
	}
	out.Set("files", files)
	return out, nil
}

// ── 路径小工具（宿主语义；实现统一在 `internal/hostpath`）────────────────────

func joinPath(base string, names ...string) string { return hostpath.Join(base, names...) }

func relativeTo(path string, base string) string { return hostpath.RelativeTo(path, base) }
