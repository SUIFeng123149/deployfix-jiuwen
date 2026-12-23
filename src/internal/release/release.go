// Package release 是**发布与更新通道**（参考实现 `release.py` 1186 行 + `release_repo.py` 440 行）：
// 发布侧的 `versions.json` 清单、消费侧的"有没有新版本"、下载包的 sha256 校验，
// 以及把 `.deb` 发布成**能用 apt 升级**的静态仓库。
//
// 它是 `prompt.md` §4.1 的 **P4（客户端与分发）** 第一块。
//
// # 这一层回答的事
//
//	format_of / PackageEntry / ReleaseManifest    清单的 schema 与**键序**（更新器按它下载）
//	parse_version / is_newer                      **按数字比版本**（不是字符串比较）
//	update_from_manifest                          纯函数：清单 + 当前版本 → 有没有新版本
//	verify_package / sha256_file                  **sha256 必校**（期望值为空 = 拒绝，宁失败不放行）
//	download_package                              下载 + 校验（校验不过就删掉临时文件）
//	build_repo / release_text / packages_entry    apt 的 `Packages` / `Release` 索引形状
//
// # ⚠ 闸门（默认全关，挂在**生产原语**上）
//
//	网络  DEPLOYFIX_RELEASE_ALLOW_NETWORK   查清单（GET versions.json）+ 下载包
//	写盘  DEPLOYFIX_RELEASE_ALLOW_WRITE     落发行目录 / 状态文件 / `write_manifest`
//	子进程 DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS `dpkg -s` / `dpkg-deb -f` / `dpkg-scanpackages`
//
// 关着时业务层**进门第一步**就如实回"这一步没做（闸门未开：…=1）"，
// **不返回**参考实现里"查不到就当没更新（None）"那个形状 —— 那会让用户以为真的查过了。
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。
//
// # 复用
//
//	internal/artifacts  `PlatformCandidates` / `NormalizePlatform` / `PlatformKey`（**平台词表只有那一份**）
//	internal/config     `AppDir`（数据根目录：`config["home"]` > `DEPLOYFIX_HOME` > `~/.deployfix`）
//	internal/pyjson     `Serialize` / `DecodeObject`（**保序** —— 清单的键序是契约）
//	internal/hostpath   宿主路径词法（**别写第四份拷贝**）
//	internal/proc       子进程唯一入口 + 容错解码
package release

import (
	"encoding/json"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/pyjson"
)

// ── 常量表（`constants` 那条用例把它们逐个列出来）─────────────────────────────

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

// Formats 是允许的形态，**顺序即 `FORMATS` 元组**（进常量表）。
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
	DefaultLabel = "DeployFix"
	// DefaultDescription 是 `Release` 的 Description 字段（**会展示给人看**）。
	DefaultDescription = "DeployFix（妙手）—— 开源项目部署排障与部署托底"
)

// RepoEntryKind 是 `RepoResult.to_dict()` 里那个固定串。
const RepoEntryKind = "apt-repo"

// FormatOf 按文件名认形态（认不出返回空串 —— 调用方按"未知"处理，别瞎猜）。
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

// hostName 取路径最后一段（`Path(p).name`）；**不给 `hostpath` 添新词法**，
// 这里就是"最后一段"这一条最小规则（`hostpath.Name` 不在该包导出面上）。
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

// ── 版本比较（**按数字**，不是字符串）─────────────────────────────────────────

// ParseVersion 把 `"1.2.3"` / `"v1.2.3"` 解析成 `[1, 2, 3]`；非数字段截断
// （`"1.2.0-rc1"` → `[1,2,0]`）。
//
// **判据**：`is_newer` 必须按数字比 —— `"0.9.0" > "0.10.0"` 是**错的**。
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

// IsNewer 判断 `candidate` 是否比 `current` 新（**用元组比较，不做字符串比较**）。
//
// 任一侧解析不出任何数字段 → false（与参考实现的 `if not left or not right` 一致）。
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

