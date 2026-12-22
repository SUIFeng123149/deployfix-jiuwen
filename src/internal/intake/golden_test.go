package intake_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// 组件模板 / 脚手架（`intake/scaffold.py`）金标重放（P2 第十四块）。
//
// 这一层冻的是**模板面 + 生成面**：16 个内置模板的解析结果、`/api/meta` 的 `templates` 段
// （`catalog`）、每个模板的逐字渲染结果、别名匹配、注册表自检的四条文案、`Param.public`
// 的十格、参数校验/拆分、默认工作区、`read_meta`、`generate_project`（落盘序列 + 密值只进
// 敏感目录 + `.deployfix-scaffold.json` 的逐字内容）、LLM 兜底的**全部纯逻辑**。
//
// 注入面与 regen 侧一一对应：假文件系统（读**写**两面）/ 假 `~` 展开 / 假敏感数据仓 /
// 假 compose 探测 / 假 LLM 网关（**真入参**）/ 假 YAML 解析器。**一次真连接、一个真子进程、
// 一次真写盘都没有。**
func TestGoldenTemplates(t *testing.T) {
	cases, expected, err := golden.Load("templates")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	groups := []struct{ casesGroup, expectedGroup string }{
		{"load_cases", "load_templates"},
		{"toml_cases", "template_from_toml"},
		{"registry_cases", "registry"},
		{"catalog_cases", "catalog"},
		{"preview_cases", "preview"},
		{"match_cases", "match"},
		{"validate_cases", "validate_templates"},
		{"params_cases", "params"},
		{"workspace_cases", "workspace"},
		{"meta_cases", "read_meta"},
		{"generate_cases", "generate"},
		{"llm_cases", "generate_with_llm"},
	}
	seen := 0
	for _, group := range groups {
		bucket := golden.Obj(golden.Value(expected, group.expectedGroup))
		if bucket == nil {
			t.Fatalf("金标里没有 %s", group.expectedGroup)
		}
		for _, raw := range golden.Arr(cases, group.casesGroup) {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			want := golden.Obj(golden.Value(bucket, id))
			if want == nil {
				t.Fatalf("%s/%s 在金标里没有期望值", group.casesGroup, id)
			}
			seen++
			got := runTemplateCase(t, c)
			gotCanon := pyjson.CanonicalString(got)
			wantCanon := pyjson.CanonicalString(want)
			if gotCanon != wantCanon {
				t.Errorf("%s/%s 不一致\n  参考: %s\n  Go  : %s", group.casesGroup, id,
					truncate(wantCanon, 800), truncate(gotCanon, 800))
			}
		}
	}
	if seen != 102 {
		t.Errorf("金标里共有 102 条用例，实际遍历到 %d 条", seen)
	}
}

// TestEmbeddedTemplatesMatchGolden 16 个模板 TOML 的**逐字节副本**必须与参考实现那份一致
// （sha256 冻在 `constants.resources_sha256` 里）。
//
// 为什么单独一条：`regen --check` 在 Python 侧也验它，而 Go 侧读的是 `go:embed` 的副本 ——
// 副本漂了（改了镜像 tag、少了一个模板、动了一个字节）在这里立刻红，而不是等到渲染结果
// 对不上才去猜。
func TestEmbeddedTemplatesMatchGolden(t *testing.T) {
	_, expected, err := golden.Load("templates")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	constants := golden.Obj(golden.Value(expected, "constants"))
	wantSHAs := golden.Obj(golden.Value(constants, "resources_sha256"))
	wantFiles := golden.StrList(constants, "TEMPLATE_FILES")

	gotFiles := intake.TemplateFiles()
	if strings.Join(gotFiles, ",") != strings.Join(wantFiles, ",") {
		t.Fatalf("模板文件清单不一致：got %v want %v", gotFiles, wantFiles)
	}
	for _, name := range wantFiles {
		text, err := intake.EmbeddedTemplateFS().ReadText(intake.TemplateDirName, name)
		if err != nil {
			t.Fatalf("读不到嵌入的 %s：%v", name, err)
		}
		sum := sha256.Sum256([]byte(text))
		if got := hex.EncodeToString(sum[:]); got != golden.Str(wantSHAs, name) {
			t.Errorf("%s 的 sha256 不一致：got %s want %s", name, got, golden.Str(wantSHAs, name))
		}
	}
}

