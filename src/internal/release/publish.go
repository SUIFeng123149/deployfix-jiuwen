package release

import (
	"path/filepath"
	"slices"
	"strings"
)

// 这一份是**发布侧**：把一个构建好的产物发布成"一个发行目录"（包文件 + `versions.json`）。

// PublishOptions 是 `publish(artifact, out_dir, ...)` 的可选参数
// （**默认值就是参考实现的默认值**）。
type PublishOptions struct {
	Version       string
	BaseURL       string
	PlatformKey   string
	Channel       string
	Notes         string
	MinVersion    string
	FileCount     int64
	MergeExisting bool
	HasMerge      bool
	Format        string
	// ReleasedAt 覆盖"发布时间"（空 = 用真时钟按 `"%Y-%m-%dT%H:%M:%SZ"` 格式化）。
	//
	// 为什么要这条缝：参考实现这里是 `time.strftime(..., time.gmtime())` —— **真时钟**。
	// 金标要逐字对账 `released_at`，所以把"读时钟"提成显式入参
	// （§10.4 第 127 条同族：判据的输入不该藏在模块级原语里）。
	ReleasedAt string
}

// DefaultPublishOptions 是"调用方什么都没给"时的默认值
// （`channel=DEFAULT_CHANNEL`、`merge_existing=True`）。
func DefaultPublishOptions() PublishOptions {
	return PublishOptions{Channel: DefaultChannel, MergeExisting: true, HasMerge: true}
}

// PublishResult 是 `publish` 的三元组返回 `(清单, 清单路径, 发布后的文件路径)`。
type PublishResult struct {
	Manifest     *ReleaseManifest
	ManifestPath string
	TargetPath   string
}

// Publish 复刻 `publish(artifact, out_dir, ...)`：
// 把构建好的产物发布成"一个发行目录"：包文件 + `versions.json`。
//
// **保留其它平台 / 其它形态的条目**（`merge_existing=True`）：多平台发布是**分平台各自构建**的，
// 而且同一平台的三种形态也是**分三步**构建出来的 —— 每发布一种都不能把前面的冲掉。
//
// `format` 缺省按文件名认（`.zip/.deb/.AppImage`）；**默认包只由 zip 设定**
// （老客户端只认顶层字段，给它最容易用的那一种），非 zip 形态只进 `formats`。
func Publish(deps Deps, artifact, outDir string, opts PublishOptions) (*PublishResult, error) {
	source := configExpandUser(artifact)
	if !deps.FS.IsFile(source) {
		return nil, &PublishError{Msg: "产物文件不存在：" + hostPathOf(source)}
	}
	out := configExpandUser(outDir)
	if err := deps.FS.MkdirAll(out); err != nil {
		return nil, err
	}

	version := opts.Version
	if version == "" {
		version = PackageVersion()
	}
	platformKey := opts.PlatformKey
	if platformKey == "" {
		platformKey = deps.PlatformKey()
	}
	format := opts.Format
	if format == "" {
		format = FormatOf(source)
	}
	if format == "" {
		format = FormatZip
	}
	if !slices.Contains(Formats, format) {
		return nil, &PublishError{Msg: "不认识的形态 " + pyRepr(format) +
			"（只支持 " + pyTuple(Formats) + "）"}
	}
	target := joinPath(out, baseNameOf(source))
	if absPath(source) != absPath(target) {
		if err := deps.FS.CopyFile(source, target); err != nil {
			return nil, err
		}
	}

	manifestPath := joinPath(out, ManifestName)
	manifest := NewManifest()
	mergeExisting := opts.MergeExisting
	if !opts.HasMerge {
		mergeExisting = true
	}
	if mergeExisting && deps.FS.IsFile(manifestPath) {
		if existing, err := readManifest(deps, manifestPath); err == nil {
			manifest = existing
		}
	}

	manifest.Version = version
	if opts.Channel != "" {
		manifest.Channel = opts.Channel
	}
	base := opts.BaseURL
	if base == "" {
		base = manifest.BaseURL
	}
	manifest.BaseURL = strings.TrimRight(base, "/") // 统一去掉尾部 `/`（拼 URL 只在一处）
	// 发布时间：**照参考实现调那两个注入点**（`time.gmtime()` + `time.strftime(...)`）。
	// 金标里的时间由假时钟给（`GMTime` 返回固定时刻、`Strftime` 返回固定串）。
	manifest.ReleasedAt = deps.Strftime("%Y-%m-%dT%H:%M:%SZ", deps.GMTime())
	if opts.Notes != "" {
		manifest.Notes = opts.Notes
	}
	if opts.MinVersion != "" {
		manifest.MinVersion = opts.MinVersion
	}
	digest, err := SHA256Of(deps, target)
	if err != nil {
		return nil, err
	}
	size, _ := deps.FS.StatSize(target)
	url := baseNameOf(target)
	if manifest.BaseURL != "" {
		// 参考实现是 `f"{manifest.base_url}/{target.name}"` —— **文件名**，
		// 不是完整路径（用路径会拼出 `https://dl//fake/out/xxx.zip` 那种地址）。
		url = manifest.BaseURL + "/" + baseNameOf(target)
	}
	entry := PackageEntry{
		Platform: platformKey, URL: url, SHA256: digest, SizeBytes: size,
		FileCount: opts.FileCount, Name: baseNameOf(target), Notes: opts.Notes,
		Format: format,
	}
	variants := variantsTable(manifest, platformKey)
	variants.Set(format, entry)
	if format == FormatZip {
		manifest.Packages.Set(platformKey, entry)
	} else if _, present := manifest.Packages.Get(platformKey); !present {
		manifest.Packages.Set(platformKey, entry)
	}
	if _, err := WriteManifest(deps, manifest, manifestPath); err != nil {
		return nil, err
	}
	return &PublishResult{Manifest: manifest, ManifestPath: manifestPath, TargetPath: target}, nil
}

// PublishError 是发布失败（消息可直接展示）。
type PublishError struct{ Msg string }

func (e *PublishError) Error() string { return e.Msg }

// pyRepr 复刻 `repr(str)`（**只用于拼错误消息**：Python 的 repr 用单引号）。
func pyRepr(text string) string {
	if !strings.Contains(text, "'") {
		return "'" + text + "'"
	}
	return `"` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

// pyTuple 复刻 `str(tuple)`（**单元素元组的那个逗号也是形状的一部分**）。
func pyTuple(items []string) string {
	if len(items) == 1 {
		return "(" + pyRepr(items[0]) + ",)"
	}
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		quoted = append(quoted, pyRepr(item))
	}
	return "(" + strings.Join(quoted, ", ") + ")"
}

// HomeDir 复刻 `Path.expanduser()` 用的那个 home（`internal/config` 那份）。
func HomeDir() string { return osUserHomeDir() }

// JoinPath 是给调用方（CLI / 验收）用的路径拼接（词法仍在 `internal/hostpath`）。
func JoinPath(base string, names ...string) string {
	return filepath.Join(append([]string{base}, names...)...)
}
