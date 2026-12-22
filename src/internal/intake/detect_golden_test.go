package intake_test

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/reuse"
)

// 形态识别面（`intake/locations.py` + `stack_detect.py` + `deploy_detect.py`）金标重放
// （P2 第十六块）。
//
// 这一层冻的是**入口归一化 → 技术栈 → 部署形态 + 健康目标**这条链的**全部纯逻辑**：
// URL/路径归一化的四种问法、8 种技术栈标记、七级部署形态优先级、local 子类与多组件、
// 四类查找（compose/dockerfile/script/systemd/helm/k8s）、启动脚本端口、Maven/Python 配置端口、
// Node 四级证据链、compose 端口写法、健康目标推导（YAML 是注入的）。
//
// 注入面与 regen 侧一一对应：**假只读文件系统**（exists/is_file/is_dir/iterdir/glob/rglob/
// read_text/open/**resolve**）/ 假 `shutil.which`（`shellenv` 挑解释器）/ 假平台
// （`platform_name` 显式）/ 假 `yaml.safe_load`。**一次真子进程、一次真网络、一次真读盘都没有。**
//
// **P2 第十七块扩进来的那一半**（`discover` 本机面 + `k8s_parse`）多了一套注入面：
// 假 `Path.expanduser` / 假 `Path.mkdir` / 假 `shutil.rmtree`（= `FS.RemoveAll`）/
// 假 `subprocess.run`（`git rev-parse`：argv 与 timeout 逐字进 `calls`）/ 假 `netproxy.clone`
// （URL + 落点 + 该次直连尝试的 argv）/ 假 `k8s_parse.yaml` / 假 `config.APP_DIR`。
//
// **两道生产闸门在本域是"开着"的**（`GateEnv` 恒 `"1"`）：金标重放走的是
// "开着时走真原语（**假件**）"那一档 —— 闸门关着时的行为（一个原语都不碰）由
// `discover_test.go` 的单测与真机验收单独钉（`TestDiscoverGatesRefuseWithoutTouchingPrimitives`）。
func TestGoldenDetect(t *testing.T) {
	cases, expected, err := golden.Load("detect")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("detect")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runDetectCase(t, c)
		if diff, overridden := allowed[id]; overridden {
			// 被批准的差异：只要求 Go 的结果是"批准的那个形状"（不再比规范化文本）。
			// `go_result: error` 是**断言**（"Go 必须失败"），不是免死金牌（§10.4 第 99 条）。
			if diff.GoResult == "error" && errorMessage(got) == "" {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id,
					firstN(diff.Reason, 40), pyjson.CanonicalString(got))
			}
			continue
		}
		gotCanon := pyjson.CanonicalString(got)
		wantCanon := pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s（fn=%s）不一致\n  参考: %s\n  Go  : %s", id, golden.Str(c, "fn"),
				truncate(wantCanon, 900), truncate(gotCanon, 900))
		}
	}
	if seen != 313 {
		t.Errorf("金标里共有 313 条用例，实际遍历到 %d 条", seen)
	}
}

// errorMessage 取"Go 侧这笔结果是不是错误形状"（看信封里的 `result`，与 `regen.py` 的
// `_error_shape` 同形）。
func errorMessage(value any) string {
	obj := golden.Obj(value)
	if obj == nil {
		return ""
	}
	inner := golden.Obj(golden.Value(obj, "result"))
	if inner == nil {
		return ""
	}
	return golden.Str(inner, "message")
}

