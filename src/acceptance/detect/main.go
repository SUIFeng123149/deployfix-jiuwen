// Command detect 是 **P2 第十六/十七块的真机验收**：`internal/intake` 的**形态识别面**
// （`locations.py` + `stack_detect.py` + `deploy_detect.py`）与 **discover 本机面**
// （`discover.py` + `k8s_parse.py`，= `POST /api/v1/detect`）在真机上真的能跑出正确结论，
// 并且在两个平台上给出**同一份结论**。
//
// 为什么必须真机跑一次：金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条）——
// `systemDetectFS`（真 `os.Stat` / `os.ReadDir` / `filepath.WalkDir` / `filepath.Match` /
// `filepath.EvalSymlinks`）/ `shellenv.LookPath` / 生产闸门有没有真的接上、
// 路径代数在 Windows 上给出什么形状，只有真机才作数
// （`toolchain` 那轮就是在 Windows 上抓到 `filepath.Join` 的反斜杠缺口）。
//
// # 安全纪律（用户明令，违反 = 这一轮白干）
//
// 本程序**绝不出网、绝不起子进程、绝不碰用户目录、绝不写工作区之外的任何地方**：
//
//   - 全部样例都造在 `os.MkdirTemp` 的临时目录里，跑完 `os.RemoveAll` 删掉；
//   - **两道闸门（clone / subprocess）默认关着**：本程序用"全空"的 `GateEnv` 装配，
//     并逐条断言"闸门未开"＋`intake.ExternalCalls() == 0`（一个原语都没碰）；
//   - 形态识别面没有探端口 / 起子进程 / 出网 / 写盘（§12.15 的论证）；
//   - 唯一会碰外部原语的是 YAML 装载点（生产=响亮登记未迁移），单独断言它**如实报错**；
//   - HTTP 面只走 `httptest`（**不监听端口**）。
//
// 为什么这台机器特别怕（2026-09-19 实测，代价是重启电脑，连踩两次）：本 WSL **当时**是 **mirrored
// 网络模式**，"真探本机端口 / 真 clone https / 执行 docker info" 这三件事把 DSH Desktop
// 宿主应用打断过网（§10.4 第 55 条）。
//
// 用法：`detect-accept`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）；
// `WARN`/`SKIP` 不计入失败，但必须带证据（PLAYBOOK §2.3）。
package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/reuse"
)

var failures int

func main() { os.Exit(run()) }

type sample struct {
	name  string
	files map[string]string
}

// 七种确定性样例（**同一份内容在两个平台上都跑**，结论必须逐字相同）。
//
// P2 第十八块把 compose 样例加厚了（`ports` / `expose` / `healthcheck`）：YAML 解析面
// 从"响亮登记的未迁移"变成**真实现**（`internal/pyyaml`），这一段要有真东西可断言。
var samples = []sample{
	{"compose", map[string]string{
		"docker-compose.yml": "services:\n" +
			"  web:\n    image: nginx:1.27\n    ports:\n      - \"8080:80\"\n" +
			"    healthcheck:\n      test: [\"CMD\", \"curl\", \"-f\", \"http://localhost\"]\n" +
			"  db:\n    image: postgres:16\n    expose:\n      - 5432\n" +
			"    environment:\n      POSTGRES_PASSWORD: secret\n      DEBUG: \"false\"\n",
		"Dockerfile":          "FROM nginx:1.27\n",
		"pom.xml":             "<project/>\n",
		"src/application.yml": "server:\n  port: 9000\n",
	}},
	{"script", map[string]string{
		"deploy.sh": "PORT=8080\nexec ./run\n",
	}},
	{"monorepo", map[string]string{
		"package.json":                `{"name": "root", "scripts": {"start": "node server.js"}}`,
		"backend/pom.xml":             "<project/>\n",
		"backend/src/application.yml": "server:\n  port: 9100\n",
	}},
	{"node", map[string]string{
		"package.json": `{"name": "n", "scripts": {"start": "node server.js --port 3100"}}`,
	}},
	{"k8s", map[string]string{
		"k8s/app.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: app\n",
	}},
	{"helm", map[string]string{
		"Chart.yaml":  "apiVersion: v2\nname: demo\n",
		"values.yaml": "replicaCount: 1\n",
	}},
	{"systemd", map[string]string{
		"deploy/app.service": "[Unit]\nDescription=demo\n",
	}},
	// P2 第十八块新增：kustomization 的 namespace 覆盖（`k8s_parse.read_ns_override`）+ 一份
	// **没写 namespace** 的工作负载 —— 最终命名空间必须是 staging（来自 kustomization）。
	{"k8sns", map[string]string{
		"k8s/deploy.yaml":    "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: nsapp\n",
		"kustomization.yaml": "namespace: staging\nresources:\n  - k8s/deploy.yaml\n",
	}},
}

