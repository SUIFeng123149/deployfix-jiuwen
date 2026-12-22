package win

import (
	"errors"
	"io"
	"strings"

	"deployfix/src/internal/proc"
)

// 这一份是「装完之后**把妙手打开**」那条原语（第十九条轨道）。
//
// 参考实现 `src/deployfix/win_setup_gui.py::_open_app`（**只读参考，D52 冻结**）：
//
//	root = self.result.get("root") or self.var_root.get()
//	exe  = Path(str(root)) / "app" / "DeployFix" / "DeployFix.exe"
//	if exe.exists():
//	    subprocess.Popen([str(exe)], close_fds=True)
//
// 它是**GUI 壳的动作**（不是安装核心的动作）：装完之后要不要顺手把应用拉起来，只有界面知道。
// Go 侧对位 = `internal/setupinstall` 的生产壳（`RealActions`）—— 界面上的
// 「安装完成后自动打开妙手」勾选框（`InstallRequest.OpenAfter`）传到那里。

// ClientExePath 是"装好的客户端在哪"（`<root>/app/DeployFix/DeployFix.exe`）。
//
// 与 `arp.go` 的卸载串、`internal/install` 的装后自检、延迟替换脚本里的 `IMAGENAME eq
// DeployFix.exe` **同一份口径**：装完的落点只有这一个形状。
func ClientExePath(root string) string {
	return joinPath(root, "app", "DeployFix", "DeployFix.exe")
}

// ErrClientExeMissing 是"安装根里没有客户端 exe"那一档（响亮，不静默什么都不做）。
var ErrClientExeMissing = errors.New("win: 安装根里没有客户端 exe（`<root>/app/DeployFix/DeployFix.exe`）")

// LaunchClient 把装好的客户端拉起来（**非阻塞**：`Popen` 的口径，不等它退出）。
//
// 两道判据照参考实现：
//
//	① exe 不存在 ⇒ 回错（参考实现那支 `if exe.exists()` 的 else 什么都不做；
//	   Go 侧**响亮**——"勾了却没打开"必须是可解释的，见 docs §10.4 第 72 条）；
//	② `ShowWindow: true`：客户端是 GUI 子系统（`-H=windowsgui`）的程序，套上 `CREATE_NO_WINDOW`
//	   会把它的窗口藏掉（与 `systemDockerLaunch` 同一条理由）。
//
// 闸门：子进程那道（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，与全树**逐字节同名**）——
// 起进程这件事只有一种机器状态。
//
// 返回真的被拉起来的那个路径（调用方拿它写日志/进验收证据）。
func LaunchClient(deps Deps, root string) (string, error) {
	exe := ClientExePath(strings.TrimSpace(root))
	if exe == "" || !deps.FS.IsFile(exe) {
		return exe, ErrClientExeMissing
	}
	return exe, systemClientLaunch(deps.GateEnv)(exe)
}

// systemClientLaunch 起 GUI 进程的生产原语（与 `systemDockerLaunch` 同形）。
//
// 走 `internal/proc.Start`（**全树唯一的子进程入口**；本包源码守卫把 `os/exec` 列为禁区）。
func systemClientLaunch(getenv func(string) string) func(exe string) error {
	return func(exe string) error {
		if GateClosedSubprocess(getenv) {
			return ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		_, err := proc.Start([]string{exe}, proc.Options{ShowWindow: true}, io.Discard)
		return err
	}
}
