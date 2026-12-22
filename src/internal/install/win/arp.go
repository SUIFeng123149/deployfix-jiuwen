package win

import "errors"

// `win_setup.register_arp` / `unregister_arp` / `arp_last_error`（**ARP 条目**）。
//
// 这一份冻的是**写进用户注册表的那几个键名、值名、值类型与正文**，以及
// "卸载命令写哪一条"那条二选一 —— 「应用和功能」与 winget 都按它认这个包。
//
// **D4（提权步骤永不代跑）**：全程只碰 `HKCU`（见 `registry.go`），
// 需要管理员权限的动作（装 Docker、`sc create`）本层**只给可复制的命令**，不代跑。

// ARPOptions 是 `register_arp` 的入参（对应它的四个关键字参数）。
type ARPOptions struct {
	// Root 是安装根（`InstallLocation` 与两条命令里的路径）。
	Root string
	// Version 是 `DisplayVersion`（空串照参考实现写空串，不是省略这一项）。
	Version string
	// SizeKB 是 `EstimatedSize`（**0 与负数不同**：参考实现是 `if size_kb:`，
	// 0 为假 ⇒ **不写这一项**；非 0 就写）。
	SizeKB int64
	// UninstallCmd 是显式给的卸载脚本路径（优先于 `<root>/uninstall.cmd`）。
	UninstallCmd string
}

// ARPResult 是 arp 那两条的结果。
//
// **为什么把 `arp_last_error()` 折进返回值**：参考实现用一个模块级全局
// `_LAST_ARP_ERROR` 来回传"上一次为什么没成"。Go 侧**不留进程级可变状态**
// （它会跨调用、跨 goroutine 泄漏，而那个值只有**紧跟着的那一次读**有意义）——
// 所以这里把 `(bool, str)` 一起交回，语义与"调完立刻读 `arp_last_error()`"逐字等价。
type ARPResult struct {
	// Registered 对应 `register_arp` 的返回值。
	Registered bool
	// LastError 对应 `arp_last_error()`（空串 = 没出错）。
	LastError string
}

// ARPScript 复刻 `register_arp` 里那段"用谁来卸载"的二选一。
//
// 优先用安装目录里的 `uninstall.cmd`（它由 `client_installer` 生成，**知道该调谁**；
// v0.37.0 修过它：冻结产物忽略 `-m`，以前的写法会让"卸载"什么都不做），
// 没有才退回"装好的 exe 自己的 `uninstall-client`"。
//
// `cmd /c ""…""` 的双引号是 cmd 的既定写法（路径带空格时才不会被切碎）——
// **逐字节冻住**，别"顺手规范化"。
func ARPScript(deps Deps, opts ARPOptions) string {
	// **路径归一成 posix**（与 `internal/install` 同一条口径，§10.4 第 123 条）：
	// 这一层的路径会进契约（注册表里的 `InstallLocation` / 两条卸载命令的正文），
	// 不归一就会出现"同一句话里一半正斜杠一半反斜杠"（Windows 真机实测抓到过）。
	root := posix(opts.Root)
	scriptPath := opts.UninstallCmd
	if scriptPath == "" {
		scriptPath = joinPath(root, "uninstall.cmd")
	}
	scriptPath = posix(scriptPath)
	if deps.FS.IsFile(scriptPath) {
		return `cmd /c ""` + scriptPath + `""`
	}
	payload := joinPath(root, "app", "DeployFix", "DeployFix.exe")
	return `"` + payload + `" uninstall-client --root "` + root + `"`
}

