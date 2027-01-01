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

func TestCITemplateIsAValidGoEraWorkflow(t *testing.T) {
	steps := ciTemplateSteps(t)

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

	for _, needle := range []string{
		"从源码构建", "从 release 下载", "releases/download", "deployfix-engine-", ".zip",
	} {
		if !strings.Contains(checker.CITemplate, needle) {
			t.Errorf("取得二进制的两条路没有写清楚，缺：%q", needle)
		}
	}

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
	moduleRoot := golden.Root()
	if _, err := os.Stat(filepath.Join(moduleRoot, "cmd", "deployfix-client", "main.go")); err != nil {
		t.Errorf("模板 go build 的包在模块里不存在：%v", err)
	}
	if _, err := os.Stat(filepath.Join(moduleRoot, "go.mod")); err != nil {
		t.Errorf("模板 setup-go 引用的 go.mod 不存在：%v", err)
	}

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

	for _, forbidden := range []string{"pip install", "python -m", "python3 -m", "setup-python"} {
		if strings.Contains(checker.CITemplate, forbidden) {
			t.Errorf("模板里还留着 Python 时代的安装口径：%q", forbidden)
		}
	}
}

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
