package intake

import (
	"regexp"
	"strings"
)

var cloneTargetRE = regexp.MustCompile(
	`(?i)(?:目标目录|克隆到|clone\s+(?:to|into)|target\s+dir(?:ectory)?)` +
		`[` + pySpaceClass + `]*[:：=]?[` + pySpaceClass + `]*` +
		`((?:[A-Za-z]:[\\/]|\\\\|~/|\.{1,2}[\\/]|/)` +
		`[^` + pySpaceClass + `\"'，。；;]+)`)

// ExtractCloneTarget returns a clone target explicitly named by the user.
// It only recognizes a labelled directory containing a known absolute/relative
// path shape; arbitrary path-looking prose is not guessed as a target.
func ExtractCloneTarget(text string) string {
	match := cloneTargetRE.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	target := strings.TrimRight(strings.TrimSpace(match[1]), `.,;:!?，。；：！？`)
	if target == "" {
		return ""
	}
	return target
}
