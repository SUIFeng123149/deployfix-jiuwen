// 命令：p220 —— P2 第二十块（`internal/tools`）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（生产原语接没接上、闸门在不在原语上）——
// 那部分只能在真机上验。这个程序做八件事：
//
//	① 生产装配真的接上了 **18** 个注入点（`System()` 自己以 `Require()` 收尾，缺一个会 panic）；
//	② 14 个工具的**名字 / 描述 / 参数 schema / 键序**与**已提交的金标**逐字一致
//	   （读 `testdata/golden/tools/expected.json`，与金标测试同源）；
//	③ 证据优先截断在真机上跑（金标里那条 marker 用例逐字节 + "显式标注省略字符数"不变量）；
//	④ 真实文件系统上的 `read_file` / `search` / `fs_patch`（**只碰临时目录**）：
//	   内容、分段读、unified diff 形状、写盘结果；
//	⑤ **执行类工具在闸门关着时零子进程**（落痕哨兵 `ExternalCalls()==0`），
//	   且措辞如实"未执行"；`http_probe` 同理（`NetworkCalls()==0`）；
//	⑥ 只走到"要不要判 T3"那一步：`rm -rf /` 的**分级**是 T3 + danger（不执行任何命令）；
//	⑦ 已提交的金标里**没有这台机器的** home / 用户名 / 主机名（掩码自查）；
//	⑧ 五个**已迁**工具（`verify_probe` / `env_plan` / `wait_service_ready` / `service_events` /
//	   `kb_search`）的到期账：缺参的如实回错、能给真结果的给真结果，**不许**回「尚未迁移」
//	   （那是它们还没迁时的形状）、**不许**静默成功。
//
// **全程零出网、零子进程、零用户目录**（只用 `os.MkdirTemp`，跑完 `RemoveAll`）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

var failures []string

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