// TestCatalogKeepsRowAndParamKeyOrder `/api/meta` 的 `templates` 段是**响应体**，
// 行序与每行的键序都是契约（§10.4 第 49 条）—— `CanonicalString` 键排序看不见它，
// 所以这一条单独钉住。
func TestCatalogKeepsRowAndParamKeyOrder(t *testing.T) {
	rows, err := intake.SystemRegistry().Catalog()
	if err != nil {
		t.Fatalf("Catalog 失败：%v", err)
	}
	if len(rows) != 16 {
		t.Fatalf("模板行数应当是 16，实际 %d", len(rows))
	}
	wantKeys := []string{"key", "title", "category", "description", "aliases", "port",
		"images", "params", "secret_params"}
	if got := fieldNames(golden.Obj(rows[0])); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Errorf("首个模板行的键序不一致：got %v want %v", got, wantKeys)
	}
	minio := golden.Find(rows, "key", "minio")
	if minio == nil {
		t.Fatal("模板表里没有 minio")
	}
	password := golden.Find(golden.Arr(minio, "params"), "key", "password")
	if password == nil {
		t.Fatal("minio 的参数里没有 password")
	}
	wantParamKeys := []string{"key", "label", "default", "choices", "type", "secret",
		"env", "required", "hint", "save_hint"}
	if got := fieldNames(password); strings.Join(got, ",") != strings.Join(wantParamKeys, ",") {
		t.Errorf("Param.public 的键序不一致：got %v want %v", got, wantParamKeys)
	}
	if !golden.Bool(password, "secret") {
		t.Error("minio 的 password 应当是密值参数")
	}
	if got := golden.Str(password, "default"); got != "" {
		t.Errorf("密值参数的 default 一律不回传，实际 %q", got)
	}
	if got := golden.Str(password, "env"); got != "MINIO_ROOT_PASSWORD" {
		t.Errorf("minio 的 password env 应当是 MINIO_ROOT_PASSWORD，实际 %q", got)
	}
}

// TestGenerateKeepsMetaKeyOrder `.deployfix-scaffold.json` 的 `params` 键序 = 模板参数
// **声明顺序**（人也会看、也会手改的文件），头六个键也是参考实现 dict 字面量的顺序。
func TestGenerateKeepsMetaKeyOrder(t *testing.T) {
	tree := emptyTree()
	deps := testDeps(tree)
	result, err := deps.GenerateProject(deps.Templates.Get("mysql"),
		intake.GenerateOptions{OutDir: "/ws/mysql", HasOutDir: true})
	if err != nil {
		t.Fatalf("GenerateProject 失败：%v", err)
	}
	meta := tree.content[path.Join(result.Root, intake.META_NAME)]
	want := "{\n" +
		"  \"component\": \"mysql\",\n" +
		"  \"images\": [\n    \"mysql:8.0\"\n  ],\n" +
		"  \"ports\": [\n    3306\n  ],\n" +
		"  \"health_url\": \"\",\n" +
		"  \"mem_mb\": 1024,\n" +
		"  \"disk_gb\": 2.0,\n" +
		"  \"params\": {\n" +
		"    \"port\": \"3306\",\n" +
		"    \"password\": \"deployfix-pass\",\n" +
		"    \"database\": \"app\"\n" +
		"  },\n" +
		"  \"secret_vars\": [],\n" +
		"  \"secrets_path\": \"\"\n" +
		"}\n"
	if meta != want {
		t.Errorf("元数据文件不一致\n  参考: %q\n  Go  : %q", want, meta)
	}
}

// ── 假件（与 regen 侧一一对应）────────────────────────────────────────────

type fakeTree struct {
	kind         map[string]string
	order        []string
	content      map[string]string
	calls        []any
	secrets      map[string]string
	compose      []string
	composeRaise bool
	gateway      string
	gatewayRaise string
	yaml         any
	yamlRaise    bool
}

