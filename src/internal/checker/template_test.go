package checker_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
)

// CI 模板（deployfix check <项目> --init --ci 的产物）的判据。
//
// 为什么单列一个文件钉它：这串字节会进**用户的仓库**、被 GitHub Actions 直接执行 ——
// 它是本仓库少数「生成物即交付物」的地方之一。P5 卡把它从 Python 时代口径
// （python -m pip install ...）改成 **Go 时代口径**：
//
//	actions/checkout → 取得/构建 deployfix 二进制 → ./deployfix check .
//
// 这是**有意的契约变更**（Constants() 的 ci_template 随之变，金标 checker 域那条用例
// 由 lead 更新），所以这里逐条钉死「新口径是怎么个 Go 法」。
//
// 每条判据都写成**可反证**的形状：把模板换回 Python 时代口径（pip / python -m），
// 或者把构建目标改成一个不存在的包，下面几条会立刻红。
func TestCITemplateIsAValidGoEraWorkflow(t *testing.T) {
	steps := ciTemplateSteps(t)

	// ① 模板是**合法 YAML**，且结构是 GitHub Actions 的 jobs.check.steps[]。
	//    （能不能解析本身就是判据：缩进错一个空格，用户 push 上去 GitHub 就静默不跑。）
	if len(steps) < 4 {
		t.Fatalf("模板只有 %d 个 step —— 回归骨架被掏空了？", len(steps))
	}
	for index, step := range steps {
		uses, hasUses := step.Get("uses")
		run, hasRun := step.Get("run")
		if hasUses == hasRun {
			t.Errorf("第 %d 个 step 必须**恰好**有 uses 或 run 之一：%s", index+1, canonicalStep(step))
			continue
		}
		if hasUses {
			if text, _ := uses.(string); !strings.HasPrefix(text, "actions/") {
				t.Errorf("第 %d 个 step 的 uses 不是 actions/*：%q", index+1, text)
			}
			continue
		}
		// 可执行的 step 必须带 name：CI 日志里认人全靠它。
		if name, _ := step.Get("name"); name == "" {
			t.Errorf("第 %d 个 step 有 run 却没有 name", index+1)
		}
		if text, _ := run.(string); strings.TrimSpace(text) == "" {
			t.Errorf("第 %d 个 step 的 run 是空的", index+1)
		}
	}

	// ② 「按你的部署方式改写启动步骤」那段**必须保留** —— 模板给的是回归骨架，
	//    启动命令得用户按自己的部署形态填（这是这条模板唯一的用处，P5 卡点名要保留）。
	start := ciTemplateStepWithRun(t, steps, "docker compose up -d --build")
	if !strings.Contains(ciStepName(t, start), "启动服务（按部署方式改写）") {
		t.Errorf("启动步骤的 name 变了：%q", ciStepName(t, start))
	}
	for _, variant := range []string{
		"# compose  : docker compose up -d --build",
		"# script   : ./scripts/start.sh",
		"# systemd  : sudo systemctl start <unit>",
		"# local    : npm ci && npm run dev & / nohup <构建产物> &",
	} {
		if !strings.Contains(checker.CITemplate, variant) {
			t.Errorf("启动步骤的常见变体注释丢了：%q", variant)
		}
	}

	// ③ 取得二进制**两条路**都在：从源码构建（默认）与从 release 下载（注释里备选）。
	//    两条都写清楚，是为了让用户在没有 Go 工具链 / 想钉版本的场景下知道怎么改。
	for _, needle := range []string{
		"从源码构建", "从 release 下载", "releases/download", "deployfix-engine-", ".zip",
	} {
		if !strings.Contains(checker.CITemplate, needle) {
			t.Errorf("取得二进制的两条路没有写清楚，缺：%q", needle)
		}
	}

	// ④ 从源码构建那条路：checkout 仓库 → actions/setup-go 装工具链 → go build 产品入口。
	//    这里逐项对平，**并且**验证 build 的目标在模块里真的存在（死了就是 CI 里 no such package）。
	if !strings.Contains(checker.CITemplate, "actions/setup-go@v5") {
		t.Error("从源码构建这条路缺 actions/setup-go（CI 里没有 Go 工具链就编不出来）")
	}
	if !strings.Contains(checker.CITemplate, "go-version-file: .deployfix-src/src/go.mod") {
		t.Error("setup-go 没有按仓库的 go.mod 定版本（装了别的 Go 版本等于换了编译器口径）")
	}
	build := ciTemplateStepWithRun(t, steps, "go build")
	buildRun := ciStepRun(t, build)
	if !strings.Contains(buildRun, "./cmd/deployfix-client") {
		t.Errorf("go build 没有编**产品入口** cmd/deployfix-client：%q", buildRun)
	}
	if !strings.Contains(buildRun, "-o "+"\"$GITHUB_WORKSPACE/deployfix\"") {
		t.Errorf("go build 的落点不是工作区根 ./deployfix：%q", buildRun)
	}
	// build 指向的包必须真实存在（这条能抓住「模板指向一个不存在的 entry」）。
	moduleRoot := golden.Root() // src/internal/golden → ../.. = 模块根 src/
	if _, err := os.Stat(filepath.Join(moduleRoot, "cmd", "deployfix-client", "main.go")); err != nil {
		t.Errorf("模板 go build 的包在模块里不存在：%v", err)
	}
	if _, err := os.Stat(filepath.Join(moduleRoot, "go.mod")); err != nil {
		t.Errorf("模板 setup-go 引用的 go.mod 不存在：%v", err)
	}

	// ⑤ 最后一次 checkout 是「取 deployfix 源码」：项目自己的 checkout 在最前、源码那份带 path。
	if count := strings.Count(checker.CITemplate, "actions/checkout@v4"); count < 2 {
		t.Errorf("checkout 只有 %d 次 —— 项目与 deployfix 源码各要一次", count)
	}
	if !strings.Contains(checker.CITemplate, "repository: your-org/deployfix") ||
		!strings.Contains(checker.CITemplate, "path: .deployfix-src") {
		t.Error("取 deployfix 源码那一步没有写 repository/path（会把自己的仓库再 checkout 一遍）")
	}

	// ⑥ 结论行：最后一步必须真的跑 check，且用的是刚取得的 ./deployfix。
	last := steps[len(steps)-1]
	if run := ciStepRun(t, last); run != "./deployfix check ." {
		t.Errorf("最后一步不是 ./deployfix check .，而是 %q", run)
	}

	// ⑦ **Python 时代口径一个字节都不许留**：Go 版没有 Python 依赖，
	//    留着 pip 安装行 = 用户照抄模板必然在 CI 里失败（或者更糟：装回 Python 版跑 Go 的清单）。
	for _, forbidden := range []string{"pip install", "python -m", "python3 -m", "setup-python"} {
		if strings.Contains(checker.CITemplate, forbidden) {
			t.Errorf("模板里还留着 Python 时代的安装口径：%q", forbidden)
		}
	}
}

