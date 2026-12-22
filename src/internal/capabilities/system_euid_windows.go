//go:build windows

package capabilities

// systemEUID 在 Windows 上是 **nil**：Python 侧 `getattr(os, "geteuid", None)` 同样拿不到
// → `_elevation` 直接 `denied`（金标 `elevation_no_geteuid_attribute` 钉住）。
//
// nil **不是装配缺口**，是"本机没有这个属性"这个有意义的状态（`HostDeps.EUID` 的文档也这么说）。
func systemEUID() EUIDFunc { return nil }
