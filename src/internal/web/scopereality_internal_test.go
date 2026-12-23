package web

// v0.56.84：**终局对账从"看计划文本"改成"看实测现实"**的判据。
//
// # 被钉的那个真实事故（2026-10-02 会话 `sf13a63cf74`，root `D:\yudao`）
//
// 用户原话：「怎么这回又不部署前端了，**明明都给我选项卡让我选择了**」。
// 一手证据（`~/.deployfix/sessions/sf13a63cf74/`）：
//
//   - `access_points.json` **只有一条 48080**（`kind:"api"`）；`80` / `8080` 从头到尾
//     没进过采集器 ⇒ 前端**从来没被起过**；
//   - 那次**提交过计划**，计划**第 6 步**写着「【前端】clone
//     https://gitee.com/yudaocode/yudao-ui-admin-vue3（用户勾选范围）」；
//   - 而**那一步一个字节都没做**（74 次工具调用里没有一次针对它的 clone / pnpm / npm）；
//   - 终局对账**没报缺口**（`未完成` 0 命中），摘要开头是「…**后端**）已…成功部署并运行」。
//
// # 缺陷的形状
//
// v0.56.79 的 C 比的是"这些单元有没有在**用户批准的计划文本**里被交代过" ⇒
// **计划里写一句 `【前端】…` 就成了一张免罪符**，哪怕前端从来没被部署。
//
// # 判据清单（本文件，**7 个 Test 函数**）
//
//	① 靶心：计划里提到了它、实际什么都没做 ⇒ **必须顶格报**（`nothing`）；
//	② 判不出来 ⇒ **如实说"无法判定"**（既不放行、也不误报成未完成）；
//	③ 真做了（源码在 + 在跑）⇒ **一个字都不许报**（防假警报）；
//	④ 它自己声明了端口却没被观测到 ⇒ 顶格报"没有在跑"（走**端口快照**交叉验证）；
//	⑤ 占位 README / 空 `src/` **不算源码到了**（真机那道坑）；
//	⑥ 探针没挂 ⇒ 源码那条判不出来 ⇒ 走"无法判定"（**不许**当已完成放行）；
//	⑦ 源码级接线守卫 + 端到端（真 `agent.Agent` 跑到终局，摘要顶格、逐字节可复核）。
//
// ⚠ 判据强度上限（如实登记）：⑦里的接线守卫是**字符串**判据（把接线写成死代码照样绿）；
// 真正跑起来的是⑦的第二半（把一份**真 agent.Agent** 喂到终局）与①～⑥的表驱动。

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

// ── 假文件系统（只读；穷举路径，**不打桩真 IO** —— 本层本来就只有"问 + 读"）────────

// normPath 把路径归一成比较键（统一分隔符）。
//
// ⚠ 必须**平台无关**：本仓的判据在 Windows 上也要跑，而 `filepath.Clean` 在 Windows 上
// 把 `/` 归一成 `\`（于是假 FS 的键与 `filepath.Join` 出来的真路径对不上）。
// 所以统一走 `path`（POSIX 词法）+ 先把 `\` 换成 `/`。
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

// norm 把路径归一成比较键（平台无关；见 `normPath`）。
func (f *fakeDetectFS) norm(p string) string { return normPath(p) }

// dir 造一个目录（**连同各级父目录** —— 假 FS 不模拟"父目录不存在"）。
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

// file 造一个文件（**连同父目录**）。
func (f *fakeDetectFS) file(p string, text string) *fakeDetectFS {
	f.dir(path.Dir(strings.ReplaceAll(p, "\\", "/")))
	f.files[normPath(p)] = true
	if text != "" {
		f.texts[normPath(p)] = text
	}
	return f
}

// placeholderUnit 造出**真机那个占位形状**：目录在、里面只有 README + 空 src/。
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

// realityUnit 造一个交付单元（形状与 `intake.SiblingRepos` 的返回**同键名**）。
//
// 真机那一批一个不少：`label` + `kind` + `source` + `evidence`（缺 `missing_path` 就不写它）。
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

// realitySeededWatcher 造一个"探到过这一批、现场也齐了"的观察者（**判据专用**）。
//
// 生产路径的现场来自活会话（端口采集器 / 组件清单）—— 判据里没有那条会话，
// 所以用 `realityExtra` 补种（见 `scopeWatcher.realityExtra` 的注释）。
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

