package web

// 部署方式偏好（参考实现 `src/deployfix/deploy_mode.py`，140 行）。
//
// 这一份是**整模块**迁移（不是"补盲模块"清单里的那三个）——`web/app.py` 的
// `_selfcheck_payload` / `_spawn_session` / `SessionWorker.__init__` 三处都要它，
// 而它是**纯函数**（一个机器原语都不碰），所以放在这一层不会引入新的原语面。
//
// 三条设计原则照抄（都写进 `docs_section.md`）：
//  1. **不猜**：形态冲突时明说冲突并停下（`Conflict` 返回人话，不偷偷换形态）；
//  2. **形态属于机器**：`mode` 是部署目标机的偏好；
//  3. **一个开关管到底**：自检查什么、提示词怎么说，都从这一个值推导。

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

// ContainerForms 归到"需要容器"的形态（`CONTAINER_FORMS`）。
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

// ModeError 对应 `ModeError`：部署方式取值非法 —— 调用方转成 400 并原样展示。
type ModeError struct{ Message string }

func (e *ModeError) Error() string { return e.Message }

// Normalize 复刻 `deploy_mode.normalize(value)`：空 = `auto`，非法抛 `*ModeError`。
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

// IsContainerForm 复刻 `deploy_mode.is_container_form(deploy_method)`。
func IsContainerForm(deployMethod string) bool {
	return ContainerForms[strings.ToLower(strings.TrimSpace(deployMethod))]
}

// WantsContainers 复刻 `deploy_mode.wants_containers(mode)`（只有 `container` 是硬要求）。
func WantsContainers(mode string) bool { return mode == "container" }

// Conflict 复刻 `deploy_mode.conflict(mode, deploy_method)`（"" = 不冲突 / 不确定就不拦）。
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

// RequirementBlock 复刻 `deploy_mode.requirement_block(mode, deploy_method)`：
// 渲染进会话首条消息的"部署方式要求"（`auto` 返回 ""，不干扰）。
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