func emptyTree() *fakeTree {
	return &fakeTree{
		kind: map[string]string{}, order: []string{}, content: map[string]string{},
		calls: []any{}, secrets: map[string]string{},
		yaml: pyjson.NewObjectFrom(pyjson.F("_unset", true)),
	}
}

func (f *fakeTree) put(p, kind string) {
	if _, seen := f.kind[p]; !seen {
		f.order = append(f.order, p)
	}
	f.kind[p] = kind
}

func (f *fakeTree) record(item any) { f.calls = append(f.calls, item) }

func (f *fakeTree) Exists(p string) bool {
	f.record(pyjson.NewObjectFrom(pyjson.F("exists", p)))
	_, ok := f.kind[p]
	return ok
}

func (f *fakeTree) IsDir(p string) bool {
	f.record(pyjson.NewObjectFrom(pyjson.F("is_dir", p)))
	return f.kind[p] == "dir"
}

func (f *fakeTree) ListDir(p string) ([]string, error) {
	f.record(pyjson.NewObjectFrom(pyjson.F("iterdir", p)))
	out := []string{}
	prefix := strings.TrimRight(p, "/") + "/"
	for _, item := range f.order {
		if strings.HasPrefix(item, prefix) && !strings.Contains(item[len(prefix):], "/") {
			out = append(out, item)
		}
	}
	return out, nil
}

func (f *fakeTree) MkdirAll(p string) error {
	f.record(pyjson.NewObjectFrom(pyjson.F("mkdir", p)))
	f.put(p, "dir")
	return nil
}

func (f *fakeTree) WriteText(p, content string) error {
	f.record(pyjson.NewObjectFrom(pyjson.F("write", p)))
	f.put(p, "file")
	f.content[p] = content
	return nil
}

func (f *fakeTree) ReadText(p string) (string, error) {
	f.record(pyjson.NewObjectFrom(pyjson.F("read", p)))
	if text, ok := f.content[p]; ok {
		return text, nil
	}
	return "", fmt.Errorf("No such file or directory: %s", p)
}

// RemoveAll = `shutil.rmtree(p, ignore_errors=True)`（P2 第十七块：`discover` 克隆失败后清半成品）。
// 模板面用不到它，加上只为满足 `intake.FS`。
func (f *fakeTree) RemoveAll(p string) error {
	f.record(pyjson.NewObjectFrom(pyjson.F("rmtree", []any{p, true})))
	delete(f.kind, p)
	return nil
}

// fakeTemplateFS 是"假模板目录"（`load_fake_dir_*` 那三条用例用）。
type fakeTemplateFS struct{ tree *fakeTree }

func (f fakeTemplateFS) IsDir(dir string) bool { return f.tree.IsDir(dir) }

func (f fakeTemplateFS) GlobTOML(dir string) []string {
	f.tree.record(pyjson.NewObjectFrom(pyjson.F("glob", []any{dir, "*.toml"})))
	names := []string{}
	prefix := strings.TrimRight(dir, "/") + "/"
	for _, item := range f.tree.order {
		if !strings.HasPrefix(item, prefix) {
			continue
		}
		rest := item[len(prefix):]
		if !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".toml") {
			names = append(names, rest)
		}
	}
	sort.Strings(names)
	return names
}

func (f fakeTemplateFS) ReadText(dir, name string) (string, error) {
	return f.tree.ReadText(path.Join(dir, name))
}

// Stats 恒 (0, 0)：假文件系统的读取已经逐条进了 `calls`（与 regen 的 `READS` 口径一致）。
func (fakeTemplateFS) Stats() (int, int) { return 0, 0 }

type fakeSecrets struct{ tree *fakeTree }

func (f fakeSecrets) Load(slug string) map[string]string {
	f.tree.record(pyjson.NewObjectFrom(pyjson.F("secret_load", slug)))
	out := map[string]string{}
	for key, value := range f.tree.secrets {
		out[key] = value
	}
	return out
}

func (f fakeSecrets) Save(slug string, values map[string]string) (string, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fields := make([]pyjson.Field, 0, len(keys))
	for _, key := range keys {
		fields = append(fields, pyjson.F(key, values[key]))
		f.tree.secrets[key] = values[key]
	}
	f.tree.record(pyjson.NewObjectFrom(pyjson.F("secret_save",
		[]any{slug, pyjson.NewObjectFrom(fields...)})))
	return "/home/tester/.deployfix/secrets/ws-minio.env", nil
}