const goldenDir = "src/testdata/golden/tools"

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenPath := filepath.Join(root, goldenDir, "expected.json")
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：acceptance/p220 认相对路径）:", err)
		os.Exit(1)
	}
	expected, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	bucket := pyjsonObj(pyjsonValue(expected, "cases"))
	if bucket == nil {
		fmt.Println("FAIL  金标里没有 cases")
		os.Exit(1)
	}

	// ① 生产装配
	// `tools.System(...)` 自己就以 `deps.Require()` 收尾（`internal/tools/system.go`）⇒
	// 缺一个注入点这里会**当场 panic 点名**；这条判据是那道装配的**个数锚**。
	// 期望值同步：`internal/tools.InjectionPointCount()` 已是 **18**（P2 第二十一块之后又加了
	// `GetKB` / `ProjectIssues` 两个知识库检索面），旧值 13 是**过期期望**（不是缺陷）。
	deps := tools.System(tools.SystemOptions{GateEnv: func(string) string { return "" }})
	check("1.1 生产装配接上 18 个注入点", tools.InjectionPointCount() == 18,
		fmt.Sprintf("注入点数 = %d", tools.InjectionPointCount()))

	sessionDir := mustTempDir("p220-session")
	projectDir := mustTempDir("p220-project")
	defer func() {
		_ = os.RemoveAll(sessionDir)
		_ = os.RemoveAll(projectDir)
	}()
	ctx := tools.NewToolContext(models.NewProjectProfile(projectDir), models.NewEnvFingerprint(),
		sessionDir)
	ctx.SessionID = "accept-p220"

	// ② 名字 / schema / 键序（与已提交金标同源）
	registry := tools.DefaultRegistry()
	namesRow := rowOf(bucket, "default_names")
	wantNames := strList(pyjsonObj(pyjsonValue(namesRow, "result")), "with_kb")
	gotNames := anyStrings(registry.Names())
	check("2.1 14 个工具名与金标逐字一致",
		pyjson.CanonicalString(gotNames) == pyjson.CanonicalString(wantNames),
		fmt.Sprintf("got=%v want=%v", gotNames, wantNames))
	schemasRow := rowOf(bucket, "default_schemas")
	wantResult := pyjsonObj(pyjsonValue(schemasRow, "result"))
	wantSchemas := pyjsonArr(wantResult, "schemas")
	wantOrder := pyjsonArr(wantResult, "order")
	gotSchemas := registry.Schemas()
	check("2.2 14 个 schema 与金标逐字节一致（CanonicalString）",
		pyjson.CanonicalString(anySlice(gotSchemas)) == pyjson.CanonicalString(anySlice(wantSchemas)),
		"schema 有差异")
	check("2.3 schema 键序与金标一致", pyjson.CanonicalString(gotOrderOf(gotSchemas)) ==
		pyjson.CanonicalString(wantOrder), "键序有差异")
	spec, _ := registry.Get("exec_command")
	params := pyjsonValue(spec.Parameters, "required")
	// v0.56.108 P0-①：`argv` 不再是 required（argv 与 command 二选一，
	// 严格按 schema 校验的 provider 会把「只给 command」的合法调用拒掉）。
	check("2.4 exec_command 的 required 只有 justification",
		pyjson.CanonicalString(params) == `["justification"]`, pyjson.CanonicalString(params))

	// ③ 证据优先截断（真机上跑金标里那条 marker 用例）
	tailRow := rowOf(bucket, "tail_marker_in_head")
	wantTail := pyjsonStr(pyjsonObj(pyjsonValue(tailRow, "result")), "text")
	markerText := strings.Repeat("a", 130) + "\n" + strings.Repeat("b", 60) + " error " +
		strings.Repeat("c", 200)
	gotTail := tools.Tail(markerText, 240)
	check("3.1 证据优先截断与金标逐字节一致", gotTail == wantTail, "截断文本有差异")
	check("3.2 截断显式标注省略字符数（不许静默丢内容）",
		strings.Contains(gotTail, "已定位报错标记（第 2 行）") &&
			strings.Contains(gotTail, "中间省 170 字符") &&
			strings.Contains(gotTail, "[... 中间省略 170 字符 ...]") &&
			strings.HasSuffix(gotTail, strings.Repeat("c", 96)),
		gotTail[:min(140, len(gotTail))])
	// 放大上限 → 报错标记所在的整行落进"标记前 120 字起的上下文"里（这才是"证据优先"的本意）。
	bigTail := tools.Tail(markerText, 400)
	check("3.3 上限够大时异常首行被保住（不只剩栈帧）",
		strings.Contains(bigTail, "error") && strings.Contains(bigTail, "b error c"),
		bigTail[:min(140, len(bigTail))])
	short := tools.Tail("hello", 3000)
	check("3.4 未超限时原样返回", short == "hello", short)

	// ④ 真实文件系统：read_file / search / fs_patch
	appFile := filepath.Join(projectDir, "app.conf")
	if err := os.WriteFile(appFile, []byte("port=8080\nhost=localhost\n"), 0o644); err != nil {
		fail("写测试文件", err)
	}
	read := tools.ReadFile(deps, args("path", "app.conf"), ctx)
	check("4.1 read_file 真读盘", read.OK && strings.Contains(read.Output, "port=8080"), read.Output)
	readOffset := tools.ReadFile(deps, args2("path", "app.conf", "offset", 2), ctx)
	check("4.2 read_file offset 分段", readOffset.OK && readOffset.Output == "host=localhost",
		readOffset.Output)
	readBig := tools.ReadFile(deps, args("path", "app.conf", "max_lines", 1), ctx)
	check("4.3 read_file 未显示尾部时给续读提示",
		strings.Contains(readBig.Output, "未显示尾部 1 行"), readBig.Output)

	search := tools.Search(deps, args("pattern", "localhost"), ctx)
	check("4.4 search 命中有行号与相对路径",
		search.OK && strings.Contains(search.Output, "app.conf:2: host=localhost"), search.Output)
	searchMiss := tools.Search(deps, args("pattern", "zzz-nope"), ctx)
	check("4.5 search 未命中如实回执", !searchMiss.OK &&
		strings.Contains(searchMiss.Output, "未匹配到"), searchMiss.Output)

	patch := tools.FsPatch(deps, args3("path", "app.conf", "old", "port=8080", "new", "port=9090"), ctx)
	check("4.6 fs_patch 的 unified diff 形状",
		patch.OK && strings.Contains(patch.Output, "--- a/app.conf") &&
			strings.Contains(patch.Output, "+++ b/app.conf") &&
			strings.Contains(patch.Output, "@@ -1,2 +1,2 @@") &&
			strings.Contains(patch.Output, "-port=8080") &&
			strings.Contains(patch.Output, "+port=9090"), patch.Output)
	written, _ := os.ReadFile(appFile)
	check("4.7 fs_patch 真的写回（替换片段而不是整文件）",
		string(written) == "port=9090\nhost=localhost\n", string(written))
	patchCreate := tools.FsPatch(deps, args3("path", "new.txt", "old", "", "new", "hi\n"), ctx)
	check("4.8 新建文件的 diff 从 @@ -0,0 +1 @@ 开始",
		patchCreate.OK && strings.Contains(patchCreate.Output, "@@ -0,0 +1 @@") &&
			strings.Contains(patchCreate.Output, "+hi"), patchCreate.Output)
	unique := tools.FsPatch(deps, args3("path", "new.txt", "old", "", "new", "x"), ctx)
	check("4.9 old 为空时不做唯一性检查（创建路径）", unique.OK, unique.Output)

	// ⑤ 闸门关着：零子进程 / 零出网
	tools.ResetSentinels()
	execResult := tools.ExecCommand(deps, args2("argv", []any{"docker", "compose", "up", "-d"},
		"justification", "验收"), ctx)
	check("5.1 闸门关着时 exec_command 如实说未执行",
		!execResult.OK && strings.Contains(execResult.Output, "命令未执行（闸门未开："+
			tools.EnvAllowSubprocess+"=1）"), execResult.Output)
	check("5.2 闸门关着时落痕哨兵恒 0（子进程）", tools.ExternalCalls() == 0,
		fmt.Sprintf("ExternalCalls=%d", tools.ExternalCalls()))
	logsResult := tools.LogsFetch(deps, args("source", "docker"), ctx)
	check("5.3 闸门关着时 logs_fetch 不起 docker", !logsResult.OK, logsResult.Output)
	check("5.4 logs_fetch 之后哨兵仍为 0", tools.ExternalCalls() == 0,
		fmt.Sprintf("ExternalCalls=%d", tools.ExternalCalls()))
	probe := tools.HTTPProbe(deps, args("url", "http://127.0.0.1:1/none"), ctx)
	check("5.5 出网闸门关着时 http_probe 如实说未发起",
		!probe.OK && strings.Contains(probe.Output, "HTTP 探测未发起（闸门未开："+
			tools.EnvAllowNetwork+"=1）"), probe.Output)
	check("5.6 落痕哨兵恒 0（出网）", tools.NetworkCalls() == 0,
		fmt.Sprintf("NetworkCalls=%d", tools.NetworkCalls()))

	// ⑥ 只走到"要不要判 T3"那一步（**不执行任何命令**）
	analysis, analyzeErr := sandbox.AnalyzeCommand(
		sandbox.AnalyzerDeps{Platform: func() string { return "linux" }},
		[]string{"rm", "-rf", "/"}, &projectDir)
	check("6.1 rm -rf / 判成 T3 + danger",
		analyzeErr == nil && analysis.Tier == 3 && analysis.Danger,
		fmt.Sprintf("tier=%v danger=%v err=%v", tierOf(analysis), dangerOf(analysis), analyzeErr))
	decision := sandbox.DecideApproval(analysis, map[string]any{"tier3": "auto"}, nil, true, nil)
	check("6.2 T3 在 tier3=auto 下也不自动放行", decision.Action != "auto", decision.Action)
	sudoAnalysis, _ := sandbox.AnalyzeCommand(
		sandbox.AnalyzerDeps{Platform: func() string { return "linux" }},
		[]string{"sudo", "rm", "-rf", "/"}, &projectDir)
	sudoDecision := sandbox.DecideApproval(sudoAnalysis, map[string]any{"tier3": "auto"}, nil, true, nil)
	check("6.3 sudo 一律 deny", sudoDecision.Action == "deny", sudoDecision.Action)
	t3Result := tools.ExecCommand(deps, args2("argv", []any{"rm", "-rf", "/"},
		"justification", "验收"), ctx)
	check("6.4 闸门关着时 T3 也一步都不执行（措辞如实：策略先拒，或闸门未开）",
		!t3Result.OK && (strings.Contains(t3Result.Output, "命令被策略拒绝: T3 危险命令") ||
			strings.Contains(t3Result.Output, "闸门未开")), t3Result.Output)
	check("6.5 分级判定不落痕（哨兵仍 0）", tools.ExternalCalls() == 0,
		fmt.Sprintf("ExternalCalls=%d", tools.ExternalCalls()))

	// ⑦ 掩码自查：已提交的金标里不许有这台机器的 home / 用户名 / 主机名
	live := liveSensitive()
	leaked := []string{}
	for _, needle := range live {
		if len([]rune(needle)) >= 4 && strings.Contains(string(raw), needle) {
			leaked = append(leaked, fmt.Sprintf("<%d 字符>", len([]rune(needle))))
		}
	}
	check("7.1 已提交金标里没有这台机器的敏感值", len(leaked) == 0, strings.Join(leaked, "、"))
	check("7.2 掩码占位符真的出现过（掩码被验证过）", strings.Contains(string(raw), "<HOME>"),
		"金标里没有 <HOME>")

	// ⑧ 五个工具的**到期账**（旧判据的名字叫"五个未迁移工具"——现在它们都迁完了）。
	//
	// 旧判据（**过期**）：`verify_probe` / `env_plan` / `wait_service_ready` / `service_events` /
	// `kb_search` 必须回「**尚未迁移**」并点名工具。事实：`internal/tools` 的"未迁移回执"机制
	// （`NotMigratedOutput`）现在**一个工具都不用了**（全树只剩机制本身与它自己的单测），
	// 五个工具都走真实现。期望值按**今天的真相**同步（下面这张表是**一手实测**出来的：
	// `ok` 与回执文案都是本程序打印出来的），判据强度**没降**：
	//
	//	① 不许回「尚未迁移」（那是过期登记的形状，出现即红）；
	//	② 不许**静默成功**（回执为空 / 只有占位即红）；
	//	③ 三条缺参工具必须 `ok=false` 并说清**缺什么 / 哪种形态不支持**（不是成功、不是崩）；
	//	④ 能给真结果的 `env_plan` 必须 `ok=true` 且带**实质内容**；`verify_probe` 在"无观测
	//	   目标"时**必须 `ok=false`** —— 那不是失败得太严格，而是它的正确契约：金标
	//	   `vs_no_targets` / `vs_no_targets_field` 冻的就是 `ok:false` + 那句「未检测任何服务
	//	   可访问」。它要守的是"**没验过就别说验过了**"，所以还要求它给下一步（"三条路"）。
	//	   （v0.56.128 订正：这张表原先把 `verify_probe` 写成 `ok=true`，与金标相反 ⇒ 8.1 恒红。）
	rows := []struct {
		name     string
		wantOK   bool
		wantText string
	}{
		// 一条**给真结果**（真去看这个项目）+ 一条**没目标就如实说没验**（ok=false 是契约）。
		{"verify_probe", false, "script 部署方式：无 compose 服务模型"},
		{"env_plan", true, "部署方式: unknown"},
		// 三条**缺参如实回错**。
		{"wait_service_ready", false, "需要 port（服务型）或 app（k8s）"},
		{"service_events", false, "当前支持 k8s/helm 形态"},
		{"kb_search", false, "query 不能为空"},
	}
	problems := []string{}
	for _, row := range rows {
		result := registry.Execute(deps, row.name, pyjson.NewObjectFrom(), ctx)
		if result.OK != row.wantOK {
			problems = append(problems, fmt.Sprintf("%s（ok=%v，期望 %v）", row.name, result.OK, row.wantOK))
		}
		if strings.TrimSpace(result.Output) == "" {
			problems = append(problems, row.name+"（回执是空的 = 静默）")
		}
		if strings.Contains(result.Output, "尚未迁移") {
			problems = append(problems, row.name+"（还回着「尚未迁移」的旧回执）")
		}
		if !strings.Contains(result.Output, row.wantText) {
			problems = append(problems, fmt.Sprintf("%s（回执里没有 %q：%q）",
				row.name, row.wantText, result.Output))
		}
		if row.name == "verify_probe" {
			// 三件事必须同时成立：如实说没探到、给出路、不冒充成功（ok 已在上面按契约比对）。
			if !strings.Contains(result.Output, "未检测任何服务可访问") {
				problems = append(problems, "verify_probe（回执里没有如实标注「未检测任何服务可访问」）")
			}
			if !strings.Contains(result.Output, "下一步") {
				problems = append(problems, "verify_probe（只报没验过、没给出路）")
			}
		}
	}
	check("8.1 五个已迁工具：三条缺参如实回错 / 无目标如实说没验 / 一条给真结果（不静默成功、不回「未迁移」）",
		len(problems) == 0, strings.Join(problems, "；"))
	envInfo := registry.Execute(deps, "env_info", pyjson.NewObjectFrom(), ctx)
	check("8.2 已迁的 env_info 给真结果（真机指纹）",
		envInfo.OK && strings.Contains(envInfo.Output, "OS: "), envInfo.Output)
	unknown := registry.Execute(deps, "nope", pyjson.NewObjectFrom(), ctx)
	check("8.3 未知工具 → ok=false + 可用清单", !unknown.OK &&
		strings.Contains(unknown.Output, "未知工具: nope（可用: "), unknown.Output)

	// ⑨ 金标里那条"允许差异"清单必须每条有理由
	allowedRaw, allowedErr := os.ReadFile(filepath.Join(root, goldenDir, "allowed_differences.json"))
	if allowedErr == nil {
		var allowed map[string]struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(allowedRaw, &allowed)
		ok := true
		for id, item := range allowed {
			if strings.TrimSpace(item.Reason) == "" {
				ok = false
				fmt.Printf("      允许差异 %s 没写理由\n", id)
			}
		}
		check("9.1 允许差异清单每条都有理由", ok, "见上面逐条")
	} else {
		check("9.1 允许差异清单存在", false, allowedErr.Error())
	}

	if len(failures) > 0 {
		fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
		os.Exit(1)
	}
	fmt.Println("ACCEPT_RESULT=PASS")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func mustTempDir(prefix string) string {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		fmt.Println("FAIL  建临时目录:", err)
		os.Exit(1)
	}
	return dir
}

