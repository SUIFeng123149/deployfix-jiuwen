package deployed

import "deployfix/src/internal/registry"

// 界面可管理面的三个取值（ManageFaces 的返回值）。
const (
	// FaceContainers 容器面：form=compose，界面上跑 compose 那套命令（与今天逐字节相同）。
	FaceContainers = "containers"
	FaceLocal      = "local"
	// FaceNone 界面不管：k8s / helm / dockerfile / systemd。不是「没有形态」，是「这一层没有可跑的面」。
	FaceNone = "none"
)

func ManageFaces(form string) string {
	switch form {
	case "compose":
		return FaceContainers
	case "dockerfile", "helm", "k8s", "systemd":
		return FaceNone
	default:
		return FaceLocal
	}
}

func manageFaceOf(item *registry.Item) string {
	if item == nil {
		return FaceLocal
	}
	return ManageFaces(item.Str("form"))
}

// unsupportedFormHints 是「这一档在界面上不支持」时给用户的 CLI 指引（按形态分开）。
var unsupportedFormHints = map[string]string{
	"dockerfile": "docker build / docker run（或把项目改成 compose 形态）",
	"helm":       "helm install / helm upgrade / helm list / helm uninstall",
	"k8s":        "kubectl apply / kubectl rollout restart / kubectl get / kubectl logs",
	"systemd":    "systemctl --user start|stop|status / journalctl -u <单元>",
}

func unsupportedManageMessage(form, action string) string {
	hint := unsupportedFormHints[form]
	if hint == "" {
		hint = "该形态自己的命令行工具"
	}
	return "这一档（form=" + form + "）不支持在界面里" + action + "，请用 CLI：" + hint +
		"。妙手不会替你跑 compose 命令。"
}

func unsupportedFace(item *registry.Item, action string) (string, bool) {
	if item == nil {
		return "", false
	}
	form := item.Str("form")
	if ManageFaces(form) != FaceNone {
		return "", false
	}
	return unsupportedManageMessage(form, action), true
}