type fakeGateway struct{ tree *fakeTree }

func (f fakeGateway) Chat(messages []intake.ChatMessage, temperature float64) (string, error) {
	items := []any{}
	for _, message := range messages {
		items = append(items, pyjson.NewObjectFrom(
			pyjson.F("role", message.Role), pyjson.F("content", message.Content)))
	}
	f.tree.record(pyjson.NewObjectFrom(pyjson.F("chat", []any{items, int(temperature)})))
	if f.tree.gatewayRaise != "" {
		return "", fmt.Errorf("%s", f.tree.gatewayRaise)
	}
	return f.tree.gateway, nil
}

// testDeps 造一份"全假件"的 Deps（**模板表用真表** —— 它是仓库数据文件，不是"这台机器"）。
func testDeps(tree *fakeTree) intake.Deps {
	return intake.Deps{
		FS: tree,
		ExpandUser: func(raw string) string {
			tree.record(pyjson.NewObjectFrom(pyjson.F("expanduser", raw)))
			return fakeExpandUser(raw)
		},
		Secrets: fakeSecrets{tree: tree},
		ComposeCmd: func() ([]string, error) {
			tree.record(pyjson.NewObjectFrom(pyjson.F("compose", true)))
			if tree.composeRaise {
				return nil, fmt.Errorf("compose 探测失败（金标里冻结的异常分支）")
			}
			return tree.compose, nil
		},
		Gateway:   fakeGateway{tree: tree},
		YAML:      fakeYAMLLoader(tree),
		Templates: intake.SystemRegistry(),
		// 金标冻的是**参考实现**的逻辑，而参考实现**没有闸门**（闸门是 Go 侧的安全加法，
		// 见 docs §10.4 第 55 条）→ 金标重放这一路把闸门当作"开着"。
		// 闸门**关着**时那条路（以及"一个外部原语都不许碰"的落痕哨兵）另有单测：
		// `intake_internal_test.go` 的 `TestLLMGateClosedNeverTouchesExternalPrimitives`。
		GateEnv: func(name string) string {
			if name == intake.EnvAllowLLM {
				return "1"
			}
			return ""
		},
	}
}

func fakeExpandUser(raw string) string {
	if strings.HasPrefix(raw, "~") {
		return "/home/tester" + raw[1:]
	}
	return raw
}

func fakeYAMLLoader(tree *fakeTree) intake.YAMLLoader {
	return func(text string) (any, error) {
		tree.record(pyjson.NewObjectFrom(pyjson.F("yaml", text)))
		if tree.yamlRaise {
			return nil, fmt.Errorf("yaml 解析失败（金标里冻结的异常分支）")
		}
		return tree.yaml, nil
	}
}

func treeFromCase(c *pyjson.Object) *fakeTree {
	tree := emptyTree()
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec != nil {
		for _, raw := range golden.StrList(spec, "dirs") {
			tree.put(raw, "dir")
		}
		for _, raw := range golden.StrList(spec, "files") {
			tree.put(raw, "file")
		}
		if reads := golden.Obj(golden.Value(spec, "read")); reads != nil {
			for _, field := range reads.Fields() {
				tree.content[field.Key] = asText(field.Value)
				tree.put(field.Key, "file")
			}
		}
	}
	if store := golden.Obj(golden.Value(c, "secrets_store")); store != nil {
		for _, field := range store.Fields() {
			tree.secrets[field.Key] = asText(field.Value)
		}
	}
	tree.compose = golden.StrList(c, "compose")
	tree.composeRaise = golden.Str(c, "compose") == "raise"
	if gateway := golden.Obj(golden.Value(c, "gateway")); gateway != nil {
		tree.gateway = golden.Str(gateway, "content")
		tree.gatewayRaise = golden.Str(gateway, "raise")
	}
	if golden.Has(c, "yaml") {
		tree.yaml = golden.Value(c, "yaml")
	}
	tree.yamlRaise = golden.Bool(c, "yaml_raise")
	return tree
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

// raisingFns 与 regen 的 `RAISING_FNS` 一字不差：只有这几组的 result 是 `{"value","error"}`。
var raisingFns = map[string]bool{
	"load_templates": true, "template_from_toml": true, "preview": true,
	"validate_templates": true, "generate_project": true, "generate_with_llm": true,
}

func runTemplateCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	tree := treeFromCase(c)
	deps := testDeps(tree)
	fn := golden.Str(c, "fn")
	call := func() (any, error) { return dispatchTemplateCase(t, deps, tree, c, fn) }
	var result any
	if raisingFns[fn] {
		result = wrapRaising(call)
	} else {
		value, err := call()
		if err != nil {
			t.Fatalf("%s 不该抛异常：%v", fn, err)
		}
		result = value
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", tree.calls),
	)
}

