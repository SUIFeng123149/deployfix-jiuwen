package intake

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 本文件是 `discover` 本机面的**单元测试**（内部包：`hostPathStr` / `pathlibStem` 不导出，
// 金标只能间接覆盖它们）。
//
// 金标覆盖的是**参考实现的行为**；这里补两件金标不适合做的事：
//   - 顺序类契约（`facts_of` 的键序、`/api/v1/detect` 响应体的 `ok` 在最前）——
//     `CanonicalString` 会按键排序，看不见顺序（docs §10.4 第 49 条）；
//   - 路径词法的边界（`Path("")` → `"."`、`..` 不被吃掉 —— `filepath.Clean` 会吃掉它）。

// TestFactsOfKeepsKeyOrder `facts_of` 的键序 = 参考实现那个 dict 字面量。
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

// TestDetectedFactsPutsOkFirst `/api/v1/detect` 的响应体是 `{"ok": True, **facts_of(profile)}`
// —— `ok` 必须**在最前**（参考实现的字典展开顺序）。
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

// TestFactsHealthTargetsLabelUsesPythonNone 复刻 `f"{t.compose_service}:{t.port}"`：
// **缺 compose_service 时是 `"None:8080"`**（f-string 打的是属性原值），而 `port` 为 0 时
// 走另一条分支（`t.compose_service or ""` → 空串被丢）。
func TestFactsHealthTargetsLabelUsesPythonNone(t *testing.T) {
	port := 8080
	zero := 0
	service := "web"
	profile := models.NewProjectProfile("/proj")
	profile.HealthTargets = []models.HealthTarget{
		{Port: &port},                           // compose_service 缺 → `None:8080`
		{Port: &zero, ComposeService: &service}, // port 0 是假值 → 只留服务名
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
	// `port` 取**第一个非假值**的 port（0 被跳过）。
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

// TestHostPathStrFollowsPathlib 路径词法是**宿主语义**（`Path(text)` 的构造期归一）。
//
// `..` **原样保留**（`filepath.Clean` 会吃掉它 —— 那是改行为，docs §10.4 第 37/41/51 条）。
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
	// `file://` 不在 `looks_like_project` 的前缀表里（与 `looks_like_git_url` 故意不同）——
	// 它要真的"存在"才算。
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