// ARPValues 复刻 `register_arp` 里那个 `values` 字典（**顺序即写入顺序**）。
//
// 参考实现写的是一个 dict 字面量，`EstimatedSize` 在**最后**由 `if size_kb:` 追加 ——
// 所以金标里 `EstimatedSize` 永远排在第八项之后（不是插在中间）。
func ARPValues(deps Deps, opts ARPOptions) []RegistryValue {
	script := ARPScript(deps, opts)
	values := []RegistryValue{
		{Name: "DisplayName", Kind: RegistryKindSZ, Text: ARPDisplayName},
		{Name: "DisplayVersion", Kind: RegistryKindSZ, Text: opts.Version},
		{Name: "InstallLocation", Kind: RegistryKindSZ, Text: posix(opts.Root)},
		{Name: "Publisher", Kind: RegistryKindSZ, Text: ARPPublisher},
		{Name: "NoModify", Kind: RegistryKindDWORD, Number: 1},
		{Name: "NoRepair", Kind: RegistryKindDWORD, Number: 1},
		{Name: "UninstallString", Kind: RegistryKindSZ, Text: script},
		{Name: "QuietUninstallString", Kind: RegistryKindSZ, Text: script},
	}
	if opts.SizeKB != 0 {
		values = append(values, RegistryValue{
			Name: "EstimatedSize", Kind: RegistryKindDWORD, Number: opts.SizeKB})
	}
	return values
}

// RegisterARP 复刻 `win_setup.register_arp`：把安装写进 Windows「应用和功能」（HKCU）。
//
// 三条短路**必须同序**（金标逐条冻）：
//
//  1. `os.name != "nt"` → `"不是 Windows"`（这句是**用户会看到的实话**）；
//  2. `import winreg` 失败 → `"winreg 不可用：<原因>"`（只可能打包漏了）；
//  3. 闸门关着 → `"写注册表未执行（闸门未开：…=1）"`。
//
// 第 3 条**不在参考实现里**（那是本层新增的闸门），所以措辞走 `GateClosedError`，
// **不是** `"不是 Windows"` 那个形状 —— 用户看到的必须是"这一步没做"，
// 而不是一个指向错误病因的诊断（§10.4 第 182 条同族）。
func RegisterARP(deps Deps, opts ARPOptions) ARPResult {
	if deps.OSName() != "nt" {
		return ARPResult{Registered: false, LastError: "不是 Windows"}
	}
	if err := deps.WinregAvailable(); err != nil {
		return ARPResult{Registered: false, LastError: "winreg 不可用：" + err.Error()}
	}
	if GateClosedRegistry(deps.GateEnv) {
		return ARPResult{Registered: false, LastError: ErrRegistryGateClosed.Error()}
	}
	values := ARPValues(deps, opts)
	if err := deps.SetRegistryValues(RegistryHiveCurrentUser, ARPKey, values); err != nil {
		// 参考实现：`f"{type(exc).__name__}: {exc}"`。
		return ARPResult{Registered: false, LastError: deps.ErrorType(err) + ": " + err.Error()}
	}
	return ARPResult{Registered: true}
}

// UnregisterARP 复刻 `win_setup.unregister_arp`（**删不存在的不算失败**）。
//
// **多一个 `error` 返回**（有意差异，写在这里）：参考实现只回 `bool`，
// 而 `False` 在这条路上有三个完全不同的原因 —— "不是 Windows" / "winreg 不可用" /
// "删失败了"。调用点（`install.ClientUninstall` 那一句 `contextlib.suppress`）
// 在参考实现里把它们**全吞掉**，但本层要求"未执行 / 未迁移要响亮"（§10.4 第 75 条），
// 所以这里把原因交回给调用方，**由调用方决定吞不吞**。
func UnregisterARP(deps Deps) (bool, error) {
	if deps.OSName() != "nt" {
		return false, nil
	}
	if err := deps.WinregAvailable(); err != nil {
		return false, nil
	}
	if GateClosedRegistry(deps.GateEnv) {
		return false, ErrRegistryGateClosed
	}
	err := deps.DeleteRegistryKey(RegistryHiveCurrentUser, ARPKey)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrRegistryKeyNotFound):
		return true, nil
	}
	return false, err
}