// firstN 截断理由文案（报错时不刷屏）。
func firstN(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

// TestDetectConstants 常量表也是契约（`constants` 段逐条对账）。
//
// 为什么单独一条：这些表决定了"哪个文件算 compose""哪些目录要翻""哪几个 kind 算工作负载"，
// 改一个字母就会让形态判定静默换答案，而用例未必覆盖到那一个组合。
func TestDetectConstants(t *testing.T) {
	_, expected, err := golden.Load("detect")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	pairs := func(items []intake.FrontendDefault) []any {
		out := []any{}
		for _, item := range items {
			out = append(out, []any{item.Key, item.Port})
		}
		return out
	}
	pairsMarker := func(groups [][]string) []any {
		out := []any{}
		for _, group := range groups {
			out = append(out, []any{group[0], anyStrings(group[1:])})
		}
		return out
	}
	stackGroups := [][]string{}
	for _, marker := range intake.StackMarkers {
		stackGroups = append(stackGroups, append([]string{marker.Name}, marker.Markers...))
	}
	localGroups := [][]string{}
	for _, marker := range intake.LocalMarkers {
		localGroups = append(localGroups, append([]string{marker.Name}, marker.Markers...))
	}
	got := pyjson.NewObjectFrom(
		pyjson.F("GIT_URL_PREFIXES", anyStrings(intake.GITURLPrefixes)),
		pyjson.F("URL_STOP", intake.URLStop),
		pyjson.F("URL_TRAILING", intake.URLTrailing),
		pyjson.F("STALE_WHEN_READY", anyStrings(intake.StaleWhenReady)),
		pyjson.F("STACK_MARKERS", pairsMarker(stackGroups)),
		pyjson.F("STACK_SUBDIRS", anyStrings(intake.StackSubdirs)),
		pyjson.F("COMPOSE_NAMES", anyStrings(intake.ComposeNames)),
		pyjson.F("COMPOSE_DIRS", anyStrings(intake.ComposeDirs)),
		pyjson.F("DOCKERFILE_DIRS", anyStrings(intake.DockerfileDirs)),
		pyjson.F("DOCKERFILE_NAMES", anyStrings(append([]string{intake.DockerfileName,
			intake.ContainerfileName}, intake.DockerfileVariantList...))),
		pyjson.F("SCRIPT_DIRS", anyStrings(intake.ScriptDirs)),
		pyjson.F("SYSTEMD_DIRS", anyStrings(intake.SystemdDirs)),
		pyjson.F("K8S_MANIFEST_DIRS", anyStrings(intake.K8sManifestDirs)),
		pyjson.F("K8S_KIND_MARKERS", anyStrings(intake.K8sKindMarkers)),
		pyjson.F("LOCAL_MARKERS", pairsMarker(localGroups)),
		pyjson.F("LOCAL_SUBDIRS", anyStrings(intake.LocalSubdirs)),
		pyjson.F("PYTHON_ENTRIES", anyStrings(intake.PythonEntries)),
		pyjson.F("NODE_ENV_FILES", anyStrings(intake.NodeEnvFiles)),
		pyjson.F("NODE_ENTRY_FILES", anyStrings(intake.NodeEntryFiles)),
		pyjson.F("NODE_FRONTEND_DEFAULTS", pairs(intake.NodeFrontendDefaults)),
		pyjson.F("NODE_FRONTEND_CONFIGS", pairs(intake.NodeFrontendConfigs)),
		// P2 第十七块：`k8s_parse` 的工作负载 kind 表。
		pyjson.F("WORKLOAD_KINDS", anyStrings(intake.WorkloadKinds)),
	)
	if pyjson.CanonicalString(got) != pyjson.CanonicalString(want) {
		// 逐键报（整张表太长，只报"哪个键不一样"才查得动）。
		for _, field := range want.Fields() {
			value, _ := got.Get(field.Key)
			if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
				t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
					pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
			}
		}
		if len(got.Fields()) != len(want.Fields()) {
			t.Errorf("常量表的键数不一致：got %d want %d", len(got.Fields()), len(want.Fields()))
		}
	}
}

// TestDetectStacksKeepTableOrder 顺序类契约：`detect_stacks` 的返回顺序 = 标记表声明序
// （不是字母序、不是"哪个先命中"）。切片天然保序，但这条判据值得单独钉住
// （§10.4 第 49 条的同族：顺序一旦落到通用序列化器上就看不见了）。
func TestDetectStacksKeepTableOrder(t *testing.T) {
	tree := detectTreeFromCase(golden.Obj(mustJSON(t, `{"fs":{"dirs":["/proj"],"files":[
		"/proj/Cargo.toml","/proj/composer.json","/proj/pom.xml","/proj/go.mod",
		"/proj/requirements.txt","/proj/package.json","/proj/Gemfile","/proj/App.csproj"]}}`)))
	deps := intake.Deps{DetectFS: tree, Which: tree.which}
	got := deps.DetectStacks("/proj")
	want := []string{"node", "python", "go", "java", "ruby", "php", "rust", "dotnet"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("技术栈顺序应当是声明序：got %v want %v", got, want)
	}
}

