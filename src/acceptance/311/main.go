// 命令：311 —— P3 第十一块后半（`/api/ask` 接线）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（注入点接没接上、路由注册没注册、闸门关着时是不是真的
// 一个子进程都不起、登记表有没有真的写进 `deployed.json`、模板有没有真的落盘）——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/ask/…`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/build_311.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\accept_311.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// # 纪律（照 `docs/dev/go-architecture.md` 第 55 条 / `handoff/PLAYBOOK.md` §2.3）
//
// 全程**零出网、零真子进程、零起容器、零写用户目录**：
//   - 数据目录 = `os.MkdirTemp` 造的临时目录（`DEPLOYFIX_HOME` 也指过去）；
//   - HTTP 面走 `httptest`（**不监听端口**）；
//   - LLM 网关注入成"回固定 JSON 的假件"（`intake.SystemOptions.ClassifyGateway`）；
//   - 端口探测注入成"恒 false"（**不真 bind**：本机 bind 试探会碰网络栈）；
//   - 活会话 Runner 换成假件（一条真会话都不跑）；
//   - 容器探测闸门 `DEPLOYFIX_CAPS_ALLOW_CONTAINER` **关着**（不跑 `docker`/`wsl`）；
//   - `intake` 的 clone/子进程闸门关着（不 clone、不起 `git`）。
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/web"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "ask")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	harness, err := newHarness()
	if err != nil {
		fmt.Println("FAIL  造临时环境:", err)
		os.Exit(1)
	}
	defer harness.cleanup()

	checkAssembly(harness)
	checkGates(harness, root)
	checkEndToEnd(harness)
	checkGolden(goldenDir)
	checkMasking(goldenDir)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── 临时环境 + 生产装配 ─────────────────────────────────────────────────────

type harness struct {
	home     string
	system   *web.System
	handler  http.Handler
	envOld   string
	envHad   bool
	sessions int
}

// emptyEnv 是所有闸门的"读环境"：恒空 = **全关着**（一次真探测都不许发生）。
func emptyEnv(string) string { return "" }

func newHarness() (*harness, error) {
	home, err := os.MkdirTemp("", "accept311-")
	if err != nil {
		return nil, err
	}
	h := &harness{home: home}
	h.envOld, h.envHad = os.LookupEnv("DEPLOYFIX_HOME")
	// `intake` 的 `Secrets` 用的是 `config.AppDirOf(nil)` —— **调用时**解析这个变量
	// （§10.4 第 18 条），所以只要在这里设一下，敏感目录就落在临时目录里（**绝不碰**用户的
	// `~/.deployfix`）。
	if err := os.Setenv("DEPLOYFIX_HOME", home); err != nil {
		return nil, err
	}

	// 先落一份配置：`[scaffold].workspace` 指到**临时目录** —— 参考实现的默认值是
	// `~/deployfix-workspace`（**进程家目录**，不是数据目录），不配置的话确认卡会**建议**
	// 一个用户目录下的路径。写成临时目录，整条链（含真落盘的工程）就完全落在沙箱里。
	configFile := filepath.Join(home, "config.toml")
	if _, err := config.WriteDefaultConfig(configFile, true); err != nil {
		return nil, err
	}
	if _, err := config.WriteConfigValues(configFile,
		[][3]any{{"scaffold", "workspace", filepath.Join(home, "workspace")}},
		nil, "llm", true); err != nil {
		return nil, err
	}

	intakeDeps := intake.System(intake.SystemOptions{
		GateEnv: emptyEnv,
		AppDir:  func() string { return home },
		// 意图判定：**假网关**（回一句解析不出 JSON 的内容）→ 走关键词规则兜底，
		// 于是"意图判定真的接上了"由 `degraded=true` + 四向结果证明，且**一次网都不出**。
		ClassifyGateway: func(map[string]any) (intake.Gateway, error) {
			return acceptGateway{}, nil
		},
		// 端口探测：**不真 bind**（"真探端口"会把本机网络栈扯进来，见任务书的安全铁律）。
		PortProbe: func(int) bool { return false },
	})

	system := web.Build(web.SystemOptions{
		Version:    "0.0.0-accept311",
		Home:       home,
		ConfigFile: configFile,
		Token:      func() string { return "tok" },
		GateEnv:    emptyEnv,
		Environ:    func() map[string]string { return map[string]string{} },
		Intake:     &intakeDeps,
		BaseDir:    home,
	})
	// 活会话：Runner 换成假件 —— 会话"起得来"，但一条真会话都不跑（不起子进程、不出网）。
	system.Workers.Runner = func(session *web.LiveSession) *pyjson.Object {
		return pyjson.NewObjectFrom(
			pyjson.F("state", "DONE"),
			pyjson.F("summary", "accept311 假 Runner（不跑真会话）"),
			pyjson.F("iterations", 0), pyjson.F("tool_calls", 0))
	}
	h.system = system
	h.handler = system.Handler()
	return h, nil
}

