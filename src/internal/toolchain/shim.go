package toolchain

import (
	"strings"
)

var WrapperFilesWindows = map[string]string{"maven": "mvnw.cmd", "gradle": "gradlew.bat"}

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

func isWindowsPlatform(deps Deps, platformName string) bool {
	name := platformName
	if name == "" {
		name = deps.HostOS()
	}
	return strings.HasPrefix(strings.ToLower(name), "win")
}

func ShimPath(deps Deps, spec *Spec, config map[string]any, platformName string) string {
	name := spec.Executable
	if isWindowsPlatform(deps, platformName) {
		name += ".cmd"
	}
	return PosixJoin(ShimDir(deps, config), name)
}

func WriteShim(deps Deps, spec *Spec, fallback string, config map[string]any,
	platformName string) (string, error) {
	deps.Require()
	isWin := isWindowsPlatform(deps, platformName)
	target := ShimPath(deps, spec, config, platformName)
	if err := deps.WriteFS.MkdirAll(posixParent(target)); err != nil {
		return "", err
	}
	if isWin {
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
