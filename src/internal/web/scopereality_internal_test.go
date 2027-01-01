package web

import (
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func normPath(value string) string {
	return strings.ToLower(path.Clean(strings.ReplaceAll(value, "\\", "/")))
}

// fakeDetectFS 是一份"盘上有什么"的只读替身（`intake.DetectFS` 的最小实现）。
type fakeDetectFS struct {
	dirs  map[string]bool
	files map[string]bool
	texts map[string]string
}

func newFakeDetectFS() *fakeDetectFS {
	return &fakeDetectFS{dirs: map[string]bool{}, files: map[string]bool{}, texts: map[string]string{}}
}

func (f *fakeDetectFS) norm(p string) string { return normPath(p) }

func (f *fakeDetectFS) dir(p string) *fakeDetectFS {
	cleaned := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	for current := cleaned; current != "" && current != "." && current != "/"; {
		f.dirs[normPath(current)] = true
		parent := path.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return f
}

func (f *fakeDetectFS) file(p string, text string) *fakeDetectFS {
	f.dir(path.Dir(strings.ReplaceAll(p, "\\", "/")))
	f.files[normPath(p)] = true
	if text != "" {
		f.texts[normPath(p)] = text
	}
	return f
}

func (f *fakeDetectFS) placeholderUnit(dir string) *fakeDetectFS {
	f.dir(path.Join(dir, "src"))
	return f.file(path.Join(dir, "README.md"), "仓库地址：https://gitee.com/yudaocode/x")
}

// realSourceUnit 造出"真源码在"的形状（`package.json` + 非空 `src/`）。
func (f *fakeDetectFS) realSourceUnit(dir string) *fakeDetectFS {
	f.file(path.Join(dir, "package.json"), `{"name":"x"}`)
	return f.file(path.Join(dir, "src", "main.js"), "console.log(1)")
}

func (f *fakeDetectFS) buildOutput(dir string) *fakeDetectFS {
	return f.file(path.Join(dir, "dist", "index.html"), "<html></html>")
}

func (f *fakeDetectFS) Exists(p string) bool { return f.IsFile(p) || f.IsDir(p) }
func (f *fakeDetectFS) IsFile(p string) bool { return f.files[normPath(p)] }
func (f *fakeDetectFS) IsDir(p string) bool  { return f.dirs[normPath(p)] }

func (f *fakeDetectFS) ListDir(p string) []string {
	if !f.IsDir(p) {
		return nil
	}
	base := normPath(p)
	if base != "/" {
		base += "/"
	}
	self := normPath(p)
	out := []string{}
	add := func(key string) {
		if key == self {
			return
		}
		if strings.HasPrefix(key, base) && !strings.Contains(strings.TrimPrefix(key, base), "/") {
			out = append(out, key)
		}
	}
	for key := range f.dirs {
		add(key)
	}
	for key := range f.files {
		add(key)
	}
	return out
}

func (f *fakeDetectFS) Glob(base string, pattern string) []string {
	out := []string{}
	for _, item := range f.ListDir(base) {
		if ok, _ := path.Match(pattern, path.Base(item)); ok {
			out = append(out, item)
		}
	}
	return out
}

func (f *fakeDetectFS) RGlob(base string, pattern string) []string {
	out := []string{}
	prefix := normPath(base)
	for key := range f.files {
		if strings.HasPrefix(key, prefix) {
			if ok, _ := path.Match(pattern, path.Base(key)); ok {
				out = append(out, key)
			}
		}
	}
	return out
}

func (f *fakeDetectFS) ReadText(p string) (string, error) {
	text, present := f.texts[normPath(p)]
	if !present {
		return "", fmt.Errorf("no such file: %s", p)
	}
	return text, nil
}

func (f *fakeDetectFS) OpenText(p string) (string, error) { return f.ReadText(p) }

func (f *fakeDetectFS) Resolve(p string) string {
	return path.Clean(strings.ReplaceAll(p, "\\", "/"))
}

// 编译期确认这份替身真的满足注入面（漏一个方法就在这里红，而不是在某个遥远的调用点）。
var _ intake.DetectFS = (*fakeDetectFS)(nil)

// ── 造件 ────────────────────────────────────────────────────────────────────

func realityUnit(label string, source string, missing string, runtime string) *pyjson.Object {
	item := pyjson.NewObjectFrom(
		pyjson.F("label", label),
		pyjson.F("kind", "frontend"),
		pyjson.F("source", source),
		pyjson.F("evidence", "yudao-ui/"+label+"/README.md:3"),
	)
	if missing != "" {
		item.Set("missing_path", missing)
	}
	if runtime != "" {
		item.Set("runtime", runtime)
	}
	return item
}

// realityRuntime 造一次对账的运行时现场。
func realityRuntime(root string, fs intake.DetectFS, ports []int, components []string) scopeRuntime {
	plan := []string{"【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3（用户勾选范围）"}
	return scopeRuntime{
		root:           root,
		fs:             fs,
		observedPorts:  ports,
		componentNames: components,
		approvedPlan:   plan,
	}
}

func realitySeededWatcher(root string, fs intake.DetectFS, ports []int, components []string,
	observed []*pyjson.Object) *scopeWatcher {
	watcher := &scopeWatcher{
		root:     root,
		detectFS: fs,
		session:  newScopeSession(),
	}
	extra := realityRuntime(root, fs, ports, components)
	watcher.realityExtra = &extra
	watcher.mu.Lock()
	watcher.observed, watcher.fired = observed, true
	watcher.mu.Unlock()
	return watcher
}

func findVerdict(t *testing.T, verdicts []ScopeUnitVerdict, name string) ScopeUnitVerdict {
	t.Helper()
	for _, verdict := range verdicts {
		if verdict.Name == name {
			return verdict
		}
	}
	t.Fatalf("判决里没有 %q（实际 %v）", name, verdictNames(verdicts))
	return ScopeUnitVerdict{}
}

func verdictNames(verdicts []ScopeUnitVerdict) []string {
	out := make([]string, 0, len(verdicts))
	for _, verdict := range verdicts {
		out = append(out, verdict.Name+":"+verdict.Status)
	}
	return out
}

func assertStatus(t *testing.T, verdicts []ScopeUnitVerdict, name string, status string,
	reasonContains ...string) {
	t.Helper()
	got := findVerdict(t, verdicts, name)
	if got.Status != status {
		t.Fatalf("%s 的状态：期望 %q，实际 %q（理由：%v）",
			name, status, got.Status, got.Reasons)
	}
	joined := strings.Join(got.Reasons, "\n")
	for _, want := range reasonContains {
		if !strings.Contains(joined, want) {
			t.Errorf("%s 的理由里缺少 %q：\n%s", name, want, joined)
		}
	}
}

func TestRealityNothingDoneIsReportedEvenWhenPlanMentionsIt(t *testing.T) {
	root := "/proj/yudao"
	fs := newFakeDetectFS().placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	unit := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "")

	runtime := realityRuntime(root, fs, []int{48080}, nil)
	if !mentionedInText(strings.Join(runtime.approvedPlan, "\n"), "yudao-ui-admin-vue3") {
		t.Fatal("造件有误：获批计划里必须提到这个单元（靶心的前提）")
	}
	verdicts := scopeRealityVerdicts([]*pyjson.Object{unit}, runtime)

	assertStatus(t, verdicts, "yudao-ui-admin-vue3", ScopeStatusNothing,
		"只有占位 README / 空目录", "没找到构建产物", "没有任何在跑的证据")

	watcher := realitySeededWatcher(root, fs, []int{48080}, nil, []*pyjson.Object{unit})
	full := scopeRealityNotice(watcher, watcher.ObservedUnits())
	if !strings.HasPrefix(full, "⚠ 未完成：") {
		t.Fatalf("必须顶格（deployed.json 的 last_message 只留前 400 字符），实际开头：%q", full)
	}
	for _, want := range []string{"实际什么都没做", "yudao-ui-admin-vue3", "计划里写过它不等于做了它"} {
		if !strings.Contains(full, want) {
			t.Errorf("顶格提示里缺少 %q：\n%s", want, full)
		}
	}
	head := []rune(full + strings.Repeat("后端部署细节。", 200))
	if len(head) > 400 {
		head = head[:400]
	}
	if !strings.Contains(string(head), "yudao-ui-admin-vue3") {
		t.Error("顶格提示落在前 400 字符之外 —— 那就等于又被截掉了")
	}
}

func TestRealityUndeterminableIsSaidHonestly(t *testing.T) {
	root := "/proj/yudao"

	// 甲：源码在（真源码），不声明端口、没有在跑的观测。
	fsA := newFakeDetectFS().realSourceUnit(scopeJoinPath(root, "apps", "portal"))
	unitA := realityUnit("portal", "https://gitee.com/example/portal", "", "")
	verdictsA := scopeRealityVerdicts([]*pyjson.Object{unitA},
		realityRuntime(root, fsA, []int{48080}, nil))
	assertStatus(t, verdictsA, "portal", ScopeStatusUndeterminable,
		"没有任何“在跑”的硬证据", "无法判定")
	noticeA := scopeRealityNotice(realitySeededWatcher(root, fsA, []int{48080}, nil,
		[]*pyjson.Object{unitA}), []*pyjson.Object{unitA})
	if !strings.HasPrefix(noticeA, "⚠ 无法判定：") {
		t.Errorf("判不出来要走「⚠ 无法判定」那一档，实际：%q", noticeA)
	}
	if strings.Contains(noticeA, "⚠ 未完成") {
		t.Errorf("判不出来**不许**写成「未完成」（那是假警报）：%q", noticeA)
	}
	if !strings.Contains(noticeA, "portal") {
		t.Errorf("必须点名是哪个单元：%q", noticeA)
	}

	fsB := newFakeDetectFS()
	unitB := realityUnit("ghost", "", "./apps/ghost", "")
	verdictsB := scopeRealityVerdicts([]*pyjson.Object{unitB},
		realityRuntime(root, fsB, []int{48080}, nil))
	assertStatus(t, verdictsB, "ghost", ScopeStatusNothing, "本地找不到它的源码目录")
	noticeB := scopeRealityNotice(realitySeededWatcher(root, fsB, []int{48080}, nil,
		[]*pyjson.Object{unitB}), []*pyjson.Object{unitB})
	if !strings.HasPrefix(noticeB, "⚠ 未完成：") {
		t.Errorf("源码没到 + 没构建 + 没在跑 ⇒ 顶格「未完成」，实际：%q", noticeB)
	}
	verdictsC := scopeRealityVerdicts([]*pyjson.Object{unitB},
		realityRuntime(root, nil, []int{48080}, nil))
	assertStatus(t, verdictsC, "ghost", ScopeStatusUndeterminable, "无法判定")
}

func TestRealityRunningIsNeverReported(t *testing.T) {
	root := "/proj/yudao"

	// 甲：端口快照里有它的端口（`runtime` 声明 8080，快照里也有 8080）。
	fsA := newFakeDetectFS().realSourceUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	unitA := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "8080")
	verdictsA := scopeRealityVerdicts([]*pyjson.Object{unitA},
		realityRuntime(root, fsA, []int{48080, 8080}, nil))
	assertStatus(t, verdictsA, "yudao-ui-admin-vue3", ScopeStatusRunning, "真在跑：端口 8080")
	if notice := scopeRealityNotice(realitySeededWatcher(root, fsA, []int{48080, 8080}, nil,
		[]*pyjson.Object{unitA}), []*pyjson.Object{unitA}); notice != "" {
		t.Errorf("真在跑的单元**一个字节都不许报**，实际：%q", notice)
	}

	fsB := newFakeDetectFS().realSourceUnit(scopeJoinPath(root, "apps", "portal"))
	unitB := realityUnit("portal", "https://gitee.com/example/portal", "", "")
	verdictsB := scopeRealityVerdicts([]*pyjson.Object{unitB},
		realityRuntime(root, fsB, []int{48080}, []string{"d:/x/portal"}))
	assertStatus(t, verdictsB, "portal", ScopeStatusRunning, "已在「已接入组件」里登记")
	if notice := scopeRealityNotice(realitySeededWatcher(root, fsB, []int{48080}, []string{"d:/x/portal"},
		[]*pyjson.Object{unitB}), []*pyjson.Object{unitB}); notice != "" {
		t.Errorf("已登记的单元**一个字节都不许报**，实际：%q", notice)
	}

	fsC := newFakeDetectFS().buildOutput(scopeJoinPath(root, "apps", "bundle"))
	unitC := realityUnit("bundle", "", "./apps/bundle", "")
	verdictsC := scopeRealityVerdicts([]*pyjson.Object{unitC},
		realityRuntime(root, fsC, []int{48080}, nil))
	if got := findVerdict(t, verdictsC, "bundle"); got.Status == ScopeStatusNothing {
		t.Errorf("有构建产物的单元不许被判成「什么都没做」：%v", got.Reasons)
	}

	if notice := scopeRealityNotice(realitySeededWatcher(root, nil, nil, nil, nil), nil); notice != "" {
		t.Errorf("没探到任何单元时必须回空串，实际 %q", notice)
	}
}

