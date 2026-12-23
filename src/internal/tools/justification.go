package tools

import (
	"strings"
)

// 本文件钉一件事：`exec_command` 的 `justification` 写成占位符 = **没写**（v0.56.162）。
//
// 为什么要这一道：schema 把 `justification` 标成必填（`defaults.go` 的 required 表），
// 于是模型**总会**填点什么；填「占位：不适用」也算填了，审批就变成"闭着眼睛点同意"。
// 事故原话（`sbc66c7cd69` 那次复盘）：模型写 `node -e "while(true){...}"`，
// `justification` 给的是「占位：不适用」，命令是 T2、`approval.tier2=auto` ⇒ 没人看就跑了。
//
// 判据故意**保守**（宁缺勿编）：只认「整句就是这几个词」和「明显在占位的片段」，
// 不做长度、不做"看起来不像人话"的模糊判定 —— 把真实的一句话拦下来，比漏放一句更糟。

// placeholderJustifications 是「整句等于没写」的原话：
// 归一化（去首尾空白含全角空格、去句末标点、小写）之后**整句**比对。
var placeholderJustifications = map[string]bool{
	"":            true,
	"无":           true,
	"没有":          true,
	"略":           true,
	"不需要":         true,
	"不适用":         true,
	"占位":          true,
	"占位的":         true,
	"随便":          true,
	"随便写":         true,
	"-":           true,
	"--":          true,
	"—":           true,
	"－":           true,
	"n/a":         true,
	"na":          true,
	"none":        true,
	"null":        true,
	"nil":         true,
	"todo":        true,
	"tbd":         true,
	"placeholder": true,
}

// placeholderMarkers 是「一眼就知道在占位」的片段（子串、小写后匹配）。
//
// 刻意不收录的（怕误伤真实的一句话）：
//
//	· 「同上」—— 它指的是上一条的真实目的，不是白旗；
//	· 「测试」「test」整句 —— `npm test` 的理由写成「测试」是真话；
//	· 「todo」当子串 —— 「删掉代码里的 TODO 注释」是正经目的。
var placeholderMarkers = []string{
	"占位",
	"不适用",
	"测试用",
	"仅为测试",
	"placeholder",
}

// normalizeJustification 做整句比对前的归一化：去首尾空白（含全角空格）、
// 去句末标点（中文/全角/半角）、ASCII 小写。**只动两端**，中间一个字不碰。
func normalizeJustification(text string) string {
	shaped := strings.ReplaceAll(text, "\u3000", " ")
	shaped = strings.TrimSpace(shaped)
	// 句末标点与「只当占位的破折号/短横」一并去掉：`——`、`－`、`--` 都归一成空。
	shaped = strings.TrimRight(shaped, "。．.，,、；;！!？?…·—-－")
	shaped = strings.TrimSpace(shaped)
	return strings.ToLower(shaped)
}

// placeholderJustification 判断这句话是不是占位符，命中时回命中的那个词（给测试/日志用）。
func placeholderJustification(text string) (string, bool) {
	normalized := normalizeJustification(text)
	if placeholderJustifications[normalized] {
		if normalized == "" {
			return "（空）", true
		}
		return normalized, true
	}
	for _, marker := range placeholderMarkers {
		if strings.Contains(normalized, marker) {
			return marker, true
		}
	}
	return "", false
}

// justificationExcerpt 把原话截成一小段放进错误信息里：让模型看见**自己写了什么**，
// 否则它只会觉得"工具又无缘无故拒了"。空串给「（空）」，超过 40 个字符截断。
func justificationExcerpt(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "（空）"
	}
	runes := []rune(trimmed)
	if len(runes) <= 40 {
		return trimmed
	}
	return string(runes[:40]) + "…"
}

// justificationRefusal 是模型看到的那段话（拒这条命令的全部理由都在这）。
//
// 三件事必须都说到：① 你写的是占位符、我把它当没写；② **这条命令没有执行**
// （模型与用户都得分得清"拒了"和"跑了但失败"）；③ 该怎么改 —— 一句话说清目的与成功判据。
func justificationRefusal(raw string, display string) string {
	return "justification 写成了占位符（" + justificationExcerpt(raw) + "），等于没写 —— 这条命令**没有执行**：" + display + "\n" +
		"请用一句话说清「这条命令要达成什么 / 看到什么才算成功」，例如「看 8080 有没有人监听，判断服务起没起来」，然后重发同一条命令。\n" +
		"schema 把它标成必填，就是因为审批要拿它判断该不该放行；写「不适用」等于让人闭着眼睛点同意。"
}
