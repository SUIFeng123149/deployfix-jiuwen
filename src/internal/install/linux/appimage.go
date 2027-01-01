package linux

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type AppImageResult struct {
	Path      string
	Version   string
	Arch      string
	Files     int
	PayloadMB float64
	ImageMB   float64
	RuntimeMB float64
	Steps     []string
}

func (r *AppImageResult) ToDict(d Deps) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("package", PackageName),
		pyjson.F("format", "appimage"),
		pyjson.F("path", r.Path),
		pyjson.F("version", r.Version),
		pyjson.F("arch", r.Arch),
		pyjson.F("files", r.Files),
		pyjson.F("payload_mb", pyRound(r.PayloadMB, 1)),
		pyjson.F("image_mb", pyRound(r.ImageMB, 1)),
		pyjson.F("runtime_mb", pyRound(r.RuntimeMB, 2)),
		pyjson.F("ok", r.OK(d)),
	)
}

func (r *AppImageResult) OK(d Deps) bool { return d.FS.IsFile(r.Path) && r.Files > 0 }

func (d Deps) AppImageArch(machine string) (string, error) {
	name := machine
	if name == "" {
		name = d.Platform.Machine()
	}
	name = strings.ToLower(name)
	if mapped, ok := appImageArchAliases[name]; ok {
		name = mapped
	}
	if _, ok := AppImageRuntimeSHA256[name]; ok {
		return name, nil
	}
	keys := []string{}
	for key := range AppImageRuntimeSHA256 {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return "", packageErrorf("AppImage runtime 只有 %s，当前机器是 %s",
		pythonListRepr(keys), pythonStrRepr(d.Platform.Machine()))
}

// RuntimeURL 是 runtime 的下载地址。
func RuntimeURL(arch string) string {
	return strings.ReplaceAll(AppImageRuntimeBase, "{arch}", arch)
}

// RuntimeCacheDir 是 runtime 缓存目录（`$XDG_CACHE_HOME/deployfix/appimage` > `~/.cache/...`）。
func (d Deps) RuntimeCacheDir() string {
	base := ""
	if value, ok := d.Environ("XDG_CACHE_HOME"); ok && value != "" {
		base = value
	} else {
		base = joinPath(d.FS.Home(), ".cache")
	}
	return joinPath(base, "deployfix", "appimage")
}

// FetchOptions 是 `fetch_runtime(...)` 的关键字参数。
type FetchOptions struct {
	Arch           string
	CacheDir       *string
	ExpectedSha256 string
	Fetcher        Fetcher
	TimeoutSeconds float64
	Attempts       int
}

func (d Deps) FetchRuntime(opts FetchOptions) (string, error) {
	if opts.Fetcher == nil && GateClosedNetwork(d.GateEnv) {
		return "", GateClosedError{Env: EnvAllowNetwork, What: "runtime 下载"}
	}
	arch := opts.Arch
	if arch == "" {
		var err error
		arch, err = d.AppImageArch("")
		if err != nil {
			return "", err
		}
	}
	want := opts.ExpectedSha256
	if want == "" {
		want = AppImageRuntimeSHA256[arch]
	}
	if want == "" {
		return "", packageErrorf("没有 %s 的 runtime 哈希 —— 拒绝下载未校验的 runtime", arch)
	}
	cache := ""
	if opts.CacheDir != nil {
		cache = *opts.CacheDir
	} else {
		cache = d.RuntimeCacheDir()
	}
	cached := joinPath(cache, "runtime-"+arch)
	if d.FS.IsFile(cached) {
		got, err := d.Sha256Of(cached)
		if err != nil {
			return "", err
		}
		if got == want {
			return cached, nil
		}
	}
	url := RuntimeURL(arch)
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = d.HTTPGet
	}
	last := ""
	attempts := opts.Attempts
	if attempts < 1 {
		attempts = 1
	}
	for i := 0; i < attempts; i++ {
		payload, err := fetcher(url, opts.TimeoutSeconds)
		if err != nil { // 网络层的异常五花八门（urllib/ssl/超时/injected fetcher），统一收集
			last = err.Error()
			continue
		}
		sum := sha256.Sum256(payload)
		got := hex.EncodeToString(sum[:])
		if got != want {
			return "", packageErrorf("runtime 的 sha256 不匹配：期望 %s… 实际 %s…"+
				"（拒绝使用未校验的 runtime）", want[:16], got[:16])
		}
		if err := d.FS.MkdirAll(cache); err != nil {
			return "", err
		}
		if err := d.FS.WriteBytes(cached, payload); err != nil {
			return "", err
		}
		_ = d.FS.Chmod(cached, 0o755)
		return cached, nil
	}
	return "", packageErrorf(
		"下载 AppImage runtime 失败（%s）：%s\n"+
			"  离线出路①：`--runtime <本机上的 runtime-%s>`（哈希对得上才用）\n"+
			"  离线出路②：把校验过的文件放到 %s（缓存命中就不再联网）",
		url, last, arch, cached)
}