func TestRealityDeclaredPortNotObservedIsReported(t *testing.T) {
	root := "/proj/yudao"
	fs := newFakeDetectFS().placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	unit := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "8080")

	verdicts := scopeRealityVerdicts([]*pyjson.Object{unit},
		realityRuntime(root, fs, []int{48080}, nil))
	assertStatus(t, verdicts, "yudao-ui-admin-vue3", ScopeStatusNothing,
		"声明用端口 8080", "不在", "真跑通过的访问点")

	notice := scopeRealityNotice(realitySeededWatcher(root, fs, []int{48080}, nil,
		[]*pyjson.Object{unit}), []*pyjson.Object{unit})
	if !strings.HasPrefix(notice, "⚠ 未完成：") {
		t.Errorf("端口没在监听是**可判定的缺口**，必须顶格报，实际：%q", notice)
	}
	for _, want := range []string{"实际什么都没做", "8080", "yudao-ui-admin-vue3"} {
		if !strings.Contains(notice, want) {
			t.Errorf("提示里缺少 %q：\n%s", want, notice)
		}
	}
	if strings.Contains(notice, "无法判定") {
		t.Errorf("端口这条是硬判据，不该落进「无法判定」那一档：%q", notice)
	}

	fsReal := newFakeDetectFS().realSourceUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	verdictsReal := scopeRealityVerdicts([]*pyjson.Object{unit},
		realityRuntime(root, fsReal, []int{48080}, nil))
	assertStatus(t, verdictsReal, "yudao-ui-admin-vue3", ScopeStatusUndeterminable,
		"没有任何“在跑”的硬证据")

	for _, shape := range []string{"8080", "127.0.0.1:8080", "http://localhost:8080/index"} {
		if got := scopeUnitDeclaredPort(shape); got != 8080 {
			t.Errorf("从 %q 取端口：期望 8080，实际 %d", shape, got)
		}
	}
	for _, shape := range []string{"", "dev server", "http://localhost/"} {
		if got := scopeUnitDeclaredPort(shape); got != 0 {
			t.Errorf("%q 认不出端口时必须回 0（不猜），实际 %d", shape, got)
		}
	}
}