func fail(name string, err error) {
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %v\n", name, err)
}

func rowOf(bucket *pyjson.Object, id string) *pyjson.Object {
	return pyjsonObj(pyjsonValue(bucket, id))
}

func pyjsonValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func pyjsonObj(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

func pyjsonArr(obj *pyjson.Object, key string) []any {
	if obj == nil {
		return nil
	}
	if items, ok := pyjsonValue(obj, key).([]any); ok {
		return items
	}
	return nil
}

func pyjsonStr(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	text, _ := pyjsonValue(obj, key).(string)
	return text
}

func strList(obj *pyjson.Object, key string) []any {
	return pyjsonArr(obj, key)
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func anySlice(items []any) []any { return items }

func gotOrderOf(schemas []any) []any {
	out := []any{}
	for _, item := range schemas {
		schema := pyjsonObj(item)
		function := pyjsonObj(pyjsonValue(schema, "function"))
		out = append(out, []any{fieldNames(schema), fieldNames(function)})
	}
	return out
}

func fieldNames(obj *pyjson.Object) []any {
	out := []any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// args 用**扁平**的键值对建参数表（`args("path","x")`）；值可以是字符串或 []any。
func args(pairs ...any) *pyjson.Object { return buildArgs(pairs) }

func args2(pairs ...any) *pyjson.Object { return buildArgs(pairs) }

func args3(pairs ...any) *pyjson.Object { return buildArgs(pairs) }

func buildArgs(pairs []any) *pyjson.Object {
	out := pyjson.NewObjectFrom()
	for index := 0; index+1 < len(pairs); index += 2 {
		key, _ := pairs[index].(string)
		out.Set(key, pairs[index+1])
	}
	return out
}

func tierOf(analysis *sandbox.CommandAnalysis) int {
	if analysis == nil {
		return -1
	}
	return analysis.Tier
}

func dangerOf(analysis *sandbox.CommandAnalysis) bool {
	if analysis == nil {
		return false
	}
	return analysis.Danger
}

func min(left int, right int) int {
	if left < right {
		return left
	}
	return right
}

func liveSensitive() []string {
	out := []string{"/tmp", "/var/tmp"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, home)
	}
	if user := os.Getenv("USER"); user != "" {
		out = append(out, user)
	}
	if user := os.Getenv("USERNAME"); user != "" {
		out = append(out, user)
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		out = append(out, host)
	}
	return out
}
