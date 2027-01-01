package cli

import (
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/diag"
)

func commandDiag(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, "配置有问题（仍会打包，便于排查）："+err.Error()+"\n")
		appConfig = map[string]any{}
	}
	outDir := firstValue(values, "out")
	if outDir == "" {
		outDir = "."
	}

	bundle := deps.DiagCollect(diag.CollectOptions{
		Config:        appConfig,
		WithSelfcheck: flagValue(values, "selfcheck"),
		Sessions:      intValue(values, "sessions", 20),
		LogTailBytes:  intValue(values, "log_tail", diag.DefaultLogTailBytes),
		Anonymize:     flagValue(values, "anonymize"),
	})
	path, err := deps.DiagWrite(bundle, outDir)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 诊断包已生成："+path+"\n")
	writeConsole(deps, diag.Summary(bundle)+"\n")
	if len(bundle.Missing) > 0 {
		limit := len(bundle.Missing)
		if limit > 6 {
			limit = 6
		}
		for _, item := range bundle.Missing[:limit] {
			writeConsole(deps, "  · 缺席 "+item["item"]+"："+item["reason"]+"\n")
		}
	}
	writeConsole(deps, "提示：包内配置与 token 已脱敏；对外分享可再加 --anonymize 抹掉用户名\n")
	return ExitOK
}

func systemDiag(deps *Deps, ctx systemFacts) {
	deps.DiagCollect = func(opts diag.CollectOptions) *diag.Bundle {
		diagDeps := diag.System()
		// `deployfix.__version__` 的 Go 侧来源：`-X main.version=…` 折进 `Deps.Version`。
		diagDeps.Version = ctx.Version
		diagDeps.RuntimeVersion = strings.TrimPrefix(runtime.Version(), "go")
		diagDeps.Platform = runtime.GOOS
		return diagDeps.Collect(opts)
	}
	deps.DiagWrite = func(bundle *diag.Bundle, outDir string) (string, error) {
		return diag.WriteBundle(bundle, outDir, "", time.Now())
	}
}
