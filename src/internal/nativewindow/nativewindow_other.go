//go:build !windows

package nativewindow

// 非 Windows 的 stub：这一档**在这一平台上不存在**（`ErrUnsupported`）。
//
// 为什么要有这个文件（而不是把整个包 gate 掉）：`internal/cli` 要**无条件** import 本包
// （生产装配那一行不该被平台宏分叉），而且"试原生档失败 ⇒ 落回 Edge 档"这条**判定逻辑
// 必须在 Linux CI 上跑得起来**（`DECISIONS` D45 约束 4：GUI 若只能人眼看 = 没有判据）。
// 有了 stub，Linux 上 `nativewindow.Start` 就是"稳定地失败"——正好用来验降级链。
func Start(Options) (Window, error) { return nil, ErrUnsupported }