// TestDeriveHealthTargetsKeepServiceOrder 健康目标按 compose 里的**声明顺序**（保序对象才看得见）。
func TestDeriveHealthTargetsKeepServiceOrder(t *testing.T) {
	yaml := pyjson.NewObjectFrom(pyjson.F("services", pyjson.NewObjectFrom(
		pyjson.F("zeta", pyjson.NewObjectFrom(pyjson.F("ports", []any{"7001:7001"}))),
		pyjson.F("alpha", pyjson.NewObjectFrom(pyjson.F("ports", []any{"7002:7002"}))),
	)))
	tree := detectTreeFromCase(golden.Obj(mustJSON(t, `{"fs":{"dirs":["/proj"],
		"read":{"/proj/compose.yml":"services:\n"}}}`)))
	tree.yamlValue = yaml
	deps := intake.Deps{DetectFS: tree, Which: tree.which, YAML: tree.yamlLoader}
	compose := "/proj/compose.yml"
	targets, err := deps.DeriveHealthTargets(&compose, "unknown")
	if err != nil {
		t.Fatalf("假 YAML 不该回错误：%v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("应当两条健康目标，实际 %d", len(targets))
	}
	first, second := "", ""
	if targets[0].ComposeService != nil {
		first = *targets[0].ComposeService
	}
	if targets[1].ComposeService != nil {
		second = *targets[1].ComposeService
	}
	if first != "zeta" || second != "alpha" {
		t.Errorf("健康目标应当按声明序（zeta 在前）：got %q, %q", first, second)
	}
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

func runDetectCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	tree := detectTreeFromCase(c)
	deps := discoverDeps(tree)
	result := dispatchDetectCase(t, deps, tree, c)
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", anyObjects(tree.calls)),
	)
}

// discoverDeps 是**本域的统一装配**：形态识别面 + `discover` 本机面（P2 第十七块）+
// 复用判定（P2 第十八块：`Reuse` 走**真的** `internal/reuse`，原语是本域的假件）共用一份假件。
// `GateEnv` 恒 `"1"` = 三道闸门**开着**（金标重放走"开着时走真原语（假件）"那一档）。
func discoverDeps(tree *detectTree) intake.Deps {
	return intake.Deps{
		FS:         discoverFS{tree: tree},
		DetectFS:   tree,
		Which:      tree.which,
		YAML:       tree.yamlLoader,
		ExpandUser: tree.expandUser,
		Runner:     tree.run,
		CloneRepo:  tree.clone,
		AppDir:     func() string { return tree.appDir },
		Reuse:      reuseKit{tree: tree},
		GateEnv:    func(string) string { return "1" },
	}
}

// reuseKit 把 `internal/reuse`（**真实现**）接到本域的假原语上：`Reuse` 注入点要的是
// `RemoteOf` / `SameOrigin` 两个动作，而 `internal/reuse` 的那两个动作各自要
// `ExpandUser` / `IsDir` / `Runner` —— 全部从本域的 `detectTree` 走（于是 `calls` 的记法
// 与 regen 侧逐条一致：`expanduser` / `is_dir` / `run`）。
type reuseKit struct{ tree *detectTree }

func (k reuseKit) deps() reuse.Deps {
	return reuse.Deps{FS: reuseTree{tree: k.tree}, Runner: k.runner,
		GateEnv: func(string) string { return "1" }}
}

// runner 把本域的 `intake.Runner` 假件折成 `reuse.RunFunc`（**记的还是那一笔 `run`**：
// 参考实现的 `_run` 就在这一层做 `(returncode, stdout.strip())`）。
func (k reuseKit) runner(argv []string, cwd string, timeout time.Duration) (int, string, error) {
	result, err := k.tree.run(argv, timeout)
	if err != nil {
		return -1, "", err
	}
	return result.Code, strings.TrimSpace(result.Stdout), nil
}

func (k reuseKit) RemoteOf(root string) string { return k.deps().RemoteOf(root) }

func (k reuseKit) SameOrigin(root string, url *string) bool {
	return k.deps().SameOrigin(root, url)
}

// reuseTree 是 `reuse.FS` 的假件（只覆盖金标走到的那几个问法；其余两个方法**响亮报错**
// —— 本域不覆盖 `reuse.inspect` 那条重链，那是 `reuse` 域自己的事）。
type reuseTree struct{ tree *detectTree }

func (t reuseTree) ExpandUser(path string) string { return t.tree.expandUser(path) }