func TestRealityPlaceholderIsNotSource(t *testing.T) {
	root := "/proj/yudao"
	dir := scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3")
	fs := newFakeDetectFS().placeholderUnit(dir)

	if scopeDirHasRealSource(fs, dir) {
		t.Fatal("只有 README + 空 src/ 的目录不算「有实际内容」")
	}
	found, hasSource, where := scopeSourceOnDisk(fs, root,
		realityUnit("yudao-ui-admin-vue3", "", "./yudao-ui-admin", ""))
	if !found {
		t.Fatalf("这个路径**在**盘上（found 应为 true），实际 found=%v where=%q", found, where)
	}
	if hasSource {
		t.Fatalf("占位目录不许被算成源码到了，实际 where=%q", where)
	}
	fs.file(scopeJoinPath(dir, "package.json"), `{"name":"yudao-ui-admin-vue3"}`)
	if !scopeDirHasRealSource(fs, dir) {
		t.Fatal("有 package.json 就该算真源码（判据不许变成「永远说不」）")
	}
	// 空 src/ 与"有东西的 src/" 必须分开（同上：判据两侧都要能红/能绿）。
	empty := newFakeDetectFS().dir(scopeJoinPath(root, "apps", "empty", "src"))
	if scopeDirHasRealSource(empty, scopeJoinPath(root, "apps", "empty")) {
		t.Error("空 src/ 不算源码")
	}
	nonEmpty := newFakeDetectFS().file(scopeJoinPath(root, "apps", "full", "src", "a.js"), "1")
	if !scopeDirHasRealSource(nonEmpty, scopeJoinPath(root, "apps", "full")) {
		t.Error("src/ 里有东西就该算源码")
	}
}

