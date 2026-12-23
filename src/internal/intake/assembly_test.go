package intake_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/reuse"
)

// 生产装配的守卫（金标冻不住装配）。
//
// 为什么要单独一组：金标与 `TestGoldenTemplates` 里的注入点**永远是注入的**，于是
// "生产装配漏一处"在它们眼里完全看不见 —— 兜底桩会给出"看着像成功"的假结论
// （缺 FS → 静默不落盘、缺 Secrets → 把密码写进工程目录、缺 Templates → 整张注册表为空）。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := intake.System(intake.SystemOptions{})
	// **逐项写 `== nil`**，不能装进 `any` 再判空：Go 里"值为 nil 的函数/接口"装箱进接口后
	// **不等于 nil**（类型有了），那样这份清单会静默失效（§10.4 第 69 / 80 条）。
	checks := []struct {
		name  string
		value any
		bad   bool
	}{
		{"FS", deps.FS, deps.FS == nil},
		{"DetectFS", deps.DetectFS, deps.DetectFS == nil},
		{"Which", deps.Which, deps.Which == nil},
		{"ExpandUser", deps.ExpandUser, deps.ExpandUser == nil},
		{"Secrets", deps.Secrets, deps.Secrets == nil},
		{"ComposeCmd", deps.ComposeCmd, deps.ComposeCmd == nil},
		{"Gateway", deps.Gateway, deps.Gateway == nil},
		{"YAML", deps.YAML, deps.YAML == nil},
		{"Templates", deps.Templates, deps.Templates == nil},
		{"GateEnv", deps.GateEnv, deps.GateEnv == nil},
		// P2 第十七块：`discover` 本机面的三个新注入点。
		{"Runner", deps.Runner, deps.Runner == nil},
		{"CloneRepo", deps.CloneRepo, deps.CloneRepo == nil},
		{"AppDir", deps.AppDir, deps.AppDir == nil},
		// P2 第十八块：复用判定（`intake/reuse.py` 那一层）。
		{"Reuse", deps.Reuse, deps.Reuse == nil},
		// P3 第十块：三个补盲模块（`intent` / `deploy_options` / `env_requirements`）。
		{"ClassifyGateway", deps.ClassifyGateway, deps.ClassifyGateway == nil},
		{"PortProbe", deps.PortProbe, deps.PortProbe == nil},
	}
	for _, check := range checks {
		if check.bad {
			t.Errorf("生产装配缺 %s（%T）", check.name, check.value)
		}
	}
	if got := len(deps.Templates.Templates()); got != 16 {
		t.Errorf("生产注册表应当有 16 个模板，实际 %d", got)
	}
	// 闸门默认关着（这是**事实**，不是配置）：`System` 不带 GateEnv 时读环境变量。
	if !intake.GateClosedLLM(os.Getenv) {
		t.Skip("本机把 DEPLOYFIX_INTAKE_ALLOW_LLM 打开了 —— 闸门默认关着这条判据不成立")
	}
	// 三道子进程/出网闸门的**环境变量名**在两层之间不许漂（同一道闸门挂两处）。
	sharedCompose := intake.EnvAllowSubprocess == compose.EnvAllowSubprocess
	sharedReuse := intake.EnvAllowSubprocess == reuse.EnvAllowSubprocess
	if !sharedCompose || !sharedReuse {
		t.Errorf("子进程闸门名不许漂：intake=%q compose=%q reuse=%q", intake.EnvAllowSubprocess,
			compose.EnvAllowSubprocess, reuse.EnvAllowSubprocess)
	}
}