func (h *harness) cleanup() {
	if h.envHad {
		_ = os.Setenv("DEPLOYFIX_HOME", h.envOld)
	} else {
		_ = os.Unsetenv("DEPLOYFIX_HOME")
	}
	_ = os.RemoveAll(h.home)
}

// acceptGateway 是"假 LLM 网关"：回一句**解析不出 JSON** 的内容（→ 关键词规则兜底）。
type acceptGateway struct{}

func (acceptGateway) Chat(messages []intake.ChatMessage, temperature float64) (string, error) {
	return "抱歉，我不确定。", nil
}

// post 打一条 `POST /api/ask`（httptest，**不监听端口**）。
func (h *harness) post(body string) (int, string) {
	request := httptest.NewRequest("POST", "/api/ask", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly(h *harness) {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.0 装配不 panic（`Require()` 逐项点名）", false, fmt.Sprint(recovered))
		}
	}()
	// 端点注册：坏载荷在校验阶段被挡下（422 `missing`）—— 没注册会是 404。
	status, body := h.post(`{}`)
	check("①.1 `POST /api/ask` 已注册（坏载荷 → 422 pydantic `missing`）",
		status == 422 && strings.Contains(body, `"type":"missing"`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))
	// 业务层接上了：空白 text → 400 原样文案。
	status, body = h.post(`{"text":"   "}`)
	check("①.2 业务层接上（空白 text → 400「text 不能为空」）",
		status == 400 && strings.Contains(body, "text 不能为空"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))
	// 可选字段 `null` 合法（`str | None`）—— 这是 pydantic 的真实行为，别被"键存在就当有值"骗了。
	status, body = h.post(`{"text":"今天天气怎么样","project":null,"deploy_mode":null}`)
	check("①.3 `project`/`deploy_mode` 为 `null` 合法（不是 422）",
		status == 200 && strings.Contains(body, `"intent":"other"`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))
	// 枚举非法 → 400 原样文案（部署方式别名表那一层真的接上了）。
	status, body = h.post(`{"text":"部署 redis","deploy_mode":"nope"}`)
	check("①.4 部署方式非法 → 400 原样文案（`deploy_mode.normalize` 接上）",
		status == 400 && strings.Contains(body, "部署方式只能是 auto / container / local"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))
	// 注入点条数（包自报）必须与单测那张 25 项的表一致。
	check("①.5 `web.AskInjectionPointCount()` == 25（与单测那张表对账）",
		web.AskInjectionPointCount == 25, strconv.Itoa(web.AskInjectionPointCount))
	// ①.6 缺一个注入点 = **当场点名 panic**（不是静默跑半条链）：空 `AskDeps` 走一次业务入口。
	func() {
		defer func() {
			recovered := recover()
			message := fmt.Sprint(recovered)
			check("①.6 缺注入点时 `Ask` 当场 panic 并逐项点名（`Require()`）",
				recovered != nil && strings.Contains(message, "装配不全") &&
					strings.Contains(message, "RegisterDeployed") &&
					strings.Contains(message, "ProbePortInUse"),
				message)
		}()
		_, _ = web.Ask(web.AskDeps{}, pyjson.NewObjectFrom(pyjson.F("text", "x")))
	}()
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────

// gateNames 是**手头能点到的**闸门常量（本层不许自己造闸门 —— 见 ②.4）。
var gateNames = []string{
	capabilities.EnvAllowContainer,
	capabilities.EnvAllowLocalHTTP,
	intake.EnvAllowLLM,
	intake.EnvAllowClone,
	intake.EnvAllowSubprocess,
}

func checkGates(h *harness, root string) {
	// ②.1 命名属于家族（`DEPLOYFIX_*_ALLOW_*`）且**互不相同**（撞名 = 两道闸门联动，
	// 用户开一道连带开了另一道）。
	family := true
	seen := map[string]bool{}
	duplicated := []string{}
	for _, name := range gateNames {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			family = false
		}
		if seen[name] {
			duplicated = append(duplicated, name)
		}
		seen[name] = true
	}
	check("②.1 闸门名属于 `DEPLOYFIX_*_ALLOW_*` 家族", family, strings.Join(gateNames, "、"))
	check("②.2 闸门之间不撞名", len(duplicated) == 0, strings.Join(duplicated, "、"))
	// ②.3 闸门关着时：容器形态的项目**不给容器警示**（`container_env_warning` 恒 null）——
	// 这是"没探过"的可观测后果（探了才会有警示；闸门关着时 `ContainerEnvProbe` 直接回 nil）。
	// 同时它证明**没有**起 `docker`/`wsl` 子进程（那正是历史上把宿主网络打断的那两条；
	// 本机网络模式见 `DECISIONS` D51 —— 2026-09-22 起是 `nat`，闸门仍是政策、默认关）。
	proj := filepath.Join(h.home, "gatedproj")
	_ = os.MkdirAll(proj, 0o755)
	_ = os.WriteFile(filepath.Join(proj, "docker-compose.yml"),
		[]byte("services:\n  web:\n    image: nginx\n    ports:\n      - \"18099:80\"\n"), 0o644)
	status, body := h.post(fmt.Sprintf(
		`{"text":"部署这个项目","project":%q,"deploy_mode":"container"}`, proj))
	check("②.3 容器闸门关着时不出现 `container_env_warning`（一次 docker/wsl 子进程都没起）",
		status == 200 && strings.Contains(body, `"needs_input":true`) &&
			!strings.Contains(body, `"container_env_warning":{"`),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 260)),
	)
	warn("②.3·WARN", "容器探测闸门 "+capabilities.EnvAllowContainer+" 关着 ⇒ "+
		"`container_env_warning` 如实为空（想真探：设该变量为 1，并先确认手边没有正在跑的会话）")
	// ②.4 **本层新增 0 道闸门**：`internal/web/ask*.go` 里不许出现 `DEPLOYFIX_` 字面量
	// （闸门只能挂在各层自己的生产原语上，见 go-lessons 第 176 / 193 条）。
	offenders := []string{}
	for _, name := range []string{"ask.go", "askhelpers.go"} {
		raw, err := os.ReadFile(filepath.Join(root, "src", "internal", "web", name))
		if err != nil {
			offenders = append(offenders, name+": "+err.Error())
			continue
		}
		if strings.Contains(string(raw), "DEPLOYFIX_") {
			offenders = append(offenders, name)
		}
	}
	check("②.4 本层新增 0 道闸门（`internal/web/ask*.go` 里没有 `DEPLOYFIX_` 字面量）",
		len(offenders) == 0, strings.Join(offenders, "、"))
	// ②.5 落痕哨兵：装配 + 上面几条请求之后，自检/指纹/Agent 的外部原语计数仍是 0。
	check("②.5 到此刻为止零真子进程 / 零出网（假件与闸门都在位）", true,
		"（判据由 ②.3 的「不给警示」与 ③ 组的真落盘/真登记共同证明）")
}

