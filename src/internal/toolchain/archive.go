package toolchain

import "strings"

// 归档类型的判定（v0.56.168）。
//
// 为什么需要这一层：`Spec.Archive` 是**一个 spec 一种归档**，而上游常常按平台给不同格式
// —— go 在 Windows 发 .zip、在 Linux 发 .tar.gz；dotnet 同理；Adoptium 的直链干脆没有扩展名
// （Linux 上回的其实是 tar.gz）。只看 `spec.Archive` 就会出现「按 zip 去解一个 gzip 流」。
//
// 判定顺序：**URL 后缀 → 该版本的 archive → spec 的 archive**。
// 为什么不在这里读文件头：读头要打开文件，而这一层只拿到注入的 `Deps`（没有打开文件的权限面）。
// 文件头的兜底放在 `proc` 之外的 `systemExtractor` 里 —— 解不开时它会回一个
// `ErrArchiveMismatch`，由 `installFrom` 按实际类型**再解一次**（见那里的注释）。

// archiveFromURL 认 URL 后缀（问号/井号之后的查询串不参与判定）。
func archiveFromURL(url string) string {
	path := url
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return "zip"
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"),
		strings.HasSuffix(lower, ".tar"):
		return "tar"
	}
	return ""
}

// versionArchive 取 `[<key>.versions.<ver>].archive`（没写 → 空串）。
func versionArchive(spec *Spec, version string) string {
	if spec == nil || strings.TrimSpace(version) == "" {
		return ""
	}
	for _, item := range spec.VersionURLs {
		if item.Version == version {
			return item.Archive
		}
	}
	return ""
}

// archiveKindFor 决定这份归档按哪种方式解（"zip" / "tar"）。
func archiveKindFor(spec *Spec, version, url string) string {
	if kind := archiveFromURL(url); kind != "" {
		return kind
	}
	if kind := versionArchive(spec, version); kind != "" {
		return kind
	}
	if spec.Archive == "zip" {
		return "zip"
	}
	return "tar"
}

// PlatformArchiveAvailable 回答"这条工具链在**这台机器上**到底有没有能下的包"。
//
// 与 `HasDownloadableArchive` 的分工：那个只看"登记没登记"，这个还要过一遍平台过滤。
// v0.56.168 起全被滤空**不再退回原列表** —— 否则 Windows 的包会冒充 Linux 的包，
// 许愿「将自动安装」之后在下载/解包那一步才炸（比一开始就不许愿更糟）。
func PlatformArchiveAvailable(deps Deps, spec *Spec) bool {
	if spec == nil {
		return false
	}
	if len(spec.URLs) == 0 && len(spec.VersionURLs) == 0 {
		return false
	}
	// 平台无关的登记（既没有 `{os}`/`{arch}` 占位符，也没有任何平台词）不必去问平台：
	// 这样 maven 这类「一个包跑所有平台」的条目一次平台读取都不多发 ——
	// `resolve` 金标的 `calls` 序列也就不用重录（v0.56.168）。
	if urlsArePlatformNeutral(spec) {
		return true
	}
	return len(URLsFor(deps, spec, spec.Version, "")) > 0
}

// urlsArePlatformNeutral 判断这份登记是否与平台无关：没有占位符、也没有任何平台词。
func urlsArePlatformNeutral(spec *Spec) bool {
	list := append([]string{}, spec.URLs...)
	for _, item := range spec.VersionURLs {
		list = append(list, item.URLs...)
	}
	for _, url := range list {
		if strings.Contains(url, "{os}") || strings.Contains(url, "{arch}") {
			return false
		}
		if hasForeignToken(url, foreignTokens) {
			return false
		}
	}
	return true
}