func wrapRaising(call func() (any, error)) any {
	value, err := call()
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("value", nil), pyjson.F("error", err.Error()))
	}
	return pyjson.NewObjectFrom(pyjson.F("value", value), pyjson.F("error", nil))
}

func dispatchTemplateCase(t *testing.T, deps intake.Deps, tree *fakeTree, c *pyjson.Object,
	fn string) (any, error) {
	t.Helper()
	switch fn {
	case "load_templates":
		return loadTemplatesCase(tree, c)
	case "template_from_toml":
		return templateFromTOMLCase(c)
	case "registry":
		return registryCase(deps)
	case "catalog":
		return catalogCase(deps)
	case "preview":
		return previewCase(deps, c)
	case "match":
		return matchCase(deps, golden.Str(c, "text"))
	case "find":
		found := deps.Templates.Find(golden.Str(c, "text"))
		if found == nil {
			return nil, nil
		}
		return found.Key, nil
	case "validate_templates":
		return validateCase(c)
	case "param_public":
		return paramPublicCase(c), nil
	case "validate_params":
		tpl := deps.Templates.Get(golden.Str(c, "template"))
		return anyStrings(intake.ValidateParams(tpl, paramsFromCase(c))), nil
	case "split_params":
		tpl := deps.Templates.Get(golden.Str(c, "template"))
		public, secrets := intake.SplitParams(tpl, paramsFromCase(c))
		return pyjson.NewObjectFrom(
			pyjson.F("public", public.Object()),
			pyjson.F("secrets", secrets.Object())), nil
	case "default_workspace":
		return deps.DefaultWorkspace(mapValue(c, "config")), nil
	case "read_meta":
		return deps.ReadMeta(golden.Str(c, "root")), nil
	case "generate_project":
		return generateCase(deps, tree, c)
	case "generate_with_llm":
		return llmCase(deps, tree, c)
	}
	t.Fatalf("未知 fn：%s", fn)
	return nil, nil
}

func loadTemplatesCase(tree *fakeTree, c *pyjson.Object) (any, error) {
	var fsys intake.TemplateFS
	dir := intake.TemplateDirName
	if golden.Has(c, "dir") {
		dir = golden.Str(c, "dir")
		fsys = fakeTemplateFS{tree: tree}
	} else {
		fsys = intake.EmbeddedTemplateFS()
	}
	repeat := int(golden.Int(c, "repeat"))
	if repeat < 1 {
		repeat = 1
	}
	keys := []any{}
	globs, reads := 0, 0
	for i := 0; i < repeat; i++ {
		registry, err := intake.LoadTemplates(fsys, dir)
		if err != nil {
			return nil, err
		}
		keys = anyStrings(registry.Keys())
		globs, reads = registry.Globs, registry.Reads
	}
	return pyjson.NewObjectFrom(
		pyjson.F("keys", keys),
		pyjson.F("repeat", repeat),
		pyjson.F("globs", globs),
		pyjson.F("reads", reads),
	), nil
}

func templateFromTOMLCase(c *pyjson.Object) (any, error) {
	data := golden.Obj(golden.Value(c, "data"))
	tpl, err := intake.TemplateFromTOML(objToMap(data), golden.Str(c, "source"), fileOrderOf(data))
	if err != nil {
		return nil, err
	}
	out := templateDump(tpl)
	if golden.Bool(c, "rendered") {
		rendered, err := tpl.Build(intake.DefaultParams(tpl))
		if err != nil {
			return nil, err
		}
		out.Set("preview", previewDump(rendered))
	}
	return out, nil
}