// TestSystemRequiresEveryInjectionPoint 逐项 drop：缺哪个必须 panic 并且**点名**哪个。
func TestSystemRequiresEveryInjectionPoint(t *testing.T) {
	drops := []struct {
		name string
		drop func(deps *intake.Deps)
	}{
		{"FS", func(d *intake.Deps) { d.FS = nil }},
		{"DetectFS", func(d *intake.Deps) { d.DetectFS = nil }},
		{"Which", func(d *intake.Deps) { d.Which = nil }},
		{"ExpandUser", func(d *intake.Deps) { d.ExpandUser = nil }},
		{"Secrets", func(d *intake.Deps) { d.Secrets = nil }},
		{"ComposeCmd", func(d *intake.Deps) { d.ComposeCmd = nil }},
		{"Gateway", func(d *intake.Deps) { d.Gateway = nil }},
		{"YAML", func(d *intake.Deps) { d.YAML = nil }},
		{"Templates", func(d *intake.Deps) { d.Templates = nil }},
		{"GateEnv", func(d *intake.Deps) { d.GateEnv = nil }},
		{"Runner", func(d *intake.Deps) { d.Runner = nil }},
		{"CloneRepo", func(d *intake.Deps) { d.CloneRepo = nil }},
		{"AppDir", func(d *intake.Deps) { d.AppDir = nil }},
		{"Reuse", func(d *intake.Deps) { d.Reuse = nil }},
		{"ClassifyGateway", func(d *intake.Deps) { d.ClassifyGateway = nil }},
		{"PortProbe", func(d *intake.Deps) { d.PortProbe = nil }},
	}
	for _, item := range drops {
		t.Run(item.name, func(t *testing.T) {
			deps := intake.System(intake.SystemOptions{})
			item.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时 Require() 应当 panic（装配缺口不许静默降级）", item.name)
				}
				text, ok := recovered.(string)
				if !ok || !strings.Contains(text, item.name) {
					t.Fatalf("panic 文案必须点名 %s，实际：%v", item.name, recovered)
				}
			}()
			deps.Require()
		})
	}
}

// TestLLMGateClosedNeverTouchesExternalPrimitives 是**落痕哨兵**：闸门关着时
// `GenerateWithLLM` 连 gateway / YAML / compose 三个原语都不许碰。
//
// 单测拿不到"真的出网了没有"，但拿得到"碰没碰那个原语" —— 而生产装配的三个原语
// 各自会给 `intake.ExternalCalls()` +1。把闸门那道 `if` 拆掉，这一条立刻红。
func TestLLMGateClosedNeverTouchesExternalPrimitives(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()
	result, err := deps.GenerateWithLLM("给我一个 redis", intake.LLMOptions{
		OutDir: t.TempDir(), HasOutDir: true})
	if !errors.Is(err, intake.ErrLLMGateClosed) {
		t.Fatalf("闸门关着时应当回 ErrLLMGateClosed，实际 result=%v err=%v", result, err)
	}
	if result != nil {
		t.Errorf("闸门关着时不许返回结果（那是「试过了」的形状）：%v", result)
	}
	if text := err.Error(); !strings.Contains(text, intake.EnvAllowLLM) {
		t.Errorf("错误文案必须点名闸门（%s），实际：%s", intake.EnvAllowLLM, text)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时碰了 %d 次外部原语（落痕哨兵响了）", calls)
	}
}

// TestLLMGateOpenUsesInjectedPrimitives 闸门**开着**时走注入的原语（假件，零网络）：
// 证明那道闸门不是"写死关着"。
func TestLLMGateOpenUsesInjectedPrimitives(t *testing.T) {
	tree := emptyTree()
	deps := testDeps(tree)
	deps.GateEnv = func(name string) string {
		if name == intake.EnvAllowLLM {
			return "1"
		}
		return ""
	}
	tree.gateway = "```yaml\nservices:\n  web:\n    image: nginx:1.27\n```"
	tree.yaml = pyjson.NewObjectFrom(pyjson.F("services", pyjson.NewObjectFrom(
		pyjson.F("web", pyjson.NewObjectFrom(pyjson.F("image", "nginx:1.27"))))))
	result, err := deps.GenerateWithLLM("静态站点", intake.LLMOptions{
		OutDir: "/ws/site", HasOutDir: true})
	if err != nil {
		t.Fatalf("闸门开着时不应当报错：%v", err)
	}
	if result == nil || len(result.Files) != 3 {
		t.Fatalf("闸门开着时应当生成三个文件，实际 %+v", result)
	}
	if len(tree.calls) == 0 || !strings.Contains(pyjson.CanonicalString(tree.calls[0]), "chat") {
		t.Errorf("闸门开着时第一个原语应当是 gateway.chat，实际 %v", tree.calls)
	}
}

