package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// Windows 计划任务统一放在这个前缀下（卸载/查询都用它，避免误删用户的其它任务）。
const TaskPrefix = "DeployFix"

// 机制名（与 `winservice.py` 的字面量**逐字相同**，用户可见文本里会出现）。
const (
	MechanismStartup       = "startup-folder"
	MechanismScheduledTask = "scheduled-task"
	MechanismSCM           = "scm"
	MechanismNSSM          = "nssm"
	MechanismXDGAutostart  = "xdg-autostart"
	MechanismSystemdUser   = "systemd-user"
)

// StartupEvidence 是真机实测的结论（决定了"免提权方案"到底该用哪个）。
//
// 真机实测（Windows 11 家庭中文版，**未提权**）：
//
//	schtasks /create /sc onlogon …                → Access is denied（Admin required）
//	schtasks /create /sc onlogon /ru <当前用户> …  → Access is denied
//	schtasks /create /tn DeployFix\x /sc onlogon … → Access is denied
//	schtasks /create /sc once /st 23:59 …          → **成功**（普通用户可建"定时"任务）
//	写 %APPDATA%\…\Startup\xxx.cmd                  → **成功**（登录时自动运行）
//
// 也就是说：**`schtasks` 的 `onlogon` 需要管理员**，第一版把它当"免提权方案"是错的
// （真机验收直接把它证伪）；Windows 上真正的免提权自启形态是**启动文件夹**。
const StartupEvidence = "真机实测：`schtasks /sc onlogon` 未提权会被拒（Access is denied），" +
	"启动文件夹未提权可写且登录即运行"

// ScOptionNote 是 `sc.exe` 的坑：`binPath=` 这类选项**等号后必须有空格**
// （写成 `binPath="..."` 会报错），用 argv 传（等号与值分成两个 token）正好满足这个要求
// —— 但别把它们拼成一个 token。
const ScOptionNote = "sc.exe 要求 `选项=` 后面有空格（写成 binPath=\"…\" 会失败）"

// IsWindows 复刻 `is_windows(platform_name)`：
// `(platform_name or sys.platform or "").lower()` 以 `win` 开头、或等于 `nt`。
func IsWindows(deps Deps, platformName string) bool {
	system := platformName
	if system == "" {
		system = deps.Platform()
	}
	system = strings.ToLower(system)
	return strings.HasPrefix(system, "win") || system == "nt"
}

// IsElevated 复刻 `is_elevated()`：回 `(值, 拿得到吗)`。
//
// Windows 上问的是 token 的 `TokenElevation`（**不是**"用户名是不是 Administrator"——
// 后者在 UAC 下**完全不可靠**：管理员账号的普通进程也是未提权的）。
// **非 Windows 上参考实现根本不 import ctypes**（直接 `return None`）—— 所以这里
// 也**不调用** TokenElevation（否则在 Linux 上会去碰一个不存在的原语）。
func IsElevated(deps Deps) (bool, bool) {
	if !IsWindows(deps, "") {
		return false, false
	}
	return deps.TokenElevation()
}

