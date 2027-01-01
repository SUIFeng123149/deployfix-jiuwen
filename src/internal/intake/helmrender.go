package intake

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

const HelmRenderTimeout = 90 * time.Second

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

var helmLocationPattern = regexp.MustCompile(`([^\s:()]+\.(?:ya?ml|tpl)):(\d+)`)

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