// TestRealPrimitivesAreLoud 三处原语在**生产装配**下的真实现（P2 第十八块起**没有**
// 任何"响亮登记的未迁移"了）：
//
//   - `Gateway` → `internal/llm`（**它自己那道出网闸门**关着 → 一次 HTTP 都不发）；
//   - `YAML` → `internal/pyyaml`（PyYAML 语义；不读机器，任何闸门下都能用）；
//   - `ComposeCmd` → `internal/compose`（子进程闸门关着 → "没探到" → 调用方回落 `docker compose`）。
func TestRealPrimitivesAreLoud(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()
	compose.ResetProbeCalls()
	compose.InvalidateCache()

	// 真 gateway：provider 链来自真配置，但**闸门关着 → 一次 HTTP 都不发**。
	if _, err := deps.Gateway.Chat([]intake.ChatMessage{{Role: "user"}}, 0); err == nil {
		t.Error("真 gateway 在出网闸门关着时应当报错")
	} else if !strings.Contains(err.Error(), "DEPLOYFIX_LLM_ALLOW_NETWORK") {
		t.Errorf("gateway 的错误应当点名**那层**的闸门，实际 %v", err)
	}
	// 真 YAML：解析出保序的服务表（**不读机器** → 哨兵不涨）。
	parsed, err := deps.YAML("services:\n  zeta: {}\n  alpha: {}\n")
	if err != nil {
		t.Fatalf("真 YAML 解析不该报错：%v", err)
	}
	root, ok := parsed.(*pyjson.Object)
	if !ok {
		t.Fatalf("YAML 顶层映射应当是保序对象，实际 %T", parsed)
	}
	services, _ := root.Get("services")
	serviceObject, ok := services.(*pyjson.Object)
	if !ok || serviceObject.Len() != 2 {
		t.Fatalf("services 应当是两格保序对象，实际 %v", services)
	}
	order := []string{}
	for _, field := range serviceObject.Fields() {
		order = append(order, field.Key)
	}
	if strings.Join(order, ",") != "zeta,alpha" {
		t.Errorf("YAML 映射必须保序（声明序）：%v", order)
	}
	// 真 compose 探测：闸门关着 → "没探到" → 回落默认命令（**一个进程都不起**）。
	cmd, err := deps.ComposeCmd()
	if err != nil {
		t.Fatalf("compose 探测（闸门关着）不该报错：%v", err)
	}
	if strings.Join(cmd, " ") != "docker compose" {
		t.Errorf("闸门关着时应当回落 docker compose，实际 %v", cmd)
	}
	if text := deps.ComposeCmdText(); text != intake.DefaultCompose {
		t.Errorf("compose 探测失败时应当回落 %q，实际 %q", intake.DefaultCompose, text)
	}
	if calls := compose.ProbeCalls(); calls != 0 {
		t.Errorf("闸门关着时 compose 探测起了 %d 次子进程", calls)
	}
	// 落痕哨兵：YAML 与 compose（关着时）都不该碰「外部原语」。
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("YAML / compose 都不该落痕（纯文本解析与「没探到」），实际 %d", calls)
	}
}

// TestProductionRegistryIsValid 进程级注册表：16 个模板 + 别名自检通过（导入期就该炸）。
func TestProductionRegistryIsValid(t *testing.T) {
	registry := intake.SystemRegistry()
	if len(registry.Templates()) != 16 {
		t.Fatalf("注册表应当有 16 个模板，实际 %d", len(registry.Templates()))
	}
	if err := registry.Validate(); err != nil {
		t.Fatalf("内置模板表的别名自检不该失败：%v", err)
	}
	if registry.Get("MYSQL") == nil {
		t.Error("get_template 应当大小写不敏感")
	}
	if registry.Get("nope") != nil {
		t.Error("不存在的 key 应当给 nil")
	}
}

