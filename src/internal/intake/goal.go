package intake

import (
	"regexp"
	"strings"
)

const GoalRunes = 400

var goalPathREs = []*regexp.Regexp{
	regexp.MustCompile(`(?:https?://|ssh://|file://|git@)[^` + pySpaceClass + urlPunctClass + `]+`),
	// Windows 盘符绝对路径：`D:\LabSystem`、`C:/x`。
	regexp.MustCompile(`[A-Za-z]:[\\/][^` + pySpaceClass + urlPunctClass + `]*`),
	// UNC：`\\host\share`。
	regexp.MustCompile(`\\\\[^` + pySpaceClass + urlPunctClass + `]*`),
	// `~` / `~/` 开头的家目录路径。
	regexp.MustCompile(`~[\\/][^` + pySpaceClass + urlPunctClass + `]*`),
	// `./` `../` 开头的相对路径。
	regexp.MustCompile(`\.{1,2}[\\/][^` + pySpaceClass + urlPunctClass + `]*`),
	regexp.MustCompile(`/[^` + pySpaceClass + urlPunctClass + `]*`),
}

var goalShellWords = []string{
	"部署这个项目", "部署一下", "部署起来", "安装一下", "装一下", "帮我", "帮忙",
	"部署", "安装", "装上", "装个", "起来", "一下", "这个项目", "麻烦", "请",
}

func ExtractGoal(text string, location *string) string {
	value := text
	if location != nil && *location != "" {
		value = strings.ReplaceAll(value, *location, " ")
	}
	for _, re := range goalPathREs {
		value = re.ReplaceAllString(value, " ")
	}
	for changed := true; changed; {
		changed = false
		for _, shell := range goalShellWords {
			if strings.Contains(value, shell) {
				value = strings.ReplaceAll(value, shell, " ")
				changed = true
			}
		}
	}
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
	if len([]rune(value)) < 2 {
		return ""
	}
	if len([]rune(value)) > GoalRunes {
		value = string([]rune(value)[:GoalRunes])
	}
	return value
}

// goalPunctClass 是判"这句话里没有要求"时一并剥掉的标点（中英文都收）。
const goalPunctClass = "，。！？；：、,.!?;:～~…·—*#`\"'“”‘’「」『』（）()【】《》<>+-=_"
