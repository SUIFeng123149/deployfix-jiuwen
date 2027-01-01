package verify

import (
	"errors"
	"os"
	"strings"

	"deployfix/src/internal/winservice"
)

const (
	MechanismStartup       = winservice.MechanismStartup
	MechanismScheduledTask = winservice.MechanismScheduledTask
	MechanismSCM           = winservice.MechanismSCM
	MechanismNSSM          = winservice.MechanismNSSM
	MechanismXDGAutostart  = winservice.MechanismXDGAutostart
	MechanismSystemdUser   = winservice.MechanismSystemdUser
)

const (
	StartupEvidence = winservice.StartupEvidence
	ScOptionNote    = winservice.ScOptionNote
)

var (
	ErrWinserviceNoName    = errors.New("winservice.plan_install: 服务名不能为空")
	ErrWinserviceNoCommand = errors.New("winservice.plan_install: 常驻命令不能为空")
)

type ErrWinserviceUnknownMechanism struct {
	Mechanism string
}

func (e ErrWinserviceUnknownMechanism) Error() string {
	known := strings.Join([]string{MechanismStartup, MechanismScheduledTask, MechanismSCM,
		MechanismNSSM, MechanismXDGAutostart, MechanismSystemdUser}, " / ")
	return "winservice.plan_install 不认识的机制：" + e.Mechanism + "（只认 " + known + "）"
}

func winserviceDeps(getenv func(string) string) winservice.Deps {
	if getenv == nil {
		getenv = os.Getenv
	}
	return winservice.System(winservice.SystemOptions{Environ: getenv, GateEnv: getenv})
}

func PlanInstall(getenv func(string) string) PlanInstallFunc {
	deps := winserviceDeps(getenv)
	return func(name string, command string, platform string, elevated bool,
		prefer string) (WindowsPlan, error) {
		plan := winservice.PlanInstall(deps, name, command, winservice.PlanInstallOptions{
			PlatformName: platform,
			Elevated:     &elevated,
			Prefer:       prefer,
		})
		if plan.Mechanism == "" {
			switch plan.Reason {
			case "服务名不能为空":
				return WindowsPlan{}, ErrWinserviceNoName
			case "常驻命令不能为空":
				return WindowsPlan{}, ErrWinserviceNoCommand
			}
			return WindowsPlan{}, ErrWinserviceUnknownMechanism{Mechanism: prefer}
		}
		return WindowsPlan{
			Mechanism:     plan.Mechanism,
			Files:         planFiles(plan),
			Steps:         plan.Steps,
			ElevatedSteps: plan.ElevatedSteps,
		}, nil
	}
}

func planFiles(plan winservice.ServicePlan) []string {
	if plan.Files == nil {
		return nil
	}
	out := make([]string, 0, plan.Files.Len())
	for _, field := range plan.Files.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func StartupDir(getenv func(string) string) string {
	return winservice.StartupDir(winserviceDeps(getenv), "")
}

func StartupEntryPath(getenv func(string) string, name string) string {
	return winservice.StartupEntryPath(winserviceDeps(getenv), name, "")
}

func StartupEntryScript(name string, command string, workdir string) string {
	return winservice.StartupEntryScript(name, command, workdir)
}