// findVerdict 在一批判决里按名字找一条（找不到 ⇒ 测试直接失败，别让 nil 静默通过）。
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

// assertStatus 断言某单元的判决状态 + 理由里必须含哪些字（**理由也是判据**）。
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

// ── ① 靶心：计划里提到了它、实际什么都没做 ⇒ 必须被顶格报出来 ──────────────────

// TestRealityNothingDoneIsReportedEvenWhenPlanMentionsIt 是**本轮的靶心判据**。
//
// 它复刻真机事故的每一个字节：占位 README 的 `yudao-ui-admin-vue3`、
// **获批的计划里点名要 clone 它**、而盘上什么都没有 ⇒ 必须 `nothing`。
//
// 反证方式（改红它会红）：把 `inspectScopeUnit` 里"计划里提到过就放行"那一类逻辑加回去
// —— 本用例里计划**确实**提到了它（`realityRuntime` 的 plan），照样必须报。
func TestRealityNothingDoneIsReportedEvenWhenPlanMentionsIt(t *testing.T) {
	root := "/proj/yudao"
	fs := newFakeDetectFS().placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	unit := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "")

	runtime := realityRuntime(root, fs, []int{48080}, nil)
	// 前提复核：计划**真的**提到了它（否则这条判据就不是"计划提过也没用"）
	if !mentionedInText(strings.Join(runtime.approvedPlan, "\n"), "yudao-ui-admin-vue3") {
		t.Fatal("造件有误：获批计划里必须提到这个单元（靶心的前提）")
	}
	verdicts := scopeRealityVerdicts([]*pyjson.Object{unit}, runtime)

	assertStatus(t, verdicts, "yudao-ui-admin-vue3", ScopeStatusNothing,
		"只有占位 README / 空目录", "没找到构建产物", "没有任何在跑的证据")

	// **顶格**：终局提示必须以「⚠ 未完成」开头，并点名这个单元 + "实际什么都没做"。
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
	// 顶格 + 前 400 字符里必须仍然看得见单元名（真事故里被截掉的正是结论结尾那段）。
	head := []rune(full + strings.Repeat("后端部署细节。", 200))
	if len(head) > 400 {
		head = head[:400]
	}
	if !strings.Contains(string(head), "yudao-ui-admin-vue3") {
		t.Error("顶格提示落在前 400 字符之外 —— 那就等于又被截掉了")
	}
}

// ── ② 判不出来 ⇒ 如实说"无法判定"（既不放行、也不误报成未完成）──────────────────

// TestRealityUndeterminableIsSaidHonestly 钉**两个方向**：
//
//   - 源码在盘上、但**不声明端口**也没有在跑的观测 ⇒ **不许**报成"未完成"（假警报），
//     **也不许**当成"已完成"放行（静默）—— 必须**说出来**那一档「⚠ 无法判定」；
//   - 源码压根找不到、也没有任何在跑的证据 ⇒ 同样只能"无法判定"（**不是**"什么都没做"
//     —— "什么都没做"要有"我们确实探测过它、它确实一处都没落地"的底气）。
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

	// 乙：源码压根找不到（探针挂着、盘上就是没有）⇒ 同样进「什么都没做」那一档 ——
	//     单元是**探到的**（探针说"这里该有它"），而源码没到 / 没构建 / 没在跑 = 一处都没落地。
	//     ⚠ 这一档与甲那一档（源码在、却判不出跑没跑）**必须分开**：甲是"我没看完"，
	//     乙是"我答应了你却没做"。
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
	// 丙：**探针没挂**（金标 / CLI 的装配）⇒ 源码那条判不出来 ⇒ 只能"无法判定"，
	//     **不许**因为"看不见盘"就报"什么都没做"（那是假警报）。
	verdictsC := scopeRealityVerdicts([]*pyjson.Object{unitB},
		realityRuntime(root, nil, []int{48080}, nil))
	assertStatus(t, verdictsC, "ghost", ScopeStatusUndeterminable, "无法判定")
}

// ── ③ 真做了的**不许误报** ──────────────────────────────────────────────────