func TestRealityWithoutFilesystemProbeSaysUndeterminable(t *testing.T) {
	root := "/proj/yudao"
	unit := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "")

	verdicts := scopeRealityVerdicts([]*pyjson.Object{unit},
		realityRuntime(root, nil, []int{48080}, nil))
	if got := findVerdict(t, verdicts, "yudao-ui-admin-vue3"); got.Status != ScopeStatusUndeterminable {
		t.Fatalf("没挂探针时必须如实说「无法判定」（既不放行也不误报），实际 %q：%v",
			got.Status, got.Reasons)
	}
	notice := scopeRealityNotice(realitySeededWatcher(root, nil, []int{48080}, nil,
		[]*pyjson.Object{unit}), []*pyjson.Object{unit})
	if !strings.HasPrefix(notice, "⚠ 无法判定：") {
		t.Fatalf("必须走「⚠ 无法判定」那一档，实际：%q", notice)
	}
	if strings.Contains(notice, "⚠ 未完成") {
		t.Errorf("判不出来**不许**写成「未完成」：%q", notice)
	}
}

// ── ⑦ 接线守卫 + 端到端 ────────────────────────────────────────────────────

func TestScopeRealityWiringIsInProductionPaths(t *testing.T) {
	raw, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读不到 run.go：%v", err)
	}
	source := string(raw)

	for _, want := range []string{
		"watcher.SetRealitySources(profile.Root, opts.Intake.DetectFS)",
		"watcher.SetBackgroundPids(ctx.BgPids)",
		"scopeTerminalSummary(session, watcher, report.Summary)",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("run.go 里缺少这一句（接线断了）：%s", want)
		}
	}
}