// ── 模板遍历小工具（都按「解析出来**真的**是这个形状」判，不做字符串猜）──────────

// ciTemplateSteps 解析模板，返回 jobs.check.steps。
func ciTemplateSteps(t *testing.T) []*pyjson.Object {
	t.Helper()
	parsed, err := pyyaml.SafeLoad(checker.CITemplate)
	if err != nil {
		t.Fatalf("CI 模板不是合法 YAML（GitHub Actions 会直接不跑）：%v", err)
	}
	document, ok := parsed.(*pyjson.Object)
	if !ok {
		t.Fatalf("CI 模板顶层不是映射：%T", parsed)
	}
	jobs := ciObjectField(t, document, "jobs")
	check := ciObjectField(t, jobs, "check")
	raw, present := check.Get("steps")
	if !present {
		t.Fatal("CI 模板的 jobs.check 里没有 steps")
	}
	list, ok := raw.([]any)
	if !ok {
		t.Fatalf("jobs.check.steps 不是列表：%T", raw)
	}
	steps := make([]*pyjson.Object, 0, len(list))
	for index, item := range list {
		step, ok := item.(*pyjson.Object)
		if !ok {
			t.Fatalf("第 %d 个 step 不是映射：%T", index+1, item)
		}
		steps = append(steps, step)
	}
	return steps
}

// ciTemplateStepWithRun 找到 run 正文里含 needle 的那一步。
func ciTemplateStepWithRun(t *testing.T, steps []*pyjson.Object, needle string) *pyjson.Object {
	t.Helper()
	for _, step := range steps {
		if strings.Contains(ciStepRun(t, step), needle) {
			return step
		}
	}
	t.Fatalf("模板里没有 run 含 %q 的 step", needle)
	return nil
}

// ciStepRun 取一步的 run 正文（没有 → 空串）。
func ciStepRun(t *testing.T, step *pyjson.Object) string {
	t.Helper()
	raw, present := step.Get("run")
	if !present {
		return ""
	}
	text, ok := raw.(string)
	if !ok {
		t.Fatalf("step 的 run 不是字符串：%T", raw)
	}
	return text
}

