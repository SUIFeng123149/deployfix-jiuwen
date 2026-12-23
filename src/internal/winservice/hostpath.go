package winservice

import "deployfix/src/internal/hostpath"

// 路径词法的**唯一一份**实现是 `internal/hostpath`（§10.4 第 122 条）——
// 这里只做三件事：给它起本层用得顺的名字、把结果归一成**契约形态**（posix）。
//
// 为什么是 posix：金标在 Linux 上生成、也要在 Windows 上重放；`calls` 里的每一次读写
// 都是路径文本。Windows 上 Python 给 `C:\…`、Go 给 `C:/…` —— 这是**已登记**的有意差异
// （`§13.6` ⑤ / `§13.16` ⑥ 第 3 条同一口径），断言在 `acceptance/46` 的 WARN 里。

// concatPath 复刻 `Path(base) / part` 的**纯拼接**（不消 `..`）。
func concatPath(base string, part string) string { return hostpath.Concat(base, part) }

// posix 是宿主路径的**契约形态**（`Path.as_posix()`）。
func posix(path string) string { return hostpath.AsPosix(path) }

// hostpathParent 取父目录（`Path(p).parent`）。
func hostpathParent(path string) string { return hostpath.Parent(path) }