func AppRunText() string {
	return "#!/bin/sh\n" +
		"# DeployFix AppRun（由 deployfix.linux_package 生成）\n" +
		"set -e\n" +
		"HERE=\"${APPDIR:-$(dirname \"$(readlink -f \"$0\")\")}\"\n" +
		"SRC=\"$HERE/" + AppDirPayload + "\"\n" +
		"CACHE=\"${XDG_CACHE_HOME:-$HOME/.cache}/deployfix/appimage-run\"\n" +
		"KEY=\"$(md5sum \"$SRC/" + ExeName + "\" 2>/dev/null | cut -c1-16)\"\n" +
		"[ -n \"$KEY\" ] || KEY=\"unknown\"\n" +
		"DEST=\"$CACHE/$KEY\"\n" +
		"if [ ! -x \"$DEST/" + ExeName + "\" ]; then\n" +
		"  echo \"DeployFix: 首次运行，把程序解到 $DEST（此后不再解包）\" >&2\n" +
		"  mkdir -p \"$CACHE\"\n" +
		"  TMP=\"$CACHE/.tmp-$$\"\n" +
		"  rm -rf \"$TMP\"\n" +
		"  mkdir -p \"$TMP\"\n" +
		"  cp -a \"$SRC/.\" \"$TMP/\"\n" +
		"  chmod 755 \"$TMP/" + ExeName + "\"\n" +
		"  rm -rf \"$DEST\"\n" +
		"  mv \"$TMP\" \"$DEST\"\n" +
		"  for old in \"$CACHE\"/*; do [ \"$old\" = \"$DEST\" ] || rm -rf \"$old\"; done\n" +
		"fi\n" +
		"exec \"$DEST/" + ExeName + "\" \"$@\"\n"
}

// AppImageDesktopText 是 AppDir 里的桌面入口（集成工具按它建菜单项；也决定图标名）。
func AppImageDesktopText(version string) string {
	if version == "" {
		version = "0.0.0"
	}
	return strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=妙手（DeployFix）",
		"Name[en]=DeployFix",
		"Comment=开源项目部署排障与部署托底",
		"Exec=AppRun",
		"Icon=" + PackageName,
		"Terminal=false",
		"Categories=Development;Utility;",
		"Keywords=deploy;docker;devops;部署;排障;",
		"X-AppImage-Version=" + version,
		"",
	}, "\n")
}

