package release

import (
	"encoding/json"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/pyjson"
)

const (
	// ManifestSchema 是清单 schema 版本（v2：每平台可带多种形态；v1 清单照读）。
	ManifestSchema = 2
	// ManifestName 是清单文件名（更新器按它取）。
	ManifestName = "versions.json"
	// StateName 是节流状态的落点（`$DEPLOYFIX_HOME/update.json`）。
	StateName = "update.json"
	// DefaultChannel 是默认渠道。
	DefaultChannel = "stable"
	// DefaultTTLS 是默认节流窗口（24h）。
	DefaultTTLS = 24 * 3600
	// ArtifactDirName 是产物目录 / exe 名（PyInstaller onedir 约定）。
	ArtifactDirName = "DeployFix"
	// PendingDir 是 Windows"退出后替换"的落脚点。
	PendingDir = ".update"
)

// 发行形态。
const (
	// FormatZip 是免 root 一键安装的产物包。
	FormatZip = "zip"
	// FormatDeb 是系统级安装包（dpkg）。
	FormatDeb = "deb"
	// FormatAppImage 是单文件（不安装）。
	FormatAppImage = "appimage"
)

var Formats = []string{FormatZip, FormatDeb, FormatAppImage}

const (
	// DebPackageName 与 `linux_package.PACKAGE_NAME` 一致。
	DebPackageName = "deployfix"
	// DebPayloadDir 是系统级安装的落点（`linux_package.PAYLOAD_DIR`）。
	DebPayloadDir = "/opt/deployfix"
)

// apt 仓库的默认值（`release_repo.py` 的四个常量）。
const (
	// DefaultSuite 是发行套件名。
	DefaultSuite = "stable"
	// DefaultComponent 是组件名。
	DefaultComponent = "main"
	// DefaultOrigin 是 `Release` 的 Origin 字段。
	DefaultOrigin = "DeployFix"
	// DefaultLabel 是 `Release` 的 Label 字段。
	DefaultLabel       = "DeployFix"
	DefaultDescription = "DeployFix（妙手）—— 开源项目部署排障与部署托底"
)

// RepoEntryKind 是 `RepoResult.to_dict()` 里那个固定串。
const RepoEntryKind = "apt-repo"

func FormatOf(path string) string {
	name := strings.ToLower(hostName(path))
	switch {
	case strings.HasSuffix(name, ".appimage"):
		return FormatAppImage
	case strings.HasSuffix(name, ".deb"):
		return FormatDeb
	case strings.HasSuffix(name, ".zip"):
		return FormatZip
	}
	return ""
}

