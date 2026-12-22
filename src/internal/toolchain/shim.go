package toolchain

import (
	"strings"
)

// shim（T2/T3 让 `mvn` 这个命令名在任何情况下都可用）——
// `container_command*` / `shim_script*` / `shim_path` / `write_shim` / `prepare_*`。
//
// 两种平台形态**都是逐字契约**（用户在磁盘上看到的字节）：
//
//   - POSIX：`-u "$(id -u):$(id -g)"`（容器里的产物属主）、`$PWD`、`$HOME/.m2`，
//     脚本以 `#!/bin/sh` 开头、可执行位 0755；
//   - Windows：**没有** `id -u` 那套（Docker Desktop 自己映射属主，硬加反而 permission denied）、
//     用 `%CD%` / `%USERPROFILE%`、文件是 `<tool>.cmd` 且**必须 CRLF**
//     （cmd.exe 按 CRLF 断行，LF-only 会逐行报错 —— 实测行为）。

// WrapperFilesWindows 是 Windows 上项目自带 wrapper 的形式（T0 在 Windows 的名字）。
//
// 进金标 constants；与 POSIX 的 `WrapperFiles`（`mvnw`/`gradlew`）成对。
var WrapperFilesWindows = map[string]string{"maven": "mvnw.cmd", "gradle": "gradlew.bat"}

// ContainerCommand 复刻 `container_command(spec, mount_m2=False)`：容器构建命令。
//
// `mount_m2` = 把宿主 `~/.m2` 挂进容器（有依赖缓存就复用，没缓存就别挂空目录）。
func ContainerCommand(spec *Spec, mountM2 bool) string {
	parts := []string{
		"docker run --rm -i",
		`-u "$(id -u):$(id -g)"`,
		"-e HOME=" + spec.ContainerHome,
		"-e MAVEN_CONFIG=" + spec.ContainerHome + "/.m2",
		`-v "$PWD":/workspace`,
	}
	if mountM2 {
		parts = append(parts, `-v "$HOME/.m2":`+spec.ContainerHome+"/.m2")
	}
	parts = append(parts, "-w /workspace", spec.ContainerImage, spec.ContainerTool)
	return strings.Join(parts, " ")
}

// ContainerCommandWindows 复刻 `container_command_windows(spec, mount_m2=False)`：
// **Windows/.cmd 语义**（无属主映射、`%CD%` / `%USERPROFILE%`）。
func ContainerCommandWindows(spec *Spec, mountM2 bool) string {
	parts := []string{
		"docker run --rm -i",
		"-e HOME=" + spec.ContainerHome,
		"-e MAVEN_CONFIG=" + spec.ContainerHome + "/.m2",
		`-v "%CD%":/workspace`,
	}
	if mountM2 {
		parts = append(parts, `-v "%USERPROFILE%\.m2":`+spec.ContainerHome+"/.m2")
	}
	parts = append(parts, "-w /workspace", spec.ContainerImage, spec.ContainerTool)
	return strings.Join(parts, " ")
}

// ShimScript 复刻 `shim_script(spec, fallback, wrapper="")`：POSIX shim
// （当前目录有项目 wrapper 就用它，否则走 fallback）。
func ShimScript(spec *Spec, fallback, wrapper string) string {
	if wrapper == "" {
		wrapper = WrapperFiles[spec.Key]
	}
	lines := []string{
		"#!/bin/sh",
		"# DeployFix 工具链 shim（自动生成，勿手改）— " + spec.Title,
		"# 优先级：当前目录的项目 wrapper → 本次解析出的兜底实现",
		"# 查看/清理：deployfix tools list | deployfix tools remove " + spec.Key,
	}
	if wrapper != "" {
		lines = append(lines, `if [ -x "./`+wrapper+`" ]; then exec ./`+wrapper+` "$@"; fi`)
	}
	lines = append(lines, `exec `+fallback+` "$@"`)
	return strings.Join(lines, "\n") + "\n"
}