func previewCase(deps intake.Deps, c *pyjson.Object) (any, error) {
	var tpl *intake.Template
	if data := golden.Obj(golden.Value(c, "data")); data != nil {
		built, err := intake.TemplateFromTOML(objToMap(data), golden.Str(c, "source"),
			fileOrderOf(data))
		if err != nil {
			return nil, err
		}
		tpl = built
	} else {
		tpl = deps.Templates.Get(golden.Str(c, "template"))
		if tpl == nil {
			return nil, fmt.Errorf("没有这个模板：%s", golden.Str(c, "template"))
		}
	}
	params := intake.DefaultParams(tpl)
	if values := golden.Obj(golden.Value(c, "params")); values != nil {
		for _, field := range values.Fields() {
			params.Set(field.Key, asText(field.Value))
		}
	}
	rendered, err := tpl.Build(params)
	if err != nil {
		return nil, err
	}
	out := previewDump(rendered)
	out.Set("key", tpl.Key)
	out.Set("title", tpl.Title)
	return out, nil
}

func registryCase(deps intake.Deps) (any, error) {
	templates := []any{}
	for _, tpl := range deps.Templates.Templates() {
		templates = append(templates, templateDump(tpl))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("keys", anyStrings(deps.Templates.Keys())),
		pyjson.F("templates", templates),
	), nil
}

func catalogCase(deps intake.Deps) (any, error) {
	rows, err := deps.Templates.Catalog()
	if err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(pyjson.F("rows", rows)), nil
}

func matchCase(deps intake.Deps, text string) (any, error) {
	out := []any{}
	for _, match := range deps.Templates.Match(text) {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("key", match.Template.Key),
			pyjson.F("alias", match.Alias),
			pyjson.F("score", match.Score)))
	}
	return out, nil
}

func validateCase(c *pyjson.Object) (any, error) {
	templates := []*intake.Template{}
	for _, raw := range golden.Arr(c, "templates") {
		item := golden.Obj(raw)
		templates = append(templates, intake.NewTemplate(
			golden.Str(item, "key"), golden.Str(item, "key"),
			golden.StrList(item, "aliases"), nil, "", "other"))
	}
	if err := intake.NewRegistry(templates...).Validate(); err != nil {
		return nil, err
	}
	return "ok", nil
}

func paramPublicCase(c *pyjson.Object) any {
	spec := golden.Obj(golden.Value(c, "param"))
	param := intake.Param{
		Key:      golden.Str(spec, "key"),
		Label:    golden.Str(spec, "label"),
		Default:  golden.Str(spec, "default"),
		Choices:  golden.StrList(spec, "choices"),
		Kind:     golden.Str(spec, "kind"),
		Secret:   golden.Bool(spec, "secret"),
		Env:      golden.Str(spec, "env"),
		Required: golden.Bool(spec, "required"),
		Hint:     golden.Str(spec, "hint"),
		SaveHint: golden.Str(spec, "save_hint"),
	}
	if param.Label == "" {
		param.Label = param.Key
	}
	if param.Kind == "" {
		param.Kind = "text"
	}
	return param.Public()
}

func generateCase(deps intake.Deps, tree *fakeTree, c *pyjson.Object) (any, error) {
	tpl := deps.Templates.Get(golden.Str(c, "template"))
	if tpl == nil {
		return nil, fmt.Errorf("没有这个模板：%s", golden.Str(c, "template"))
	}
	result, err := deps.GenerateProject(tpl, intake.GenerateOptions{
		Params:    paramsFromCase(c),
		OutDir:    golden.Str(c, "out_dir"),
		HasOutDir: golden.Has(c, "out_dir"),
		Force:     golden.Bool(c, "force"),
		Config:    mapValue(c, "config"),
	})
	if err != nil {
		return nil, err
	}
	return scaffoldDump(tree, result), nil
}