// PackageEntry 是一个平台的**某一种形态**的可下载包（zip / deb / appimage）。
type PackageEntry struct {
	// Platform 是平台键（不是载荷字段 —— `to_dict` 里不带它）。
	Platform string
	// URL 是下载地址。
	URL string
	// SHA256 是包的哈希（**必校**）。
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

// ToDict 复刻 `PackageEntry.to_dict()`：**`name` / `notes` 为空时不进载荷**（键序也是契约）。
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

// PackageEntryFromDict 复刻 `PackageEntry.from_dict(platform_key, data)`。
//
// `format` 的推导链是 `data["format"] or format_of(name) or FORMAT_ZIP` —— **两级 `or`**。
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

// ReleaseManifest 是 `versions.json`：某渠道下"每平台有哪几种形态的包"。
//
// **schema 2**：每个平台除"默认包"（顶层那几个字段）外还可以带 `formats`（形态 → 包）。
// 老客户端读新清单照样能用（它只看顶层字段）；新客户端按**本机安装形态**挑最合适的那个。
type ReleaseManifest struct {
	Version    string
	Channel    string
	ReleasedAt string
	BaseURL    string
	Notes      string
	Packages   *pyjson.Object // 平台键 → PackageEntry（**保序**）
	Variants   *pyjson.Object // 平台键 → (形态 → PackageEntry)
	MinVersion string
}

// NewManifest 建一份空清单（默认渠道 = stable，两个表为空）。
func NewManifest() *ReleaseManifest {
	return &ReleaseManifest{Channel: DefaultChannel,
		Packages: pyjson.NewObject(), Variants: pyjson.NewObject()}
}

// ManifestFromDict 复刻 `ReleaseManifest.from_dict(data)`。
//
// 三处容易写错的判据：
//
//  1. `packages` 的**键序** = 输入 JSON 的键序（Go 侧一律走保序 `*pyjson.Object`）；
//  2. `variants` 只在 `formats` 非空时登记；
//  3. 默认包：有 `url` 或 `sha256` → 直接用原始字段；否则**只在有 formats 时**取
//     `sorted(formats)` 的第一个（`next(iter(sorted(formats)))` —— 是**字典序最小的形态名**，
//     不是"第一个写的"）。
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
				// **条目自己的平台仍是外层的平台键**（`fmtField.Key` 是形态名）——
				// 参考实现是 `PackageEntry.from_dict(str(key), item)`，`key` 是外层那个。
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

// ToDict 复刻 `ReleaseManifest.to_dict()`。
//
// 键序：`schema` / `version` / `channel` / `released_at` / `base_url` / `packages`
// （+ 可选的 `notes` / `min_version`）—— **顶层顺序是契约**，更新器与人都按它读。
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

// entryOf 从一个平台表里取出条目（表里存的可能是 `PackageEntry` 也可能是 `*pyjson.Object`，
// 后者出现在"只有 formats 没有默认包"那条路上 —— 统一折成值类型）。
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

// PackageFor 取某个平台的包：给了 `format` 就优先那一种形态，否则给默认包。
//
// 查的键**先按新词表归一，再补上历史别名**（`darwin-*` / `*-aarch64`）——
// 老清单与老 install.json 仍然能拿到包，不会因为改名就更新不了。
// 另外保留"同 OS 不同架构退让"（`windows` ↔ `windows-x86_64`）这条历史行为。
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

// AvailableFormats 复刻 `available_formats(platform_key)`：这个平台在清单里有哪些形态
// （默认包算一种），**去重后按字典序**。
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

// ToDict 复刻 `UpdateInfo.to_dict()`（**十个字段，顺序固定**）。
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

// Summary 复刻 `UpdateInfo.summary()`（**用户可见文案**：措辞、空格、全角标点都是契约）。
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

// Ok 复刻 `UpdateApplyResult.ok`。
func (r UpdateApplyResult) Ok() bool { return r.Applied && r.Error == "" }

// Summary 复刻 `UpdateApplyResult.summary()`。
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

// ToDict 复刻 `UpdateApplyResult.to_dict()`（`steps` / `cleaned` 是**拷贝**）。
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

// UpdateFromManifest 是**纯函数**：清单 + 当前版本 + 平台（+形态）→ 是否有更新
// （不联网、可单测）。
//
// 两处判据：
//
//  1. 清单没有版本 / 不比当前新 → `nil`；
//  2. `required` = 清单有 `min_version` **且** `min_version` 比当前新（"低于它就提示必须升级"）。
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

// ManifestURL 复刻 `manifest_url(config)`：`[update].manifest_url`（空 = 关闭更新检查）。
func ManifestURL(config *pyjson.Object) string {
	section := pyObj(config, "update")
	if section == nil {
		return ""
	}
	return pyStr(section, "manifest_url")
}

// IsEnabled 复刻 `is_enabled(config)`：默认开，但**没有配置地址时等于关**；
// `enabled = false` 显式关。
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

// pyStr 复刻 `str(data.get(key) or "")` —— **非字符串值也要能"变成字符串"**：
// Python 侧 `str(5)` 是 `"5"`、`str(True)` 是 `"True"`、`str(None or "")` 是 `""`。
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

// pyText 复刻 `str(x)` 的常用子集（None → ""；bool → True/False；数字保留字面量）。
func pyText(value any) string {
	switch typed := value.(type) {
	case nil:
		return "" // `str(None)` 在参考实现里从不进载荷（调用点一律先 `or ""`），如实给空串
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
		// **这一档不能少**：`pyjson.Decode` 把 JSON 数字一律解成 `json.Number` ——
		// 少它一档，所有数值字段的 `str(x)` 都会静默变成空串（§10.4 第 135 条同族）。
		return typed.String()
	default:
		return ""
	}
}

// pyInt 复刻 `int(data.get(key) or 0)`（认 `json.Number` / 整数 / 浮点 / 字符串数字）。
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

// pyObj 取一个对象字段（缺失 / 不是对象 → nil）。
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

// pyOrStr 复刻 `x or fallback`（空串算假）。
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

// sortedKeys 取对象的键**按字典序**（复刻 `sorted(obj)` / `sorted(set)`）。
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

// formatMB0 复刻 f-string 的 `{x / 1048576:.0f}`（**四舍五入到偶数**，与 Python 一致）。
func formatMB0(sizeBytes int64) string {
	return formatFloatFixed(roundHalfEven(float64(sizeBytes)/1048576.0), 0)
}