// AppDirTree 是 AppDir 的布局：`AppRun` + `.desktop` + 图标 + `<APPDIR_PAYLOAD>/`（整份产物）。
//
// 与 `.deb` 的 `StagingTree` 同构（`Source == ""` 表示"内容是 `Text`"）。
func (d Deps) AppDirTree(artifactDir string, version string, icon string) (Tree, error) {
	artifact := d.FS.Resolve(d.FS.ExpandUser(artifactDir))
	if !d.FS.IsFile(joinPath(artifact, ExeName)) {
		return nil, packageErrorf("%s 里没有 %s：AppImage 需要 onedir 产物目录", artifact, ExeName)
	}
	tree := Tree{
		{Target: "AppRun", Text: AppRunText()},
		{Target: PackageName + ".desktop", Text: AppImageDesktopText(version)},
	}
	if icon != "" {
		iconPath := d.FS.ExpandUser(icon)
		if !d.FS.IsFile(iconPath) {
			return nil, packageErrorf("图标不存在：%s", iconPath)
		}
		tree = append(tree,
			TreeEntry{Target: PackageName + ".png", Source: iconPath},
			TreeEntry{Target: ".DirIcon", Source: iconPath}) // AppImage 约定：根目录的 .DirIcon
	}
	// 整份产物一次拷过去（与 .deb 的 `{PAYLOAD_DIR}: (artifact, "")` 同一套语义）。
	tree = append(tree, TreeEntry{Target: AppDirPayload, Source: artifact})
	return tree, nil
}

func (d Deps) NormalizeModes(root string) (int, error) {
	executable := map[string]bool{ExeName: true, "AppRun": true}
	changed := 0
	items := d.FS.Rglob(root, "*")
	sort.Strings(items)
	for _, path := range items {
		if d.FS.IsSymlink(path) {
			continue
		}
		want := 0o644
		if d.FS.IsDir(path) || executable[hostpath.Name(path)] {
			want = 0o755
		}
		stat, err := d.FS.Stat(path)
		if err != nil {
			return changed, err
		}
		if stat.Mode&0o7777 != want {
			if err := d.FS.Chmod(path, want); err != nil {
				return changed, err
			}
			changed++
		}
	}
	_ = d.FS.Chmod(root, 0o755)
	return changed, nil
}

// FindMksquashfs 找 `mksquashfs`（squashfs-tools）。
func (d Deps) FindMksquashfs() (string, error) {
	found := d.Shutil.Which("mksquashfs")
	if found == "" {
		return "", packageErrorf("找不到 mksquashfs：装一下 squashfs-tools（apt install squashfs-tools）")
	}
	return found, nil
}

// AppImageOptions 是 `build_appimage(...)` 的关键字参数。
type AppImageOptions struct {
	OutDir               string
	Version              string
	Icon                 string
	Runtime              string
	WorkDir              *string
	AllowUnpinnedRuntime bool
}

