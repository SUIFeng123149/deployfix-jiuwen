package cli

import (
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/diag"
)

// ── `diag`（`cli/main.py::diag`，1525–1554）────────────────────────────────────
//
// 参考实现的六件事（顺序即契约）：
//
//	① `load_config()` 失败**不退出** —— 打一句黄字（"仍会打包，便于排查"）后按空配置继续
//	② `collect(app_cfg, with_selfcheck=…, sessions=…, log_tail_bytes=…, anonymize=…)`
//	③ `write_bundle(bundle, out)`
//	④ 绿字"✓ 诊断包已生成：<path>"
//	⑤ 暗色一行 `summary(bundle)`
//	⑥ 缺席项**最多 6 条**（`bundle.missing[:6]`）+ 最后那句脱敏提示
//
// 第 ① 条是这一条命令最容易接错的地方：**配置坏了也要出包**（诊断包本来就是给人排查用的）。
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

// systemDiag 装配 `diag` 的两条钩子（判据层 `internal/diag`）。
//
// `Collect` 与 `WriteBundle` 都在那一层（脱敏规则、zip 形状、manifest 对账都在里面），
// 本层只把 flag 折成 `CollectOptions` 并把两句话打出来。
//
// ⚠ **2026-10-08 修**：原来直接 `diag.System().Collect(...)`，而 `diag.System()` 是
// "生产用注入点"的**零值骨架** —— 它把 `Version` 写死 `"0.0.0"`、`RuntimeVersion` 写死
// `"unknown"`、`Platform` 写死 `"unknown"`。后果：`deployfix diag` 打出来的 `meta.json` 里
// **版本是假的**（`"deployfix": "0.0.0"` / `"python": "unknown"`），而发诊断包给人排障时
// 第一眼就是这三个字段。这里按 `internal/web` 那条路（引擎侧）同样把真实值接上。
func systemDiag(deps *Deps, ctx systemFacts) {
	deps.DiagCollect = func(opts diag.CollectOptions) *diag.Bundle {
		diagDeps := diag.System()
		// `deployfix.__version__` 的 Go 侧来源：`-X main.version=…` 折进 `Deps.Version`。
		diagDeps.Version = ctx.Version
		// 运行时版本：与 `internal/agentstdio/system.go` 同口径（去掉 `go` 前缀，
		// 金标里记的是 `1.22.x` 这种形状）。**键名仍叫 `python`**（`meta.json` 的键是
		// 冻结契约的一部分，改键名要升协议，不在这次修复范围内）。
		diagDeps.RuntimeVersion = strings.TrimPrefix(runtime.Version(), "go")
		diagDeps.Platform = runtime.GOOS
		return diagDeps.Collect(opts)
	}
	deps.DiagWrite = func(bundle *diag.Bundle, outDir string) (string, error) {
		return diag.WriteBundle(bundle, outDir, "", time.Now())
	}
}
