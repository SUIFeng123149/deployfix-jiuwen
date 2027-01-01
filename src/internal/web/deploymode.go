package web

import (
	"sort"
	"strings"
)

// 三种部署方式（`MODES`）。顺序进 `constants` 用例的报错文案（`' / '.join(MODES)`）。
var Modes = []string{"auto", "container", "local"}

// ModeText 是界面上的中文说明（`MODE_TEXT`）。
var ModeText = map[string]string{
	"auto":      "自动（按项目探测）",
	"container": "容器化部署（Docker/compose）",
	"local":     "本地部署（本机运行时直跑）",
}

var ContainerForms = map[string]bool{
	"compose": true, "dockerfile": true, "helm": true, "k8s": true,
	"deps": true, "container": true,
}

// LocalForms 归到"本机运行"的形态（`LOCAL_FORMS`）。
var LocalForms = map[string]bool{"local": true, "script": true, "systemd": true}

// modeAlias 是 `normalize` 的别名表（键序无关，只是查表）。
var modeAlias = map[string]string{
	"自动": "auto", "auto": "auto", "default": "auto", "默认": "auto",
	"容器": "container", "容器化": "container", "docker": "container",
	"compose": "container", "container": "container",
	"本地": "local", "本机": "local", "local": "local", "native": "local",
}

type ModeError struct{ Message string }

func (e *ModeError) Error() string { return e.Message }

func Normalize(value any) (string, error) {
	if value == nil {
		return "auto", nil
	}
	text := strings.ToLower(strings.TrimSpace(pyTextValue(value)))
	if text == "" {
		return "auto", nil
	}
	if mode, ok := modeAlias[text]; ok {
		return mode, nil
	}
	return "", &ModeError{Message: "部署方式只能是 " + strings.Join(Modes, " / ") +
		"（收到「" + pyTextValue(value) + "」）"}
}

func IsContainerForm(deployMethod string) bool {
	return ContainerForms[strings.ToLower(strings.TrimSpace(deployMethod))]
}

func WantsContainers(mode string) bool { return mode == "container" }

func Conflict(mode string, deployMethod string) string {
	method := strings.ToLower(strings.TrimSpace(deployMethod))
	if mode == "container" && method != "" && !IsContainerForm(method) {
		return "项目按「" + method + "」形态识别（没有 compose / Dockerfile），" +
			"而你选了「容器化部署」：要么把部署方式改回「自动」，" +
			"要么先给项目补一份 Dockerfile 再部署"
	}
	if mode == "local" && IsContainerForm(method) {
		return "项目是「" + method + "」形态（镜像/清单决定怎么跑），" +
			"而你选了「本地部署」：要么改成「自动」（用容器跑），" +
			"要么改用一个能本机直跑的项目目录"
	}
	return ""
}

func RequirementBlock(mode string, deployMethod string) string {
	if mode == "auto" {
		return ""
	}
	lines := []string{"# 部署方式要求（用户设置，硬性）"}
	if mode == "container" {
		lines = append(lines,
			"- 用户要求**容器化部署**：用 compose / Dockerfile 起服务；"+
				"不要把项目改成「源码直跑」来绕过容器问题。",
			"- 容器不可用（docker 守护进程/ compose 缺失）时：如实说明并 mark_stuck，"+
				"不要偷偷退回本机直跑。")
	} else {
		lines = append(lines,
			"- 用户要求**本地部署**：用本机运行时直跑（node/java/python/go…），"+
				"**不要** docker build / docker compose up；",
			"- 本机缺运行时/依赖时装或换版本要说明清楚（能自动装的走工具链，"+
				"系统包安装不在你能力内 → mark_stuck 讲清缺什么）。")
	}
	if deployMethod != "" {
		lines = append(lines, "- 项目形态（探测）："+deployMethod)
	}
	return strings.Join(lines, "\n")
}

// ModeKeys 是 `MODE_TEXT` 的键（排序后；`constants` 用例用它，避免 map 顺序不确定）。
func ModeKeys() []string {
	out := make([]string, 0, len(ModeText))
	for key := range ModeText {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