// TestRealityRunningIsNeverReported 防"假警报"那一侧：源码在 + 在跑有硬证据 ⇒
// **一个字都不许加**（既有路径逐字节不变）。
//
// 两条独立证据各钉一遍（端口快照 / 已接入组件）—— 有一份就够。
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

	// 乙：已在「已接入组件」里登记（端口那条证据不在）。
	fsB := newFakeDetectFS().realSourceUnit(scopeJoinPath(root, "apps", "portal"))
	unitB := realityUnit("portal", "https://gitee.com/example/portal", "", "")
	verdictsB := scopeRealityVerdicts([]*pyjson.Object{unitB},
		realityRuntime(root, fsB, []int{48080}, []string{"d:/x/portal"}))
	assertStatus(t, verdictsB, "portal", ScopeStatusRunning, "已在「已接入组件」里登记")
	if notice := scopeRealityNotice(realitySeededWatcher(root, fsB, []int{48080}, []string{"d:/x/portal"},
		[]*pyjson.Object{unitB}), []*pyjson.Object{unitB}); notice != "" {
		t.Errorf("已登记的单元**一个字节都不许报**，实际：%q", notice)
	}

	// 丙：只有**构建产物**在（源码目录的工程标记不在，但 `dist/` 非空）⇒ 也算真做了
	//     （第二条硬证据的独立落点）。
	fsC := newFakeDetectFS().buildOutput(scopeJoinPath(root, "apps", "bundle"))
	unitC := realityUnit("bundle", "", "./apps/bundle", "")
	verdictsC := scopeRealityVerdicts([]*pyjson.Object{unitC},
		realityRuntime(root, fsC, []int{48080}, nil))
	if got := findVerdict(t, verdictsC, "bundle"); got.Status == ScopeStatusNothing {
		t.Errorf("有构建产物的单元不许被判成「什么都没做」：%v", got.Reasons)
	}

	// 丁：**空清单 ⇒ 一个字都不加**（既有路径逐字节不变的前提）。
	if notice := scopeRealityNotice(realitySeededWatcher(root, nil, nil, nil, nil), nil); notice != "" {
		t.Errorf("没探到任何单元时必须回空串，实际 %q", notice)
	}
}

// ── ④ 端口型单元：声明了端口却没被观测到 ⇒ 顶格报 ─────────────────────────────

// TestRealityDeclaredPortNotObservedIsReported 走**端口快照交叉验证**那条硬判据。
//
// 这是最硬的一条：`access_points` 采集器只收 `wait_service_ready` / `http_probe`
// **真跑通过**的端口（`observe` 只收 `result.OK`）⇒ 声明了 8080、快照里没有 8080
// 就是"它没在跑"的硬证据（真机事故里 80/8080 正是这样一条都没有）。
//
// ⚠ 这一档归 `nothing`（"一处都没落地"那一句），理由里会逐条写清：
// "源码没到 / 没构建产物 / 声明用端口 8080 而它不在真跑通过的访问点里"。
func TestRealityDeclaredPortNotObservedIsReported(t *testing.T) {
	root := "/proj/yudao"
	fs := newFakeDetectFS().placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	unit := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "8080")

	// 快照里只有后端 48080 —— 真机 `access_points.json` 的形状。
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

	// **源码真在、构建产物也在、只是没跑起来** ⇒ 那一档是"无法判定"（源码到了，
	// 我们没看见它跑，但也不能断定它没做）—— 与上面那一档**必须分开**。
	fsReal := newFakeDetectFS().realSourceUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))
	verdictsReal := scopeRealityVerdicts([]*pyjson.Object{unit},
		realityRuntime(root, fsReal, []int{48080}, nil))
	assertStatus(t, verdictsReal, "yudao-ui-admin-vue3", ScopeStatusUndeterminable,
		"没有任何“在跑”的硬证据")

	// 端口号三种写法都认（真机 `runtime` 可能是 `127.0.0.1:8080` 或 `http://localhost:8080/x`）。
	for _, shape := range []string{"8080", "127.0.0.1:8080", "http://localhost:8080/index"} {
		if got := scopeUnitDeclaredPort(shape); got != 8080 {
			t.Errorf("从 %q 取端口：期望 8080，实际 %d", shape, got)
		}
	}
	// 认不出 ⇒ 0（**不猜**）：认不出就走"无法判定"，绝不凭空编一个端口。
	for _, shape := range []string{"", "dev server", "http://localhost/"} {
		if got := scopeUnitDeclaredPort(shape); got != 0 {
			t.Errorf("%q 认不出端口时必须回 0（不猜），实际 %d", shape, got)
		}
	}
}

// ── ⑤ 占位 README / 空 src 不算源码到了 ──────────────────────────────────────