func llmCase(deps intake.Deps, tree *fakeTree, c *pyjson.Object) (any, error) {
	result, err := deps.GenerateWithLLM(golden.Str(c, "text"), intake.LLMOptions{
		Config:    mapValue(c, "config"),
		OutDir:    golden.Str(c, "out_dir"),
		HasOutDir: golden.Has(c, "out_dir"),
		Force:     golden.Bool(c, "force"),
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, nil
	}
	return scaffoldDump(tree, result), nil
}

// ── 输出形状（与 regen 的 `*_dump` 一一对应）────────────────────────────────

func templateDump(tpl *intake.Template) *pyjson.Object {
	raw := []any{}
	public := []any{}
	for _, param := range tpl.Params {
		raw = append(raw, param.Dump())
		public = append(public, param.Public())
	}
	return pyjson.NewObjectFrom(
		pyjson.F("key", tpl.Key),
		pyjson.F("title", tpl.Title),
		pyjson.F("aliases", anyStrings(tpl.Aliases)),
		pyjson.F("category", tpl.Category),
		pyjson.F("description", tpl.Description),
		pyjson.F("param_raw", raw),
		pyjson.F("param_public", public),
	)
}

func previewDump(rendered *intake.RenderedProject) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("files", rendered.Files),
		pyjson.F("file_order", anyStrings(rendered.FileNames())),
		pyjson.F("images", anyStrings(rendered.Images)),
		pyjson.F("port", portValue(rendered.Port)),
		pyjson.F("health_url", rendered.HealthURL),
		pyjson.F("mem_mb", rendered.MemMB),
		pyjson.F("disk_gb", rendered.DiskGB),
		pyjson.F("notes", anyStrings(rendered.Notes)),
	)
}

func scaffoldDump(tree *fakeTree, result *intake.ScaffoldResult) *pyjson.Object {
	digests := pyjson.NewObject()
	for _, rel := range result.Files {
		sum := sha256.Sum256([]byte(tree.content[path.Join(result.Root, rel)]))
		digests.Set(rel, hex.EncodeToString(sum[:]))
	}
	var secretsPath any
	if result.SecretsPath != nil {
		secretsPath = *result.SecretsPath
	}
	return pyjson.NewObjectFrom(
		pyjson.F("root", result.Root),
		pyjson.F("written", anyStrings(result.Files)),
		pyjson.F("digests", digests),
		pyjson.F("project", previewDump(result.Project)),
		pyjson.F("secrets_path", secretsPath),
		pyjson.F("secret_vars", anyStrings(result.SecretVars)),
		pyjson.F("start_hint", result.StartHint),
		pyjson.F("save_hint", result.SaveHint),
		pyjson.F("meta", tree.content[path.Join(result.Root, intake.META_NAME)]),
	)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func portValue(port *int) any {
	if port == nil {
		return nil
	}
	return *port
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func paramsFromCase(c *pyjson.Object) *intake.Params {
	// 两组用例用的键不同：`validate_params` / `split_params` 用 `values`，
	// `generate_project` / `generate_with_llm` 用 `params`（与参考实现的形参名一致）。
	values := golden.Obj(golden.Value(c, "values"))
	if values == nil {
		values = golden.Obj(golden.Value(c, "params"))
	}
	if values == nil {
		return nil
	}
	out := intake.NewParams()
	for _, field := range values.Fields() {
		out.Set(field.Key, asText(field.Value))
	}
	return out
}

func mapValue(c *pyjson.Object, key string) map[string]any {
	obj := golden.Obj(golden.Value(c, key))
	if obj == nil {
		return nil
	}
	return objToMap(obj)
}

// objToMap 把保序对象折成 map（**嵌套对象保持 `*pyjson.Object`** —— `dictOf` 认两种容器）。
func objToMap(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// fileOrderOf 取 `data["files"]` 的键序（参考实现是 Python dict，保序）。
func fileOrderOf(data *pyjson.Object) []string {
	files := golden.Obj(golden.Value(data, "files"))
	if files == nil {
		return nil
	}
	out := []string{}
	for _, field := range files.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// asText 把 JSON 标量折成字符串（TOML 声明里的 default/choices 都是字符串）。
func asText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return pyjson.CanonicalString(value)
}

func fieldNames(obj *pyjson.Object) []string {
	out := []string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
