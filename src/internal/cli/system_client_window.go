package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/tray"
	"deployfix/src/internal/winres"
)

func clientShellOptions(shell clientshell.ShellOptions, ctx systemFacts,
	browser clientshell.BrowserOpener) clientshell.ShellOptions {
	if shell.WindowOpener == nil {
		shell.WindowOpener = clientWindowOpener(systemClientHostProbes(ctx, browser))
	}
	if shell.NativeWindow == nil && shell.WindowOpener != nil {
		shell.NativeWindow = clientNativeWindowOpener(ctx)
	}
	if shell.Splash == nil && shell.WindowOpener != nil {
		shell.Splash = clientshell.SystemSplashStarter(ctx.Environ)
	}
	if shell.TrayIcon == nil && shell.NativeWindow != nil {
		shell.TrayIcon = clientTrayIcon(ctx)
	}
	return shell
}

func clientTrayIcon(ctx systemFacts) func(tray.Options) (*tray.Icon, error) {
	dataPath := nativewindow.DataPathFor(ctx.Home)
	return func(opts tray.Options) (*tray.Icon, error) {
		opts.IconID = winres.GroupIconID
		opts.DataPath = dataPath
		return tray.Start(opts)
	}
}

func clientNativeWindowOpener(ctx systemFacts) clientshell.NativeWindowOpener {
	return func(request clientshell.WindowOpenRequest) (nativewindow.Window, error) {
		title := request.Title
		if title == "" {
			title = nativewindow.DefaultTitle
		}
		return nativewindow.Start(nativewindow.Options{
			Title:    title,
			Width:    clientshell.AppWindowWidth,
			Height:   clientshell.AppWindowHeight,
			Center:   true,
			IconID:   winres.GroupIconID,
			DataPath: nativewindow.DataPathFor(ctx.Home),
		})
	}
}

func clientWindowOpener(probes clientshell.HostProbes) clientshell.WindowOpener {
	return func(request clientshell.WindowOpenRequest) (string, error) {
		return clientWindowBackend(clientshell.ChooseHost(probes, request.URL))
	}
}

func clientWindowBackend(decision clientshell.HostDecision) (string, error) {
	switch decision.Tier {
	case clientshell.HostWindow:
		return clientshell.WindowNative, nil
	case clientshell.HostBrowser:
		return clientshell.WindowBrowser, nil
	}
	return "", nil
}

func systemClientHostProbes(ctx systemFacts,
	browser clientshell.BrowserOpener) clientshell.HostProbes {
	return clientshell.HostProbes{
		WindowPath: func() (string, bool) {
			return clientshell.FindEdge(clientshell.EdgeProbe{
				Environ:  ctx.Environ,
				Exists:   hostPathIsExecutable,
				LookPath: hostLookPath,
			})
		},
		WindowCandidates: func() []string { return clientshell.EdgeCandidates(ctx.Environ) },
		StartWindow:      hostStartAppWindow,
		OpenBrowser:      browser,
		Logf:             clientWindowLogf(ctx.Stderr),
	}
}

func hostPathIsExecutable(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	return shellenv.LookPath(path) != ""
}

// hostLookPath 是 `where msedge` 那一档（`LookPath` 兜底）。
func hostLookPath(name string) (string, bool) {
	found := shellenv.LookPath(name)
	return found, found != ""
}

func clientAppWindowArgv(exe string, url string) []string {
	return append(clientshell.EdgeAppArgv(exe, url), clientshell.AppWindowSizeFlag())
}

func hostStartAppWindow(exe string, url string) error {
	if strings.TrimSpace(exe) == "" {
		return errNoAppWindowHost
	}
	_, err := proc.Start(clientAppWindowArgv(exe, url), proc.Options{ShowWindow: true}, io.Discard)
	return err
}

var errNoAppWindowHost = errors.New("客户端壳：没有 Edge 应用窗口的宿主程序（`msedge.exe`）")

func clientWindowLogf(out io.Writer) func(string, ...any) {
	if out == nil {
		out = discard{}
	}
	return func(format string, args ...any) {
		_, _ = fmt.Fprintf(out, "clientshell: "+format+"\n", args...)
	}
}
