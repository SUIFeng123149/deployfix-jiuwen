package intake

import (
	"regexp"
	"strings"
)

// 本文件是 P1-⑤（v0.56.103）的落点：**用户的交付要求（goal）要有地方落**。
//
// # 要解决什么（用户原话）
//
// 「我告诉它让他前后端全都部署完成，结果 mysql 和 redis 都没给我配置」——
// 会话 `s9a53d4386f` 的根因链里有决定性的一环：`/api/ask` 的 `text`（用户那句话）
// 只被用来做意图分类与模板匹配（`ask.go` 的 `ClassifyIntent` / `Templates.Match`），
// **一个字节都没有进会话**（`SpawnSession(location, mission, appCfg, opts, mode)` 里没有它）。
// 于是用户写的"前后端全都部署完成"在模型眼里**根本不存在**，它只看到项目路径。
//
// 本文件提供那一句话的**提取器**：从自由文本里剥掉"位置"与空壳词，剩下的就是要求。
//
// # 两条纪律
//
//   - **剥不出东西就回空串**（不猜、不硬塞）。四条会真的起会话的金标用例
//     （`confirm_ok_dir` / `confirm_register_fails` / `confirm_dir_differs` /
//     `confirm_url_reuse_clone`）的 text 都是「把 <路径> 部署起来」这种空壳句 ——
//     剥完必须为空，否则 `deploy_options` 逐字节变红（金标 `ask` 域钉着）。
//   - **位置片段按"形状"剥**，不是只剥 `location` 那一个串：`confirm_url_reuse_clone`
//     的 text 里那个路径（`<LIVE_HOME>/clone`）与 `location`（`https://github.com/a/b`）
//     **不是同一个东西** —— 只剥 location 会把它留成"要求"。

// GoalRunes 用户原话的上限（码点）。超出就截断 —— 它是被塞进首条上下文消息的，
// 不能让它把 `user_requirements` 那一段撑爆（语境与 `requiredEvidenceRunes` 同族）。
const GoalRunes = 400

// goalPathREs 是"这是一段位置而不是一句要求"的形状（与界面侧 `normalizeLocationText`
// 放行的那几种形状同源，另加"看起来像路径的裸片段"）。
//
// 顺序即契约：URL 先于路径（URL 里一定含 `/`，反过来的话会被路径规则切碎）。
var goalPathREs = []*regexp.Regexp{
	// git / URL（含 `git@host:path`）—— 终止字符集与 `urlRE` 同族。
	regexp.MustCompile(`(?:https?://|ssh://|file://|git@)[^` + pySpaceClass + urlPunctClass + `]+`),
	// Windows 盘符绝对路径：`D:\LabSystem`、`C:/x`。
	regexp.MustCompile(`[A-Za-z]:[\\/][^` + pySpaceClass + urlPunctClass + `]*`),
	// UNC：`\\host\share`。
	regexp.MustCompile(`\\\\[^` + pySpaceClass + urlPunctClass + `]*`),
	// `~` / `~/` 开头的家目录路径。
	regexp.MustCompile(`~[\\/][^` + pySpaceClass + urlPunctClass + `]*`),
	// `./` `../` 开头的相对路径。
	regexp.MustCompile(`\.{1,2}[\\/][^` + pySpaceClass + urlPunctClass + `]*`),
	// `/opt/apps/demo` 这类**以斜杠开头**的绝对路径（放最后：它最宽）。
	regexp.MustCompile(`/[^` + pySpaceClass + urlPunctClass + `]*`),
}

// goalShellWords 是"句子的壳"：把位置剥掉之后剩下的这些词本身不构成要求。
//
// 只收**确定性高**的壳（"把 X 部署起来"那几种写法）；**不收**裸的"项目 / 部署"
// ——它们在别的句子里是实义词（"部署完成后要能登录"），收了就会把真要求切碎。
var goalShellWords = []string{
	"部署这个项目", "部署一下", "部署起来", "安装一下", "装一下", "帮我", "帮忙",
	"部署", "安装", "装上", "装个", "起来", "一下", "这个项目", "麻烦", "请",
}

// ExtractGoal 从用户那句话里提取"交付要求"（剥掉位置片段与空壳词）。
//
// 返回空串 = **这句话里没有要求**（只有位置与客套）——调用方据此**不写 goal 这一格**
// （`opts` 与首条上下文消息于是逐字节不变）。
func ExtractGoal(text string, location *string) string {
	value := text
	// ① 先把 `location` 那个串本身剥掉（它在 text 里多半是原样出现的）。
	if location != nil && *location != "" {
		value = strings.ReplaceAll(value, *location, " ")
	}
	// ② 再按**形状**把剩下的位置片段剥掉（`confirm_url_reuse_clone` 那种
	//    "location 是 URL、text 里写的却是另一个本地目录"的形状靠这一步）。
	for _, re := range goalPathREs {
		value = re.ReplaceAllString(value, " ")
	}
	// ③ 剥空壳词：反复扫到不动为止（"把 X 部署起来"剥掉"部署起来"之后
	//    还可能露出"部署"）。
	for changed := true; changed; {
		changed = false
		for _, shell := range goalShellWords {
			if strings.Contains(value, shell) {
				value = strings.ReplaceAll(value, shell, " ")
				changed = true
			}
		}
	}
	// ④ 去掉标点与空白（两侧与中间都去：剩下的要求按"内容"判有没有）。
	value = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if strings.ContainsRune(goalPunctClass, r) {
			return ' '
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	// ⑤ 少于 2 个码点 = 没有要求（单个字多半是剥剩下的残渣）。
	if len([]rune(value)) < 2 {
		return ""
	}
	// ⑥ 截断（**按码点**，同 `pytext.TruncateRunes` 的口径）。
	if len([]rune(value)) > GoalRunes {
		value = string([]rune(value)[:GoalRunes])
	}
	return value
}

// goalPunctClass 是判"这句话里没有要求"时一并剥掉的标点（中英文都收）。
const goalPunctClass = "，。！？；：、,.!?;:～~…·—*#`\"'“”‘’「」『』（）()【】《》<>+-=_"
