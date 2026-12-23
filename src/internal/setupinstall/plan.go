package setupinstall

// 计划面：**纯函数**部分（不读机器、不写盘、不起进程）。
//
// 注释里说的「参考实现」= Python 的 `win_setup_gui.SetupWindow`。
//
// # 从哪搬来（2026-12-16）
//
// 这一份原来在 `internal/setupgui/plan.go`，随自研 Setup 向导一起被删。Inno 的内层
// `DeployFix-Setup.exe /S` 仍然要报「装到哪 / Docker 三档 / 要不要管理员」，于是纯函数
// 那半搬到这里，**判据一条没删**（`plan_test.go` 逐档钉住）。
//
// # 三条口径（都是踩出来的，别随手改）
//
//	① 安装位置的次序照参考实现：`--root`（request）→ `DEPLOYFIX_SETUP_ROOT`（env）
//	   → `DEPLOYFIX_INSTALL_ROOT` / 平台默认位置（`client_installer.default_root`）；
//	② Docker 文案四档**逐档写全**（三档 kind + 未知）—— 漏一档不是"少一个分支"，
//	   而是整段静默失效（`go-lessons.md` 第 158 条）；
//	③ 「要不要管理员」**只在"本机没有 Docker、要去装"时为真**（v0.56.63 起的有意收窄）——
//	   启动一个已经装在机器上的 GUI 程序不需要提权，而参考实现把那一档也算成"要"，
//	   于是双击走的向导里"启动 Docker"那一步**必然** blocked（清单是 asInvoker）。

import "strings"

// DockerStateText 复刻 `win_setup_gui.SetupWindow._docker_state_text(plan)`：
// 返回（给用户看的正文, 配色）。四档（三档 kind + 未知）**逐档写全**。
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

// DockerCheckText 复刻 `_docker_check_text(plan)`（只有"本机没有"那一档是"现在安装"）。
func DockerCheckText(plan DockerPlan) string {
	if plan.Kind == DockerInstall {
		return "现在安装 Docker Desktop（含后台服务）"
	}
	return "现在启动 Docker 并等它就绪"
}

// DockerNeedsAdmin 是"这一步要不要管理员"：
//
//	`ready`   ⇒ 不要（引擎已在跑，直接复用）；
//	`start`   ⇒ **不要**（v0.56.63 起；见文件头的"有意收窄"）；
//	`install` ⇒ 要（装 Docker Desktop 本身要提权）。
func DockerNeedsAdmin(plan DockerPlan) bool { return plan.Kind == DockerInstall }

// SetupRootFromEnv 复刻 `win_setup.default_root_from_env()`：安装器专用覆盖
// （`DEPLOYFIX_SETUP_ROOT`；winget 场景下没法给 exe 传 `--dir`）。**空串 = 没设**。
func SetupRootFromEnv(environ func(string) string) string {
	if environ == nil {
		return ""
	}
	return strings.TrimSpace(environ("DEPLOYFIX_SETUP_ROOT"))
}

// InstallRootDefault 是「平台默认安装位置」的注入形状（`install.ClientDefaultRoot` 的薄包装）：
// 返回（路径, 来源），来源两档 `"env"` / `"default"`。
type InstallRootDefault func(platform string) (string, string)

// Plan 把底座给的原始事实 + 默认安装位置装配成一份计划。
//
// 取安装位置的次序**照参考实现**（`win_setup.main`）：
//
//	① `PlanSource.Root`（`--root` / Inno 的 `{app}`）  → `root_source = "request"`
//	② `DEPLOYFIX_SETUP_ROOT`（`default_root_from_env`） → `root_source = "env"`
//	③ `InstallRoot`（`client_installer.default_root`）  → `"env"`（有 `DEPLOYFIX_INSTALL_ROOT`）/`"default"`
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
	// 提权判定**只有一处**：要在这一步（不是 kind）就判掉，否则"已经是管理员"的机器上
	// 计划会显示"还需要提权"，用户点按钮才发现不用。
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