// TestRealityPlaceholderIsNotSource 钉真机那道坑（**这一条错了整个修复就白做**）：
//
// 真机 `D:\yudao\yudao-ui\yudao-ui-admin-vue3` 的 `src/` 是**空的**、
// 顶层只有一个写着仓库地址的 `README.md`。如果"目录在"就算"源码到了"，
// 那么事故里那个空位就会被当成交付了。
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
	// 加上一个工程标记 ⇒ 立刻算真源码（判据不是"永远说不"，而是"只认显式标记"）。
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

// ── ⑥ 探针没挂 ⇒ 源码那条判不出来 ⇒ 走"无法判定"（不放行）────────────────────

// TestRealityWithoutFilesystemProbeSaysUndeterminable 钉"没挂探针"这条路：
//
// 金标 / CLI / 某些装配里 `DetectFS` 是 nil。**那时源码那条判不出来** ——
// 正确行为是**如实说"无法判定"**，而**不是**：
//
//	甲 因为"判不出来"就**放行**（那等于把洞原样留着）；
//	乙 把"判不出来"写成"未完成"（假警报）。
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

// TestScopeRealityWiringIsInProductionPaths 钉**引擎侧的接线**（源码级守卫）。
//
// ⚠ 强度上限如实登记：字符串判据（把接线写成死代码照样绿）。它挡的是"有人把这几句删了"，
// 挡不住"有人把它写得不起作用" —— 后者由本文件①～⑥与下面的端到端一起兜。
func TestScopeRealityWiringIsInProductionPaths(t *testing.T) {
	raw, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读不到 run.go：%v", err)
	}
	source := string(raw)

	// ① 三样证据的**原料**必须由生产路径挂上（少一句，"实测现实"就退化成"看计划文本"）。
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

// TestPortSnapshotFeedsTheRealityCheck 钉"在跑"那条证据的**原料来源**：
// 端口快照必须真的来自采集器（`access_points` 那套：只有**真跑通过**的端口才进集合），
// 而不是本层自己另探一份。
func TestPortSnapshotFeedsTheRealityCheck(t *testing.T) {
	session := newScopeSession()
	if ports := session.PortSnapshot(); len(ports) != 0 {
		t.Fatalf("刚起的会话不该有端口快照，实际 %#v", ports)
	}
	session.ensurePortCollector("local", []accessPointCandidate{{port: 48080}})
	if ports := session.PortSnapshot(); len(ports) != 1 || ports[0] != 48080 {
		t.Fatalf("种子端口必须进快照，实际 %#v", ports)
	}
	// **失败的工具调用一条都不收**（`observe` 的第一道闸）—— 这正是"快照 = 真跑通过"的判据。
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
	// 返回的是**副本**：调用方改它不许污染采集器。
	got := session.PortSnapshot()
	got[0] = 1
	if again := session.PortSnapshot(); again[0] == 1 {
		t.Error("必须回副本（改返回值不许污染采集器状态）")
	}
}

// TestRealityVerdictActuallyReachesTheTerminalSummary 是**端到端**判据：
// 拿一份**真 `agent.Agent`** 跑到 `escalate` 终局，再用 `run.go` 的**同一句话**组装摘要。
//
// 三件事一起钉：
//
//	甲 靶心那个单元（占位 README、计划里提到过）⇒ 终局摘要**顶格**出现「⚠ 未完成」+ 单元名；
//	乙 硬边界：`agentCtx.SiblingRepos` **一个字节没被写**（观察者碰不到 agent 侧那一格）；
//	丙 ①那本台账（"从未进入部署范围"）**不报**它（计划里提过）—— 这一条正是"旧口径放它过去"的
//	   证据：**同一份输入，旧口径沉默、新口径报出来**。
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
	// **等观察者把探测走完**（否则"探到的那一批"可能还是空的 ⇒ 判据变成赌时序）。
	// 同 `TestScopeGapNoticeActuallyReachesTheTerminalPayload` 的做法：真 agent 跑到终局之后
	// `Wait()` 一次 —— 探到非空它就退出了，所以这里不会等（也不会挂）。
	watcher.Wait()
	if len(watcher.ObservedUnits()) == 0 {
		t.Fatal("观察者应当已经探到那一批单元（探到就退出）")
	}

	// ── 核对：本会话**批过一份点名要部署它的计划**（旧口径的免罪符）──
	session.recordApprovedPlan([]string{
		"【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3（用户勾选范围）"})
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Fatalf("前提复核：旧口径（①从未进入部署范围）必须**沉默**（计划里提过它）—— "+
			"这正是它放过这个洞的证据，实际 %q", got)
	}
	summary := scopeTerminalSummary(session, watcher, "芋道源码（yudao / ruoyi-vue-pro 后端）已成功部署并运行。")

	// ── 甲：新口径必须顶格报出来 ──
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