func run() int {
	fmt.Println("== P2 第十六/十七块真机验收 · internal/intake 形态识别面 + discover 本机面（/api/v1/detect）==")
	fmt.Printf("  平台: %s/%s   pid=%d\n\n", runtime.GOOS, runtime.GOARCH, os.Getpid())

	// ── 1. 生产装配（14 个注入点，含 P2 第十八块的 Reuse）────────────────────────
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	check("1.1 生产装配 14 个注入点全部接上",
		deps.FS != nil && deps.DetectFS != nil && deps.Which != nil && deps.ExpandUser != nil &&
			deps.Secrets != nil && deps.ComposeCmd != nil && deps.Gateway != nil &&
			deps.YAML != nil && deps.Templates != nil && deps.GateEnv != nil &&
			deps.Runner != nil && deps.CloneRepo != nil && deps.AppDir != nil && deps.Reuse != nil,
		"FS/DetectFS/Which/ExpandUser/Secrets/ComposeCmd/Gateway/YAML/Templates/GateEnv"+
			"/Runner/CloneRepo/AppDir/Reuse")
	check("1.2 两道闸门默认关着（本程序传的是全空 GateEnv）",
		intake.GateClosedClone(func(string) string { return "" }) &&
			intake.GateClosedSubprocess(func(string) string { return "" }),
		"GateClosedClone=true GateClosedSubprocess=true")

	root, err := os.MkdirTemp("", "deployfix-detect-accept-")
	if err != nil {
		fail("1.2 造临时样例根目录", err)
		return finish()
	}
	defer os.RemoveAll(root)
	fmt.Printf("INFO  样例根目录：%s（**临时**，跑完删掉）\n\n", root)

	for _, item := range samples {
		if err := writeSample(filepath.Join(root, item.name), item.files); err != nil {
			fail("造样例 "+item.name, err)
			return finish()
		}
	}

	// ── 2. 形态判定 + 技术栈（两平台必须给出同一份结论）─────────────────────
	intake.ResetExternalCalls()
	conclusions := []string{}

	composeRoot := filepath.Join(root, "compose")
	method, composeFile, dockerfile := deps.DetectDeployMethod(composeRoot, "")
	stacks := deps.DetectStacks(composeRoot)
	port := deps.MavenPort(composeRoot)
	check("2.1 compose 项目 → compose 形态 + java 栈 + 配置端口 9000",
		method == "compose" && strings.Join(stacks, ",") == "java" && port != nil && *port == 9000 &&
			composeFile != nil && dockerfile != nil,
		fmt.Sprintf("method=%s stacks=%v port=%v compose=%v dockerfile=%v", method, stacks,
			valueOf(port), baseName(composeFile), baseName(dockerfile)))
	conclusions = append(conclusions,
		fmt.Sprintf("compose|%s|%s|%s", method, strings.Join(stacks, ","), valueOf(port)))

	scriptRoot := filepath.Join(root, "script")
	method, _, _ = deps.DetectDeployMethod(scriptRoot, "")
	script := deps.FindScript(scriptRoot, "")
	scriptPort := deps.DeriveScriptPort(filepath.Join(scriptRoot, "deploy.sh"))
	check("2.2 script 项目 → script 形态 + 脚本端口 8080（离平台选解释器那步不在这里断言）",
		method == "script" && script != nil && scriptPort != nil && *scriptPort == 8080,
		fmt.Sprintf("method=%s script=%v port=%v", method, baseName(script), valueOf(scriptPort)))
	conclusions = append(conclusions,
		fmt.Sprintf("script|%s|%s", method, valueOf(scriptPort)))

	monoRoot := filepath.Join(root, "monorepo")
	method, _, _ = deps.DetectDeployMethod(monoRoot, "")
	stacks = deps.DetectStacks(monoRoot)
	kinds := deps.DetectLocalKinds(monoRoot)
	port = deps.MavenPort(monoRoot)
	monoOK := method == "local" && strings.Join(stacks, ",") == "node,java" &&
		len(kinds) == 1 && kinds[0].Label == "" && kinds[0].Kind == "maven" &&
		port != nil && *port == 9100
	check("2.3 monorepo 项目 → local 形态 + node,java 栈 + 主组件 maven + 端口 9100（子目录递归）",
		monoOK, fmt.Sprintf("method=%s stacks=%v kinds=%v port=%v", method, stacks, kinds, valueOf(port)))
	conclusions = append(conclusions,
		fmt.Sprintf("monorepo|%s|%s|%s", method, strings.Join(stacks, ","), valueOf(port)))

	nodeRoot := filepath.Join(root, "node")
	method, _, _ = deps.DetectDeployMethod(nodeRoot, "")
	stacks = deps.DetectStacks(nodeRoot)
	nodePort := deps.NodeDevPort(nodeRoot)
	check("2.4 node 项目 → local 形态 + node 栈 + package.json scripts 里的端口 3100",
		method == "local" && strings.Join(stacks, ",") == "node" &&
			nodePort != nil && *nodePort == 3100,
		fmt.Sprintf("method=%s stacks=%v port=%v", method, stacks, valueOf(nodePort)))
	conclusions = append(conclusions,
		fmt.Sprintf("node|%s|%s|%s", method, strings.Join(stacks, ","), valueOf(nodePort)))

	k8sRoot := filepath.Join(root, "k8s")
	method, _, _ = deps.DetectDeployMethod(k8sRoot, "")
	manifests := deps.FindK8sManifests(k8sRoot)
	check("2.5 k8s 项目 → k8s 形态 + 认出工作负载清单（kind 子串判据）",
		method == "k8s" && len(manifests) == 1 && filepath.Base(manifests[0]) == "app.yaml",
		fmt.Sprintf("method=%s manifests=%v", method, baseNames(manifests)))
	conclusions = append(conclusions, fmt.Sprintf("k8s|%s", method))

	helmRoot := filepath.Join(root, "helm")
	method, _, _ = deps.DetectDeployMethod(helmRoot, "")
	chart := deps.FindHelmChart(helmRoot)
	check("2.6 helm 项目 → helm 形态 + Chart.yaml（需同目录 values.yaml 或 templates/）",
		method == "helm" && chart != nil && filepath.Base(*chart) == "Chart.yaml",
		fmt.Sprintf("method=%s chart=%v", method, baseName(chart)))
	conclusions = append(conclusions, fmt.Sprintf("helm|%s", method))

	systemdRoot := filepath.Join(root, "systemd")
	method, _, _ = deps.DetectDeployMethod(systemdRoot, "")
	units := deps.FindSystemdUnits(systemdRoot)
	check("2.7 systemd 项目 → systemd 形态 + 单元名（deploy/ 子目录、stem 不带 .service）",
		method == "systemd" && strings.Join(units, ",") == "app",
		fmt.Sprintf("method=%s units=%v", method, units))
	conclusions = append(conclusions, fmt.Sprintf("systemd|%s|%s", method, strings.Join(units, ",")))

	// ── 3. 两平台同一份结论（路径分隔符另行断言）────────────────────────────
	want := []string{
		"compose|compose|java|9000",
		"script|script|8080",
		"monorepo|local|node,java|9100",
		"node|local|node|3100",
		"k8s|k8s",
		"helm|helm",
		"systemd|systemd|app",
	}
	got := strings.Join(conclusions, " / ")
	check("3.1 七种样例的结论在两平台上**逐字相同**（路径不进这份结论）",
		got == strings.Join(want, " / "), got)

	// ── 4. 路径代数是**宿主语义**（§10.4 第 90 条：这一层照参考实现用 Path/filepath）──
	sep := string(filepath.Separator)
	foreign := "\\"
	if sep == "\\" {
		foreign = "/"
	}
	check("4.1 返回的路径用宿主分隔符（与参考实现的 `Path(...) / name` 同一口径）",
		composeFile != nil && strings.Contains(*composeFile, sep) &&
			!strings.Contains(*composeFile, foreign),
		fmt.Sprintf("sep=%q compose=%s", sep, textOf(composeFile)))

	// ── 5. 落痕哨兵：形态识别面**一个外部原语都没碰** ────────────────────────
	check("5.1 形态识别面零外部原语（gateway / yaml / compose 都没被调到）",
		intake.ExternalCalls() == 0, fmt.Sprintf("ExternalCalls=%d", intake.ExternalCalls()))

	// ── 6. YAML 解析面（P2 第十八块：`internal/pyyaml` 真实现）─────────────────
	//
	// 参考实现的三条链都走 `yaml.safe_load`；这一轮把它接上真实现（PyYAML 的 YAML 1.1
	// 语义），于是 compose / helm / k8s 的画像**不再是"识别失败"**。下面用同一份 compose
	// 样例钉住"真解析出来的健康目标"（含 `ports` 优先于 `expose`、`healthcheck` 标记）。
	composePath := filepath.Join(composeRoot, "docker-compose.yml")
	targets, err := deps.DeriveHealthTargets(&composePath, "java")
	targetsOK := err == nil && len(targets) == 2
	if targetsOK {
		web, db := targets[0], targets[1]
		targetsOK = web.ComposeService != nil && *web.ComposeService == "web" &&
			web.Port != nil && *web.Port == 8080 && web.Origin == "ports" && web.UseHealthcheck &&
			db.ComposeService != nil && *db.ComposeService == "db" &&
			db.Port != nil && *db.Port == 5432 && db.Origin == "expose" && !db.UseHealthcheck
	}
	check("6.1 compose 真解析 → 两条健康目标（ports 优先 expose、healthcheck 标记；**服务声明序**）",
		targetsOK, fmt.Sprintf("err=%v targets=%s", err, targetsText(targets)))
	check("6.2 打开失败那条既有分支仍然静默（参考实现的「解析不阻塞」）",
		func() bool {
			missing := filepath.Join(composeRoot, "nope.yml")
			items, err := deps.DeriveHealthTargets(&missing, "java")
			return err == nil && len(items) == 0
		}(), "targets=[] err=nil")
	check("6.3 YAML 坏掉那条既有分支也静默（`except yaml.YAMLError` → 空表，不是报错）",
		func() bool {
			broken := filepath.Join(composeRoot, "broken.yml")
			if err := os.WriteFile(broken, []byte("services:\n  web: [1,\n"), 0o644); err != nil {
				return false
			}
			items, err := deps.DeriveHealthTargets(&broken, "java")
			return err == nil && len(items) == 0
		}(), "targets=[] err=nil")
	// k8s 清单真解析：工作负载名/命名空间 + 多文档 + 去重保序。
	manifest := filepath.Join(k8sRoot, "k8s", "app.yaml")
	workloads, err := deps.ParseWorkloads([]string{manifest}, "default")
	check("6.4 k8s 清单真解析 → 工作负载名/命名空间（缺 namespace 时用 default）",
		err == nil && len(workloads) == 1 && workloads[0].Name == "app" &&
			workloads[0].Kind == "Deployment" && workloads[0].Namespace == "default",
		fmt.Sprintf("err=%v workloads=%v", err, workloads))

	// ── 7. discover 本机面（`discover.py` 的本机那一半）= `POST /api/v1/detect` ────
	//
	// 这一半会读**真项目目录**（形态/技术栈/健康目标/本地步骤），但**不出网、不起子进程**：
	// `git clone` 与 `git rev-parse` 各自挂着一道默认关着的闸门。下面逐条钉住这个事实。
	intake.ResetExternalCalls()
	profile, err := deps.PrepareProject(scriptRoot, nil)
	if err != nil {
		fail("7.1 PrepareProject（本机 script 目录）", err)
	} else {
		facts := intake.FactsOf(profile)
		check("7.1 本机 script 目录 → 画像字段与顺序（stack=unknown / method=script / 端口 8080）",
			profile.DeployMethod == "script" && profile.Stack == "unknown" &&
				profile.Root == scriptRoot &&
				strings.Join(fieldNames(facts), ",") == "root,stack,stacks,deploy_method,"+
					"local_hint,compose_file,health_targets,endpoints,warnings,port,git_url,head_commit",
			fmt.Sprintf("root=%s method=%s stack=%s facts=%s", profile.Root, profile.DeployMethod,
				profile.Stack, compact(facts)))
		check("7.2 健康目标一条（v0.56.159 有意分歧：参考实现写两条同端口 —— `derive_script_steps` 一条 + `find_run_script` 一条；我们在第二处追加前查重，见 `DECISIONS` D111）", len(profile.HealthTargets) == 1 && profile.HealthTargets[0].Port != nil && *profile.HealthTargets[0].Port == 8080 && profile.HealthTargets[0].ComposeService != nil && *profile.HealthTargets[0].ComposeService == "script" && len(intake.AccessPoints(profile)) == 1, // 地址按端口去重 → 只有一条
			fmt.Sprintf("targets=%d endpoints=%d", len(profile.HealthTargets),
				len(intake.AccessPoints(profile))))
	}
	// 子进程闸门关着 → `head_commit` 折进参考实现那条"git 说不上来 → None"的既有分支
	// （**有意差异**，登记在 docs §12.16），而且**一次子进程都没起**。
	check("7.3 闸门关着时 head_commit 未探测（折进既有分支）且零外部调用",
		profile != nil && profile.HeadCommit == nil && intake.ExternalCalls() == 0,
		fmt.Sprintf("head_commit=%v ExternalCalls=%d", profile.HeadCommit, intake.ExternalCalls()))

	// 克隆闸门关着 → **进门第一步**回点名闸门的错误（不出网、不返回"试过了都失败"的形状）。
	cloneProfile, cloneErr := deps.PrepareProject("https://github.com/example/never.git", nil)
	check("7.4 闸门关着时 git URL → ErrCloneGateClosed（点名闸门，不出网）",
		errors.Is(cloneErr, intake.ErrCloneGateClosed) && cloneProfile == nil &&
			strings.Contains(cloneErr.Error(), intake.EnvAllowClone) &&
			intake.ExternalCalls() == 0,
		fmt.Sprintf("profile=%v err=%v ExternalCalls=%d", cloneProfile, trim(cloneErr),
			intake.ExternalCalls()))

	// compose 样本：YAML 真解析之后**不再报错** —— 画像给出真健康目标（`web:8080` 走宿主端口映射、
	// `db:5432` 只有 `expose` → 不进可访问地址），`DetectProject`（= 路由体）回 200 那一份事实快照。
	composeProfile, composeErr := deps.PrepareProject(composeRoot, nil)
	detected, endpointErr := deps.DetectProject(composeRoot)
	healthText := ""
	if composeProfile != nil {
		healthText = strings.Join(profileTargets(composeProfile), ",")
	}
	check("7.5 compose 目录 → 真画像（method=compose + 两条健康目标 + 一条可访问地址）",
		composeErr == nil && endpointErr == nil && composeProfile != nil &&
			composeProfile.DeployMethod == "compose" && healthText == "web:8080,db:5432" &&
			len(intake.AccessPoints(composeProfile)) == 1 &&
			composeEndpointURL(composeProfile) == "http://localhost:8080",
		fmt.Sprintf("prepare=%v endpoint=%v method=%s targets=%s endpoints=%d url=%q",
			trim(composeErr), trim(endpointErr), methodOf(composeProfile), healthText,
			len(intake.AccessPoints(composeProfile)), composeEndpointURL(composeProfile)))
	if detected != nil {
		health, _ := detected.Get("health_targets")
		endpoints, _ := detected.Get("endpoints")
		check("7.6 DetectProject 事实快照：health_targets 两条 + endpoints 只有宿主端口那条",
			pyjson.CanonicalString(health) == `["web:8080","db:5432"]` &&
				pyjson.CanonicalString(endpoints) ==
					`[{"kind":"compose","label":"web","port":8080,"url":"http://localhost:8080"}]`,
			fmt.Sprintf("health=%s endpoints=%s", pyjson.CanonicalString(health),
				pyjson.CanonicalString(endpoints)))
	}

	// ── 8. HTTP 装配面：`/api/v1/detect` **已接线**（走 httptest，不监听端口）──────
	//
	// 这一段要问的是：**克隆与子进程那两道闸门关着时，一个外部原语都不碰**
	// （YAML 从 P2 第十八块起是真实现，本来就不读机器、不进哨兵）。
	intake.ResetExternalCalls()
	server := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok-accept" },
		Detect:  func(location string) (any, error) { return deps.DetectProject(location) },
	})
	handler := server.Handler()
	post := func(body string) (int, string) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/v1/detect", strings.NewReader(body))
		request.Header.Set("X-DeployFix-Token", "tok-accept")
		request.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	status, body := post(`{"location": ` + quoteJSON(scriptRoot) + `}`)
	check("8.1 POST /api/v1/detect（真目录）→ 200 + ok 在最前 + script 形态",
		status == http.StatusOK && strings.HasPrefix(body, `{"ok":true,"root":`) &&
			strings.Contains(body, `"deploy_method":"script"`) &&
			strings.Contains(body, `"http://localhost:8080"`),
		fmt.Sprintf("status=%d body=%s", status, trim(body)))
	status, body = post(`{"location": "/df-p217-missing-dir"}`)
	check("8.2 POST /api/v1/detect（不存在的目录）→ 400 + 原样 message 文案",
		status == http.StatusBadRequest &&
			strings.Contains(body, `"message":"只能识别本机已存在的目录：/df-p217-missing-dir"`),
		fmt.Sprintf("status=%d body=%s", status, trim(body)))
	status, body = post(`{}`)
	check("8.3 POST /api/v1/detect（空 body）→ 422 + FastAPI 的 missing 形状",
		status == http.StatusUnprocessableEntity && strings.Contains(body, `"type":"missing"`) &&
			strings.Contains(body, `"msg":"Field required"`),
		fmt.Sprintf("status=%d body=%s", status, trim(body)))
	// 另一条端点的登记与现实应当一致：`/api/v1/remote/bundle` **是"按接线注册"的**
	// （`httpapi.go` 里包在 `if s.deps.Bundle != nil` 里，见 `wiring_test.go` 的 `nilHookRoutes`）。
	//
	// ⚠ **2026-10-08 订正**：原来这里写的是
	// 「`/api/v1/remote/bundle` **仍未注册** → 404（**packaging 未迁**，登记与现实一致）」——
	// **理由是假的**：`internal/packaging` 早就迁完，路由也早就注册了
	// （`src/internal/httpapi/httpapi.go:393`，`acceptance/p219` 专门验它）。
	// 那时 404 只是因为**本程序没接 `Bundle` 钩子**，与"未迁"无关 ——
	// 一句错的理由比没有理由更坏（下一个人会据此以为 packaging 还没做）。
	// 现在按**真实语义**双向验：**钩子没接 ⇒ 404；接了 ⇒ 200**。
	probeBundle := func(withHook bool) (int, string) {
		depsFor := httpapi.Deps{
			Version: "0.0.0-test",
			Token:   func() string { return "tok-accept" },
			Detect:  func(location string) (any, error) { return deps.DetectProject(location) },
		}
		if withHook {
			depsFor.Bundle = func() (any, error) {
				// 只回一个最小形状（本程序验的是**注册与鉴权**，不是找包逻辑本身）
				return map[string]any{"found": false, "path": nil, "version": nil,
					"size_mb": 0, "candidates": []any{}, "hint": "（本程序不找包）"}, nil
			}
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/v1/remote/bundle", strings.NewReader(""))
		req.Header.Set("X-DeployFix-Token", "tok-accept")
		httpapi.New(depsFor).Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	// ① 没接钩子 ⇒ 路由根本不注册 ⇒ 404（这才是"按接线注册"的判据）
	code, body := probeBundle(false)
	check("8.4a /api/v1/remote/bundle（**没接 `Bundle` 钩子**）→ 404：按接线注册，不是「未迁移」",
		code == http.StatusNotFound, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	// ② 接了钩子 ⇒ 200（证明这条路由**确实**已实现；与 `acceptance/p219` 的结论一致）
	code, body = probeBundle(true)
	check("8.4b /api/v1/remote/bundle（**接了钩子**）→ 200：packaging 早已迁完，路由已注册",
		code == http.StatusOK, fmt.Sprintf("status=%d body=%s", code, trim(body)))

	// ── 9. 全程零外部原语（落痕哨兵）────────────────────────────────────────
	check("9.1 HTTP 面 + 本机目录那一路零外部原语（没出网、没起子进程、没真 clone）",
		intake.ExternalCalls() == 0, fmt.Sprintf("ExternalCalls=%d", intake.ExternalCalls()))

	// ── 10. P2 第十八块：compose / helm / k8s **不再是"识别失败"** + 复用的那道闸门 ──
	//
	// 这一节全是**只读**动作：真读临时样例目录、真解析 YAML，零子进程、零出网。
	intake.ResetExternalCalls()
	k8snsRoot := filepath.Join(root, "k8sns")
	nsProfile, nsErr := deps.PrepareProject(k8snsRoot, nil)
	nsTargets := ""
	if nsProfile != nil {
		for _, target := range nsProfile.HealthTargets {
			if target.K8sApp != nil && target.K8sNamespace != nil {
				nsTargets += *target.K8sApp + "@" + *target.K8sNamespace
			}
		}
	}
	check("10.1 k8s 目录 + kustomization 的 namespace 覆盖 → 画像给出 nsapp@staging",
		nsErr == nil && nsProfile != nil && nsProfile.DeployMethod == "k8s" &&
			nsTargets == "nsapp@staging" &&
			contains(nsProfile.Warnings, "云原生（k8s）排障 V2.1：只读探测优先（kubectl get/describe/logs），"+
				"写操作（apply）需计划审批；无集群环境自动降级为提示"),
		fmt.Sprintf("err=%v method=%v targets=%s", trim(nsErr), methodOf(nsProfile), nsTargets))

	helmProfile, helmErr := deps.PrepareProject(helmRoot, nil)
	check("10.2 helm 目录 → 画像不再报错（YAML 真解析），并如实提示「未解析出工作负载」",
		helmErr == nil && helmProfile != nil && helmProfile.DeployMethod == "helm" &&
			contains(helmProfile.Warnings, "检测到 helm/k8s 部署但未解析出工作负载（Deployment/StatefulSet）"),
		fmt.Sprintf("err=%v method=%v warnings=%v", trim(helmErr), methodOf(helmProfile),
			warningsOf(helmProfile)))

	// 复用的那道闸门：`prepare_project(dest_dir=非空)` 要判"是不是同一个仓库"→ 真跑 git。
	// **克隆闸门开着、子进程闸门关着**：既到得了那条判据，又保证判不了时**响亮**说
	// "判定不了"（而不是骗用户说"该目录已存在且非空"）。clone 原语换成**假件**，
	// 于是即使分支顺序被改坏，也**一个字节都不会出网**。
	gated := intake.System(intake.SystemOptions{GateEnv: func(name string) string {
		if name == intake.EnvAllowClone {
			return "1"
		}
		return ""
	}})
	cloned := 0
	gated.CloneRepo = func(url, dest string, say func(string)) netproxy.CloneResult {
		cloned++
		return netproxy.CloneResult{OK: true}
	}
	nonEmptyDest := filepath.Join(root, "k8s")
	gatedProfile, gatedErr := gated.PrepareProject("https://github.com/example/never.git", &nonEmptyDest)
	check("10.3 克隆开、子进程关 → dest_dir 非空时回 `reuse.ErrReuseGateClosed`（点名闸门，不猜）",
		errors.Is(gatedErr, reuse.ErrReuseGateClosed) && gatedProfile == nil &&
			strings.Contains(gatedErr.Error(), intake.EnvAllowSubprocess) &&
			cloned == 0 && intake.ExternalCalls() == 0,
		fmt.Sprintf("profile=%v err=%v cloned=%d ExternalCalls=%d", gatedProfile,
			trim(gatedErr), cloned, intake.ExternalCalls()))

	return finish()
}

// composeEndpointURL 取第一条可访问地址的 url。
//
// `access_points` 返回的是**保序对象**（`label`/`port`/`url`/`kind` 的键序是契约 ——
// §10.4 第 77 条），所以这里必须按 `*pyjson.Object` 取，**不能**按 `map[string]any` 取
// （§10.4 第 76 条那条"取值助手要认两种容器"的老坑，本轮验收第一版又踩了一次）。
func composeEndpointURL(profile *models.ProjectProfile) string {
	points := intake.AccessPoints(profile)
	if len(points) == 0 {
		return ""
	}
	object, ok := points[0].(*pyjson.Object)
	if !ok {
		return ""
	}
	text, _ := object.Get("url")
	value, _ := text.(string)
	return value
}

// profileTargets 把画像里的健康目标折成 `服务:端口`（与 `facts_of` 同口径）。
func profileTargets(profile *models.ProjectProfile) []string {
	out := []string{}
	for _, target := range profile.HealthTargets {
		name := ""
		if target.ComposeService != nil {
			name = *target.ComposeService
		}
		if target.Port != nil {
			out = append(out, fmt.Sprintf("%s:%d", name, *target.Port))
			continue
		}
		out = append(out, name)
	}
	return out
}

// methodOf / warningsOf 给证据行用（nil 画像也要能打）。
func methodOf(profile *models.ProjectProfile) string {
	if profile == nil {
		return "<nil>"
	}
	return profile.DeployMethod
}

func warningsOf(profile *models.ProjectProfile) []string {
	if profile == nil {
		return nil
	}
	return profile.Warnings
}

// targetsText 把健康目标折成一行证据（`web:8080(ports,healthcheck)` 那种）。
func targetsText(targets []models.HealthTarget) string {
	parts := []string{}
	for _, target := range targets {
		name := ""
		if target.ComposeService != nil {
			name = *target.ComposeService
		}
		port := ""
		if target.Port != nil {
			port = fmt.Sprintf(":%d", *target.Port)
		}
		flags := target.Origin
		if target.UseHealthcheck {
			flags += ",healthcheck"
		}
		parts = append(parts, fmt.Sprintf("%s%s(%s)", name, port, flags))
	}
	return strings.Join(parts, " ")
}

// fieldNames 保序对象的键（**顺序敏感**的地方用它，别用 CanonicalString）。
func fieldNames(obj *pyjson.Object) []string {
	out := make([]string, 0, obj.Len())
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// compact 把保序对象压成一行紧凑 JSON（证据用）。
func compact(obj *pyjson.Object) string {
	text, err := pyjson.SerializeCompact(obj)
	if err != nil {
		return "<序列化失败>"
	}
	return text
}

// quoteJSON 把一个路径包成 JSON 字符串字面量（`\` 也要转义 —— Windows 上会用到）。
func quoteJSON(text string) string { return pyjson.Quote(text) }

func writeSample(dir string, files map[string]string) error {
	for name, content := range files {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// contains 判断字符串表里有没有某项（告警文案的断言用）。
func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// baseName 取路径的基名（nil → "<nil>"）。
func baseName(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return filepath.Base(*value)
}

func baseNames(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, filepath.Base(item))
	}
	return out
}

func valueOf(value *int) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprint(*value)
}

func textOf(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}

func finish() int {
	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 处）\n", failures)
	return 1
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 240 {
		return string([]rune(joined)[:240]) + "…"
	}
	return joined
}
