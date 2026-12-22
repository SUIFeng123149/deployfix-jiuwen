package deployed

// M0 · P3（登记形态）：把 deployed.json 的 form 这一格从「怎么起」扩成「怎么起 + 界面能管哪个面」。
//
// 背景：registry.DeployedFields 是冻结的 22 格，form 长期被迫同时回答两件事。web 的
// backfill 以前把 k8s / helm / dockerfile 这些形态统统写成 form=compose（参考实现那个
// 容器元组），于是「我的项目」对这类工程一按「状态/启动/停止/日志」就去跑
// docker compose ps / up -d / stop / logs —— 那些工程里根本没有 compose 文件，命令必然
// 失败，用户看到的却是「一条容器都没起」/「compose ps 失败」。这一轮（M0）先把读取侧
// 修成如实：这些形态在界面上明说不支持，绝不跑 compose 命令；真正的只读/启停面是 M3 的
// D1/D3（kubectl / helm / docker ps --filter）。
//
// 纪律：
//   - 老数据逐字节不变：form=="compose" 仍然只走容器面（deployed 金标 action_cases 全盯着这一条）；
//   - 不新增登记字段（22 格冻结），只扩 form 的取值；
//   - 纯函数，不读盘、不起子进程 —— 判据可以直接喂字符串。

import "deployfix/src/internal/registry"

// 界面可管理面的三个取值（ManageFaces 的返回值）。
const (
	// FaceContainers 容器面：form=compose，界面上跑 compose 那套命令（与今天逐字节相同）。
	FaceContainers = "containers"
	// FaceLocal 本地面：form=local（以及老登记里没有/认不出的取值 —— 与今天一样按本地管）。
	FaceLocal = "local"
	// FaceNone 界面不管：k8s / helm / dockerfile / systemd。不是「没有形态」，是「这一层没有可跑的面」。
	FaceNone = "none"
)

// ManageFaces 把 deployed.json 的 form 翻成「界面上能管哪个面」。
//
// 映射（M0 · P3 的契约）：
//
//	compose                          → containers（老数据的主体，行为逐字节不变）
//	local / script / unknown / 空    → local（与今天的兜底一致：按登记的启动命令/脚本管）
//	dockerfile / helm / k8s / systemd→ none（明说不支持，绝不跑 compose 命令）
//
// **认不出的取值一律按 local 管**：老登记/手改的行里出现过空串，而今天这条路的
// Start/Stop/Logs 本来就是按本地面走的（layoutOf 只认 compose 是容器）。保持它，
// 别让「升级一版之后老登记突然变成不支持」。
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

// manageFaceOf 读一条登记的形态并翻译（item == nil 按 local 兜底）。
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

// unsupportedManageMessage 是「这一档不支持在界面管理」的统一话术。
//
// 两个常量串（「不支持在界面」与「请用 CLI」）是判据的一部分：manage_internal_test.go
// 按它们断言，免得哪天被顺手改成一句没有出路的「操作失败」——用户需要知道的是
// 「这一档请用 CLI」，而不是一条红字。
func unsupportedManageMessage(form, action string) string {
	hint := unsupportedFormHints[form]
	if hint == "" {
		hint = "该形态自己的命令行工具"
	}
	return "这一档（form=" + form + "）不支持在界面里" + action + "，请用 CLI：" + hint +
		"。妙手不会替你跑 compose 命令。"
}

// unsupportedFace 判断这条登记是不是「界面不管」的形态，是就返回一句统一话术。
//
// 四个调用点（Status / Logs / Start / Stop）都走这里，话术只有一份。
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