func TestPortSnapshotFeedsTheRealityCheck(t *testing.T) {
	session := newScopeSession()
	if ports := session.PortSnapshot(); len(ports) != 0 {
		t.Fatalf("刚起的会话不该有端口快照，实际 %#v", ports)
	}
	session.ensurePortCollector("local", []accessPointCandidate{{port: 48080}})
	if ports := session.PortSnapshot(); len(ports) != 1 || ports[0] != 48080 {
		t.Fatalf("种子端口必须进快照，实际 %#v", ports)
	}
	session.observeToolResult("wait_service_ready",
		pyjson.NewObjectFrom(pyjson.F("port", 8080)), tools.ToolResult{OK: false})
	if ports := session.PortSnapshot(); slices.Contains(ports, 8080) {
		t.Fatalf("失败的调用不许进快照（否则「在跑」这条判据就假了），实际 %#v", ports)
	}
	// 成功的那一次要进。
	session.observeToolResult("wait_service_ready",
		pyjson.NewObjectFrom(pyjson.F("port", 8080)), tools.ToolResult{OK: true})
	if ports := session.PortSnapshot(); !slices.Contains(ports, 8080) {
		t.Fatalf("真跑通过的端口必须进快照，实际 %#v", ports)
	}
	got := session.PortSnapshot()
	got[0] = 1
	if again := session.PortSnapshot(); again[0] == 1 {
		t.Error("必须回副本（改返回值不许污染采集器状态）")
	}
}

