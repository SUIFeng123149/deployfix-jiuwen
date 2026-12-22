// P3 第十块真机验收：三个补盲模块（`intent` / `deploy_options` / `env_requirements`）
// + 两处"第二实现"的收敛 + `agentstdio` 的意图判定接线。
//
// 跑法（两平台，**跨编译后原生跑**）：
//
//	bash  _scratch/round_p3_10/build_40.sh                     # 交叉编译 linux + windows
//	bash  _scratch/round_p3_10/accept_40_linux.sh              # WSL 里跑
//	powershell -NoProfile -File _scratch\round_p3_10\accept_40.ps1   # Windows 原生跑
//
// 三条纪律（**安全铁律**）：
//
//   - **零出网 / 零真探端口 / 零起容器 / 零碰用户目录**：LLM 网关是程序内的假件，
//     端口占用是注入的假件（`PortProbe`），文件系统只碰 `os.MkdirTemp` 造的临时目录（自删）；
//   - **判据的第二来源写在程序里**（不是读金标 —— 交叉编译会把源码路径烘进二进制，
//     第 199 条）：期望文案是从真参考实现（CPython）量出来的，硬编码在本文件；
//   - **只走导出的生产入口**（`intake.*` / `agentstdio.System`），不复制实现。
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

var (
	passed int
	failed int
	warned int
)

// check 记录一条判据（`detail` 只在失败时打印；可以是多段）。
func check(name string, ok bool, detail ...string) {
	if ok {
		passed++
		fmt.Printf("  ✓ %s\n", name)
		return
	}
	failed++
	fmt.Printf("  ✗ %s —— %s\n", name, strings.Join(detail, " "))
}

func warn(name string, detail string) {
	warned++
	fmt.Printf("  ⚠ WARN %s —— %s\n", name, detail)
}

func emptyEnv(string) string { return "" }

// ── ① 常量与"收敛后的单一实现"────────────────────────────────────────────────

func checkConstants() {
	fmt.Println("① 常量表（导出的生产入口）")
	check("①.1 PortMin/PortMax = 1/65535",
		intake.PortMin == 1 && intake.PortMax == 65535,
		fmt.Sprintf("%d/%d", intake.PortMin, intake.PortMax))
	want := []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"}
	check("①.2 ComposeNames 名字序逐字", strings.Join(intake.ComposeNames, ",") == strings.Join(want, ","),
		strings.Join(intake.ComposeNames, ","))
	check("①.3 Intents 四向声明序", strings.Join(intake.Intents, ",") == "deploy,preflight,debug,other",
		strings.Join(intake.Intents, ","))
	check("①.4 ImageKind 13 条（Dockerfile FROM 镜像表）", len(intake.ImageKind) == 13,
		fmt.Sprintf("%d", len(intake.ImageKind)))
	check("①.5 IntentLabels 四档逐字",
		intake.IntentDecision{Intent: "other"}.Label() == "与部署无关/没说清",
		intake.IntentDecision{Intent: "other"}.Label())
}

// ── ② 端口四档（含 Unicode 数字那一档）───────────────────────────────────────

func checkParsePort() {
	fmt.Println("② parse_port（用户可见文案逐字；**Unicode 十进制也是数字**）")
	cases := []struct {
		name string
		in   any
		port *int
		err  string
	}{
		{"②.1 None → 自动", nil, nil, ""},
		{"②.2 int 8080", 8080, intPtr(8080), ""},
		{"②.3 bool 先判（True 不是端口 1）", true, nil, "端口必须是数字"},
		{"②.4 文本档 \"'8080'\"", "'8080'", intPtr(8080), ""},
		{"②.5 别名 auto → 自动", "AUTO", nil, ""},
		{"②.6 浮点文本走文本档", 8080.0, nil, "端口必须是 1-65535 的数字，收到「8080.0」"},
		{"②.7 越界文案", 70000, nil, "端口 70000 超出范围 1-65535"},
		{"②.8 全角数字 = 8080（CPython isdigit+int 的语义）", "８０８０", intPtr(8080), ""},
		{"②.9 阿拉伯-印度数字 = 44", "٤٤", intPtr(44), ""},
		{"②.10 非数字文案带原文", "abc", nil, "端口必须是 1-65535 的数字，收到「abc」"},
	}
	for _, item := range cases {
		port, err := intake.ParsePort(item.in)
		switch {
		case item.err != "":
			check(item.name, err != nil && err.Error() == item.err,
				fmt.Sprintf("err=%v（期望 %q）", err, item.err))
		default:
			ok := err == nil && port == nil && item.port == nil
			if item.port != nil {
				ok = err == nil && port != nil && *port == *item.port
			}
			check(item.name, ok, fmt.Sprintf("port=%v err=%v", port, err))
		}
	}
}