func (d Deps) BuildAppImage(artifactDir string, opts AppImageOptions) (*AppImageResult, error) {
	if GateClosedSubprocess(d.GateEnv) {
		return nil, GateClosedError{Env: EnvAllowSubprocess, What: "打包（AppImage）"}
	}
	if GateClosedWrite(d.GateEnv) {
		return nil, GateClosedError{Env: EnvAllowWrite, What: "打包（AppImage）"}
	}
	mksquashfs, err := d.FindMksquashfs()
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
		if version == "" {
			version = "0.0.0"
		}
	}
	arch, err := d.AppImageArch("")
	if err != nil {
		return nil, err
	}
	finalPath := ""
	out := ""
	if strings.TrimSpace(opts.OutDir) != "" {
		out = d.FS.ExpandUser(opts.OutDir)
		finalPath = joinPath(out, PackageName+"-"+version+"-"+arch+".AppImage")
	} else {
		platform := artifacts.PlatformKey(d.Platform.System(), d.Platform.Machine())
		finalPath, err = artifacts.ArtifactPath("client", version, platform, "AppImage", d.FS.Cwd())
		if err != nil {
			return nil, err
		}
		out = hostpath.Parent(finalPath)
	}
	if err := d.FS.MkdirAll(out); err != nil {
		return nil, err
	}

	runtimePath := ""
	if opts.Runtime != "" {
		runtimePath = d.FS.ExpandUser(opts.Runtime)
		if !d.FS.IsFile(runtimePath) {
			return nil, packageErrorf("runtime 不存在：%s", runtimePath)
		}
		if !opts.AllowUnpinnedRuntime {
			want := AppImageRuntimeSHA256[arch]
			got, err := d.Sha256Of(runtimePath)
			if err != nil {
				return nil, err
			}
			if got != want {
				return nil, packageErrorf(
					"指定的 runtime 与钉死的哈希不符（期望 %s… 实际 %s…）；"+
						"确认来源可靠再加 --allow-unpinned-runtime", want[:16], got[:16])
			}
		}
	} else {
		runtimePath, err = d.FetchRuntime(FetchOptions{Arch: arch, TimeoutSeconds: 180, Attempts: 2})
		if err != nil {
			return nil, err
		}
	}

	work := ""
	if opts.WorkDir == nil {
		work = d.TempDir("deployfix-appimage-")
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
	appdir := joinPath(work, PackageName+".AppDir")
	if err := d.FS.MkdirAll(appdir); err != nil {
		return nil, err
	}

	tree, err := d.AppDirTree(artifact, version, opts.Icon)
	if err != nil {
		return nil, err
	}
	files, err := d.Populate(appdir, tree)
	if err != nil {
		return nil, err
	}
	fixed, err := d.NormalizeModes(appdir)
	if err != nil {
		return nil, err
	}

	squashfs := joinPath(work, "payload.squashfs")
	squashed := joinPath(work, PackageName+"-"+version+"-"+arch+".AppImage")
	argv := []string{mksquashfs, appdir, squashfs, "-root-owned", "-all-root", "-noappend",
		"-comp", "zstd", "-quiet"}
	run, err := d.Run(argv, RunOptions{})
	if err != nil {
		return nil, err
	}
	code := run.Code
	output := run.Stdout + run.Stderr
	if code != 0 || !d.FS.IsFile(squashfs) {
		_ = d.Shutil.Rmtree(work, true)
		return nil, packageErrorf("mksquashfs 失败（退出码 %d）：%s", code, pytext.TruncateRunes(strings.TrimSpace(output), 400))
	}

	dst, err := d.FS.OpenWrite(squashed) // runtime 在前 = 可执行头部
	if err != nil {
		return nil, err
	}
	runtimeBytes, err := d.FS.ReadBytes(runtimePath)
	if err != nil {
		_ = dst.Close()
		return nil, err
	}
	if _, err := dst.Write(runtimeBytes); err != nil {
		_ = dst.Close()
		return nil, err
	}
	src, err := d.FS.OpenRead(squashfs)
	if err != nil {
		_ = dst.Close()
		return nil, err
	}
	if _, err := d.FS.CopyFileObj(src, dst); err != nil {
		_ = src.Close()
		_ = dst.Close()
		return nil, err
	}
	_ = src.Close()
	_ = dst.Close()

	head, err := d.FS.OpenRead(squashed)
	if err != nil {
		return nil, err
	}
	magic, err := head.Read(4)
	_ = head.Close()
	if err != nil {
		return nil, err
	}
	if string(magic) != AppImageMagic {
		_ = d.Shutil.Rmtree(work, true)
		return nil, packageErrorf("拼出来的文件不是 ELF 开头（runtime 没拼上？）—— 拒绝产出")
	}
	if err := d.FS.Chmod(squashed, 0o755); err != nil {
		return nil, err
	}

	if squashed != finalPath {
		if err := d.FS.MkdirAll(hostpath.Parent(finalPath)); err != nil {
			return nil, err
		}
		if err := d.Shutil.Copy2(squashed, finalPath); err != nil {
			return nil, err
		}
	}
	payloadBytes := int64(0)
	appFiles, err := d.IterFiles(appdir)
	if err != nil {
		return nil, err
	}
	for _, item := range appFiles {
		stat, err := d.FS.Stat(item)
		if err != nil {
			return nil, err
		}
		payloadBytes += stat.Size
	}
	if err := d.Shutil.Rmtree(work, true); err != nil {
		return nil, err
	}

	imageStat, err := d.FS.Stat(finalPath)
	if err != nil {
		return nil, err
	}
	runtimeStat, err := d.FS.Stat(runtimePath)
	if err != nil {
		return nil, err
	}
	result := &AppImageResult{
		Path: finalPath, Version: version, Arch: arch, Files: files,
		PayloadMB: float64(payloadBytes) / 1048576,
		ImageMB:   float64(imageStat.Size) / 1048576,
		RuntimeMB: float64(runtimeStat.Size) / 1048576,
	}
	result.Steps = []string{
		"runtime：" + runtimePath + "（sha256 校验通过）",
		"AppDir：" + appdir + "（权限归一化 " + strconv.Itoa(fixed) + " 项）",
		"mksquashfs: " + strings.Join(argv, " "),
		"payload 文件数：" + strconv.Itoa(files),
		"成品：" + finalPath,
	}
	return result, nil
}

