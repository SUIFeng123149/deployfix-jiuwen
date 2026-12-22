package linux

import (
	"os"
	"os/exec"
	"runtime"
)

// 平台事实：参考实现用 `platform.system()` / `platform.machine()`，Go 用 `runtime.GOOS/GOARCH`。
//
// **登记在案**：两者的**字符串不同**（`Linux`/`Windows` vs `linux`/`windows`；
// `x86_64`/`AMD64` vs `amd64`）——但 `internal/artifacts` 的平台归一表把两者映到同一个键
// （`linux` + `amd64` → `linux-x86_64`），所以**产物名与落点逐字一致**。唯一会露出差别的是
// `AppImageArch` 报错文案里那句 `当前机器是 …`（那是错误分支，金标只冻类名）。

// hostMachine 对应 `platform.machine()` 的 Go 对位（`runtime.GOARCH`）。
func hostMachine() string { return runtime.GOARCH }

// hostSystem 对应 `platform.system()` 的 Go 对位（`runtime.GOOS`）。
func hostSystem() string { return runtime.GOOS }

// lookPath 是 `shutil.which` 的对位。
//
// **它不是起子进程**（只查 PATH）——所以不走 `internal/proc`。单独抽成一个函数是为了让
// 源码守卫看清"这一层没有第二个起进程的地方"。
func lookPath(name string) (string, error) { return exec.LookPath(name) }

// posixMode 把 Go 的 `os.FileMode` 换成 **POSIX `st_mode`**（含类型位）。
//
// 为什么不能直接用 `int(info.Mode())`：Go 的类型位编在**高位**（`os.ModeDir` 是 1<<31），
// 与 POSIX 的 `0o040000` / `0o100000` / `0o120000` 不是一套。而参考实现拿到的是
// `stat.st_mode`（`S_IMODE` 取权限、`& 0xFFFF` 进 zip 的 `external_attr`）。
func posixMode(info os.FileInfo) int {
	mode := int(info.Mode().Perm())
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		mode |= 0o120000
	case info.IsDir():
		mode |= 0o040000
	default:
		mode |= 0o100000
	}
	return mode
}