func intPtr(value int) *int { return &value }

// ── ③ 目录归一（短路语义 + 人话文案）─────────────────────────────────────────

func checkNormalizeDir() {
	fmt.Println("③ normalize_dir / normalize（`Path` 的三步 + 短路判定）")
	// **平台语义**：参考实现的 `str(Path("/opt/apps/demo"))` 在 Windows 上是 `\opt\apps\demo`
	// （pathlib 把 `/` 归一成 `os.sep`）⇒ 期望值按平台给（这是"第二来源"，不是回抄实现）。
	expand := func(text string) string {
		if text == "~" {
			return hostPath("/home/tester")
		}
		if strings.HasPrefix(text, "~/") {
			return hostPath("/home/tester") + text[1:]
		}
		return text
	}
	statNone := func(string) (bool, bool) { return false, false }
	dir, err := intake.NormalizeDir("/opt/apps/demo", "", expand, statNone)
	check("③.1 绝对路径原样（按平台归一）", err == nil && dir == hostPath("/opt/apps/demo"),
		fmt.Sprintf("%q %v（期望 %q）", dir, err, hostPath("/opt/apps/demo")))
	dir, err = intake.NormalizeDir("~/apps/demo", "", expand, statNone)
	check("③.2 `~` 展开", err == nil && dir == hostPath("/home/tester/apps/demo"),
		fmt.Sprintf("%q %v", dir, err))
	dir, err = intake.NormalizeDir("apps/demo", hostPath("/work"), expand, statNone)
	check("③.3 相对路径接 base_dir", err == nil && dir == hostPath("/work/apps/demo"),
		fmt.Sprintf("%q %v", dir, err))
	_, err = intake.NormalizeDir("/opt/apps/demo", "", expand, func(string) (bool, bool) { return true, false })
	check("③.4 目录被文件占用 → 原样文案",
		err != nil && err.Error() == "部署目录 "+hostPath("/opt/apps/demo")+" 是一个文件，不能作为目录使用",
		fmt.Sprintf("%v", err))
	options, err := intake.NormalizeOptions(pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", "/opt/apps/demo"), pyjson.F("port", 8080)), "", expand, statNone)
	check("③.5 normalize 的键序（deploy_dir 在前）",
		err == nil && strings.Join(keysOf(options), ",") == "deploy_dir,port",
		fmt.Sprintf("%v %v", options, err))
}

// hostPath 复刻参考实现在**当前平台**上 `str(Path(posix))` 的结果（只有分隔符那一处差别）。
func hostPath(posix string) string {
	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(posix, "/", `\`)
	}
	return posix
}

func keysOf(obj *pyjson.Object) []string {
	if obj == nil {
		return nil
	}
	out := make([]string, 0, obj.Len())
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// ── ④ 端口探测（真文件系统 + 临时目录；**不碰用户目录**）──────────────────────

func checkDetectPort() {
	fmt.Println("④ detect_port / compose_host_port（真文件系统，临时目录）")
	root, err := os.MkdirTemp("", "accept40-*")
	if err != nil {
		check("④.0 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	deps := intake.System(intake.SystemOptions{GateEnv: emptyEnv, PortProbe: func(int) bool { return false }})

	_ = os.WriteFile(filepath.Join(root, "compose.yml"),
		[]byte("services:\n  db:\n    ports:\n      - \"8080:80\"\n"), 0o644)
	check("④.1 compose ports 段 → 宿主端口", deref(deps.DetectPort(&root)) == 8080,
		fmt.Sprintf("%v", deref(deps.DetectPort(&root))))

	_ = os.WriteFile(filepath.Join(root, ".deployfix-scaffold.json"), []byte("{\"ports\": [9090]}"), 0o644)
	check("④.2 meta 优先于 compose", deref(deps.DetectPort(&root)) == 9090,
		fmt.Sprintf("%v", deref(deps.DetectPort(&root))))

	_ = os.Remove(filepath.Join(root, "compose.yml"))
	_ = os.Remove(filepath.Join(root, ".deployfix-scaffold.json"))
	_ = os.WriteFile(filepath.Join(root, "Dockerfile"), []byte("FROM node:22-alpine\nEXPOSE 3000\n"), 0o644)
	check("④.3 Dockerfile EXPOSE 兜底", deref(deps.DetectPort(&root)) == 3000,
		fmt.Sprintf("%v", deref(deps.DetectPort(&root))))

	_ = os.Remove(filepath.Join(root, "Dockerfile"))
	check("④.4 什么都探不到 → nil（**不猜** 8080）", deps.DetectPort(&root) == nil, "非 nil")

	check("④.5 同缩进的键结束 ports 段（深一层的那行不算端口）",
		intake.ComposeHostPort("services:\n  db:\n    ports:\n    image: nginx\n      - \"7777:7777\"\n") == nil, "探到了 7777")
	check("④.6 ports 键的 `\\s` 是 Unicode（全角空格也算）",
		deref(intake.ComposeHostPort("services:\n  db:\n    ports\u3000:\n      - \"8080:80\"\n")) == 8080, "没探到")
}

func deref(port *int) int {
	if port == nil {
		return -1
	}
	return *port
}

// ── ⑤ 端口占用（**注入的假件**：不真 bind）──────────────────────────────────

func checkProbe() {
	fmt.Println("⑤ probe_port_in_use / port_conflict（假件；零真 bind）")
	deps := intake.System(intake.SystemOptions{GateEnv: emptyEnv,
		PortProbe: func(port int) bool { return port == 8080 }})
	check("⑤.1 被占的端口 → true", deps.ProbePortInUse(intPtr(8080)))
	check("⑤.2 空闲端口 → false", !deps.ProbePortInUse(intPtr(8081)))
	check("⑤.3 None / 0 → false（**连假件都不问**）",
		!deps.ProbePortInUse(nil) && !deps.ProbePortInUse(intPtr(0)))
	check("⑤.4 占用提示文案逐字",
		intake.PortConflict(intPtr(8080), []int{8080}) ==
			"端口 8080 当前已被本机其他进程占用：部署时可能需要先停掉占用者，或换一个端口",
		intake.PortConflict(intPtr(8080), []int{8080}))
	check("⑤.5 没占用 → 空串", intake.PortConflict(intPtr(8080), []int{80}) == "")
}

// ── ⑥ 首条消息块（**逐字**；本层唯一的"模型可见文本"）────────────────────────

func checkRequirementsBlock() {
	fmt.Println("⑥ requirements_block / summary / location_kind")
	options := pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", "/opt/apps/demo"), pyjson.F("port", 8080))
	block := intake.RequirementsBlock(options)
	wantLines := []string{
		"# 用户指定的部署要求（硬性，优先于项目默认值）",
		"- 部署目录（用户指定）：/opt/apps/demo",
		"  · compose/项目工作目录请指向它（`--project-directory` 或 cd 到该目录）；文件落地、数据卷相对路径都按它算；目录不存在请先创建。",
		"  · 不要把项目部署到其它目录（用户已明确指定）；确有必要改，先说明原因。",
		"- 对外端口（用户指定）：8080",
		"  · 必须让服务**实际监听 8080**：改 compose 的 ports 映射（`\"8080:<容器端口>\"`）、启动参数（`--port`）或配置文件；",
		"  · 验证要给出证据（`docker compose ps` / `ss -ltnp` / 探测该端口的输出）；",
		"  · 端口被占用时先查占用者并说明，**不允许静默换端口**；确实无法满足 → mark_stuck。",
		"  · 若占用者是**妙手已登记的项目**（「我的项目」里那条，或 ~/.deployfix/procs.json 里记的进程），**必须先让用户选**（停掉旧项目 / 换端口 / 取消），**不许直接 taskkill** —— 那是另一个项目正在跑的服务；用户没答复就用别的端口或 mark_stuck，不要替他决定。",
	}
	got := strings.Split(block, "\n")
	check("⑥.1 requirements_block 行数", len(got) == len(wantLines),
		fmt.Sprintf("Go=%d 参考=%d", len(got), len(wantLines)))
	for index, want := range wantLines {
		if index >= len(got) {
			break
		}
		check(fmt.Sprintf("⑥.1.%d 第 %d 行逐字", index+1, index+1), got[index] == want,
			fmt.Sprintf("Go=%q", got[index]))
	}
	check("⑥.2 空要求 → 空串", intake.RequirementsBlock(nil) == "", intake.RequirementsBlock(nil))
	check("⑥.3 summary 逐字",
		intake.Summary(options) == "部署目录 /opt/apps/demo；对外端口 8080", intake.Summary(options))
	check("⑥.4 空要求摘要", intake.Summary(nil) == "使用默认部署参数", intake.Summary(nil))
	check("⑥.5 location_kind：URL 来源 = git、本地 = path、空 = ''",
		intake.LocationKind("https://github.com/a/b") == "git" &&
			intake.LocationKind("git@x:a/b.git") == "git" &&
			intake.LocationKind("/opt/apps/demo") == "path" &&
			intake.LocationKind("") == "")
	check("⑥.6 is_url_source / is_remote 同义", intake.IsURLSource(strPtr("https://a/b")) &&
		intake.IsRemote(strPtr("https://a/b")) && !intake.IsURLSource(strPtr("/x")))
}

func strPtr(text string) *string { return &text }

// ── ⑦ 模板端口面 ────────────────────────────────────────────────────────────

func checkTemplatePort() {
	fmt.Println("⑦ 模板端口面（primary_port_param / template_default_port / apply_scaffold_port）")
	tpl := intake.NewTemplate("probe", "探针", nil, []intake.Param{
		{Key: "memory", Default: "512"},
		{Key: "ui_port", Default: "8081"},
	}, "", "")
	check("⑦.1 优先 `port`，否则第一个以 port 结尾的", intake.PrimaryPortParam(tpl) == "ui_port",
		intake.PrimaryPortParam(tpl))
	check("⑦.2 模板默认端口", deref(intake.TemplateDefaultPort(tpl)) == 8081,
		fmt.Sprintf("%v", deref(intake.TemplateDefaultPort(tpl))))
	merged := intake.ApplyScaffoldPort(pyjson.NewObjectFrom(pyjson.F("port", 9000)),
		intake.ParamsFrom("memory", "512"), tpl)
	check("⑦.3 用户确认的端口落进模板参数", merged.Get("ui_port") == "9000",
		merged.Get("ui_port"))
	check("⑦.4 没指定端口 → 参数原样", intake.ApplyScaffoldPort(nil,
		intake.ParamsFrom("memory", "512"), tpl).Get("ui_port") == "")
}

// ── ⑧ 意图判定（假网关；四向优先级 + 降级可见）──────────────────────────────

type fakeGateway struct {
	content string
	calls   *int
}

func (g fakeGateway) Chat(messages []intake.ChatMessage, temperature float64) (string, error) {
	*g.calls++
	if len(messages) != 1 || messages[0].Role != "user" {
		return "", fmt.Errorf("messages 形状不对：%v", messages)
	}
	return g.content, nil
}

func checkIntent() {
	fmt.Println("⑧ classify_intent（**假网关**：零出网、零模型调用）")
	calls := 0
	deps := intake.Deps{ClassifyGateway: func(map[string]any) (intake.Gateway, error) {
		return fakeGateway{content: `{"intent": "debug", "location": null, "note": "排查卡点"}`, calls: &calls}, nil
	}}
	decision := deps.ClassifyIntent("帮我看看部署卡在哪了", intake.ClassifyOptions{})
	check("⑧.1 LLM 路径：意图/来源/文案",
		decision.Intent == "debug" && decision.Confidence == "llm" &&
			decision.Label() == "部署卡点诊断" && !decision.Degraded() &&
			decision.Note == "排查卡点", fmt.Sprintf("%+v", decision))

	deps = intake.Deps{ClassifyGateway: func(map[string]any) (intake.Gateway, error) {
		return fakeGateway{content: "我看不懂", calls: &calls}, nil
	}}
	decision = deps.ClassifyIntent("这个项目部署不了，一直报错", intake.ClassifyOptions{})
	check("⑧.2 模型没按要求回 JSON → 规则兜底 + 降级可见",
		decision.Intent == "debug" && decision.Degraded() &&
			decision.DegradeReason == "模型未按要求返回 JSON",
		fmt.Sprintf("%+v", decision))

	deps = intake.Deps{ClassifyGateway: func(map[string]any) (intake.Gateway, error) {
		return fakeGateway{content: `{"intent": "hack"}`, calls: &calls}, nil
	}}
	decision = deps.ClassifyIntent("部署 redis", intake.ClassifyOptions{})
	check("⑧.3 意图不在允许集合 → 规则兜底 + 点名",
		decision.Intent == "deploy" &&
			decision.DegradeReason == "模型给出的意图不在允许集合内（hack）",
		decision.DegradeReason)

	priority := []struct {
		text string
		want string
	}{
		{"部署失败，需要什么环境", "debug"},
		{"部署前先做一次环境自检", "preflight"},
		{"帮我装一个 redis", "deploy"},
		{"今天天气不错", "other"},
	}
	for index, item := range priority {
		got := intake.RuleFallback(item.text, "")
		check(fmt.Sprintf("⑧.4.%d 规则四向：%q → %s", index+1, item.text, item.want),
			got.Intent == item.want, got.Intent)
	}
	check("⑧.5 路径/URL 提取（全角空格与不换行空格都终止）",
		derefStr(intake.ExtractLocation("部署 /opt/apps/demo\u3000下一个")) == "/opt/apps/demo" &&
			derefStr(intake.ExtractLocation("部署 C:\\apps\\demo\u00a0x")) == "C:\\apps\\demo" &&
			derefStr(intake.ExtractLocation("看看 https://github.com/a/b，谢谢")) == "https://github.com/a/b")
	check("⑧.6 占位词归零（\"null\" / \"无\" / 非字符串）",
		intake.CleanLocation("null") == nil && intake.CleanLocation("无") == nil &&
			intake.CleanLocation(42) == nil && derefStr(intake.CleanLocation("`/tmp/x`")) == "/tmp/x")
	check("⑧.7 LLM 的 location 带中文说明 → 只留 URL",
		derefStr(intake.NormalizeLLMLocation("https://github.com/a/b 帮我部署")) == "https://github.com/a/b")
	check("⑧.8 `把.*部署` 那条按正则匹配（纯子串匹配不上）",
		intake.HitKeys("把 my-app 部署", intake.DeployKeys) && !intake.HitKeys("把 my-app", intake.DeployKeys))
}

func derefStr(text *string) string {
	if text == nil {
		return "<nil>"
	}
	return *text
}

// ── ⑨ 环境需求（真文件系统 + 临时目录）──────────────────────────────────────

func checkEnvReq() {
	fmt.Println("⑨ extract/compare/merge requirements（真文件系统，临时目录）")
	root, err := os.MkdirTemp("", "accept40-env-*")
	if err != nil {
		check("⑨.0 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	write := func(name, text string) {
		_ = os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	write("package.json", `{"engines": {"node": ">=22"}}`)
	write(".nvmrc", "22\n")
	write("pom.xml", "<java.version>1.8</java.version>")
	write("Dockerfile", "FROM python:3.11-slim\n")
	write("go.mod", "module x\n\ngo 1.21\n")
	write("pyproject.toml", "requires-python = \">=3.10\"")
	deps := intake.System(intake.SystemOptions{GateEnv: emptyEnv})

	items, err := deps.ExtractRequirements(&root)
	if err != nil {
		check("⑨.1 extract_requirements 不报错", false, err.Error())
		return
	}
	got := []string{}
	for _, item := range items {
		got = append(got, item.Name+"="+item.Spec+"@"+item.Source)
	}
	want := []string{"node=>=22@package.json engines", "node=22@.nvmrc",
		"java=1.8@pom.xml", "python=3.11@Dockerfile FROM", "go=1.21@go.mod",
		"python=>=3.10@pyproject.toml"}
	check("⑨.1 extract_requirements 的来源顺序与去重（`(name,spec)` 第一次出现的出处赢）",
		strings.Join(got, "|") == strings.Join(want, "|"), strings.Join(got, "|"))

	rows := intake.CompareRequirements(items, pyjson.NewObjectFrom(
		pyjson.F("java", "1.8.0_312"), pyjson.F("node", "18.19.0"),
		pyjson.F("go", "1.21.5"), pyjson.F("python", "3.10.12")), pyjson.NewObject())
	check("⑨.2 系列语义：需求 22 vs 本机 18.19.0 → 缺口",
		rows[1].OK == false && rows[1].Advice == "版本低/不一致：需 22，本机 18.19.0",
		fmt.Sprintf("%+v", rows[1]))
	check("⑨.3 系列语义：需求 1.8 vs 本机 1.8.0_312 → 满足", rows[2].OK, fmt.Sprintf("%+v", rows[2]))
	check("⑨.4 `>=` 语义：需求 >=3.10 vs 本机 3.10.12 → 满足", rows[5].OK, fmt.Sprintf("%+v", rows[5]))

	merged := intake.MergeRequirements([]intake.ComparedRequirement{
		{Name: "node", Need: ">=22", Have: "18.19.0", OK: false, Advice: "版本低/不一致：需 >=22，本机 18.19.0", Source: "package.json engines"},
		{Name: "node", Need: "22", Have: "18.19.0", OK: false, Advice: "版本低/不一致：需 22，本机 18.19.0", Source: ".nvmrc"},
	})
	check("⑨.5 merge_requirements：need 去重连接 + 出处连接 + 全满足才算 ok",
		len(merged) == 1 && merged[0].Need == ">=22 / 22" &&
			merged[0].Source == "package.json engines · .nvmrc" &&
			merged[0].Advice == "版本低/不一致：需 >=22 / 22，本机 18.19.0",
		fmt.Sprintf("%+v", merged))
	check("⑨.6 版本元组（按码位取前三段）",
		strings.Trim(fmt.Sprint(intake.VersionTuple("1.8.0_312")), "[]") == "1 8 0" &&
			intake.VersionTuple("latest") == nil)
	check("⑨.7 无法解析 → 判缺口（人工核对）", !intake.Satisfied("22", "abc") && !intake.Satisfied("22", ""))
}

// ── ⑩ 装配守卫（本轮新增的两个注入点）───────────────────────────────────────

func checkAssembly() {
	fmt.Println("⑩ 装配：新注入点非 nil + 逐项 drop 点名 panic")
	full := intake.System(intake.SystemOptions{GateEnv: emptyEnv})
	check("⑩.1 ClassifyGateway 非 nil", full.ClassifyGateway != nil)
	check("⑩.2 PortProbe 非 nil", full.PortProbe != nil)
	for _, item := range []struct {
		name string
		drop func(*intake.Deps)
	}{
		{"ClassifyGateway", func(d *intake.Deps) { d.ClassifyGateway = nil }},
		{"PortProbe", func(d *intake.Deps) { d.PortProbe = nil }},
	} {
		deps := full
		item.drop(&deps)
		text := recovered(func() { deps.Require() })
		check("⑩.3 缺 "+item.name+" 时 panic 且点名",
			text != "" && strings.Contains(text, item.name), fmt.Sprintf("%q", text))
	}
}

func recovered(run func()) (text string) {
	defer func() {
		if value := recover(); value != nil {
			text = fmt.Sprint(value)
		}
	}()
	run()
	return ""
}

// ── ⑪ Agent 入口（本轮把 agentstdio 的 Classify 接上真实现）─────────────────

func checkAgentStdio() {
	fmt.Println("⑪ agentstdio.System().Classify（自然语言 → 意图/路径）")
	deps := agentstdio.System(agentstdio.SystemOptions{
		Version: "0.0.0-accept40",
		Stdin:   bytes.NewReader(nil),
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: emptyEnv,
	})
	intent, location, err := deps.Classify("部署 /nonexistent-accept40",
		map[string]any{"llm": map[string]any{"providers": []any{}}})
	check("⑪.1 不报错（意图判定已接上真实现）", err == nil, fmt.Sprintf("%v", err))
	check("⑪.2 规则兜底判出 deploy", intent == "deploy", intent)
	check("⑪.3 `looks_like_project` 为假的路径被丢掉", location == nil, derefStr(location))
}

// ── ⑫ 结构判据（第二实现不许复活）──────────────────────────────────────────

func checkStructure() {
	fmt.Println("⑫ 结构：`internal/web` / `internal/agent` 那两份第二实现只剩单次委托")
	delegates := []struct {
		file string
		fn   string
		pkg  string
	}{
		{"src/internal/web/deployoptions.go", "ParsePort", "intake"},
		{"src/internal/web/deployoptions.go", "NormalizeDir", "intake"},
		{"src/internal/web/deployoptions.go", "NormalizeOptions", "intake"},
		{"src/internal/agent/textblocks.go", "RequirementsBlock", "intake"},
	}
	for _, item := range delegates {
		ok, detail := delegatesTo(item.file, item.fn, item.pkg)
		check(fmt.Sprintf("⑫.%s 单次委托给 %s.%s", item.fn, item.pkg, item.fn), ok, detail)
	}
	// `/api/ask` **已接线**（P3 第十一块后半）——整条链一起落的：`httpapi.Deps.Ask` + 路由注册
	// + `internal/web/ask.go` 的 13 条分支 + 新金标域 `ask`（30 例）+ `acceptance/311`。
	// 所以这条结构判据**反过来**（本轮翻了）：路由注册必须**在** —— 谁把注册删了，
	// 用户面前那个自然语言入口就又变回 404 了（"看起来接上了"的反面同样是缺陷）。
	//
	// ⚠ **判据强度上限（如实登记）**：它是**字符串字面量**判据（`go/parser` 找 `BasicLit`），
	// 把注册写成 `if false && …`（死代码）时**照样绿**。它拦的是"谁把注册删了"那件事；
	// "端点真的没注册"由 `http` 域金标**跑起来**判红（`ask_bad_payload` 404 ≠ 422）。
	found := routeRegistered("src/internal/httpapi", "/api/ask")
	check("⑫.5 `/api/ask` 已接线（路由必须注册；契约见金标域 ask + acceptance/311）", found,
		"httpapi 里找不到 /api/ask 的注册 —— 自然语言入口又回到 404 了！")
	// ⑫.6 `internal/web` 的 `/api/ask` 装配必须**薄转发**到已迁的层（第 198 条：不许在本层
	// 重造判据）。判据是 `go/parser` 收集 `web.go` 里真正的调用（`ident.Sel` 形状）后逐条点名。
	assembly, err := calledFunctions("src/internal/web/web.go")
	if err != nil {
		check("⑫.6 `/api/ask` 装配薄转发（解析 internal/web/web.go）", false, err.Error())
	} else {
		wanted := []string{
			"intakeDeps.ClassifyIntent", "intakeDeps.DefaultWorkspace",
			"intakeDeps.GenerateProject", "intakeDeps.ReadMeta", "intakeDeps.PrepareProject",
			"intakeDeps.EnsureDir", "intakeDeps.ProbePortInUse", "intakeDeps.DetectPort",
			"intakeDeps.DetectDeployMethod", "deployed.Register", "deployed.RegisterSystem",
			"reuser.Inspect", "reuser.SameOrigin", "reuser.RemoteOf",
		}
		missing := []string{}
		for _, name := range wanted {
			if assembly[name] == 0 {
				missing = append(missing, name)
			}
		}
		check("⑫.6 `/api/ask` 装配薄转发到 intake / deployed / reuse（14 处点名）",
			len(missing) == 0, "缺："+strings.Join(missing, "、"))
	}
	// ⑫.7 **本层不新增闸门**（第 176 / 193 条）：`internal/web` 的非测试源码里不许出现
	// `DEPLOYFIX_` 字面量 —— 闸门只能挂在各层自己的生产原语上。
	check("⑫.7 本层不新增闸门（`internal/web` 里没有 `DEPLOYFIX_` 字面量）",
		!routeRegistered("src/internal/web", "DEPLOYFIX_"),
		"src/internal/web 出现了闸门字面量 —— 闸门要挂到原语所在的那一层")
	// ⑫.8 **W4 六条写/动作端点已接线**（P3 第十三块）—— 判据**反过来**：路由注册必须在。
	//
	// 用户可见后果：「我的项目」页面的**启动 / 停止 / 重启 / 日志 / 打开目录**按钮按不动
	// （端点全是 404）、前端「导出诊断包」的 `pick-folder` 弹不出目录选择器。
	//
	// ⚠ **判据强度上限（与 ⑫.5 同一条，如实登记）**：这是**字符串字面量**判据
	// （`go/parser` 找 `BasicLit`），把注册写成 `if false && …`（死代码）时**照样绿**。
	// 它拦的是"谁把注册删了"那件事；"端点真的没注册 / 真的没接上业务层"由
	// `internal/httpapi/wiring_test.go`（`nilHookRoutes` 账本 + 空壳对照）、
	// `internal/web/assembly_test.go`（生产装配逐项 + 真调六条）与真机 `acceptance/47` 判红。
	w4Routes := []string{
		"/api/v1/deployed/{item_id}/stop-holders",
		"/api/v1/deployed/{item_id}/{action}",
		"DELETE /api/v1/deployed/{item_id}",
		"/api/v1/storage/data-dir",
		"/api/v1/pick-folder",
		"/api/v1/open-folder",
	}
	missingRoutes := []string{}
	for _, route := range w4Routes {
		if !routeRegistered("src/internal/httpapi", route) {
			missingRoutes = append(missingRoutes, route)
		}
	}
	check("⑫.8 W4 六条写/动作端点已接线（路由必须注册；契约见 acceptance/47）",
		len(missingRoutes) == 0,
		"httpapi 里找不到这些路由的注册："+strings.Join(missingRoutes, "、")+
			" —— 「我的项目」的动作按钮又回到 404 了！")
}

// delegatesTo 用 `go/parser` 断言：函数体是**唯一一条** `return <pkg>.<fn>(…)`（AST 判据）。
func delegatesTo(file string, fn string, pkg string) (bool, string) {
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		return false, "解析失败：" + err.Error()
	}
	for _, decl := range parsed.Decls {
		funcDecl, ok := decl.(*ast.FuncDecl)
		if !ok || funcDecl.Name.Name != fn || funcDecl.Body == nil {
			continue
		}
		statements := funcDecl.Body.List
		if len(statements) != 1 {
			return false, fmt.Sprintf("函数体有 %d 条语句（期望 1 条委托）", len(statements))
		}
		ret, ok := statements[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			return false, "唯一一条语句不是单值 return"
		}
		call, ok := ret.Results[0].(*ast.CallExpr)
		if !ok {
			return false, "return 的不是调用"
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false, "调用的不是包函数"
		}
		ident, ok := selector.X.(*ast.Ident)
		if !ok || ident.Name != pkg {
			return false, "委托的不是 " + pkg
		}
		return true, ""
	}
	return false, "没找到函数 " + fn
}

// routeRegistered 在某个包的**非测试**源码里找字符串字面量（路由注册的判据）。
func routeRegistered(dir string, route string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
		if err != nil {
			continue
		}
		found := false
		ast.Inspect(parsed, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if ok && literal.Kind == token.STRING && strings.Contains(literal.Value, route) {
				found = true
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

// ── ⑬ 掩码自查（验收程序不许碰用户目录 / 出网 / 真探端口）──────────────────
//
// **AST 判据**（不是字符串搜索）：字符串搜索会被"检查器自己写的字面量"骗过
// —— 上一版就在这里假红过（`"net.Listen"` 出现在检查语句里）。所以走 `go/parser`
// 收集**真正的调用**（`pkg.Func` 形状），再断言禁用清单一个都没出现。

func checkNoSecrets() {
	fmt.Println("⑬ 自查：本程序不读用户目录 / 不出网 / 不真探端口（AST 判据）")
	// ⚠ 2026-10-07 布局变更（`DECISIONS` D72）：**Go 模块根搬进了 `src/`**，而验收程序的
	// cwd 是被测面本身 = 仓库根（`run_all_acceptance.sh` 钉死）⇒ 这里原来写死的
	// `acceptance/40/main.go` 在 D72 之后恒回 `no such file or directory`（⑬.0 常红）。
	// 两个候选都试：先新布局、再老布局 —— 这样在仓库根与 `src/` 里跑都能过。
	var calls map[string]int
	var err error
	var selfUsed string
	for _, candidate := range []string{"src/acceptance/40/main.go", "acceptance/40/main.go"} {
		calls, err = calledFunctions(candidate)
		if err == nil {
			selfUsed = candidate
			break
		}
	}
	if err != nil {
		check("⑬.0 解析自身源码", false, err.Error())
		return
	}
	fmt.Println("　　（解析的是 " + selfUsed + "）")
	forbidden := []string{"os.UserHomeDir", "net.Listen", "net.Dial", "exec.Command",
		"http.Get", "http.Post", "os.Getenv"}
	for _, name := range forbidden {
		_, present := calls[name]
		check("⑬.1 不调用 "+name, !present, "出现了 "+name)
	}
	check("⑬.2 只碰 os.MkdirTemp 造的临时目录（恰好 2 处：env / detect 各一）",
		calls["os.MkdirTemp"] == 2, fmt.Sprintf("os.MkdirTemp 出现 %d 次", calls["os.MkdirTemp"]))
}

// calledFunctions 收集一个 Go 文件里所有 `pkg.Func(...)` 形状的调用 → 次数。
func calledFunctions(path string) (map[string]int, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := selector.X.(*ast.Ident)
		if !ok {
			return true
		}
		out[ident.Name+"."+selector.Sel.Name]++
		return true
	})
	return out, nil
}

func main() {
	fmt.Println("== P3 第十块真机验收（acceptance/40）==")
	checkConstants()
	checkParsePort()
	checkNormalizeDir()
	checkDetectPort()
	checkProbe()
	checkRequirementsBlock()
	checkTemplatePort()
	checkIntent()
	checkEnvReq()
	checkAssembly()
	checkAgentStdio()
	checkStructure()
	checkNoSecrets()
	fmt.Printf("\n通过 %d / 失败 %d / WARN %d\n", passed, failed, warned)
	if failed > 0 {
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	fmt.Println("ACCEPT_RESULT=PASS")
}
