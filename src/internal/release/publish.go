package release

import (
	"path/filepath"
	"slices"
	"strings"
)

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
	ReleasedAt    string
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

func pyRepr(text string) string {
	if !strings.Contains(text, "'") {
		return "'" + text + "'"
	}
	return `"` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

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

func HomeDir() string { return osUserHomeDir() }

func JoinPath(base string, names ...string) string {
	return filepath.Join(append([]string{base}, names...)...)
}
