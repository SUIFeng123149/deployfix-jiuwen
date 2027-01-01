package win

import (
	"errors"
	"io"
	"strings"

	"deployfix/src/internal/proc"
)

func ClientExePath(root string) string {
	return joinPath(root, "app", "DeployFix", "DeployFix.exe")
}

// ErrClientExeMissing 是"安装根里没有客户端 exe"那一档（响亮，不静默什么都不做）。
var ErrClientExeMissing = errors.New("win: 安装根里没有客户端 exe（`<root>/app/DeployFix/DeployFix.exe`）")

func LaunchClient(deps Deps, root string) (string, error) {
	exe := ClientExePath(strings.TrimSpace(root))
	if exe == "" || !deps.FS.IsFile(exe) {
		return exe, ErrClientExeMissing
	}
	return exe, systemClientLaunch(deps.GateEnv)(exe)
}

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
