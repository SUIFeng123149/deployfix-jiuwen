package winservice

import "deployfix/src/internal/hostpath"

func concatPath(base string, part string) string { return hostpath.Concat(base, part) }

func posix(path string) string { return hostpath.AsPosix(path) }

// hostpathParent 取父目录（`Path(p).parent`）。
func hostpathParent(path string) string { return hostpath.Parent(path) }