func TestRealityVerdictActuallyReachesTheTerminalSummary(t *testing.T) {
	session := newScopeSession()
	root := "/proj/yudao"
	fs := newFakeDetectFS().placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	units := []*pyjson.Object{
		realityUnit("yudao-ui-admin-vue3",
			"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", ""),
	}

	agentCtx := newScopeAgentContext(session)
	watcher := StartScopeWatcher(session, func() []*pyjson.Object { return units })
	if watcher == nil {
		t.Fatal("Web 形态应当起观察者")
	}
	defer watcher.Stop()
	watcher.SetRealitySources(root, fs)

	report := runScopeAgentToEscalate(t, agentCtx)
	if report == nil {
		t.Fatal("终局报告不该是 nil")
	}
	watcher.Wait()
	if len(watcher.ObservedUnits()) == 0 {
		t.Fatal("观察者应当已经探到那一批单元（探到就退出）")
	}

	session.recordApprovedPlan([]string{
		"【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3（用户勾选范围）"})
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Fatalf("前提复核：旧口径（①从未进入部署范围）必须**沉默**（计划里提过它）—— "+
			"这正是它放过这个洞的证据，实际 %q", got)
	}
	summary := scopeTerminalSummary(session, watcher, "芋道源码（yudao / ruoyi-vue-pro 后端）已成功部署并运行。")

	if !strings.HasPrefix(summary, "⚠ 未完成：") {
		t.Fatalf("实测现实那条**必须顶格**，实际开头：%q", summary[:min(120, len(summary))])
	}
	for _, want := range []string{"实际什么都没做", "yudao-ui-admin-vue3", "计划里写过它不等于做了它"} {
		if !strings.Contains(summary, want) {
			t.Errorf("终局摘要里缺少 %q：\n%s", want, summary)
		}
	}
	if !strings.Contains(summary, "后端") {
		t.Error("顶格提示是**加在**原摘要前面，不是替换它")
	}
	// ── 乙：硬边界（观察者碰不到 agent 侧字段）──
	if len(agentCtx.SiblingRepos) != 0 {
		t.Fatalf("观察者不许写 agentCtx.SiblingRepos，实际 %#v", agentCtx.SiblingRepos)
	}
}

