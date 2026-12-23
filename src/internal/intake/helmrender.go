package intake

// 本文件是 v0.56.143 的「helm 渲染预检」（`CURRENT.md` 产品能力缺口审查 P3）。
//
// # 为什么要有它
//
// 产品里**没有** helm install / upgrade 调用 —— 下发 chart 是模型用 `exec_command` 跑
// `helm install` 完成的（system_up.txt 的提示词就是这么教的）。于是 chart 里 values 写错、
// 模板引用了不存在的键、`include` 指向一个不存在的文件，这些**纯静态就能发现**的问题，
// 全都要等到 `helm install` 打到集群上、由 helm 在集群侧报错才暴露 —— 而那时的报错已经和
// 「集群连不上 / 权限不足 / CRD 没装」混在一起，定位成本高一个数量级。
//
// 这里在**接入（detect/discover）阶段**跑一次 `helm template`：不连集群、不碰集群，
// 纯静态渲染。渲染失败就把「哪个模板、第几行、什么错、多半是什么原因」写进接入警告，
// 用户在点「部署」之前就能看到。
//
// # 闸门与边界
//
//   - 走的是 intake 既有的 `Runner`（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`），**不新增注入点**：
//     闸门关着时静默跳过（"没做"不是"做失败"——与 D15 同一条纪律）；
//   - 没装 helm（`runner` 起不来）也只写一行「本项跳过，不据此判失败」；
//   - 只看 `Chart.yaml` 存在的目录，别的形态（compose / dockerfile）一行都不碰；
//   - **不**校验渲染出来的对象能不能被集群接受（那要 apiserver），也**不**代替 `kubectl diff`。

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// HelmRenderTimeout 是 `helm template` 的上限。
//
// 90 秒：最大的一类 chart（kube-prometheus-stack 那种 40+ 子 chart）在本机实测 10 秒上下；
// 留余量给慢磁盘与首次下载子 chart 的情况。超时不算渲染失败（见 RenderHelmChart）。
const HelmRenderTimeout = 90 * time.Second

// helmChartCandidates 是"chart 根目录"的候选相对路径（第一个存在 `Chart.yaml` 的就是它）。
//
// 只收常见布局：根目录、`chart/`、`charts/`（单 chart 仓库常见）、`deploy/chart/`。
// **不做递归搜索** —— 深挖整棵树在多仓库单测里很贵，而且 `output/`、`vendor/` 里的
// 第三方 chart 不是这个项目的交付物。
var helmChartCandidates = []string{
	"Chart.yaml",
	"chart/Chart.yaml",
	"charts/Chart.yaml",
	"deploy/chart/Chart.yaml",
}

// FindChartDir 返回 chart 根目录（没有就空串）。
func FindChartDir(d Deps, root string) string {
	if d.FS == nil {
		return ""
	}
	base := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(root), "\\", "/"), "/")
	if base == "" {
		return ""
	}
	for _, relative := range helmChartCandidates {
		if d.FS.Exists(base + "/" + relative) {
			return parentOfPath(base + "/" + relative)
		}
	}
	return ""
}

// parentOfPath 取父目录（纯词法，不碰盘）。
func parentOfPath(path string) string {
	if index := strings.LastIndex(path, "/"); index > 0 {
		return path[:index]
	}
	return path
}

// RenderHelmChart 在接入阶段静态渲染一次 chart。
//
// 返回 `ok=false` 时 `lines` 是给用户看的警告（已经归好类，可直接进 `warnings`）。
// 其余情况一律 `ok=true` 且 `lines` 为空 —— **只有正面证据（helm 真的报了错）才判失败**。
func RenderHelmChart(d Deps, root string) (bool, []string) {
	if !d.HelmRender || d.Runner == nil {
		return true, nil
	}
	chartDir := FindChartDir(d, root)
	if chartDir == "" {
		return true, nil
	}
	result, err := d.Runner([]string{"helm", "template", "deployfix-preview", chartDir,
		"--namespace", "default"}, HelmRenderTimeout)
	if err != nil {
		if errors.Is(err, ErrSubprocessGateClosed) {
			return true, nil
		}
		return true, []string{"helm 渲染预检没跑起来（" + err.Error() +
			"）—— 本项跳过，不据此判失败；要手动看渲染结果可以跑 helm template deployfix-preview " +
			chartDir}
	}
	if result.Code == 0 {
		return true, nil
	}
	return false, ExplainHelmRenderError(result.Stderr)
}