// TaskName 复刻 `task_name(name)`：带 `DeployFix\` 前缀，便于查询/卸载且不误伤。
func TaskName(name string) string {
	clean := strings.Trim(strings.TrimSpace(name), `\/`)
	if clean != "" {
		return TaskPrefix + `\` + clean
	}
	return TaskPrefix
}

// UnitName 复刻 `unit_name(name)`：统一加 `deployfix-` 前缀，避免和系统单元重名。
func UnitName(name string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(name), "deployfix-")
	if clean != "" {
		return "deployfix-" + clean + ".service"
	}
	return "deployfix.service"
}

// UserUnitPath 复刻 `user_unit_path(name, home=…)`：
// `Path(home or os.environ.get("HOME") or Path.home()) / ".config" / "systemd" / "user" / unit_name(name)`。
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

// StartupDir 复刻 `startup_dir(appdata=…)`：
// Windows 启动文件夹（**用户级、免提权**，登录时自动运行里面的东西）。
//
// `appdata` 空串 = 参考实现的 `None`（走 `APPDATA` 环境变量，再退回 `Path.home()`）。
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

// StartupEntryPath 复刻 `startup_entry_path(name, appdata=…)`。
func StartupEntryPath(deps Deps, name string, appdata string) string {
	return joinPath(StartupDir(deps, appdata), "deployfix-"+strings.TrimSpace(name)+".cmd")
}

// StartupEntryScript 复刻 `startup_entry_script(name, command, workdir=…)`：
// 启动文件夹里的 `.cmd`（登录时由资源管理器执行）。
//
// 带 `cd /d`（切盘符也行）+ 原命令；**不隐藏窗口**：项目自己的服务日志正好留在这里，
// 而且"隐藏窗口"那套（`STARTUPINFO` 的 SW_HIDE）在 v0.26.0 踩过坑，不在这里复用。
// **CRLF 结尾**（是 Windows 批处理）。
func StartupEntryScript(name string, command string, workdir string) string {
	lines := []string{"@echo off",
		"rem DeployFix 自启项：" + name + "（登录时运行；删掉本文件即取消）"}
	if workdir != "" {
		lines = append(lines, `cd /d "`+workdir+`"`)
	}
	lines = append(lines, command)
	return strings.Join(lines, "\r\n") + "\r\n"
}

// AutostartDir 复刻 `autostart_dir(home=…, xdg_config=…)`。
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

// AutostartEntryPath 复刻 `autostart_entry_path(name, home=…, xdg_config=…)`。
func AutostartEntryPath(deps Deps, name string, home string, xdgConfig string) string {
	return joinPath(AutostartDir(deps, home, xdgConfig),
		"deployfix-"+strings.TrimSpace(name)+".desktop")
}

// DesktopEntry 复刻 `desktop_entry(name, command, workdir=…, description=…)`：
// XDG autostart 的 `.desktop`（免 root，桌面登录时启动）。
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

// SystemdUserUnit 复刻 `systemd_user_unit(name, command, workdir=…, description=…)`：
// 用户级 systemd 单元（**免 root**：`systemctl --user`）。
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

// orDefault 复刻 Python 的 `a or b`（空串为假）。
func orDefault(value string, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// NSSMAvailable 复刻 `nssm_available(which=…)`：`bool(find("nssm"))`。
func NSSMAvailable(deps Deps) bool { return deps.Which("nssm") != "" }

// mechanismReason 是 `choose_mechanism` 里那张 `known` 表的键 → 展示名。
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

// ChooseMechanism 复刻 `choose_mechanism(...)` → `(mechanism, 理由)`。
//
// 规则（都有测试；**默认一律免提权**）：
//
//   - **显式 `prefer` 优先**；
//   - Windows **已提权** → SCM（真正的开机服务，不需要有人登录）；
//   - Windows **未提权** → **启动文件夹**（真机实测：任务计划的 `onlogon` 反而要管理员）；
//   - POSIX → **XDG autostart**（`~/.config/autostart/`，免 root；桌面环境登录时启动），
//     `systemd-user` 需要显式指定（更严格，但依赖用户 systemd 会话）。
//
// `elevated` 是 `bool | None`：`nil`（不知道）**按未提权处置**（与 Python 的假值语义一致）。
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

// SplitFirst 复刻 `_split_first(command)`：`shlex.split(command, posix=False)`。
//
// **posix=False 的语义**（照 CPython 的 `shlex`：`escape` 是空串、`commenters` 是 `#`
// 但 `comments=False`）：引号**保留在 token 里**、反斜杠**不是**转义、`#` 是普通字符、
// 空白（空格 / `\t` / `\r` / `\n`）在引号外切分；**引号不配对 → ValueError → 整串当一段**
// （参考实现的 `except ValueError: return [command]`）。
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

// Constants 是这一层的**口径常量表**（金标 `constants` 逐项对账）。
//
// 每一项都是会被用户 / 「应用和功能」/ 系统读到的口径 —— 少一项就是一个漂移入口。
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
