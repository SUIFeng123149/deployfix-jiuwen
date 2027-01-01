package intake

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func TestFactsOfKeepsKeyOrder(t *testing.T) {
	profile := models.NewProjectProfile("/proj")
	facts := FactsOf(&profile)
	want := []string{"root", "stack", "stacks", "deploy_method", "local_hint", "compose_file",
		"health_targets", "endpoints", "warnings", "port", "git_url", "head_commit"}
	got := fieldNames(facts)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("facts_of 的键序不对\n  got : %v\n  want: %v", got, want)
	}
	// 序列化出来的文本也得以 root 开头（响应体是文本契约，不只是键集）。
	text, err := pyjson.SerializeCompact(facts)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	if !strings.HasPrefix(text, `{"root":`) {
		t.Errorf("`facts_of` 的文本应当以 root 开头，实际：%s", firstN(text, 80))
	}
}

func TestDetectedFactsPutsOkFirst(t *testing.T) {
	profile := models.NewProjectProfile("/proj")
	text, err := pyjson.SerializeCompact(DetectedFacts(&profile))
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	if !strings.HasPrefix(text, `{"ok":true,"root":`) {
		t.Errorf("响应体应当以 `{\"ok\":true,\"root\":` 开头，实际：%s", firstN(text, 80))
	}
}

func TestFactsHealthTargetsLabelUsesPythonNone(t *testing.T) {
	port := 8080
	zero := 0
	service := "web"
	profile := models.NewProjectProfile("/proj")
	profile.HealthTargets = []models.HealthTarget{
		{Port: &port},
		{Port: &zero, ComposeService: &service},
	}
	facts := FactsOf(&profile)
	labels, _ := facts.Get("health_targets")
	got, err := pyjson.SerializeCompact(labels)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	if got != `["None:8080","web"]` {
		t.Errorf("health_targets 不对：%s", got)
	}
	if value, _ := facts.Get("port"); pyjson.CanonicalString(value) != "8080" {
		t.Errorf("port 应当是第一个非假值（8080），实际 %v", value)
	}
	onlyZero := models.NewProjectProfile("/proj")
	onlyZero.HealthTargets = []models.HealthTarget{{Port: &zero, ComposeService: &service}}
	value, _ := FactsOf(&onlyZero).Get("port")
	if pyjson.CanonicalString(value) != "0" {
		t.Errorf("只有 0 端口时应当给 0（0 是假值 → 跳过），实际 %v", value)
	}
}

func TestHostPathStrFollowsPathlib(t *testing.T) {
	cases := map[string]string{
		"":        ".",
		".":       ".",
		"/proj":   "/proj",
		"/proj/":  "/proj",
		"a//b/":   "a/b",
		"./x":     "x",
		"~/p":     "~/p",
		"a/../b":  "a/../b", // filepath.Clean 会给 "b"
		"/a/./b/": "/a/b",
		"../x":    "../x",
		"/":       "/",
		"中文 名/x":  "中文 名/x",
	}
	for input, want := range cases {
		if got := hostPathStr(input); got != want {
			t.Errorf("hostPathStr(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// TestPathlibStemMatchesRepoNameEdges `_repo_name` 的那几个边界（`.git` / `repo.` / `...` / 空）。
func TestPathlibStemMatchesRepoNameEdges(t *testing.T) {
	cases := map[string]string{
		"https://github.com/a/my-repo.git": "my-repo",
		"https://github.com/a/b/":          "b",
		"https://github.com/":              "github",
		"https://x/...":                    "repo",
		"https://x/.git":                   "git",
		"https://x/repo.":                  "repo",
		"":                                 "repo",
		"https://host/我的 项目.git":           "repo",
	}
	for input, want := range cases {
		if got := RepoName(input); got != want {
			t.Errorf("RepoName(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// TestLooksLikeProjectNeedsPrefixesOrExistingPath 只有"存在的路径"或"git URL"才算已有项目。
func TestLooksLikeProjectNeedsPrefixesOrExistingPath(t *testing.T) {
	// 这里的 `Deps` 只需要两个注入点（前缀判定 + `expanduser().exists()`）。
	deps := Deps{
		DetectFS:   emptyDetectFS{},
		ExpandUser: func(path string) string { return path },
	}
	for _, location := range []string{"https://x/y", "http://x/y", "git@x:y", "ssh://x/y"} {
		if !deps.LooksLikeProject(location) {
			t.Errorf("%q 应当算已有项目（URL 前缀）", location)
		}
	}
	if deps.LooksLikeProject("file:///srv/bare.git") {
		t.Error("`file://` 不在这一层的前缀表里（要真存在才算）")
	}
	if deps.LooksLikeProject("/nope") {
		t.Error("不存在的路径不算已有项目")
	}
}

// emptyDetectFS 是"什么都没有"的只读文件系统（内部测试用得到的那几个问法）。
type emptyDetectFS struct{}

func (emptyDetectFS) Exists(string) bool              { return false }
func (emptyDetectFS) IsFile(string) bool              { return false }
func (emptyDetectFS) IsDir(string) bool               { return false }
func (emptyDetectFS) ListDir(string) []string         { return nil }
func (emptyDetectFS) Glob(string, string) []string    { return nil }
func (emptyDetectFS) RGlob(string, string) []string   { return nil }
func (emptyDetectFS) ReadText(string) (string, error) { return "", nil }
func (emptyDetectFS) OpenText(string) (string, error) { return "", nil }
func (emptyDetectFS) Resolve(path string) string      { return path }

// fieldNames 保序对象的键（顺序敏感的地方用它，别用 CanonicalString）。
func fieldNames(obj *pyjson.Object) []string {
	out := make([]string, 0, obj.Len())
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// firstN 截断（报错文案用）。
func firstN(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