func TestRealityAccidentShapeIsReportedAndTheOtherTiersAreNotHurt(t *testing.T) {
	root := "/proj/yudao"
	planText := "【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3（用户勾选范围）"

	accident := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "8080")
	fsAccident := newFakeDetectFS().
		placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))

	session := newScopeSession()
	// 用户在计划卡上勾的就是它（`RequestApprovalChecked` 里那一格的落点）。
	session.SetApprovalSelection("req-plan-1", []string{"yudao-ui-admin-vue3"})
	session.recordApprovedPlan([]string{planText})

	watcher := realitySeededWatcher(root, fsAccident, []int{48080}, nil,
		[]*pyjson.Object{accident})
	summary := scopeTerminalSummary(session, watcher, "芋道源码（yudao / ruoyi-vue-pro 后端）已成功部署并运行。")

	if !strings.HasPrefix(summary, "⚠ 未完成：") {
		t.Fatalf("甲档（事故形状）必须顶格「⚠ 未完成」：勾了它、计划里写了它、实际一个字节没做。实际开头：%q",
			summary[:min(160, len(summary))])
	}
	for _, want := range []string{
		"实际什么都没做", "yudao-ui-admin-vue3", "计划里写过它不等于做了它",
		"源码**没到**", "没找到构建产物", "声明用端口 8080",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("甲档提示里缺少 %q：\n%s", want, summary)
		}
	}
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Fatalf("前提复核：旧口径必须沉默（计划里提过它），实际 %q", got)
	}
	if len(watcher.scopeRuntimeSnapshot().observedPorts) != 1 {
		t.Error("现场复核：采集器里应当只有后端 48080")
	}

	undetermined := realityUnit("portal", "https://gitee.com/example/portal", "", "")
	running := realityUnit("storefront", "https://gitee.com/example/storefront", "", "4173")
	fsAll := newFakeDetectFS().
		placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3")).
		realSourceUnit(scopeJoinPath(root, "apps", "portal")).
		realSourceUnit(scopeJoinPath(root, "apps", "storefront"))
	watcherAll := realitySeededWatcher(root, fsAll, []int{48080, 4173}, nil,
		[]*pyjson.Object{accident, undetermined, running})
	verdicts := scopeRealityVerdicts(watcherAll.ObservedUnits(), watcherAll.scopeRuntimeSnapshot())
	assertStatus(t, verdicts, "yudao-ui-admin-vue3", ScopeStatusNothing, "源码**没到**")
	assertStatus(t, verdicts, "portal", ScopeStatusUndeterminable, "没有任何“在跑”的硬证据")
	assertStatus(t, verdicts, "storefront", ScopeStatusRunning, "真在跑：端口 4173")

	notice := scopeRealityNotice(watcherAll, watcherAll.ObservedUnits())
	if !strings.HasPrefix(notice, "⚠ 未完成：") {
		t.Fatalf("甲档必须顶格，实际：%q", notice)
	}
	if !strings.Contains(notice, "⚠ 无法判定：") {
		t.Error("乙档也必须说出来（既不放行、也不误报成未完成）")
	}
	if strings.Contains(notice, "storefront") {
		t.Errorf("丙档（真在跑）**一个字都不许报**，实际：\n%s", notice)
	}
}

func newScopeAgentContext(session *LiveSession) *agent.Context {
	return &agent.Context{
		Project:          models.NewProjectProfile("/proj/yudao"),
		EnvDict:          pyjson.NewObject(),
		Config:           map[string]any{},
		SessionDir:       "/tmp/session",
		Mission:          "bringup",
		DeployOptions:    pyjson.NewObject(),
		DeployMode:       "auto",
		ExtraMessages:    session.TakeUserMessages,
		RequestApproval:  session.RequestApproval,
		TakeBudgetChoice: func() string { return "" },
		Cancelled:        func() bool { return false },
	}
}

func runScopeAgentToEscalate(t *testing.T, agentCtx *agent.Context) *agent.Report {
	t.Helper()
	deps := scopeAgentDeps(func(_ []any, _ []any, _ bool, _ func(string)) (llm.Result, error) {
		text := "现场已看过，没有更多可做的。"
		return llm.Result{Content: &text, Provider: "api"}, nil
	})
	deps.Require()
	report, err := agent.New(deps, agentCtx, agent.Options{}).Run("s0123456789")
	if err != nil {
		t.Fatalf("真 agent 跑终局出错：%v", err)
	}
	if report.FinalState != agent.StateEscalate {
		t.Fatalf("要走的是 escalate 终局，实际 %s", report.FinalState)
	}
	return &report
}
