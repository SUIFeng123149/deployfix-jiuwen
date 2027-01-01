package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// Windows 计划任务统一放在这个前缀下（卸载/查询都用它，避免误删用户的其它任务）。
const TaskPrefix = "DeployFix"

const (
	MechanismStartup       = "startup-folder"
	MechanismScheduledTask = "scheduled-task"
	MechanismSCM           = "scm"
	MechanismNSSM          = "nssm"
	MechanismXDGAutostart  = "xdg-autostart"
	MechanismSystemdUser   = "systemd-user"
)

const StartupEvidence = "真机实测：`schtasks /sc onlogon` 未提权会被拒（Access is denied），" +
	"启动文件夹未提权可写且登录即运行"

const ScOptionNote = "sc.exe 要求 `选项=` 后面有空格（写成 binPath=\"…\" 会失败）"

func IsWindows(deps Deps, platformName string) bool {
	system := platformName
	if system == "" {
		system = deps.Platform()
	}
	system = strings.ToLower(system)
	return strings.HasPrefix(system, "win") || system == "nt"
}

func IsElevated(deps Deps) (bool, bool) {
	if !IsWindows(deps, "") {
		return false, false
	}
	return deps.TokenElevation()
}

func TaskName(name string) string {
	clean := strings.Trim(strings.TrimSpace(name), `\/`)
	if clean != "" {
		return TaskPrefix + `\` + clean
	}
	return TaskPrefix
}

func UnitName(name string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(name), "deployfix-")
	if clean != "" {
		return "deployfix-" + clean + ".service"
	}
	return "deployfix.service"
}

func UserUnitPath(deps Deps, name string, home string) string {
	base := home
	if base == "" {
		base = deps.Environ("HOME")
	}
	if base == "" {
		base = deps.HomeDir()
	}
	return joinPath(base, ".config", "systemd", "user", UnitName(name))
}

func StartupDir(deps Deps, appdata string) string {
	base := appdata
	if base == "" {
		base = deps.Environ("APPDATA")
	}
	if base == "" {
		base = joinPath(deps.HomeDir(), "AppData", "Roaming")
	}
	return joinPath(base, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
}

func StartupEntryPath(deps Deps, name string, appdata string) string {
	return joinPath(StartupDir(deps, appdata), "deployfix-"+strings.TrimSpace(name)+".cmd")
}

func StartupEntryScript(name string, command string, workdir string) string {
	lines := []string{"@echo off",
		"rem DeployFix 自启项：" + name + "（登录时运行；删掉本文件即取消）"}
	if workdir != "" {
		lines = append(lines, `cd /d "`+workdir+`"`)
	}
	lines = append(lines, command)
	return strings.Join(lines, "\r\n") + "\r\n"
}

func AutostartDir(deps Deps, home string, xdgConfig string) string {
	base := xdgConfig
	if base == "" {
		base = deps.Environ("XDG_CONFIG_HOME")
	}
	if base == "" {
		root := home
		if root == "" {
			root = deps.HomeDir()
		}
		base = joinPath(root, ".config")
	}
	return joinPath(base, "autostart")
}

func AutostartEntryPath(deps Deps, name string, home string, xdgConfig string) string {
	return joinPath(AutostartDir(deps, home, xdgConfig),
		"deployfix-"+strings.TrimSpace(name)+".desktop")
}

func DesktopEntry(name string, command string, workdir string, description string) string {
	lines := []string{"[Desktop Entry]",
		"Type=Application",
		"Name=" + orDefault(description, "DeployFix: "+name),
		"Exec=" + command}
	if workdir != "" {
		lines = append(lines, "Path="+workdir)
	}
	lines = append(lines, "X-GNOME-Autostart-enabled=true", "Terminal=true", "")
	return strings.Join(lines, "\n")
}

func SystemdUserUnit(name string, command string, workdir string, description string) string {
	lines := []string{"[Unit]",
		"Description=" + orDefault(description, "DeployFix: "+name),
		"After=default.target",
		"",
		"[Service]",
		"Type=simple",
		"ExecStart=" + command}
	if workdir != "" {
		lines = append(lines, "WorkingDirectory="+workdir)
	}
	lines = append(lines, "Restart=on-failure", "RestartSec=3",
		"", "[Install]", "WantedBy=default.target", "")
	return strings.Join(lines, "\n")
}

func orDefault(value string, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func NSSMAvailable(deps Deps) bool { return deps.Which("nssm") != "" }

func mechanismReason(prefer string) (string, bool) {
	switch prefer {
	case MechanismSCM:
		return "SCM 服务（需要管理员）", true
	case MechanismNSSM:
		return "nssm（需要管理员，且需先装 nssm）", true
	case MechanismScheduledTask:
		return "任务计划（`onlogon` 需要管理员；真机实测）", true
	case MechanismStartup:
		return "启动文件夹（免管理员，登录时运行）", true
	case MechanismSystemdUser:
		return "用户级 systemd（免 root，需用户 systemd 会话）", true
	case MechanismXDGAutostart:
		return "XDG autostart（免 root，桌面登录时运行）", true
	}
	return "", false
}

func ChooseMechanism(deps Deps, platformName string, elevated *bool, prefer string) (string, string) {
	if prefer != "" {
		if reason, known := mechanismReason(prefer); known {
			return prefer, "显式指定：" + reason
		}
		return "", "不认识的机制：" + prefer
	}
	if IsWindows(deps, platformName) {
		if elevated != nil && *elevated {
			return MechanismSCM, "已提权 → 用 SCM 服务（开机即跑，不需要有人登录）"
		}
		extra := ""
		if NSSMAvailable(deps) {
			extra = "（本机有 nssm，但它同样需要管理员，这里用不了）"
		}
		return MechanismStartup, "未提权 → 启动文件夹（登录时自动运行，免管理员）" + extra + "；" +
			StartupEvidence + "；想装成真正的 Windows 服务/开机自启，请用管理员终端跑 sc create"
	}
	return MechanismXDGAutostart, "POSIX：XDG autostart（`~/.config/autostart/`，免 root，桌面登录时启动）；" +
		"要开机即跑（无需登录）用 `--mechanism systemd-user` 或系统级 unit（需 root）"
}

func SplitFirst(command string) []string {
	out := []string{}
	current := strings.Builder{}
	quote := rune(0)
	hasToken := false
	for _, char := range command {
		switch {
		case quote != 0:
			current.WriteRune(char)
			hasToken = true
			if char == quote {
				quote = 0
			}
		case char == '\'' || char == '"':
			quote = char
			current.WriteRune(char)
			hasToken = true
		case char == ' ' || char == '\t' || char == '\r' || char == '\n':
			if hasToken {
				out = append(out, current.String())
				current.Reset()
				hasToken = false
			}
		default:
			current.WriteRune(char)
			hasToken = true
		}
	}
	if quote != 0 {
		return []string{command}
	}
	if hasToken {
		out = append(out, current.String())
	}
	return out
}

func Constants() *pyjson.Object {
	out := pyjson.NewObject()
	out.Set("TASK_PREFIX", TaskPrefix)
	out.Set("MECHANISM_STARTUP", MechanismStartup)
	out.Set("MECHANISM_SCHEDULED_TASK", MechanismScheduledTask)
	out.Set("MECHANISM_SCM", MechanismSCM)
	out.Set("MECHANISM_NSSM", MechanismNSSM)
	out.Set("MECHANISM_XDG_AUTOSTART", MechanismXDGAutostart)
	out.Set("MECHANISM_SYSTEMD_USER", MechanismSystemdUser)
	out.Set("STARTUP_EVIDENCE", StartupEvidence)
	out.Set("SC_OPTION_NOTE", ScOptionNote)
	return out
}
