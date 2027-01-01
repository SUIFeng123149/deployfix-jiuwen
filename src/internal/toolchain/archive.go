package toolchain

import "strings"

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

func PlatformArchiveAvailable(deps Deps, spec *Spec) bool {
	if spec == nil {
		return false
	}
	if len(spec.URLs) == 0 && len(spec.VersionURLs) == 0 {
		return false
	}
	if urlsArePlatformNeutral(spec) {
		return true
	}
	return len(URLsFor(deps, spec, spec.Version, "")) > 0
}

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
