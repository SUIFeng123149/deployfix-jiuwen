package cli

import (
	"strconv"
	"strings"

	"deployfix/src/internal/engine"
)

func commandEngineStart(deps Deps, values map[string][]string) int {
	config := loadConfigOrEmpty(deps)
	host := firstValue(values, "host")
	if host == "" {
		host = "127.0.0.1"
	}
	port := intValue(values, "port", 0)
	waitS := floatValue(values, "wait_s", engine.DefaultWaitS)
	info, err := deps.EngineStart(config, host, port, waitS)
	if err != nil {
		writeConsole(deps, "引擎启动失败："+err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 引擎已就绪 "+info.BaseURL()+"（pid "+strconv.Itoa(info.Pid)+
		"，v"+info.Version+"）\n")
	writeConsole(deps, "  协议面: "+info.BaseURL()+"/api/v1/capabilities\n")
	writeConsole(deps, "  token : "+deps.EngineTokenPath(config)+"（请求头 X-DeployFix-Token）\n")
	return ExitOK
}

func commandEngineStop(deps Deps, values map[string][]string) int {
	config := loadConfigOrEmpty(deps)
	timeout := floatValue(values, "timeout", engine.DefaultStopTimeoutS)
	stopped, err := deps.EngineStop(config, timeout)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if stopped {
		writeConsole(deps, "✓ 引擎已停止\n")
		return ExitOK
	}
	writeConsole(deps, "没有在运行的引擎\n")
	return ExitOK
}

func commandEngineStatus(deps Deps) int {
	config := loadConfigOrEmpty(deps)
	info, err := deps.EngineStatus(config)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if info == nil {
		writeConsole(deps, "引擎未运行（deployfix engine start 启动）\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 运行中 "+info.BaseURL()+"（pid "+strconv.Itoa(info.Pid)+
		"，启动于 "+info.StartedAt+"）\n")
	writeConsole(deps, "  token: "+deps.EngineTokenPath(nil)+"\n")
	return ExitOK
}

func commandEngineServe(deps Deps, values map[string][]string) int {
	host := "127.0.0.1"
	if items, ok := values["host"]; ok && len(items) > 0 {
		host = items[len(items)-1]
	}
	port := intValue(values, "port", 8988)
	if err := deps.EngineServe(host, port); err != nil {
		writeConsole(deps, "引擎前台运行失败："+err.Error()+"\n")
		return ExitBusiness
	}
	return ExitOK
}

func commandPickFolder(deps Deps, values map[string][]string) int {
	initial := ""
	if items := values["initial"]; len(items) > 0 {
		initial = items[len(items)-1]
	}
	return deps.PickFolder([]string{initial}, deps.Stdout)
}

func loadConfigOrEmpty(deps Deps) map[string]any {
	config, err := deps.LoadConfig()
	if err != nil || config == nil {
		return map[string]any{}
	}
	return config
}

func floatValue(values map[string][]string, name string, fallback float64) float64 {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return fallback
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(items[len(items)-1]), 64)
	if err != nil {
		return fallback
	}
	return parsed
}