func (d Deps) AppImageOffset(path string) (int64, error) {
	handle, err := d.FS.OpenRead(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = handle.Close() }()
	head, err := handle.Read(64)
	if err != nil {
		return 0, err
	}
	if len(head) < 4 || string(head[:4]) != AppImageMagic {
		return 0, packageErrorf("%s 不是 ELF（不像 AppImage）", path)
	}
	if len(head) < 5 || head[4] != 2 {
		return 0, packageErrorf("只支持 ELF64 的 AppImage（32 位没做）")
	}
	if len(head) < 0x3e {
		return 0, packageErrorf("%s 的 ELF 头不完整（读不到节表头）", path)
	}
	shoff := binary.LittleEndian.Uint64(head[0x28:0x30])     // e_shoff
	shentsize := binary.LittleEndian.Uint16(head[0x3a:0x3c]) // e_shentsize
	shnum := binary.LittleEndian.Uint16(head[0x3c:0x3e])     // e_shnum
	return int64(shoff) + int64(shentsize)*int64(shnum), nil
}

func (d Deps) InspectAppImage(path string) (*pyjson.Object, error) {
	image := path
	out := pyjson.NewObjectFrom(
		pyjson.F("path", image),
		pyjson.F("exists", d.FS.IsFile(image)),
	)
	if !d.FS.IsFile(image) {
		return out, nil
	}
	stat, err := d.FS.Stat(image)
	if err != nil {
		return nil, err
	}
	out.Set("size_mb", pyRound(float64(stat.Size)/1048576, 1))
	handle, err := d.FS.OpenRead(image)
	if err != nil {
		return nil, err
	}
	magic, err := handle.Read(4)
	_ = handle.Close()
	if err != nil {
		return nil, err
	}
	elf := string(magic) == AppImageMagic
	out.Set("elf", elf)
	digest, err := d.Sha256Of(image)
	if err != nil {
		return nil, err
	}
	out.Set("sha256", digest)
	if !elf {
		return out, nil
	}
	offset, err := d.AppImageOffset(image)
	if err != nil {
		return nil, err
	}
	out.Set("offset", offset)
	stat2, err := d.FS.Stat(image)
	if err != nil {
		return nil, err
	}
	out.Set("payload_mb", pyRound(float64(stat2.Size-offset)/1048576, 1))
	tool := d.Shutil.Which("unsquashfs")
	files := []any{}
	modes := map[string]any{}
	out.Set("files", files)
	out.Set("modes", modes)
	if tool == "" {
		out.Set("note", "没有 unsquashfs，跳过清单（装 squashfs-tools 即可）")
		return out, nil
	}
	argv := []string{tool, "-o", strconv.FormatInt(offset, 10), "-ll", image}
	run, err := d.Run(argv, RunOptions{})
	if err != nil {
		return nil, err
	}
	for _, line := range pySplitLines(run.Stdout + run.Stderr) {
		parts := strings.Fields(line)
		if len(parts) < 6 {
			continue
		}
		if !strings.HasPrefix(parts[0], "d") && !strings.HasPrefix(parts[0], "-") &&
			!strings.HasPrefix(parts[0], "l") {
			continue
		}
		rel := strings.TrimPrefix(parts[len(parts)-1], "squashfs-root/")
		files = append(files, rel)
		modes[rel] = parts[0]
	}
	out.Set("files", files)
	out.Set("modes", modes)
	return out, nil
}

func pythonListRepr(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		quoted = append(quoted, "'"+item+"'")
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func pythonStrRepr(text string) string { return "'" + text + "'" }