// helmLocationPattern 从 helm 的报错里抠出「模板文件:行号」。
//
// helm 3 的两种写法都认：
//
//	Error: execution error at (web/templates/deploy.yaml:12): ...
//	Error: YAML parse error on web/templates/svc.yaml:5: ...
//
// 只认 `.yaml` / `.yml` / `.tpl`：helm 也会在别的后缀上报错，但那不是"模板位置"。
var helmLocationPattern = regexp.MustCompile(`([^\s:()]+\.(?:ya?ml|tpl)):(\d+)`)

// ExplainHelmRenderError 把 helm 的 stderr 翻成「位置 + 原始错误 + 多半是什么原因」三行。
//
// 为什么不直接把 stderr 贴给用户：helm 的错误动辄几十行（每条都是 `Error: ...` 的重复），
// 而**真正有用的只有第一行里的位置**。这里只保留首条错误 + 一句人话提示。
func ExplainHelmRenderError(stderr string) []string {
	text := strings.TrimSpace(stderr)
	if text == "" {
		return []string{"helm 渲染预检失败，但 helm 一个字的错误也没输出 —— 手动跑一次 helm template 看看" +
			"（多半是 helm 自己崩了，而不是 chart 有问题）"}
	}
	primary := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Error:") {
			primary = trimmed
			break
		}
	}
	if primary == "" {
		for _, line := range strings.Split(text, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				primary = trimmed
			}
		}
	}
	out := []string{"helm 渲染预检失败：这个 chart 现在渲染不出可下发的清单" +
		"（接入阶段就发现了，不用等 helm install 在集群侧报错）"}
	if match := helmLocationPattern.FindStringSubmatch(primary); len(match) == 3 {
		out = append(out, "  出错位置："+match[1]+":"+match[2])
	}
	out = append(out, "  原始错误："+helmClipRunes(primary, 240))
	if hint := helmRenderHint(primary); hint != "" {
		out = append(out, "  提示："+hint)
	}
	return out
}

// helmRenderHint 按错误内容给一句「多半是什么原因」。
//
// 命中不了就**不给提示**（宁可少说一句，也不猜一个错方向让人白改）——
// 与 D81「先写观察、再写原因」同一条纪律。
func helmRenderHint(message string) string {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "values don't meet the specifications"),
		strings.Contains(lower, "unable to continue with update"):
		return "values.yaml 里某个值不符合 chart 的 values.schema.json（类型或取值范围不对）"
	case strings.Contains(lower, "execution error at"):
		return "模板执行出错：多半是引用了 values 里不存在的键，或者用了个当前 helm 版本没有的函数"
	case strings.Contains(lower, "not defined"):
		return "模板用了一个当前 helm 版本里没有的函数（helm 3 去掉了一批 2.x 的函数）"
	case strings.Contains(lower, "yaml parse error"),
		strings.Contains(lower, "error converting yaml to json"):
		return "渲染出来的 YAML 本身不合法（缩进 / 冒号 / 引号），看上面那个位置"
	case strings.Contains(lower, "chart.yaml"):
		return "chart 元数据（Chart.yaml）有问题"
	case strings.Contains(lower, "could not find"),
		strings.Contains(lower, "no such file"):
		return "模板里 include / template 引用的文件不存在"
	case strings.Contains(lower, "repository not found"),
		strings.Contains(lower, "failed to download"),
		strings.Contains(lower, "401"),
		strings.Contains(lower, "403"):
		return "chart 的依赖拉不下来（私有仓库要登录，或者镜像源连不上）"
	}
	return ""
}

// helmClipRunes 按**字符**截断（中文一个字算一个，不会切出半个字）。
func helmClipRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
