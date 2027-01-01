package netproxy

import (
	"regexp"
	"strings"
)

type CloneFailure string

const (
	// CloneFailedAuth 私有仓库要凭据（或凭据无效）。
	CloneFailedAuth CloneFailure = "auth"
	// CloneFailedMissing 仓库不存在 / 地址写错（私有仓库没凭据时 GitHub 也回这一句）。
	CloneFailedMissing CloneFailure = "missing"
	// CloneFailedUnknown 认不出来。宁可归到未知，也不要硬塞进 auth。
	CloneFailedUnknown CloneFailure = "unknown"
)

// classifyAuthMarkers 是「要凭据」的指纹（子串，全部小写）。
var classifyAuthMarkers = []string{
	"could not read username",
	"terminal prompts disabled",
	"authentication failed",
	"permission denied (publickey)",
	"invalid username or password",
	"the requested url returned error: 401",
	"the requested url returned error: 403",
}

// ClassifyCloneFailure 按 git 的输出去分类（认不出 = unknown，不硬猜）。
func ClassifyCloneFailure(detail string) CloneFailure {
	lower := strings.ToLower(detail)
	for _, marker := range classifyAuthMarkers {
		if strings.Contains(lower, marker) {
			return CloneFailedAuth
		}
	}
	for _, marker := range classifyMissingMarkers {
		if strings.Contains(lower, marker) {
			return CloneFailedMissing
		}
	}
	// git 会把地址插进这句话中间（repository '<url>' not found），所以按两段判。
	if strings.Contains(lower, "repository") && strings.Contains(lower, "not found") {
		return CloneFailedMissing
	}
	return CloneFailedUnknown
}

// classifyMissingMarkers 是「仓库不在那儿」的指纹。
var classifyMissingMarkers = []string{
	"repository not found",
	"does not appear to be a git repository",
	"the requested url returned error: 404",
}

// privateRepoGuidance 是给用户看的下一步（具体命令，不是「请配置凭据」这种废话）。
var privateRepoGuidance = []string{
	"（这一步要的是「私有仓库的凭据」—— 产品把「等终端输入」关掉了，所以它不会停下来问）",
	"  · HTTPS：先配一次凭据助手：git config --global credential.helper store；" +
		"然后手动 git clone 一次这个仓库，用户名填账号、密码填个人访问令牌" +
		"（GitHub 在 Settings → Developer settings → Personal access tokens 生成；不是登录密码）",
	"  · SSH：git clone git@github.com:owner/repo.git —— 私钥要能被 ssh 找到" +
		"（ssh-add，或 ~/.ssh/config 里的 IdentityFile）",
	"  · 不要把令牌写进仓库地址（https://user:token@… 会留在 shell 历史与进程表里）；" +
		"本产品在输出里也会把这种地址脱敏成 https://user:***@…",
}

// withCloneGuidance 在认得出原因时补一段下一步；认不出就原样返回（不多说一句）。
func withCloneGuidance(detail string) string {
	switch ClassifyCloneFailure(detail) {
	case CloneFailedAuth:
		return detail + "\n" + strings.Join(privateRepoGuidance, "\n")
	case CloneFailedMissing:
		return detail + "\n（若是私有仓库：没凭据时 GitHub 也回 Repository not found ——" +
			"先按下面的办法配一次凭据再试）\n" + strings.Join(privateRepoGuidance, "\n")
	}
	return detail
}

// redactUserinfo 匹配 https://user:secret@host 里那段用户信息。
var redactUserinfo = regexp.MustCompile(`https?://[^/@\s:]+:[^/@\s]+@`)

var redactTokens = regexp.MustCompile(`(gh[pousr]_[A-Za-z0-9]{16,}|glpat-[A-Za-z0-9_-]{16,}|xox[abposr]-[A-Za-z0-9-]{10,})`)

func RedactCloneText(text string) string {
	if text == "" {
		return text
	}
	out := redactUserinfo.ReplaceAllStringFunc(text, func(match string) string {
		prefix := "http://"
		rest := match
		if strings.HasPrefix(match, "https://") {
			prefix = "https://"
			rest = match[len("https://"):]
		} else {
			rest = match[len("http://"):]
		}
		user := rest
		if index := strings.Index(rest, ":"); index >= 0 {
			user = rest[:index]
		}
		return prefix + user + ":***@"
	})
	return redactTokens.ReplaceAllString(out, "***")
}
