package cli

import (
	"errors"

	"deployfix/src/internal/config"
	"deployfix/src/internal/eval"
	"deployfix/src/internal/pyjson"
)

func commandInit(deps Deps, values map[string][]string) int {
	path, err := deps.InitConfig(flagValue(values, "force"))
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	panel := RichPanel{
		Title: "deployfix init",
		Body: []string{
			"配置文件: " + path,
			"",
			"请编辑 [llm.providers] 填入 api_key（或确认本地 Ollama 可用）；",
			"embedding.mode 默认 local（bge-small-zh-v1.5，ONNX 免 GPU），可切换为 api。",
		},
	}
	writeLines(deps.Stdout, renderWrappedPanel(panel, deps.width()))
	return ExitOK
}

func commandConfig(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if flagValue(values, "show_all") {
		return writeJSON(deps, appConfig)
	}
	userConfig, exists, err := deps.ConfigUserValues()
	if !exists {
		return writeJSON(deps, appConfig)
	}
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	return writeJSON(deps, userConfig)
}

func writeJSON(deps Deps, value any) int {
	text, err := pyjson.Indent(value, "  ")
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	writeText(deps.Stdout, text+"\n")
	return ExitOK
}

func renderWrappedPanel(panel RichPanel, width int) []string {
	inner := width - 4
	if inner < 1 {
		inner = 1
	}
	wrapped := make([]string, 0, len(panel.Body))
	for _, line := range panel.Body {
		wrapped = append(wrapped, divideLogical(line, inner, true)...)
	}
	panel.Body = wrapped
	return RenderPanel(panel, width)
}

func systemConfig(deps *Deps, ctx systemFacts) {
	configFile := ctx.ConfigFile

	deps.InitConfig = func(force bool) (string, error) {
		path, err := config.WriteDefaultConfig(configFile, force)
		if err != nil {
			if errors.Is(err, config.ErrConfigExists) {
				return "", &config.ConfigError{Msg: configFile + " 已存在，使用 --force 覆盖"}
			}
			return "", err
		}
		return path, nil
	}

	deps.ConfigUserValues = func() (map[string]any, bool, error) {
		fs := eval.OSFS{}
		if !fs.Exists(configFile) {
			return nil, false, nil
		}
		text, err := fs.ReadText(configFile)
		if err != nil {
			return nil, true, &config.ConfigError{Msg: "读取配置失败: " + configFile + " — " + err.Error()}
		}
		table, err := config.ParseTOML(text, configFile)
		if err != nil {
			return nil, true, err
		}
		return table, true, nil
	}
}