// ciStepName 取一步的 name（没有 → 空串）。
func ciStepName(t *testing.T, step *pyjson.Object) string {
	t.Helper()
	raw, present := step.Get("name")
	if !present {
		return ""
	}
	text, _ := raw.(string)
	return text
}

// ciObjectField 取一个必须是映射的字段。
func ciObjectField(t *testing.T, object *pyjson.Object, key string) *pyjson.Object {
	t.Helper()
	raw, present := object.Get(key)
	if !present {
		t.Fatalf("缺少字段 %q", key)
	}
	nested, ok := raw.(*pyjson.Object)
	if !ok {
		t.Fatalf("字段 %q 不是映射：%T", key, raw)
	}
	return nested
}

// TestOtherConstantsAreByteIdentical 把 P5 卡的「其它常量一个字节没变」写成判据。
//
// 改 CI 模板是**有意的契约变更**（只有 cid_template 那一项该动）；同一张 Constants()
// 表里其余每一项都是**用户可见结论的形状**（三个标记、清单与 workflow 的落点、
// compose ps 的 --format、三个超时、两道闸门名），P5 一个都不许碰。
//
// 这里逐项写**字面量**（不是引用常量自己跟自己比 —— 那样改了就测不出来），
// 所以任何一项被改动，这条立刻红并指出是哪一项。
func TestOtherConstantsAreByteIdentical(t *testing.T) {
	constants := checker.Constants()
	want := []struct {
		key   string
		value any
	}{
		{"check_file", "deployfix-check.yml"},
		{"ci_file", hostpath.Concat(hostpath.Concat(".github", "workflows"), "deployfix-check.yml")},
		{"compose_ps_format", "{{.Service}} {{.Status}}"},
		{"http_timeout_s", 6.0},
		{"gates.network", "DEPLOYFIX_CHECKER_ALLOW_NETWORK"},
		{"gates.write", "DEPLOYFIX_CHECKER_ALLOW_WRITE"},
		{"markers.ok", "✓"},
		{"markers.bad", "✗"},
		{"markers.hint", "[!]"},
		{"run_timeouts.compose_ps", int64(60)},
		{"run_timeouts.kubectl", int64(60)},
		{"run_timeouts.systemctl", int64(30)},
	}
	if checker.MarkOK != "✓" || checker.MarkBad != "✗" || checker.MarkHint != "[!]" {
		t.Errorf("三种标记变了：%q / %q / %q", checker.MarkOK, checker.MarkBad, checker.MarkHint)
	}
	for _, item := range want {
		got, present := constantPath(constants, item.key)
		if !present {
			t.Errorf("Constants() 里没有 %s 这一项", item.key)
			continue
		}
		if !sameConstant(got, item.value) {
			t.Errorf("%s 变了：%#v → %#v", item.key, item.value, got)
		}
	}
}

// constantPath 按 "a.b" 取 Constants() 里的嵌套项。
func constantPath(object *pyjson.Object, path string) (any, bool) {
	current := object
	parts := strings.Split(path, ".")
	for index, part := range parts {
		value, present := current.Get(part)
		if !present {
			return nil, false
		}
		if index == len(parts)-1 {
			return value, true
		}
		nested, ok := value.(*pyjson.Object)
		if !ok {
			return nil, false
		}
		current = nested
	}
	return nil, false
}

// sameConstant 比数值时放行 int/int64/float64 三档（http_timeout_s 是 6.0 的浮点口径，
// 超时那一族是未定型整数常量 ⇒ 落进 any 之后是 int）。
func sameConstant(got any, want any) bool {
	gotFloat, gotIsNumber := constantNumber(got)
	wantFloat, wantIsNumber := constantNumber(want)
	if gotIsNumber || wantIsNumber {
		return gotIsNumber && wantIsNumber && gotFloat == wantFloat
	}
	return got == want
}

// constantNumber 把 int / int64 / float64 折成 float64（其余类型原样不认）。
func constantNumber(value any) (float64, bool) {
	switch item := value.(type) {
	case int:
		return float64(item), true
	case int64:
		return float64(item), true
	case float64:
		return item, true
	}
	return 0, false
}

// canonicalStep 把一步折成一行（错误信息里指认用）。
func canonicalStep(step *pyjson.Object) string {
	text, err := pyjson.SerializeCompact(step)
	if err != nil {
		return "<无法序列化>"
	}
	return text
}