// ShimScriptWindows 复刻 `shim_script_windows(spec, fallback, wrapper="")`：Windows `.cmd` shim。
//
// 三处与 POSIX 版的差别（都是 cmd.exe 的语义要求，**照抄**）：
//   - 项目 wrapper 是 `mvnw.cmd`（POSIX 是 `mvnw`）；
//   - 退出码要 `exit /b %ERRORLEVEL%` 显式传出去（否则上层拿到的是 shim 自己的码）；
//   - `%*` 原样转发参数（含引号），不要用 `%1 %2 …` 拼。
func ShimScriptWindows(spec *Spec, fallback, wrapper string) string {
	if wrapper == "" {
		wrapper = WrapperFilesWindows[spec.Key]
	}
	lines := []string{
		"@echo off",
		"rem DeployFix 工具链 shim（自动生成，勿手改）— " + spec.Title,
		"rem 优先级：当前目录的项目 wrapper → 本次解析出的兜底实现",
		"rem 查看/清理：deployfix tools list | deployfix tools remove " + spec.Key,
		"setlocal",
	}
	if wrapper != "" {
		lines = append(lines,
			`if exist "%~dp0..\..\`+wrapper+`" set "WRAPPER=%~dp0..\..\`+wrapper+`"`,
			`if exist "%CD%\`+wrapper+`" set "WRAPPER=%CD%\`+wrapper+`"`,
			`if defined WRAPPER ( call "%WRAPPER%" %* & exit /b %ERRORLEVEL% )`)
	}
	lines = append(lines, "call "+fallback+" %*", "exit /b %ERRORLEVEL%")
	return strings.Join(lines, "\r\n") + "\r\n"
}

// isWindowsPlatform 复刻 `(platform_name or winhost.host_os()).lower().startswith("win")`。
//
// **显式给了平台名就不读 `HostOS`**（金标 `shim_path_explicit_*` 钉住这条短路）。
func isWindowsPlatform(deps Deps, platformName string) bool {
	name := platformName
	if name == "" {
		name = deps.HostOS()
	}
	return strings.HasPrefix(strings.ToLower(name), "win")
}

// ShimPath 复刻 `shim_path(spec, config, *, platform_name="")`：shim 的文件路径。
//
// **为什么必须分平台**：cmd.exe 只按 PATHEXT（`.COM;.EXE;.BAT;.CMD`）找命令，
// 一个没有扩展名的 `mvn` 脚本在 Windows 上永远不会被调用 —— shim 写了也等于没写。
func ShimPath(deps Deps, spec *Spec, config map[string]any, platformName string) string {
	name := spec.Executable
	if isWindowsPlatform(deps, platformName) {
		name += ".cmd"
	}
	return PosixJoin(ShimDir(deps, config), name)
}

// WriteShim 复刻 `write_shim(spec, fallback, config, *, platform_name="")`：
// 写 shim（按平台选 `.cmd` 或 POSIX 脚本）。`fallback` 必须是该平台的命令形式。
func WriteShim(deps Deps, spec *Spec, fallback string, config map[string]any,
	platformName string) (string, error) {
	deps.Require()
	isWin := isWindowsPlatform(deps, platformName)
	target := ShimPath(deps, spec, config, platformName)
	if err := deps.WriteFS.MkdirAll(posixParent(target)); err != nil {
		return "", err
	}
	if isWin {
		// `.cmd` 用 CRLF：cmd.exe 按 CRLF 断行，LF-only 会逐行报错（实测行为）。
		if err := deps.WriteFS.WriteFile(target,
			[]byte(ShimScriptWindows(spec, fallback, "")), 0o644); err != nil {
			return "", err
		}
		deps.CRLF([]string{target})
		return target, nil
	}
	if err := deps.WriteFS.WriteFile(target,
		[]byte(ShimScript(spec, fallback, "")), 0o644); err != nil {
		return "", err
	}
	if err := deps.Chmod(target, 0o755); err != nil {
		return "", err
	}
	return target, nil
}

// PrepareContainerShim 复刻 `prepare_container_shim(spec, config, *, platform_name="")`：
// 写 shim，让 `mvn …` 自动走容器（挂载当前目录；有依赖缓存则复用）。
//
// Windows 上走 `container_command_windows` + `.cmd` shim（同样的"命令名可用"效果，
// 但没有 `id -u` 那套 POSIX 语义）。
func PrepareContainerShim(deps Deps, spec *Spec, config map[string]any,
	platformName string) (string, error) {
	deps.Require()
	if isWindowsPlatform(deps, platformName) {
		mountM2 := deps.WriteFS.IsDir(PosixJoin(deps.ExpandUser("~"), ".m2"))
		return WriteShim(deps, spec, ContainerCommandWindows(spec, mountM2), config, platformName)
	}
	mountM2 := deps.WriteFS.IsDir(deps.ExpandUser("~/.m2"))
	return WriteShim(deps, spec, ContainerCommand(spec, mountM2), config, platformName)
}