// TestReadMetaAndGenerateOnRealFileSystem 生产装配的**真文件系统**这条路：
// 在临时目录里真渲染一份工程骨架 → 真读回 `.deployfix-scaffold.json`。
func TestReadMetaAndGenerateOnRealFileSystem(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mysql")
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	result, err := deps.GenerateProject(deps.Templates.Get("mysql"), intake.GenerateOptions{
		OutDir: root, HasOutDir: true})
	if err != nil {
		t.Fatalf("真渲染失败：%v", err)
	}
	for _, rel := range []string{"docker-compose.yml", "README.md", intake.META_NAME} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("应当落盘 %s：%v", rel, err)
		}
	}
	meta := deps.ReadMeta(result.Root)
	if got, _ := meta.Get("component"); got != "mysql" {
		t.Errorf("元数据的 component 应当是 mysql，实际 %v", got)
	}
	// 目录非空且未 force → 报错文案逐字（真文件系统那一路也走同一条判据）。
	if _, err := deps.GenerateProject(deps.Templates.Get("mysql"), intake.GenerateOptions{
		OutDir: root, HasOutDir: true}); err == nil {
		t.Error("目录非空且未 force 时应当报错")
	}
}

// TestTemplateRowsAddsDefaultRoot `/api/templates` 的 `default_root`（前端预填部署目录）。
func TestTemplateRowsAddsDefaultRoot(t *testing.T) {
	deps := intake.System(intake.SystemOptions{
		ExpandUser: fakeExpandUser,
		GateEnv:    func(string) string { return "" },
	})
	rows, err := deps.TemplateRows(map[string]any{"scaffold": map[string]any{"workspace": "~/ws"}})
	if err != nil {
		t.Fatalf("TemplateRows 失败：%v", err)
	}
	if len(rows) != 16 {
		t.Fatalf("模板行应当 16 行，实际 %d", len(rows))
	}
	first, ok := rows[0].(*pyjson.Object)
	if !ok {
		t.Fatalf("模板行应当是保序对象，实际 %T", rows[0])
	}
	if got, _ := first.Get("default_root"); got != "/home/tester/ws/elasticsearch" {
		t.Errorf("default_root 不对：%v", got)
	}
}

// TestPreviewUnknownKeyIsLoud 不存在的模板 → 点名 key 的错误（HTTP 层折成 404 原样文案）。
func TestPreviewUnknownKeyIsLoud(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	_, err := deps.Preview("nope")
	var notFound *intake.ErrTemplateNotFound
	if !errors.As(err, &notFound) {
		t.Fatalf("应当回 *ErrTemplateNotFound，实际 %v", err)
	}
	if err.Error() != "模板不存在：nope" {
		t.Errorf("404 文案逐字应当是 `模板不存在：nope`，实际 %q", err.Error())
	}
}

