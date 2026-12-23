package httpapi

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 本文件是 `docs/dev/web-api.md` 的**文档守卫**（2026-10-08 新增）。
//
// ## 为什么要有它
//
// 这一层有 55 条路由，注册散在 `httpapi.go` 的 `routes()` 里（每条还包在
// `if s.deps.X != nil` 里，见 `wiring_test.go`）。"加了接口忘了写文档"或"删了接口文档还留着"
// 都只有使用者会撞到 —— 让它变成红灯，而不是靠人记得。
//
// ⚠ 在这条守卫之前，`tests/test_docs_web_api.py` 的注释**声称**存在一条
// `TestRoutesMatchTheDocumentedTable` 在比 Go 路由与本文档 —— **它并不存在**（全仓零命中）。
// 于是文档那时候比的是**已归档的 Python 参考实现** `web/app.py`（按 D52 留在 `python-reference/`），
// 结果是"文档 51 条 / 真正在跑的 Go 55 条"长期不一致，**而且两边都没人管**。
// 本文件就是把那句声明兑现：**比的是真正注册路由的那段 Go 代码**。
//
// ## 比什么（三条）
//
//  1. `routes()` 注册的每条 (方法, 路径) 文档里必须有；
//  2. 文档里的每条 (方法, 路径) 必须真的注册（防"幽灵路由"把人带沟里）；
//  3. 文档 §2 标题那句"**N 条路由里 M 条在这**"必须与真实数量一致（数字最容易过期）。
//
// 读源码而不用 `Server` 实例枚举，是**故意的**：`New(Deps{})` 传零值 Deps 时几乎所有路由
// 都不注册（全 nil），枚举不出完整表；而这里要守的正是"**全部可能注册的路由**"这份契约。

var (
	// `s.mux.HandleFunc("GET /api/v1/health", s.health)`
	reHandleFunc = regexp.MustCompile(`HandleFunc\(\s*"([A-Z]+)\s+([^"]+)"`)
	// 文档表格行：`| GET | \`/api/v1/health\` | …`
	reDocRow = regexp.MustCompile("(?m)^\\|\\s*(GET|POST|PATCH|DELETE|PUT)\\s*\\|\\s*`([^`]+)`")
	// 文档 §2 标题里的数量说明
	reDocCounts = regexp.MustCompile(`\*\*(\d+) 条路由里 (\d+) 条在这\*\*`)
)

// docsWebAPIPath 定位 `docs/dev/web-api.md`。
//
// 目录形状：`<repo>/src/internal/httpapi` ⇒ 从包目录往上数三层到仓库根。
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

// codeRoutes 从**生产源码**里读出全部可能注册的 (方法, 路径)。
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

// docRoutes 读出文档表格里登记的全部 (方法, 路径)。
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

// TestDocsCoverEveryRoute —— 代码里注册的路由，文档必须都写。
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

// TestDocsHaveNoGhostRoutes —— 文档里写的路由必须真的注册。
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

// TestDocsCountsMatch —— 文档 §2 标题那句数量说明必须与真实数量一致。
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
