package agent

import (
	"strings"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

func RequirementsBlock(opts *pyjson.Object) string { return intake.RequirementsBlock(opts) }

func DeployModeBlock(mode string, deployMethod string) string {
	if mode == "auto" {
		return ""
	}
	lines := []string{"# 部署方式要求（用户设置，硬性）"}
	if mode == "container" {
		lines = append(lines,
			"- 用户要求**容器化部署**：用 compose / Dockerfile 起服务；"+
				"不要把项目改成「源码直跑」来绕过容器问题。",
			"- 容器不可用（docker 守护进程/ compose 缺失）时：如实说明并 mark_stuck，"+
				"不要偷偷退回本机直跑。",
		)
	} else {
		lines = append(lines,
			"- 用户要求**本地部署**：用本机运行时直跑（node/java/python/go…），"+
				"**不要** docker build / docker compose up；",
			"- 本机缺运行时/依赖时装或换版本要说明清楚（能自动装的走工具链，"+
				"系统包安装不在你能力内 → mark_stuck 讲清缺什么）。",
		)
	}
	if deployMethod != "" {
		lines = append(lines, "- 项目形态（探测）："+deployMethod)
	}
	return strings.Join(lines, "\n")
}

func objectValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func objectStr(obj *pyjson.Object, key string) string {
	value := objectValue(obj, key)
	if isFalsy(value) {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyStr(value)
}
