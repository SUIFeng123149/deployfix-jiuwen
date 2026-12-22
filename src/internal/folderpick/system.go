package folderpick

// `Deps` 的生产装配那两格（"读机器"）：自己的可执行文件在哪、PATH 上有没有某个选择器。
//
// **为什么单独一个文件**：这两条是**平台原语**（`os.Executable` / `exec.LookPath`）——
// 金标与单测注入假件时，这一份是"生产那一边"，与 `folderpick.go` 里的判据分开摆，
// 于是"判据里有没有偷偷读机器"一眼能看出来（照 `internal/deployed` 的 `pidalive_*.go` 的先例）。

import (
	"os"
	"os/exec"
)

// osExecutable = `sys.executable` 的对位（Go 里就是自己这个二进制）。
//
// 拿不到（极少见）时回 `os.Args[0]`：**绝不回空串** —— 空串会让 `PickerCommand` 拼出
// 一条以空元素开头的 argv（`proc.RunText` 会报"args 不能为空"那样的错，用户看到的是
// "起不了目录选择器"，而根因是这里）。
func osExecutable() string {
	if path, err := os.Executable(); err == nil && path != "" {
		return path
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		return os.Args[0]
	}
	return "deployfix"
}

// lookPath = `shutil.which` 的对位。
func lookPath(name string) (string, bool) {
	found, err := exec.LookPath(name)
	if err != nil || found == "" {
		return "", false
	}
	return found, true
}