// TestDetectFaceNeverTouchesExternalPrimitives 是形态识别面的**落痕哨兵**。
//
// 为什么这一面**不需要闸门**（与 toolchain / llm 那两批不同，见 docs §12.15 的说明）：
// `locations` / `stack_detect` / `deploy_detect` 三个模块里**没有**探端口、起子进程、出网、
// 写盘的路径 —— 它们只读"调用方指过来的那个项目目录"（这就是功能本身）。
// 唯一会碰外部原语的是 `derive_health_targets` 的 YAML 装载点（下面单独一条）。
//
// 这一条把上面那句话变成可执行判据：真文件系统上跑一遍**绝大多数**形态识别函数，
// `intake.ExternalCalls()` 必须恒为 0（碰了 gateway / yaml / compose 就会涨）。
func TestDetectFaceNeverTouchesExternalPrimitives(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"), []byte("PORT=8080\n"), 0o644); err != nil {
		t.Fatalf("造样例脚本失败：%v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatalf("造样例目录失败：%v", err)
	}
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()

	if stacks := deps.DetectStacks(root); len(stacks) != 0 {
		t.Errorf("空样例目录不该识别出技术栈：%v", stacks)
	}
	if method, _, _ := deps.DetectDeployMethod(root, ""); method != "script" {
		t.Errorf("有 deploy.sh 的目录应当是 script 形态，实际 %q", method)
	}
	if port := deps.DeriveScriptPort(filepath.Join(root, "deploy.sh")); port == nil || *port != 8080 {
		t.Errorf("脚本里的 PORT=8080 应当被认出来，实际 %v", port)
	}
	if steps, port := deps.DeriveScriptSteps(root, ""); len(steps) == 0 || port == nil {
		t.Errorf("script 形态应当给出步骤与端口，实际 %v / %v", steps, port)
	}
	if kind := deps.DetectLocalKind(root); kind != "unknown" {
		t.Errorf("样例目录不该判成 local 子类，实际 %q", kind)
	}
	if units := deps.FindSystemdUnits(root); len(units) != 0 {
		t.Errorf("样例目录里没有 unit，实际 %v", units)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("形态识别面碰了 %d 次外部原语（落痕哨兵响了）", calls)
	}
}