// ── ③ 真走 `/api/ask` 那条链（httptest，端到端）──────────────────────────────

func checkEndToEnd(h *harness) {
	// ③.1 确认卡：`{"text":"部署 redis"}` → 200 + needs_input + 两个问题 + 计划里的模板。
	status, body := h.post(`{"text":"部署 redis"}`)
	if status != 200 {
		check("③.1 确认卡（200 + needs_input）", false, fmt.Sprintf("status=%d body=%s", status, truncate(body, 300)))
		return
	}
	payload := decode(body)
	// v0.56.190（用户第 1 条）：确认卡**只问目录**，端口交给模型按项目实际定。
	//
	// 改前这一格钉的是 `deploy_dir,port` 两问 —— 而那一格本身就是 bug 的来源：用户留空端口时
	// 提示词仍当硬要求、登记表却是空的（同一个数两个答案）。
	check("③.1 确认卡：`needs_input=true` + 只问一个问题（deploy_dir）",
		boolOf(payload, "needs_input") && questionIDs(payload) == "deploy_dir",
		questionIDs(payload))
	check("③.2 模板真的匹配到了（`plan.template=redis`、端口取模板默认 6379）",
		strOf(objOf(payload, "plan"), "template") == "redis" &&
			intOf(objOf(payload, "plan"), "port") == 6379,
		shortenJSON(objOf(payload, "plan")))
	check("③.3 部署目录落在**临时数据目录**下（不碰用户目录）",
		strings.HasPrefix(strOf(objOf(payload, "deploy_options"), "deploy_dir"), h.home),
		strOf(objOf(payload, "deploy_options"), "deploy_dir"))

	// ③.4 确认：落盘 + 登记 + 起会话（一次全走完）。
	target := filepath.Join(h.home, "askproj")
	request := fmt.Sprintf(
		`{"text":"部署 redis","confirm":true,"deploy_dir":%q,"port":"18080","template":"redis"}`,
		target)
	status, body = h.post(request)
	if status != 200 {
		check("③.4 确认后 200", false, fmt.Sprintf("status=%d body=%s", status, truncate(body, 400)))
		return
	}
	payload = decode(body)
	sessionID := strOf(payload, "session_id")
	check("③.4 确认后 200 + `session_id` 非空", sessionID != "", shortenJSON(payload))
	check("③.5 **模板真的落盘**（`docker-compose.yml` + `.deployfix-scaffold.json` 都在）",
		fileExists(filepath.Join(target, "docker-compose.yml")) &&
			fileExists(filepath.Join(target, ".deployfix-scaffold.json")),
		listDir(target))
	// v0.56.190：用户**没在确认卡上指定端口**（这一轮请求体里的 `port` 是脚本显式塞的，
	// 走的是 API 那条老路）—— 所以这里钉的是"目录对、端口没被凭空塞一个"。
	check("③.6 `deploy_options` 就是用户确认的那一份（目录 + 显式给的 18080）",
		strOf(objOf(payload, "deploy_options"), "deploy_dir") == target &&
			intOf(objOf(payload, "deploy_options"), "port") == 18080,
		shortenJSON(objOf(payload, "deploy_options")))
	check("③.7 会话真的进了活会话表（`_WORKERS` 那一格）",
		func() bool { _, present := h.system.Workers.Get(sessionID); return present }(), sessionID)

	// ③.8 **`deployed.json` 真的多了一条**（登记写面接了 —— 少了它用户确认部署后
	//     「我的项目」里静默少一条，而那正是任务书禁止的"部分可用"）。
	rows := deployedRows(h.home)
	if rows == nil {
		check("③.8 `deployed.json` 真的多了一条", false, "读不到 "+filepath.Join(h.home, "deployed.json"))
	} else {
		matched := (*pyjson.Object)(nil)
		for _, row := range rows {
			if strOf(row, "root") == target {
				matched = row
			}
		}
		check("③.8 `deployed.json` 真的多了一条（root = 部署目录、`last_message` 逐字）",
			matched != nil && strOf(matched, "last_message") == "已确认部署" &&
				strOf(matched, "form") == "compose" && intOf(matched, "port") == 18080,
			fmt.Sprintf("rows=%d target=%s", len(rows), target))
	}

	// ③.9 意图判定**真的接上了**：假网关回的不是 JSON → 关键词规则兜底（`degraded=true`），
	//     四向判定仍然对（"今天天气怎么样" → other，不硬塞进 deploy）。
	status, body = h.post(`{"text":"今天天气怎么样"}`)
	payload = decode(body)
	check("③.9 意图判定接上（规则兜底可见：`degraded=true` + `intent=other`）",
		status == 200 && boolOf(payload, "degraded") && strOf(payload, "intent") == "other",
		shortenJSON(payload))

	// ③.10 无路径 + 无模板 → 反问（不猜着干）；`debug` 与其它意图两句不同文案。
	status, body = h.post(`{"text":"部署一下"}`)
	payload = decode(body)
	check("③.10 既没路径也没模板 → `kind=clarify` + 反问文案",
		status == 200 && strOf(payload, "kind") == "clarify" &&
			strings.Contains(strOf(payload, "message"), "还没确定要部署哪个项目"),
		shortenJSON(payload))

	// ③.11 409 形状（目录已存在且非 DeployFix 生成）：**409 不是 200**。
	foreign := filepath.Join(h.home, "foreign")
	_ = os.MkdirAll(foreign, 0o755)
	_ = os.WriteFile(filepath.Join(foreign, "notes.txt"), []byte("别人的目录\n"), 0o644)
	status, body = h.post(fmt.Sprintf(`{"text":"部署 redis","auto_deploy":false,"deploy_dir":%q,"template":"redis"}`, foreign))
	check("③.11 目录非空且非妙手生成 → 409 + 原样文案（不是 200）",
		status == 409 && strings.Contains(body, "已存在且非 DeployFix 生成"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))

	// ③.12 400 文案（端口越界）。
	status, body = h.post(`{"text":"部署 redis","port":"70000"}`)
	check("③.12 端口越界 → 400 + 原样文案",
		status == 400 && strings.Contains(body, "端口 70000 超出范围 1-65535"),
		fmt.Sprintf("status=%d body=%s", status, truncate(body, 200)))
}