func (t reuseTree) IsDir(path string) bool { return t.tree.IsDir(path) }

func (t reuseTree) IsFile(path string) bool { return t.tree.IsFile(path) }

func (t reuseTree) ListDir(path string) ([]string, error) { return t.tree.ListDir(path), nil }

func (t reuseTree) Glob(base string, pattern string) []string { return t.tree.Glob(base, pattern) }

func (t reuseTree) ReadText(path string) (string, error) { return t.tree.ReadText(path) }

func (t reuseTree) ScanDir(string) ([]reuse.DirEntry, error) {
	return nil, fmt.Errorf("detect 域不覆盖 reuse 的 ScanDir（见 reuse 域自己的金标）")
}

func (t reuseTree) Stat(string) (reuse.Stat, error) {
	return reuse.Stat{}, fmt.Errorf("detect 域不覆盖 reuse 的 Stat（见 reuse 域自己的金标）")
}

func anyObjects(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func dispatchDetectCase(t *testing.T, deps intake.Deps, tree *detectTree, c *pyjson.Object) any {
	t.Helper()
	root := golden.Str(c, "root")
	if root == "" {
		root = "/proj"
	}
	platform := golden.Str(c, "platform_name")
	host := hostPlatform(c)
	switch fn := golden.Str(c, "fn"); fn {
	case "looks_like_git_url":
		return intake.LooksLikeGitURL(golden.Str(c, "location"))
	case "strip_url_tail":
		return intake.StripURLTail(golden.Str(c, "text"))
	case "normalize_location":
		return strOrNil(intake.NormalizeLocation(golden.Value(c, "location")))
	case "extract_url":
		return strOrNil(intake.ExtractURL(golden.Str(c, "text")))
	case "detect_stacks":
		return anyStrings(deps.DetectStacks(root))
	case "primary_stack":
		return intake.PrimaryStack(golden.StrList(c, "stacks"))
	case "find_compose":
		return strOrNil(deps.FindCompose(root))
	case "find_dockerfile":
		return strOrNil(deps.FindDockerfile(root))
	case "find_script":
		return strOrNil(deps.FindScript(root, platform))
	case "find_systemd_units":
		return anyStrings(deps.FindSystemdUnits(root))
	case "find_run_script":
		return strOrNil(deps.FindRunScript(root, host))
	case "find_helm_chart":
		return strOrNil(deps.FindHelmChart(root))
	case "find_k8s_manifests":
		return anyStrings(deps.FindK8sManifests(root))
	case "detect_deploy_method":
		method, compose, dockerfile := deps.DetectDeployMethod(root, host)
		return []any{method, strOrNil(compose), strOrNil(dockerfile)}
	case "detect_local_kind":
		return deps.DetectLocalKind(root)
	case "detect_local_kinds":
		out := []any{}
		for _, item := range deps.DetectLocalKinds(root) {
			out = append(out, []any{item.Label, item.Kind})
		}
		return out
	case "derive_script_port":
		return intOrNil(deps.DeriveScriptPort(golden.Str(c, "script")))
	case "derive_script_steps":
		steps, port := deps.DeriveScriptSteps(root, platform)
		return []any{anyStrings(steps), intOrNil(port)}
	case "derive_local_steps":
		steps, port := deps.DeriveLocalSteps(golden.Str(c, "kind"), root)
		return []any{anyStrings(steps), intOrNil(port)}
	case "maven_port":
		return intOrNil(deps.MavenPort(root))
	case "python_port":
		return intOrNil(deps.PythonPort(root))
	case "node_port":
		return intOrNil(deps.NodeDevPort(root))
	case "parse_port":
		return intOrNil(intake.ParseComposePort(golden.Value(c, "spec")))
	case "derive_health_targets":
		var compose *string
		if golden.Has(c, "compose") {
			if text, ok := golden.Value(c, "compose").(string); ok {
				compose = &text
			}
		}
		out := []any{}
		targets, err := deps.DeriveHealthTargets(compose, golden.Str(c, "stack"))
		if err != nil {
			t.Fatalf("金标这条路的 YAML 是注入的假件，不该回错误：%v", err)
		}
		for _, target := range targets {
			out = append(out, healthTargetObject(target))
		}
		return out
	// ── P2 第十七块：`discover` 本机面 + `k8s_parse`（与 regen 的 `dispatch` 一一对应）──
	case "looks_like_project":
		return deps.LooksLikeProject(golden.Str(c, "location"))
	case "repo_name":
		return intake.RepoName(golden.Str(c, "url"))
	case "head_commit":
		head, err := deps.HeadCommit(root)
		if err != nil {
			return errorShape(err)
		}
		return strOrNil(head)
	case "clone_repo":
		notes := []string{}
		err := deps.CloneInto(golden.Str(c, "url"), golden.Str(c, "dest"), &notes)
		if err != nil {
			return errorShape(err).Set("notes", anyStrings(notes))
		}
		return pyjson.NewObjectFrom(pyjson.F("notes", anyStrings(notes)))
	case "prepare_project":
		var destDir *string
		if golden.Has(c, "dest_dir") {
			if text, ok := golden.Value(c, "dest_dir").(string); ok {
				destDir = &text
			}
		}
		profile, err := deps.PrepareProject(golden.Str(c, "location"), destDir)
		if err != nil {
			return errorShape(err)
		}
		return profileObject(profile)
	case "parse_workloads":
		defaultNS := golden.Str(c, "default_ns")
		if defaultNS == "" {
			defaultNS = "default"
		}
		workloads, err := deps.ParseWorkloads(golden.StrList(c, "files"), defaultNS)
		if err != nil {
			return errorShape(err)
		}
		out := []any{}
		for _, item := range workloads {
			out = append(out, pyjson.NewObjectFrom(
				pyjson.F("name", item.Name), pyjson.F("kind", item.Kind),
				pyjson.F("namespace", item.Namespace)))
		}
		return out
	case "read_ns_override":
		namespace, err := deps.ReadNSOverride(root)
		if err != nil {
			return errorShape(err)
		}
		return strOrNil(namespace)
	case "split_docs":
		return anyStrings(deps.SplitDocs(golden.Str(c, "path")))
	case "facts_of":
		return intake.FactsOf(profileFromCase(t, c))
	case "access_points":
		return intake.AccessPoints(profileFromCase(t, c))
	case "refresh_facts":
		// P2 第十九块：刷新面。返回**前后两份**画像（"原样返回"与"只改几个字段"两种结果
		// 都能逐字冻住）。
		profile := profileFromCase(t, c)
		refreshed, err := deps.RefreshFacts(profile)
		if err != nil {
			return errorShape(err)
		}
		return pyjson.NewObjectFrom(
			pyjson.F("before", profileObject(profile)),
			pyjson.F("after", profileObject(refreshed)),
		)
	}
	t.Fatalf("未知 fn：%s", golden.Str(c, "fn"))
	return nil
}

// errorShape 与 `regen.py` 的 `_error_shape` 同形：类名掩码成 `<EXC>`、正文逐字。
func errorShape(err error) *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"),
		pyjson.F("message", err.Error()))
}

