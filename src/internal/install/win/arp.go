package win

import "errors"

// ARPOptions 是 `register_arp` 的入参（对应它的四个关键字参数）。
type ARPOptions struct {
	// Root 是安装根（`InstallLocation` 与两条命令里的路径）。
	Root    string
	Version string
	SizeKB  int64
	// UninstallCmd 是显式给的卸载脚本路径（优先于 `<root>/uninstall.cmd`）。
	UninstallCmd string
}

type ARPResult struct {
	// Registered 对应 `register_arp` 的返回值。
	Registered bool
	// LastError 对应 `arp_last_error()`（空串 = 没出错）。
	LastError string
}

func ARPScript(deps Deps, opts ARPOptions) string {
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
		return ARPResult{Registered: false, LastError: deps.ErrorType(err) + ": " + err.Error()}
	}
	return ARPResult{Registered: true}
}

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