func hostName(path string) string {
	trimmed := strings.TrimRight(path, `/\`)
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndexAny(trimmed, `/\`); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

func ParseVersion(text string) []int {
	cleaned := strings.TrimLeft(strings.TrimSpace(text), "vV")
	parts := []int{}
	for _, chunk := range strings.Split(cleaned, ".") {
		digits := ""
		for _, ch := range chunk {
			if ch >= '0' && ch <= '9' {
				digits += string(ch)
				continue
			}
			break
		}
		if digits == "" {
			break
		}
		parts = append(parts, atoiDigits(digits))
	}
	return parts
}

// atoiDigits 只吃数字（调用方已保证），溢出就当 0（Python 的 int 无上限，但版本号不会有这种量级）。
func atoiDigits(digits string) int {
	value := 0
	for _, ch := range digits {
		value = value*10 + int(ch-'0')
		if value > 1<<40 {
			return 0
		}
	}
	return value
}

func IsNewer(candidate, current string) bool {
	left, right := ParseVersion(candidate), ParseVersion(current)
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	length := len(left)
	if len(right) > length {
		length = len(right)
	}
	for index := 0; index < length; index++ {
		a, b := 0, 0
		if index < len(left) {
			a = left[index]
		}
		if index < len(right) {
			b = right[index]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

// ── 清单数据类 ──────────────────────────────────────────────────────────────

type PackageEntry struct {
	Platform string
	// URL 是下载地址。
	URL    string
	SHA256 string
	// SizeBytes 是体积。
	SizeBytes int64
	// FileCount 是文件数。
	FileCount int64
	// Name 是文件名。
	Name string
	// Notes 是更新说明。
	Notes string
	// Format 是形态。
	Format string
}

func (e PackageEntry) ToDict() *pyjson.Object {
	out := pyjson.NewObjectFrom(
		pyjson.F("url", e.URL),
		pyjson.F("sha256", e.SHA256),
		pyjson.F("size_bytes", e.SizeBytes),
		pyjson.F("file_count", e.FileCount),
		pyjson.F("format", e.Format),
	)
	if e.Name != "" {
		out.Set("name", e.Name)
	}
	if e.Notes != "" {
		out.Set("notes", e.Notes)
	}
	return out
}

func PackageEntryFromDict(platformKey string, data *pyjson.Object) PackageEntry {
	name := pyStr(data, "name")
	format := pyStr(data, "format")
	if format == "" {
		format = FormatOf(name)
	}
	if format == "" {
		format = FormatZip
	}
	return PackageEntry{
		Platform:  platformKey,
		URL:       pyStr(data, "url"),
		SHA256:    pyStr(data, "sha256"),
		SizeBytes: pyInt(data, "size_bytes"),
		FileCount: pyInt(data, "file_count"),
		Name:      name,
		Notes:     pyStr(data, "notes"),
		Format:    format,
	}
}

type ReleaseManifest struct {
	Version    string
	Channel    string
	ReleasedAt string
	BaseURL    string
	Notes      string
	Packages   *pyjson.Object
	Variants   *pyjson.Object
	MinVersion string
}

// NewManifest 建一份空清单（默认渠道 = stable，两个表为空）。
func NewManifest() *ReleaseManifest {
	return &ReleaseManifest{Channel: DefaultChannel,
		Packages: pyjson.NewObject(), Variants: pyjson.NewObject()}
}

func ManifestFromDict(data *pyjson.Object) *ReleaseManifest {
	manifest := NewManifest()
	manifest.Version = pyStr(data, "version")
	manifest.Channel = pyOrStr(pyStr(data, "channel"), DefaultChannel)
	manifest.ReleasedAt = pyStr(data, "released_at")
	manifest.BaseURL = pyStr(data, "base_url")
	manifest.Notes = pyStr(data, "notes")
	manifest.MinVersion = pyStr(data, "min_version")

	packages := pyObj(data, "packages")
	if packages == nil {
		return manifest
	}
	for _, field := range packages.Fields() {
		key := field.Key
		raw := objOf(field.Value)
		if raw == nil {
			continue
		}
		formats := pyObj(raw, "formats")
		if formats != nil && formats.Len() > 0 {
			variants := pyjson.NewObject()
			for _, fmtField := range formats.Fields() {
				item := objOf(fmtField.Value)
				if item == nil {
					item = pyjson.NewObject()
				}
				variants.Set(fmtField.Key, PackageEntryFromDict(key, item))
			}
			manifest.Variants.Set(key, variants)
		}
		if pyStr(raw, "url") != "" || pyStr(raw, "sha256") != "" {
			manifest.Packages.Set(key, PackageEntryFromDict(key, raw))
			continue
		}
		if formats != nil && formats.Len() > 0 {
			names := sortedKeys(formats)
			first := objOf(mustGet(formats, names[0]))
			if first == nil {
				first = pyjson.NewObject()
			}
			manifest.Packages.Set(key, PackageEntryFromDict(key, first))
		}
	}
	return manifest
}

func (m *ReleaseManifest) ToDict() *pyjson.Object {
	packages := pyjson.NewObject()
	for _, key := range sortedKeys(m.Packages) {
		entry := m.entryOf(m.Packages, key)
		payload := entry.ToDict()
		formats := pyObj(m.Variants, key)
		if formats != nil && formats.Len() > 0 {
			items := pyjson.NewObject()
			for _, name := range sortedKeys(formats) {
				items.Set(name, m.entryOf(formats, name).ToDict())
			}
			payload.Set("formats", items)
		}
		packages.Set(key, payload)
	}
	// 有形态、却没有"默认包"的平台（理论上不该有）：也要能被读出来。
	for _, key := range sortedKeys(m.Variants) {
		if _, present := packages.Get(key); present {
			continue
		}
		formats := pyObj(m.Variants, key)
		items := pyjson.NewObject()
		for _, name := range sortedKeys(formats) {
			items.Set(name, m.entryOf(formats, name).ToDict())
		}
		packages.Set(key, pyjson.NewObjectFrom(pyjson.F("formats", items)))
	}
	payload := pyjson.NewObjectFrom(
		pyjson.F("schema", ManifestSchema),
		pyjson.F("version", m.Version),
		pyjson.F("channel", m.Channel),
		pyjson.F("released_at", m.ReleasedAt),
		pyjson.F("base_url", m.BaseURL),
		pyjson.F("packages", packages),
	)
	if m.Notes != "" {
		payload.Set("notes", m.Notes)
	}
	if m.MinVersion != "" {
		payload.Set("min_version", m.MinVersion)
	}
	return payload
}

func (m *ReleaseManifest) entryOf(table *pyjson.Object, key string) PackageEntry {
	if table == nil {
		return PackageEntry{}
	}
	value, present := table.Get(key)
	if !present {
		return PackageEntry{}
	}
	switch typed := value.(type) {
	case PackageEntry:
		return typed
	case *PackageEntry:
		if typed != nil {
			return *typed
		}
	case *pyjson.Object:
		return PackageEntryFromDict(key, typed)
	}
	return PackageEntry{}
}

func (m *ReleaseManifest) PackageFor(platformKey, format string) (PackageEntry, bool) {
	lookup := func(key string) (PackageEntry, bool) {
		if format != "" {
			variants := pyObj(m.Variants, key)
			if variants != nil {
				if _, present := variants.Get(format); present {
					return m.entryOf(variants, format), true
				}
			}
		}
		if _, present := m.Packages.Get(key); present {
			return m.entryOf(m.Packages, key), true
		}
		return PackageEntry{}, false
	}
	for _, key := range artifacts.PlatformCandidates(platformKey) {
		if entry, found := lookup(key); found {
			return entry, true
		}
	}
	if entry, found := lookup(platformKey); found {
		return entry, true
	}
	// "同 OS 不同架构退让"：按 `packages` 的键序，再补上"只有 variants 的键"。
	keys := sortedKeys(m.Packages)
	for _, key := range sortedKeys(m.Variants) {
		if _, present := m.Packages.Get(key); present {
			continue
		}
		keys = append(keys, key)
	}
	head := strings.Split(platformKey, "-")[0]
	for _, key := range keys {
		if strings.Split(key, "-")[0] == head {
			if entry, found := lookup(key); found {
				return entry, true
			}
		}
	}
	return PackageEntry{}, false
}

func (m *ReleaseManifest) AvailableFormats(platformKey string) []string {
	names := map[string]bool{}
	variants := pyObj(m.Variants, platformKey)
	if variants != nil {
		for _, field := range variants.Fields() {
			names[field.Key] = true
		}
	}
	if _, present := m.Packages.Get(platformKey); present {
		names[m.entryOf(m.Packages, platformKey).Format] = true
	}
	return sortedKeysOf(names)
}

// ── 更新检查的数据类 ────────────────────────────────────────────────────────

// UpdateInfo 是一次"有新版本"的事实（`nil` 表示没有 / 没查到）。
type UpdateInfo struct {
	Current   string
	Available string
	Channel   string
	Platform  string
	URL       string
	SHA256    string
	SizeBytes int64
	Notes     string
	Required  bool
	Format    string
}

func (u UpdateInfo) ToDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("current", u.Current),
		pyjson.F("available", u.Available),
		pyjson.F("channel", u.Channel),
		pyjson.F("platform", u.Platform),
		pyjson.F("url", u.URL),
		pyjson.F("sha256", u.SHA256),
		pyjson.F("size_bytes", u.SizeBytes),
		pyjson.F("notes", u.Notes),
		pyjson.F("required", u.Required),
		pyjson.F("format", u.Format),
	)
}

func (u UpdateInfo) Summary() string {
	size := ""
	if u.SizeBytes != 0 {
		size = "（" + formatMB0(u.SizeBytes) + "MB）"
	}
	form := ""
	if u.Format != "" {
		form = "［" + u.Format + " 形态］"
	}
	lead := "有新版本"
	if u.Required {
		lead = "必须升级"
	}
	return strings.TrimSpace(lead + "：" + u.Current + " → " + u.Available + size + form + "　" + u.URL)
}

// UpdateApplyResult 是一次"应用更新"的结果（给 CLI / 壳 / 测试看的事实）。
type UpdateApplyResult struct {
	Package       string
	Root          string
	Applied       bool
	VersionBefore string
	VersionAfter  string
	Cleaned       []string
	Steps         []string
	Error         string
	Pending       string
	Delegate      string
}

func (r UpdateApplyResult) Ok() bool { return r.Applied && r.Error == "" }

func (r UpdateApplyResult) Summary() string {
	if r.Delegate != "" {
		return "⇢ 已下载并校验，需要你执行：" + r.Delegate
	}
	if r.Error != "" {
		return "✗ 未应用更新：" + r.Error
	}
	if r.VersionBefore == r.VersionAfter {
		return "✓ 已是最新（" + r.VersionAfter + "）"
	}
	before := r.VersionBefore
	if before == "" {
		before = "?"
	}
	return "✓ 已更新 " + before + " → " + r.VersionAfter
}

func (r UpdateApplyResult) ToDict() *pyjson.Object {
	cleaned := []any{}
	for _, item := range r.Cleaned {
		cleaned = append(cleaned, item)
	}
	steps := []any{}
	for _, item := range r.Steps {
		steps = append(steps, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("package", r.Package),
		pyjson.F("root", r.Root),
		pyjson.F("applied", r.Applied),
		pyjson.F("ok", r.Ok()),
		pyjson.F("version_before", r.VersionBefore),
		pyjson.F("version_after", r.VersionAfter),
		pyjson.F("cleaned", cleaned),
		pyjson.F("steps", steps),
		pyjson.F("error", r.Error),
		pyjson.F("pending", r.Pending),
		pyjson.F("delegate", r.Delegate),
	)
}

func UpdateFromManifest(manifest *ReleaseManifest, current, platformKey, format string) *UpdateInfo {
	if manifest == nil || manifest.Version == "" || !IsNewer(manifest.Version, current) {
		return nil
	}
	entry, found := manifest.PackageFor(platformKey, format)
	required := manifest.MinVersion != "" && IsNewer(manifest.MinVersion, current)
	info := &UpdateInfo{
		Current:   current,
		Available: manifest.Version,
		Channel:   manifest.Channel,
		Platform:  platformKey,
		Required:  required,
	}
	if found {
		info.URL = entry.URL
		info.SHA256 = entry.SHA256
		info.SizeBytes = entry.SizeBytes
		info.Format = entry.Format
	}
	info.Notes = manifest.Notes
	if info.Notes == "" && found {
		info.Notes = entry.Notes
	}
	return info
}

// ── 配置读取（`[update]` 段）────────────────────────────────────────────────

func ManifestURL(config *pyjson.Object) string {
	section := pyObj(config, "update")
	if section == nil {
		return ""
	}
	return pyStr(section, "manifest_url")
}

func IsEnabled(config *pyjson.Object) bool {
	section := pyObj(config, "update")
	if section == nil {
		return false
	}
	if value, present := section.Get("enabled"); present {
		if flag, ok := value.(bool); ok && !flag {
			return false
		}
	}
	return ManifestURL(config) != ""
}

// ── 小工具（Python 的假值语义）──────────────────────────────────────────────

func pyStr(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	value, present := obj.Get(key)
	if !present {
		return ""
	}
	return pyText(value)
}

func pyText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case int:
		return itoa(int64(typed))
	case int64:
		return itoa(typed)
	case float64:
		return formatFloatPy(typed)
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}

func pyInt(obj *pyjson.Object, key string) int64 {
	if obj == nil {
		return 0
	}
	value, present := obj.Get(key)
	if !present {
		return 0
	}
	return toInt(value)
}

func pyObj(obj *pyjson.Object, key string) *pyjson.Object {
	if obj == nil {
		return nil
	}
	value, present := obj.Get(key)
	if !present {
		return nil
	}
	return objOf(value)
}

func pyOrStr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func mustGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func sortedKeys(obj *pyjson.Object) []string {
	if obj == nil {
		return nil
	}
	out := make([]string, 0, obj.Len())
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	sortStrings(out)
	return out
}

func sortedKeysOf(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sortStrings(out)
	return out
}

func formatMB0(sizeBytes int64) string {
	return formatFloatFixed(roundHalfEven(float64(sizeBytes)/1048576.0), 0)
}
