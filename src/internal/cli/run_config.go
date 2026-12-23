package cli

import (
	"errors"

	"deployfix/src/internal/config"
	"deployfix/src/internal/eval"
	"deployfix/src/internal/pyjson"
)

// ── `init` / 裸 `config`（`cli/main.py` 78–95 与 2455–2478）────────────────────
//
// 这两条是"配置面"的命令体：判据层早就迁完了（`internal/config` 的
// `WriteDefaultConfig` / `LoadConfig` / `ParseTOML` 与 `internal/settings` 的整份 spec），
// 第十批之前一直**只差装配**（`notMigrated` 里挂着"命令体本轮未接"）。
//
// 逐条照参考实现：
//
//	init   写默认配置（已存在且没 `--force` → 那句黄字 + 退出码 1）→ 一个 Panel
//	config 不带子命令时：先 `load_config()`（失败 → 红字 + 1），
//	       再 `--all` 或文件不存在 → 打**深合并后的**配置；否则打**用户文件**的原始 TOML
//
// 一处**有意差异（登记在 docs_section）**：`print_json(data=…)` 在参考实现里走 Python
// `dict` 的**插入序**（TOML 文件序 / 默认值模板序），而 `internal/config` 交回的是
// `map[string]any`（Go 没有插入序）⇒ 本层用 `pyjson.Indent`（**按键排序**）保证输出
// **确定**。这与 `config_list` 那条已登记的缺口同源（有序 TOML 解码是另一条判据）。

// commandInit `cli/main.py::init`（78–95）。
//
// 参考实现两句：`write_default_config(force=force)`；失败（`FileExistsError`）→
// `console.print(f"[yellow]{exc}[/yellow]")` + `raise typer.Exit(code=1)`；
// 成功 → `Panel(正文, title="deployfix init")`。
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

// commandConfig `cli/main.py::config_cmd`（2455–2478）：**不带子命令**时的回调。
//
// 三条分支逐字照抄（顺序也是契约）：
//  1. `load_config()` 失败 → 红字 + 退出码 1（**先于**下面两条分支）；
//  2. `--all` 或 `CONFIG_FILE` 不存在 → 打深合并后的配置；
//  3. 否则读**用户文件**的原始 TOML（解析失败 → 红字 + 退出码 1）。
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
		// 参考实现：`if show_all or not CONFIG_FILE.exists()` → 打 `app_cfg`。
		return writeJSON(deps, appConfig)
	}
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	return writeJSON(deps, userConfig)
}

// writeJSON 是 `console.print_json(data=…)` 的对位（`pyjson.Indent`，两个空格；
// **不**折行 —— 与 `config get` 那条同一条口径，见 `richtable.go::writeConsole` 的注释）。
func writeJSON(deps Deps, value any) int {
	text, err := pyjson.Indent(value, "  ")
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	writeText(deps.Stdout, text+"\n")
	return ExitOK
}

// renderWrappedPanel 先按 rich 的换行口径把面板正文折到**内宽**，再交给 `RenderPanel`。
//
// 为什么需要它：`RenderPanel` 对正文行做的是 `TruncateCells(fold)`（**硬裁**），而 rich 的
// `Panel` 正文是 `Text`（`DEFAULT_OVERFLOW="fold"` ⇒ `divide_line(fold=True)` 先**折行**再排版）。
// 正文里有长句（`init` 的两句提示就是）时不先折行会被裁掉半句 —— 那是**用户可见**的差异。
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

// systemConfig 装配 `init` / 裸 `config` 两条命令的钩子。
//
// 文件原语说明：本层**不许 import 那个 os 包**（源码守卫 `TestLayerOwnsNoPrimitive`），
// 所以"用户配置文件在不在 / 原始 TOML"借 `internal/eval` 已导出的 `OSFS`
// （它就是 `internal/eval` 自己的生产文件系统，与 `RunScenario` 用的是同一个实现）。
func systemConfig(deps *Deps, ctx systemFacts) {
	configFile := ctx.ConfigFile

	deps.InitConfig = func(force bool) (string, error) {
		path, err := config.WriteDefaultConfig(configFile, force)
		if err != nil {
			if errors.Is(err, config.ErrConfigExists) {
				// 参考实现的 `FileExistsError(f"{path} 已存在，使用 --force 覆盖")` 原话；
				// `config` 包为了让调用方能 `errors.Is` 而多带了前缀，这里还原用户可见的那句。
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
