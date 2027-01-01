package setupinstall

import "strings"

func DockerStateText(plan DockerPlan) (string, string) {
	switch plan.Kind {
	case DockerReady:
		message := plan.Message
		if message == "" {
			message = "Docker 已就绪"
		}
		return "✔ " + message, "#4cd9a0"
	case DockerInstall:
		return "✖ 本机没有 Docker：内置模板全是容器形态，没有它部署跑不起来", "#ff7b72"
	case DockerStart:
		message := plan.Message
		if message == "" {
			message = "Docker 已安装但引擎没在跑"
		}
		return "⚠ " + message, "#f2b45e"
	}
	return "Docker 状态未知", "#b3a795"
}

func DockerCheckText(plan DockerPlan) string {
	if plan.Kind == DockerInstall {
		return "现在安装 Docker Desktop（含后台服务）"
	}
	return "现在启动 Docker 并等它就绪"
}

func DockerNeedsAdmin(plan DockerPlan) bool { return plan.Kind == DockerInstall }

func SetupRootFromEnv(environ func(string) string) string {
	if environ == nil {
		return ""
	}
	return strings.TrimSpace(environ("DEPLOYFIX_SETUP_ROOT"))
}

// InstallRootDefault 是「平台默认安装位置」的注入形状（`install.ClientDefaultRoot` 的薄包装）：
// 返回（路径, 来源），来源两档 `"env"` / `"default"`。
type InstallRootDefault func(platform string) (string, string)

func BuildPlan(src PlanSource, platform string, environ func(string) string,
	installRoot InstallRootDefault) Plan {
	if installRoot == nil {
		installRoot = func(string) (string, string) { return "", "default" }
	}
	rootDefault, rootSource := installRoot(platform)
	root := src.Root
	switch {
	case root != "":
		rootSource = "request"
	default:
		if override := SetupRootFromEnv(environ); override != "" {
			root, rootSource = override, "env"
		} else {
			root = rootDefault
		}
	}
	stateText, stateColor := DockerStateText(src.Docker)
	needsAdmin := !src.Elevated && DockerNeedsAdmin(src.Docker)
	return Plan{
		Root:        root,
		RootSource:  rootSource,
		RootDefault: rootDefault,
		NeedsAdmin:  needsAdmin,
		Payload:     src.Payload,
		Docker: PlanDocker{
			Kind:       src.Docker.Kind,
			Message:    src.Docker.Message,
			NeedAsk:    src.Docker.NeedAsk,
			StateText:  stateText,
			StateColor: stateColor,
			CheckText:  DockerCheckText(src.Docker),
			NeedsAdmin: needsAdmin,
		},
	}
}

// Plan 是"装到哪 / Docker 怎样 / 要不要管理员 / 载荷是什么"的那一份结论。
type Plan struct {
	Root        string
	RootSource  string
	RootDefault string
	Docker      PlanDocker
	NeedsAdmin  bool
	Payload     PayloadInfo
}

// PlanDocker 是计划里的 Docker 一格：三档 + 算出来的文案与提权结论。
type PlanDocker struct {
	Kind       string
	Message    string
	NeedAsk    bool
	StateText  string
	StateColor string
	CheckText  string
	NeedsAdmin bool
}
