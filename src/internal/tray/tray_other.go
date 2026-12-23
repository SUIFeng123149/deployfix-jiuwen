//go:build !windows

package tray

// 非 Windows 的 stub：这一档**在这一平台上不存在**（与 `internal/nativewindow` 同一条口径 ——
// `internal/cli` 要能**无条件** import 本包，"试托盘失败 ⇒ 如实说一行"这条判定逻辑
// 才能在 Linux CI 上跑得起来）。
func Start(Options) (*Icon, error) { return nil, ErrUnsupported }

// Stop 在非 Windows 上是空操作（没有图标可摘）。
func (i *Icon) Stop() {}