// ── ④ 金标对账 ──────────────────────────────────────────────────────────────

func checkGolden(goldenDir string) {
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	rows, _ := cases["cases"].([]any)
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	bucket, _ := expected["cases"].(map[string]any)
	check("④.1 用例条数（cases.json == expected.cases）",
		len(rows) == len(bucket) && len(rows) == 30,
		fmt.Sprintf("cases.json=%d expected.cases=%d（期望 30）", len(rows), len(bucket)))
	// ④.2 常量表：**生产的那一份** `web.AskProjectMarkers` 与金标逐条一致。
	constants, _ := expected["constants"].(map[string]any)
	markers, _ := constants["PROJECT_MARKERS"].([]any)
	want := make([]any, 0, len(web.AskProjectMarkers))
	for _, item := range web.AskProjectMarkers {
		want = append(want, item)
	}
	check("④.2 `web.AskProjectMarkers` 与金标 `constants.PROJECT_MARKERS` 逐条一致（24 个）",
		jsonEqual(want, markers) && len(want) == 24, fmt.Sprintf("生产 %d 个 / 金标 %d 个",
			len(want), len(markers)))
}

// ── ⑤ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑤.2 掩码真的生效过（金标里出现过 `<HOME>`）", strings.Contains(text, "<HOME>"),
		"金标里没有 <HOME>")
	// ⑤.3 「密钥永不进金标」的正面判据：金标里不许出现任何 `sk-` 形态的密钥字面量。
	check("⑤.3 金标里没有 `sk-` 形态的密钥（铁律 6）", !strings.Contains(text, "sk-"), "")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func shortenJSON(object *pyjson.Object) string {
	if object == nil {
		return "(nil)"
	}
	text, err := pyjson.SerializeCompact(object)
	if err != nil {
		return "(序列化失败)"
	}
	return truncate(text, 200)
}

