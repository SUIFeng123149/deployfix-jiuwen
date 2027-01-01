package httpapi

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	// `s.mux.HandleFunc("GET /api/v1/health", s.health)`
	reHandleFunc = regexp.MustCompile(`HandleFunc\(\s*"([A-Z]+)\s+([^"]+)"`)
	// 文档表格行：`| GET | \`/api/v1/health\` | …`
	reDocRow    = regexp.MustCompile("(?m)^\\|\\s*(GET|POST|PATCH|DELETE|PUT)\\s*\\|\\s*`([^`]+)`")
	reDocCounts = regexp.MustCompile(`\*\*(\d+) 条路由里 (\d+) 条在这\*\*`)
)

func docsWebAPIPath(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("解析仓库根失败：%v", err)
	}
	p := filepath.Join(root, "docs", "dev", "web-api.md")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("读不到接口面文档，路径可能不对：%s（%v）", p, err)
	}
	return p
}

func codeRoutes(t *testing.T) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		// 只看生产源码：跳过测试文件与 golden/装配辅助
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		for _, m := range reHandleFunc.FindAllStringSubmatch(string(raw), -1) {
			out[m[1]+" "+m[2]] = true
		}
	}
	if len(out) == 0 {
		t.Fatal("一条路由都没扫到 —— 注册写法可能变了，请修本守卫的正则")
	}
	return out
}

func docRoutes(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(docsWebAPIPath(t))
	if err != nil {
		t.Fatalf("读文档失败：%v", err)
	}
	out := map[string]bool{}
	for _, m := range reDocRow.FindAllStringSubmatch(string(raw), -1) {
		out[m[1]+" "+m[2]] = true
	}
	if len(out) == 0 {
		t.Fatal("文档里一条路由都没解析到 —— 表格格式可能变了，请修本守卫的正则")
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestDocsCoverEveryRoute(t *testing.T) {
	code, doc := codeRoutes(t), docRoutes(t)
	var missing []string
	for _, k := range sortedKeys(code) {
		if !doc[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		t.Errorf("这些路由在 internal/httpapi 里注册了、但 docs/dev/web-api.md 没写：\n  %s\n"+
			"（加接口不写文档 = 这一层只有代码知道）", strings.Join(missing, "\n  "))
	}
}

func TestDocsHaveNoGhostRoutes(t *testing.T) {
	code, doc := codeRoutes(t), docRoutes(t)
	var ghost []string
	for _, k := range sortedKeys(doc) {
		if !code[k] {
			ghost = append(ghost, k)
		}
	}
	if len(ghost) > 0 {
		t.Errorf("docs/dev/web-api.md 里写了、但 internal/httpapi 里不存在的路由：\n  %s\n"+
			"（删接口忘了改文档会把人带沟里）", strings.Join(ghost, "\n  "))
	}
}

func TestDocsCountsMatch(t *testing.T) {
	raw, err := os.ReadFile(docsWebAPIPath(t))
	if err != nil {
		t.Fatalf("读文档失败：%v", err)
	}
	code := codeRoutes(t)
	total := len(code)
	v1 := 0
	for k := range code {
		if strings.HasPrefix(strings.SplitN(k, " ", 2)[1], "/api/v1/") {
			v1++
		}
	}
	m := reDocCounts.FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatalf("文档里没找到数量说明（形如 **%d 条路由里 %d 条在这**）—— 格式变了请同步本守卫", total, v1)
	}
	if m[1] != itoa(total) || m[2] != itoa(v1) {
		t.Errorf("文档里的数量说明过期了：文档写 %s 条路由 / %s 条在 v1，真实是 %d 条 / %d 条在 v1",
			m[1], m[2], total, v1)
	}
}