// profileFromCase 把用例声明的画像 JSON 还原成 `models.ProjectProfile`
// （参考侧是 `ProjectProfile(**case["profile"])`）。
func profileFromCase(t *testing.T, c *pyjson.Object) *models.ProjectProfile {
	t.Helper()
	raw, err := pyjson.Serialize(golden.Value(c, "profile"))
	if err != nil {
		t.Fatalf("序列化画像失败：%v", err)
	}
	profile, err := models.ParseProjectProfile([]byte(raw))
	if err != nil {
		t.Fatalf("解析画像失败：%v（%s）", err, raw)
	}
	return &profile
}

// profileObject 把画像折成 `model_dump()` 的十二格（**字段顺序 = pydantic 声明序**）。
func profileObject(profile *models.ProjectProfile) *pyjson.Object {
	targets := []any{}
	for _, target := range profile.HealthTargets {
		targets = append(targets, healthTargetObject(target))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("root", profile.Root),
		pyjson.F("git_url", strOrNil(profile.GitURL)),
		pyjson.F("head_commit", strOrNil(profile.HeadCommit)),
		pyjson.F("stack", profile.Stack),
		pyjson.F("stacks", anyStrings(profile.Stacks)),
		pyjson.F("deploy_method", profile.DeployMethod),
		pyjson.F("compose_file", strOrNil(profile.ComposeFile)),
		pyjson.F("dockerfile", strOrNil(profile.Dockerfile)),
		pyjson.F("local_hint", profile.LocalHint),
		pyjson.F("local_steps", anyStrings(profile.LocalSteps)),
		pyjson.F("health_targets", targets),
		pyjson.F("warnings", anyStrings(profile.Warnings)),
	)
}