// ── ⑦ 三档各有一条判据（**用真机事故的形状做输入**）────────────────────────

// TestRealityAccidentShapeIsReportedAndTheOtherTiersAreNotHurt 是**用真机事故的完整形状**
// 做输入的判据，三档**各钉一条**（parent 要求：别只钉一档）。
//
// # 事故形状（`sf13a63cf74` 逐项复刻）
//
//	· 用户在**计划卡**上勾选了 `yudao-ui-admin-vue3`（`SetApprovalSelection`）；
//	· 提交的计划**里也写了它**（计划第 6 步原文「【前端】clone …（用户勾选范围）」）；
//	· 盘上那一格**只有占位 README + 空 `src/`**（真机 `D:\yudao\yudao-ui\yudao-ui-admin-vue3`）；
//	· 采集器里**只有后端 48080**（真机 `access_points.json` 的形状），80/8080 一条都没有。
//
// ⇒ **必须**出现顶格 `⚠ 未完成：`（`nothing` 档）。
//
// # 三档**各一条**（不许互相误伤）
//
//	甲 `nothing`       —— 上面那个事故形状 ⇒ 顶格「⚠ 未完成」；
//	乙 `undeterminable` —— 源码在、就是不声明端口也没跑的证据 ⇒ 顶格「⚠ 无法判定」，
//	                      **不许**写成「未完成」（假警报）、**不许**静默放行；
//	丙 `running`        —— 源码在 + 端口真跑通过 ⇒ **一个字都不加**（不许误报）。
func TestRealityAccidentShapeIsReportedAndTheOtherTiersAreNotHurt(t *testing.T) {
	root := "/proj/yudao"
	planText := "【前端】clone https://gitee.com/yudaocode/yudao-ui-admin-vue3（用户勾选范围）"

	// ── 甲：事故形状 ──
	accident := realityUnit("yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3", "./yudao-ui-admin", "8080")
	fsAccident := newFakeDetectFS().
		placeholderUnit(scopeJoinPath(root, "yudao-ui", "yudao-ui-admin-vue3"))

	session := newScopeSession()
	// 用户在计划卡上勾的就是它（`RequestApprovalChecked` 里那一格的落点）。
	session.SetApprovalSelection("req-plan-1", []string{"yudao-ui-admin-vue3"})
	// 计划**获批**且原文里点名要部署它 —— v0.56.79 那句"提过就是交代过"的免罪符。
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
	// **旧口径沉默**（计划里提过它）—— 这一条正是"提过就是免罪符"的证据：
	// 同一份输入，旧口径一个字不说、新口径顶格报。
	if got := scopeGapNoticeFor(session, watcher.ObservedUnits()); got != "" {
		t.Fatalf("前提复核：旧口径必须沉默（计划里提过它），实际 %q", got)
	}
	// 勾选本身**不许**被当成"做过了"的证据：`SetApprovalSelection` 只是用户的意图。
	if len(watcher.scopeRuntimeSnapshot().observedPorts) != 1 {
		t.Error("现场复核：采集器里应当只有后端 48080")
	}

	// ── 乙：不相干的另两个单元，同一次对账里**必须各走各档** ──
	//
	// ⚠ 三个单元**不许共用端口**：端口的"在跑"证据是跨单元看快照的（快照里有这个端口
	// 就是"它真的应过"），两个单元声明同一个端口会让判据自己撞自己。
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

// newScopeAgentContext 造一份 agent 上下文（**只给消息通道** —— 观察者拿不到 agent 侧字段）。
//
// 同形状的装配在 `scopewatch_internal_test.go` 里已有一份（假 LLM 连续两轮只出文本不调工具
// ⇒ `escalate` 终局）；这里复用那一份 `scopeAgentDeps`，**不另造一份 agent 装配**
// （第 198 条：两处判据就是等着漂移）。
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

// runScopeAgentToEscalate 把一份**真 `agent.Agent`** 跑到 `escalate` 终局，回它的 `Report`。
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