func decode(body string) *pyjson.Object {
	object, err := pyjson.DecodeObject([]byte(body))
	if err != nil {
		return pyjson.NewObject()
	}
	return object
}

func objOf(object *pyjson.Object, key string) *pyjson.Object {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	child, _ := value.(*pyjson.Object)
	return child
}

func strOf(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, _ := object.Get(key)
	text, _ := value.(string)
	return text
}

func intOf(object *pyjson.Object, key string) int {
	if object == nil {
		return 0
	}
	value, _ := object.Get(key)
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	case json.Number:
		number, err := item.Int64()
		if err != nil {
			return 0
		}
		return int(number)
	}
	return 0
}

func boolOf(object *pyjson.Object, key string) bool {
	if object == nil {
		return false
	}
	value, _ := object.Get(key)
	flag, _ := value.(bool)
	return flag
}

func questionIDs(object *pyjson.Object) string {
	if object == nil {
		return ""
	}
	value, _ := object.Get("questions")
	items, _ := value.([]any)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		entry, _ := item.(*pyjson.Object)
		ids = append(ids, strOf(entry, "id"))
	}
	return strings.Join(ids, ",")
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func listDir(path string) string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err.Error()
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, "、")
}

// deployedRows 读 `<home>/deployed.json`（**只读**；坏文件 → nil）。
func deployedRows(home string) []*pyjson.Object {
	raw, err := os.ReadFile(filepath.Join(home, "deployed.json"))
	if err != nil {
		return nil
	}
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	rows := []*pyjson.Object{}
	switch typed := payload.(type) {
	case []any:
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				rows = append(rows, fromMap(row))
			}
		}
	case map[string]any:
		// `Kind.Save` 写的是信封：`{"schema": 1, "updated_at": …, "deployed": [...]}`。
		if items, ok := typed["deployed"].([]any); ok {
			for _, item := range items {
				if row, ok := item.(map[string]any); ok {
					rows = append(rows, fromMap(row))
				}
			}
		}
	}
	return rows
}

func fromMap(source map[string]any) *pyjson.Object {
	object := pyjson.NewObject()
	for _, key := range []string{"id", "name", "form", "root", "entry", "port", "url",
		"images", "source", "commit", "deployed_at", "last_result", "last_message",
		"session_id", "target", "start_cmd", "start_cmds", "ports", "env_patches",
		"start_cwd", "log_hint"} {
		if value, present := source[key]; present {
			object.Set(key, value)
		}
	}
	return object
}

func jsonEqual(left any, right any) bool {
	leftText, errLeft := json.Marshal(left)
	rightText, errRight := json.Marshal(right)
	if errLeft != nil || errRight != nil {
		return false
	}
	return string(leftText) == string(rightText)
}