func hostPlatform(c *pyjson.Object) string {
	if value := golden.Str(c, "host_platform"); value != "" {
		return value
	}
	return "linux"
}

func strOrNil(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func intOrNil(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// healthTargetObject 把健康目标折成 `model_dump()` 的八格（**键集**是契约，顺序由 CanonicalString 抹平）。
//
// 指针字段要**解引用**再交给序列化器：`**string` / `**int` 不是 pyjson 认识的 JSON 形状
// （第一版直接塞指针 → 整段 `<uncanonical>`）。
func healthTargetObject(target models.HealthTarget) *pyjson.Object {
	service, port, httpPath, unit, app, namespace := any(nil), any(nil), any(nil), any(nil), any(nil), any(nil)
	if target.ComposeService != nil {
		service = *target.ComposeService
	}
	if target.Port != nil {
		port = *target.Port
	}
	if target.HTTPPath != nil {
		httpPath = *target.HTTPPath
	}
	if target.ServiceUnit != nil {
		unit = *target.ServiceUnit
	}
	if target.K8sApp != nil {
		app = *target.K8sApp
	}
	if target.K8sNamespace != nil {
		namespace = *target.K8sNamespace
	}
	return pyjson.NewObjectFrom(
		pyjson.F("compose_service", service),
		pyjson.F("port", port),
		pyjson.F("http_path", httpPath),
		pyjson.F("use_healthcheck", target.UseHealthcheck),
		pyjson.F("service_unit", unit),
		pyjson.F("k8s_app", app),
		pyjson.F("k8s_namespace", namespace),
		pyjson.F("origin", target.Origin),
	)
}

// ── 假只读文件系统（记录每一次"读机器"）─────────────────────────────────────

type detectTree struct {
	kind        map[string]string
	order       []string
	content     map[string]string
	extraExists map[string]bool
	whichTable  map[string]string
	yamlValue   any
	yamlRaise   bool
	// P2 第十八块：`discover` 本机面 + `k8s_parse` 的新输入。
	yamlByText     map[string]any
	yamlRaiseTexts map[string]bool
	home           string
	appDir         string
	runner         *pyjson.Object
	runnerRaise    string
	runnerByArgv   map[string]*pyjson.Object
	cloneResult    *pyjson.Object
	calls          []*pyjson.Object
}

func detectTreeFromCase(c *pyjson.Object) *detectTree {
	tree := &detectTree{kind: map[string]string{}, content: map[string]string{},
		extraExists: map[string]bool{}, whichTable: map[string]string{},
		yamlByText: map[string]any{}, yamlRaiseTexts: map[string]bool{},
		runnerByArgv: map[string]*pyjson.Object{},
		home:         "/home/tester", appDir: "/home/tester/.deployfix"}
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec != nil {
		for _, item := range golden.StrList(spec, "dirs") {
			tree.put(item, "dir")
		}
		for _, item := range golden.StrList(spec, "files") {
			tree.put(item, "file")
		}
		if reads := golden.Obj(golden.Value(spec, "read")); reads != nil {
			for _, field := range reads.Fields() {
				text, _ := field.Value.(string)
				tree.content[field.Key] = text
				tree.put(field.Key, "file")
			}
		}
		for _, item := range golden.StrList(spec, "exists") {
			tree.extraExists[item] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			tree.whichTable[field.Key] = text
		}
	}
	tree.yamlValue = golden.Value(c, "yaml")
	tree.yamlRaise = golden.Bool(c, "yaml_raise")
	if table := golden.Obj(golden.Value(c, "yaml_by_text")); table != nil {
		for _, field := range table.Fields() {
			tree.yamlByText[field.Key] = field.Value
		}
	}
	for _, item := range golden.StrList(c, "yaml_raise_texts") {
		tree.yamlRaiseTexts[item] = true
	}
	if home := golden.Str(c, "home"); home != "" {
		tree.home = home
	}
	if appDir := golden.Str(c, "app_dir"); appDir != "" {
		tree.appDir = appDir
	}
	tree.runner = golden.Obj(golden.Value(c, "runner"))
	tree.runnerRaise = golden.Str(c, "runner_raise")
	if table := golden.Obj(golden.Value(c, "runner_by_argv")); table != nil {
		for _, field := range table.Fields() {
			tree.runnerByArgv[field.Key] = golden.Obj(field.Value)
		}
	}
	tree.cloneResult = golden.Obj(golden.Value(c, "clone_result"))
	return tree
}

func (d *detectTree) record(fields ...pyjson.Field) {
	d.calls = append(d.calls, pyjson.NewObjectFrom(fields...))
}

func (d *detectTree) put(item string, kind string) {
	item = strings.TrimRight(item, "/")
	if item == "" {
		item = "/"
	}
	if _, ok := d.kind[item]; !ok {
		d.order = append(d.order, item)
	}
	d.kind[item] = kind
}

func (d *detectTree) children(base string) []string {
	prefix := strings.TrimRight(base, "/") + "/"
	out := []string{}
	for _, item := range d.order {
		rest := strings.TrimPrefix(item, prefix)
		if !strings.HasPrefix(item, prefix) || strings.Contains(rest, "/") {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (d *detectTree) Exists(p string) bool {
	d.record(pyjson.F("exists", p))
	return d.kind[p] != "" || d.extraExists[p]
}

func (d *detectTree) IsFile(p string) bool {
	d.record(pyjson.F("file", p))
	return d.kind[p] == "file"
}

func (d *detectTree) IsDir(p string) bool {
	d.record(pyjson.F("is_dir", p))
	return d.kind[p] == "dir"
}

func (d *detectTree) ListDir(p string) []string {
	d.record(pyjson.F("iterdir", p))
	return d.children(p)
}

func (d *detectTree) Glob(base string, pattern string) []string {
	d.record(pyjson.F("glob", []any{base, pattern}))
	out := []string{}
	for _, item := range d.children(base) {
		if matched, err := filepath.Match(pattern, path.Base(item)); err == nil && matched {
			out = append(out, item)
		}
	}
	return out
}

func (d *detectTree) RGlob(base string, pattern string) []string {
	d.record(pyjson.F("rglob", []any{base, pattern}))
	prefix := strings.TrimRight(base, "/") + "/"
	out := []string{}
	for _, item := range d.order {
		if !strings.HasPrefix(item, prefix) {
			continue
		}
		if matched, err := filepath.Match(pattern, path.Base(item)); err == nil && matched {
			out = append(out, item)
		}
	}
	return out
}

func (d *detectTree) ReadText(p string) (string, error) {
	d.record(pyjson.F("read", p))
	if text, ok := d.content[p]; ok {
		return text, nil
	}
	return "", fmt.Errorf("No such file or directory: %s", p)
}

func (d *detectTree) OpenText(p string) (string, error) {
	d.record(pyjson.F("open", []any{p, "r"}))
	if text, ok := d.content[p]; ok {
		return text, nil
	}
	return "", fmt.Errorf("No such file or directory: %s", p)
}

// which 对应 regen 里的假 `shutil.which`（**每次问都记一笔**）。
func (d *detectTree) which(name string) string {
	d.record(pyjson.F("which", name))
	return d.whichTable[name]
}

// yamlLoader 对应 regen 里的假 `deploy_detect.yaml` / `k8s_parse.yaml`
// （`safe_load` 收到的是文件正文；`yaml_by_text` / `yaml_raise_texts` 支持**按文本**回答）。
func (d *detectTree) yamlLoader(text string) (any, error) {
	d.record(pyjson.F("yaml", text))
	if d.yamlRaiseTexts[text] {
		return nil, fmt.Errorf("yaml 解析失败（金标里冻结的异常分支）")
	}
	if value, ok := d.yamlByText[text]; ok {
		return value, nil
	}
	if d.yamlRaise {
		return nil, fmt.Errorf("yaml 解析失败（金标里冻结的异常分支）")
	}
	return d.yamlValue, nil
}

// mustJSON 把一段 JSON 解成保序对象（本文件里几条手写用例用）。
func mustJSON(t *testing.T, text string) *pyjson.Object {
	t.Helper()
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		t.Fatalf("解析内联 JSON 失败：%v", err)
	}
	object, ok := value.(*pyjson.Object)
	if !ok {
		t.Fatalf("内联 JSON 应当是对象，实际 %T", value)
	}
	return object
}