// TestDeriveHealthTargetsParsesRealCompose 生产装配下 `YAML` 是**真实现**（`internal/pyyaml`）：
// compose 的健康目标真的从 YAML 里推出来（`ports` 优先 `expose`、`healthcheck` 标记、
// **按服务声明序**），而"解析失败 / 打开失败"两条**既有**分支仍然静默给空表。
func TestDeriveHealthTargetsParsesRealCompose(t *testing.T) {
	root := t.TempDir()
	compose := filepath.Join(root, "docker-compose.yml")
	body := "services:\n" +
		"  zeta:\n    ports:\n      - \"7002:80\"\n" +
		"  alpha:\n    healthcheck:\n      test: [\"CMD\", \"true\"]\n" +
		"    expose:\n      - 9000\n"
	if err := os.WriteFile(compose, []byte(body), 0o644); err != nil {
		t.Fatalf("造 compose 样例失败：%v", err)
	}
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()
	targets, err := deps.DeriveHealthTargets(&compose, "unknown")
	if err != nil {
		t.Fatalf("真 YAML 解析不该报错：%v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("应当两条健康目标，实际 %d：%v", len(targets), targets)
	}
	first, second := targets[0], targets[1]
	if first.ComposeService == nil || *first.ComposeService != "zeta" || first.Port == nil ||
		*first.Port != 7002 || first.Origin != "ports" {
		t.Errorf("第一条应当是 zeta:7002（ports），实际 %+v", first)
	}
	if second.ComposeService == nil || *second.ComposeService != "alpha" || second.Port == nil ||
		*second.Port != 9000 || second.Origin != "expose" || !second.UseHealthcheck {
		t.Errorf("第二条应当是 alpha:9000（expose + healthcheck），实际 %+v", second)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("YAML 是纯文本解析（不读机器），不该落痕，实际 %d", calls)
	}
	// 文件不存在（参考实现的"打开失败静默 []"那条既有分支）→ 不报错、也不碰 YAML。
	missing := filepath.Join(root, "nope.yml")
	targets, err = deps.DeriveHealthTargets(&missing, "unknown")
	if err != nil || len(targets) != 0 {
		t.Errorf("打开失败应当静默给空表，实际 targets=%v err=%v", targets, err)
	}
	// YAML 坏掉（参考实现的 `except yaml.YAMLError` 那条既有分支）→ 同样静默给空表。
	broken := filepath.Join(root, "broken.yml")
	if err := os.WriteFile(broken, []byte("services:\n  web: [1,\n"), 0o644); err != nil {
		t.Fatalf("造坏 YAML 失败：%v", err)
	}
	targets, err = deps.DeriveHealthTargets(&broken, "unknown")
	if err != nil || len(targets) != 0 {
		t.Errorf("YAML 坏掉应当静默给空表，实际 targets=%v err=%v", targets, err)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("这三条路都不该落痕，实际 %d", calls)
	}
}

// TestParseWorkloadsParsesRealManifests `k8s_parse` 的 YAML 装载点同样是真实现：
// 工作负载名 / 命名空间真的从清单里解析出来（含 kustomization 的 namespace 覆盖）。
func TestParseWorkloadsParsesRealManifests(t *testing.T) {
	root := t.TempDir()
	manifests := filepath.Join(root, "k8s")
	if err := os.MkdirAll(manifests, 0o755); err != nil {
		t.Fatalf("造样例目录失败：%v", err)
	}
	manifest := filepath.Join(manifests, "app.yaml")
	body := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: app\n" +
		"---\napiVersion: v1\nkind: Service\nmetadata:\n  name: svc\n"
	if err := os.WriteFile(manifest, []byte(body), 0o644); err != nil {
		t.Fatalf("造样例清单失败：%v", err)
	}
	kustomization := filepath.Join(root, "kustomization.yaml")
	if err := os.WriteFile(kustomization, []byte("namespace: prod\n"), 0o644); err != nil {
		t.Fatalf("造 kustomization 失败：%v", err)
	}
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()

	namespace, err := deps.ReadNSOverride(root)
	if err != nil || namespace == nil || *namespace != "prod" {
		t.Fatalf("ReadNSOverride 应当读出 prod，实际 %v err=%v", namespace, err)
	}
	workloads, err := deps.ParseWorkloads([]string{manifest}, "default")
	if err != nil {
		t.Fatalf("真 YAML 解析不该报错：%v", err)
	}
	if len(workloads) != 1 || workloads[0].Name != "app" || workloads[0].Kind != "Deployment" ||
		workloads[0].Namespace != "default" {
		t.Fatalf("应当只有 app/Deployment/default（Service 不算工作负载），实际 %v", workloads)
	}
	// 整条链（`prepare_project` 本机分支）也要给出**完整**画像：k8s 目录 → 一条 k8s 健康目标。
	profile, err := deps.PrepareProject(root, nil)
	if err != nil || profile == nil {
		t.Fatalf("k8s 目录的画像推导不该报错：profile=%v err=%v", profile, err)
	}
	if profile.DeployMethod != "k8s" || len(profile.HealthTargets) != 1 {
		t.Fatalf("k8s 画像应当一条健康目标，实际 method=%s targets=%v", profile.DeployMethod,
			profile.HealthTargets)
	}
	target := profile.HealthTargets[0]
	if target.K8sApp == nil || *target.K8sApp != "app" || target.K8sNamespace == nil ||
		*target.K8sNamespace != "prod" || target.ComposeService == nil ||
		*target.ComposeService != "k8s:app" {
		t.Errorf("k8s 健康目标应当是 app@prod（compose_service=k8s:app），实际 %+v", target)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("k8s 解析不读机器，不该落痕，实际 %d", calls)
	}
	// `SplitDocs` 自己**不**碰 YAML（纯文本切分）—— 读不到文件也不报错。
	if docs := deps.SplitDocs(filepath.Join(root, "nope.yaml")); len(docs) != 0 {
		t.Errorf("读不到的清单应当给空切片，实际 %v", docs)
	}
}

// ── P2 第十七块：`discover` 本机面的**两道闸门**（用户明令，见 docs §10.4 第 55 条）──
//
// 这一层真的会碰外部世界（与形态识别面不同）：`git clone`（**出网**）与
// `git -C <root> rev-parse HEAD`（**子进程**）。两道闸门**默认都关着**：
//
//	DEPLOYFIX_INTAKE_ALLOW_CLONE=1       真 clone
//	DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1  真起子进程

// TestCloneGateClosedNeverTouchesPrimitives 闸门关着时：**进门第一步**就回点名闸门的错误，
// `CloneRepo` 一次都不被调用（更不会返回参考实现里"试过了都失败"那个形状）。
func TestCloneGateClosedNeverTouchesPrimitives(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()
	cloned := 0
	deps.CloneRepo = func(url, dest string, say func(string)) netproxy.CloneResult {
		cloned++
		return netproxy.CloneResult{OK: true}
	}
	profile, err := deps.PrepareProject("https://github.com/a/b.git", nil)
	if !errors.Is(err, intake.ErrCloneGateClosed) {
		t.Fatalf("闸门关着时应当回 ErrCloneGateClosed，实际 profile=%v err=%v", profile, err)
	}
	if profile != nil {
		t.Errorf("闸门关着时不许返回画像（那是「试过了」的形状）：%v", profile)
	}
	if text := err.Error(); !strings.Contains(text, intake.EnvAllowClone) {
		t.Errorf("错误文案必须点名闸门（%s），实际：%s", intake.EnvAllowClone, text)
	}
	if cloned != 0 {
		t.Errorf("闸门关着时 clone 原语被调了 %d 次", cloned)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时碰了 %d 次外部原语（落痕哨兵响了）", calls)
	}
	// 本地目录形态**不受克隆闸门影响**（那一半一个字节都不出网）—— 空目录照样给画像。
	profile, err = deps.PrepareProject(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("本机目录不该受克隆闸门影响：%v", err)
	}
	if profile == nil || profile.DeployMethod != "unknown" {
		t.Errorf("空目录的画像应当是 unknown 形态，实际 %+v", profile)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("本机目录那条路也不该碰外部原语，实际 %d", calls)
	}
}

// TestSubprocessGateClosedNeverTouchesPrimitives 子进程闸门关着时：`HeadCommit` 不碰 runner
// （闸门在**生产原语**里，所以这里**故意不注入 runner** —— 观测点是落痕哨兵）。
//
// **有意差异**（登记在 docs §12.16）：闸门关着时 `HeadCommit` 折成 `nil`（= 参考实现那条
// "git 说不上来 → None"的**既有**分支），而不是把整个画像打成错误 —— 与 `toolchain.ProbeVersion`
// 同族。这条测试同时钉住"折了，但**没碰**原语"。
func TestSubprocessGateClosedNeverTouchesPrimitives(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()
	// runner 本身（生产原语）关着闸门时点名回错 —— 这是"没碰原语"的直接证据。
	if _, err := deps.Runner([]string{"git", "--version"}, time.Second); !errors.Is(err, intake.ErrSubprocessGateClosed) {
		t.Fatalf("生产 runner 关着闸门时应当回 ErrSubprocessGateClosed，实际 %v", err)
	}
	head, err := deps.HeadCommit(t.TempDir())
	if err != nil {
		t.Fatalf("闸门关着时 HeadCommit 不该报错（折进既有分支）：%v", err)
	}
	if head != nil {
		t.Errorf("闸门关着时 head_commit 必须是 nil（没探过），实际 %q", *head)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时碰了 %d 次外部原语（落痕哨兵响了）", calls)
	}
	if !intake.GateClosedSubprocess(func(string) string { return "" }) {
		t.Error("GateClosedSubprocess 应当如实回答「关着」")
	}
	if !intake.GateClosedClone(func(string) string { return "" }) {
		t.Error("GateClosedClone 应当如实回答「关着」")
	}
	if !intake.GateClosedSubprocess(func(string) string { return "" }) ||
		intake.GateClosedSubprocess(func(name string) string {
			if name == intake.EnvAllowSubprocess {
				return "1"
			}
			return ""
		}) {
		t.Error("GateClosedSubprocess 应当认得 `1` 这个开关")
	}
}

// TestDiscoverGatesOpenUseInjectedPrimitives 闸门**开着**时走注入的原语（**假件**，零网络、
// 零真子进程）—— 证明那两道闸门不是"写死关着"，而且生产原语**真的会**去调它们。
func TestDiscoverGatesOpenUseInjectedPrimitives(t *testing.T) {
	cache := t.TempDir() // 真 `FS` 会**真建** `projects/` → 只能落在临时目录里
	deps := intake.System(intake.SystemOptions{
		GateEnv: func(name string) string {
			if name == intake.EnvAllowClone || name == intake.EnvAllowSubprocess {
				return "1"
			}
			return ""
		},
		AppDir: func() string { return cache },
	})
	intake.ResetExternalCalls()
	ran := []string{}
	deps.Runner = func(argv []string, timeout time.Duration) (netproxy.RunResult, error) {
		ran = append(ran, strings.Join(argv, " "))
		if timeout != intake.HeadCommitTimeout {
			t.Errorf("runner 的超时应当是 %v，实际 %v", intake.HeadCommitTimeout, timeout)
		}
		return netproxy.RunResult{Code: 0, Stdout: "cafe\n"}, nil
	}
	cloned := []string{}
	deps.CloneRepo = func(url, dest string, say func(string)) netproxy.CloneResult {
		cloned = append(cloned, url+" → "+dest)
		return netproxy.CloneResult{OK: true}
	}
	profile, err := deps.PrepareProject("https://github.com/a/b.git", nil)
	if err != nil {
		t.Fatalf("闸门开着时不应当报错：%v", err)
	}
	if len(cloned) != 1 || !strings.HasPrefix(cloned[0],
		"https://github.com/a/b.git → "+filepath.Join(cache, "projects")+string(filepath.Separator)+"b-") {
		t.Fatalf("闸门开着时应当按 `APP_DIR/projects/<name>-<sha1[:10]>` 克隆，实际 %v", cloned)
	}
	if !strings.HasSuffix(cloned[0], "b-b0467180bf") {
		t.Errorf("目录名里的 sha1 前缀应当是参考实现的 `b0467180bf`（sha1(url)[:10]），实际 %v", cloned)
	}
	if profile.GitURL == nil || *profile.GitURL != "https://github.com/a/b.git" {
		t.Errorf("画像里应当带上 git_url，实际 %v", profile.GitURL)
	}
	if profile.HeadCommit == nil || *profile.HeadCommit != "cafe" {
		t.Errorf("闸门开着时 head_commit 应当来自 runner，实际 %v", profile.HeadCommit)
	}
	if len(ran) != 1 || ran[0] != "git -C "+profile.Root+" rev-parse HEAD" {
		t.Errorf("runner 的 argv 不对：%v", ran)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("走的是**注入的假件**，落痕哨兵不该涨（真原语才 +1），实际 %d", calls)
	}
}

// TestSubprocessGateBypassIsObservable 落痕哨兵对**生产原语**的作用：闸门关着时它们自己
// 也拒绝（"原语不许被绕过"），一次都不落痕 —— 拆掉那一句 `if` 就会真起子进程 / 真出网。
func TestSubprocessGateBypassIsObservable(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	intake.ResetExternalCalls()
	if _, err := deps.Runner([]string{"git", "--version"}, time.Second); !errors.Is(err, intake.ErrSubprocessGateClosed) {
		t.Fatalf("生产 runner 关着闸门时应当回 ErrSubprocessGateClosed，实际 %v", err)
	}
	result := deps.CloneRepo("https://example.invalid/x.git", "/nowhere", nil)
	if result.OK || !strings.Contains(result.Err, intake.EnvAllowClone) {
		t.Fatalf("生产 clone 关着闸门时应当回点名闸门的失败（且 attempts 为空），实际 %+v", result)
	}
	if len(result.Attempts) != 0 {
		t.Errorf("闸门关着时不许留下「试过了」的痕迹：%+v", result.Attempts)
	}
	if calls := intake.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时碰了 %d 次外部原语（落痕哨兵响了）", calls)
	}
}
