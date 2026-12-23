package web_test

// W3（会话收尾的登记回填）的**真原语、真 IO**判据 —— P3 第十三块。
//
// 这一条**一个假件都不用**：生产装配（`web.Build`）的 `BackfillDeps` + 真 `deployed.Register`
// + 真 `procs.json` 读取 + 真 `intake.FactsOf` + 真 `reuse.env_patches_from_scripts`（真读盘上的
// 启动脚本）+ 真 `registry.Deployed.Load`。判据是**文件系统上的事实**：
//
//	<临时 home>/deployed.json 里真的出现了那条登记，且七格事实全对；
//	老版本留下的"工程目录 = 仓库地址"假登记真的没了。
//
// 为什么必须真写一次盘：金标域 `backfill` 冻的是**判据**（交给 `register` 的那份 kwargs），
// 而"这份 kwargs 真的落进 `deployed.json` 的哪一格"只有真 IO 看得见 —— 装配断一格
// （例如 `Register` 接错了包、`Save` 写到别的 home）时金标照样全绿。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/web"
)

func TestBackfillWritesRealDeployedJSON(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home

	// ① 工程目录：真的存在，且带一个项目自带的启动脚本（`find_run_script` 要找到它）。
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "start.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("写启动脚本失败：%v", err)
	}

	// ② 预置一条老版本的**假登记**：`root` 是仓库地址、`source` 也是它 —— 回填该顺手清掉它。
	//    （判据在**文件**上：回填之后 `deployed.json` 里不许再有这一行。）
	fake := registry.NewItem(registry.Deployed)
	fake.Set("id", "dfake000001")
	fake.Set("name", "old-fake")
	fake.Set("form", "compose")
	fake.Set("root", "https://github.com/x/y.git")
	fake.Set("source", "https://github.com/x/y.git")
	fake.Set("deployed_at", "2026-01-01T00:00:00Z")
	if err := registry.Deployed.Save(home, []*registry.Item{fake}, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("预置假登记失败：%v", err)
	}

	// ③ 项目事实：本机形态 + 一个健康目标端口。
	port := 8080
	profile := &models.ProjectProfile{
		Root: root, Stack: "node", DeployMethod: "local",
		HealthTargets: []models.HealthTarget{{Port: &port, Origin: "ports"}},
	}
	input := web.BackfillInput{
		Project: profile, Profile: profile,
		State: "HARVEST", Summary: strings.Repeat("结", 500),
		SessionID: "sbackfill01", Location: "https://github.com/x/y.git",
	}
	options, err := web.BackfillDeployed(system.Backfill, input)
	if err != nil {
		t.Fatalf("回填报错：%v", err)
	}

	// ④ kwargs 那一层（金标域冻的就是它）。
	if options.Form != "local" || options.Port != port || options.URL != "http://localhost:8080" {
		t.Errorf("形态/端口/URL 不对：%+v", options)
	}
	if options.Entry != filepath.Join(root, "start.sh") {
		t.Errorf("本地形态的 entry 应当是项目自带的启动脚本，实际 %q", options.Entry)
	}
	// `last_message` 截断到 400 个**字符**（不是字节 —— 中文一个字三个字节）。
	if len([]rune(options.LastMessage)) != 400 {
		t.Errorf("last_message 应当截到 400 字符，实际 %d", len([]rune(options.LastMessage)))
	}
	if options.LastResult != "ok" || options.SessionID != "sbackfill01" ||
		options.LogHint != "~/.deployfix/sessions/sbackfill01/logs" {
		t.Errorf("结论/会话/日志提示不对：%+v", options)
	}
	if options.StartCwd != root || len(options.StartCmds) != 0 {
		t.Errorf("没有登记进程时 start_cwd=root、start_cmds 空，实际 %+v / %v",
			options.StartCwd, options.StartCmds)
	}

	// ⑤ **落点**：`<home>/deployed.json` 里真的出现了那条登记，且七格事实全对。
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("登记表应当只剩 1 条（假登记被清掉 + 真登记新增），实际 %d 条", len(rows))
	}
	row := rows[0]
	if row.Str("root") != root {
		t.Errorf("登记表的 root 应当是工程目录 %q，实际 %q", root, row.Str("root"))
	}
	if row.Str("source") != "https://github.com/x/y.git" {
		t.Errorf("source 应当是仓库地址（用户填的部署地址），实际 %q", row.Str("source"))
	}
	if row.Str("form") != "local" || row.Str("last_result") != "ok" ||
		row.Str("session_id") != "sbackfill01" {
		t.Errorf("落盘的形态/结论/会话号不对：%v", row.Dump())
	}
	if row.Int("port") != port || len(row.List("ports")) != 1 {
		t.Errorf("落盘的端口不对：%v", row.Dump())
	}
	if row.Str("entry") != filepath.Join(root, "start.sh") {
		t.Errorf("落盘的 entry 不对：%q", row.Str("entry"))
	}
	if row.Str("log_hint") != "~/.deployfix/sessions/sbackfill01/logs" {
		t.Errorf("落盘的 log_hint 不对：%q", row.Str("log_hint"))
	}
	if row.Str("id") == "" || row.Str("deployed_at") == "" {
		t.Errorf("落盘的行缺 id/deployed_at：%v", row.Dump())
	}
	// 假登记真的没了（**文件里**没有那一行，不是"内存里没有"）。
	raw, err := os.ReadFile(filepath.Join(home, "deployed.json"))
	if err != nil {
		t.Fatalf("读 deployed.json 失败：%v", err)
	}
	if strings.Contains(string(raw), "dfake000001") {
		t.Errorf("老版本的假登记还在 deployed.json 里：%s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Errorf("deployed.json 必须是合法 JSON：%v", err)
	}
}

// TestBackfillRecordsPartialWhenDeliveryIncomplete v0.56.99（P0-③）：终态是 `HARVEST`
// 但**交付对账没到齐** ⇒ `last_result` 必须记 `"partial"`，不许记 `"ok"`。
//
// 现场事故：模块从 `verify_probe` 过了（终态 HARVEST）⇒ 记 `ok`；可同一个会话的观察者看见
// 一个交付单元（前端仓）**从未进过部署范围**，于是同一行卡片上写着
// 「上次结果 ok · ⚠ 未完成：…」—— 用户读到的第一格是"成功"。证据同一行两格自相矛盾。
//
// 三档口径（`backfill.go` 文件头）：
//
//	HARVEST 且到齐 → `ok`；HARVEST 但没到齐 → `partial`；其余终态 → `failed`。
//
// 反证：把 `backfill.go` 里那一句 `if input.Incomplete { lastResult = "partial" }` 删掉
// ⇒ 本文件必红（这是**文件上**的判据，不是 kwargs 那一层的）。
func TestBackfillRecordsPartialWhenDeliveryIncomplete(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home
	root := t.TempDir()
	profile := &models.ProjectProfile{Root: root, Stack: "node", DeployMethod: "local"}
	incompleteSummary := "⚠ 未完成：本次探测到 1 个交付单元从未进入部署范围（前端）\n\n后端已就绪"

	options, err := web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST",
		Summary: incompleteSummary, SessionID: "spartial001", Location: root,
		Incomplete: true,
	})
	if err != nil {
		t.Fatalf("回填报错：%v", err)
	}
	if options.LastResult != "partial" {
		t.Fatalf("终态 HARVEST 但交付没到齐 ⇒ kwargs 里必须是 partial，实际 %q", options.LastResult)
	}

	rows, err := registry.Deployed.Load(home)
	if err != nil || len(rows) != 1 {
		t.Fatalf("登记表读回失败：%v（%d 条）", err, len(rows))
	}
	if got := rows[0].Str("last_result"); got != "partial" {
		t.Errorf("落盘的 last_result 必须是 partial，实际 %q", got)
	}
	// 警示文本要留在 `last_message` 的**开头**（`report.summary[:400]` 截的是尾巴）。
	if got := rows[0].Str("last_message"); !strings.HasPrefix(got, "⚠ 未完成") {
		t.Errorf("警示必须在 last_message 开头（否则被 400 字符截掉）：%q", got)
	}

	// 判别性：同一个终态、同一份摘要，**没有** `Incomplete` 时回到 `ok`
	// （说明这一格确实由对账结论决定，不是被摘要文本糊出来的）。
	if err := registry.Deployed.Save(home, nil, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("清登记表失败：%v", err)
	}
	options, err = web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST",
		Summary: incompleteSummary, SessionID: "spartial002", Location: root,
	})
	if err != nil {
		t.Fatalf("第二次回填报错：%v", err)
	}
	if options.LastResult != "ok" {
		t.Errorf("交付到齐时仍然记 ok，实际 %q", options.LastResult)
	}
}

// TestBackfillLandsImagesIntoDeployedJSON —— v0.56.70（用户第 2 条）：
// 编排声明层认出来的镜像必须**真的落进** `deployed.json` 的 `images` 那一格。
//
// 为什么单独立一条：卡片上「镜像」有数、而「我的项目」详情卡照旧空，是这一批最容易漏的一半
// （`BackfillInput.Images` 传了但没接进 `deployed.RegisterOptions` 也照样能编译）。
// 反证：把 `backfill.go` 里的 `Images: input.Images,` 删掉 ⇒ 本文件必红。
func TestBackfillLandsImagesIntoDeployedJSON(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home
	root := t.TempDir()
	profile := &models.ProjectProfile{Root: root, Stack: "unknown", DeployMethod: "compose"}
	options, err := web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST", Summary: "ok",
		SessionID: "simages00001", Location: root,
		Images: []string{"redis:7-alpine", "nginx:1.27-alpine"},
	})
	if err != nil {
		t.Fatalf("回填报错：%v", err)
	}
	if len(options.Images) != 2 {
		t.Errorf("kwargs 里应当带 2 个镜像，实际 %#v", options.Images)
	}
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("登记表应当 1 条，实际 %d 条", len(rows))
	}
	images := rows[0].List("images")
	if len(images) != 2 || images[0] != "redis:7-alpine" || images[1] != "nginx:1.27-alpine" {
		t.Errorf("落盘的 images 不对：%v", rows[0].Dump())
	}
	// 判别性：**不给**镜像时那一格是空的（说明这一格确实由入参决定，不是默认值糊的）。
	if err := registry.Deployed.Save(home, nil, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("清登记表失败：%v", err)
	}
	if _, err := web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST", Summary: "ok",
		SessionID: "simages00002", Location: root,
	}); err != nil {
		t.Fatalf("第二次回填报错：%v", err)
	}
	rows, err = registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 || len(rows[0].List("images")) != 0 {
		t.Errorf("没有镜像时那一格应当空：%v", rows[0].Dump())
	}
}

// TestBackfillWritesEnvPatchesFromRealScripts：环境补丁那一路要**真读盘上的脚本**。
//
// 判据：项目里的 `start.sh` 写死 `export JAVA_HOME=/opt/jdk21` → 回填之后
// `deployed.json` 那一行的 `env_patches` 里真的有这条（v0.56.49 的"环境经验沉淀"）。
func TestBackfillWritesEnvPatchesFromRealScripts(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home
	root := t.TempDir()
	script := "#!/bin/sh\nexport JAVA_HOME=/opt/jdk21\nexport NODE_OPTIONS=--openssl-legacy-provider\n"
	if err := os.WriteFile(filepath.Join(root, "start.sh"), []byte(script), 0o644); err != nil {
		t.Fatalf("写启动脚本失败：%v", err)
	}
	profile := &models.ProjectProfile{Root: root, Stack: "node", DeployMethod: "local"}
	if _, err := web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST",
		Summary: "ok", SessionID: "spatches01",
	}); err != nil {
		t.Fatalf("回填报错：%v", err)
	}
	rows, err := registry.Deployed.Load(home)
	if err != nil || len(rows) != 1 {
		t.Fatalf("登记表读回失败：%v（%d 条）", err, len(rows))
	}
	patches := rows[0].List("env_patches")
	if len(patches) != 2 {
		t.Fatalf("env_patches 应当有 2 条（脚本里两条 export），实际 %v", patches)
	}
	text := pyjson.CanonicalString(rows[0].Dump())
	for _, needle := range []string{"JAVA_HOME", "/opt/jdk21", "NODE_OPTIONS", "start.sh"} {
		if !strings.Contains(text, needle) {
			t.Errorf("env_patches 里少了 %q：%s", needle, text)
		}
	}
}

// TestBackfillAssemblyIsComplete：生产装配的**10 个注入点逐项非 nil**（`Commands` 除外 ——
// 它 nil 是一个事实：按会话注入）。
//
// 判别性那一段：拿一个**空壳** `BackfillDeps{}` 走同一格 → `Require()` 当场点名 panic
// （不是静默少一格事实）；点名清单里必须出现 `Register` 与 `FactsOf`。
func TestBackfillAssemblyIsComplete(t *testing.T) {
	system := buildTestSystem(t, nil)
	deps := system.Backfill
	checks := []struct {
		name  string
		value any
	}{
		{"Register", deps.Register}, {"ForRoot", deps.ForRoot}, {"FactsOf", deps.FactsOf},
		{"FindRunScript", deps.FindRunScript},
		{"EnvPatchesFromScripts", deps.EnvPatchesFromScripts},
		{"EnvPatchesFromCommands", deps.EnvPatchesFromCommands},
		{"MergeEnvPatches", deps.MergeEnvPatches},
		{"LoadRows", deps.LoadRows}, {"Remove", deps.Remove}, {"LooksLikeURL", deps.LooksLikeURL},
	}
	if len(checks) != web.BackfillInjectionPointCount {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), web.BackfillInjectionPointCount)
	}
	for _, check := range checks {
		// 真判据：`check.value == nil` 是**恒假**的（值装箱进 `any` 之后类型非空，
		// §10.4 第 69 条 / go-lessons 第 69/80/182 条）—— 这一格此前从来没真判过。
		// 计数对账（上一格）保持**相等**语义不变，判据强度只升不降。
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
	if deps.Commands != nil {
		t.Error("生产装配**不该**预填 Commands：它按会话注入（`run.go` 的 `backfillSafely`）")
	}

	// 逐项 drop → Require 必须点名那一个。
	drops := []struct {
		name string
		drop func(d *web.BackfillDeps)
	}{
		{"Register", func(d *web.BackfillDeps) { d.Register = nil }},
		{"ForRoot", func(d *web.BackfillDeps) { d.ForRoot = nil }},
		{"FactsOf", func(d *web.BackfillDeps) { d.FactsOf = nil }},
		{"FindRunScript", func(d *web.BackfillDeps) { d.FindRunScript = nil }},
		{"EnvPatchesFromScripts", func(d *web.BackfillDeps) { d.EnvPatchesFromScripts = nil }},
		{"EnvPatchesFromCommands", func(d *web.BackfillDeps) { d.EnvPatchesFromCommands = nil }},
		{"MergeEnvPatches", func(d *web.BackfillDeps) { d.MergeEnvPatches = nil }},
		{"LoadRows", func(d *web.BackfillDeps) { d.LoadRows = nil }},
		{"Remove", func(d *web.BackfillDeps) { d.Remove = nil }},
		{"LooksLikeURL", func(d *web.BackfillDeps) { d.LooksLikeURL = nil }},
	}
	if len(drops) != web.BackfillInjectionPointCount {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), web.BackfillInjectionPointCount)
	}
	for _, drop := range drops {
		func() {
			broken := deps
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}

	// **判别性**：空壳走业务入口 → 当场 panic（不是"静默少一格事实"）。
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("空壳 BackfillDeps 走 BackfillDeployed 应当 panic")
		}
		message := strings.Contains(toString(recovered), "Register") &&
			strings.Contains(toString(recovered), "FactsOf")
		if !message {
			t.Errorf("空壳的 panic 应当点名 Register 与 FactsOf：%v", recovered)
		}
	}()
	_, _ = web.BackfillDeployed(web.BackfillDeps{}, web.BackfillInput{
		Profile: &models.ProjectProfile{Root: "/x"}})
}

// TestBackfillDispatchesCommandsToAttachedComponent —— v0.56.96（在册缺陷④）：
// 回填要**按 `cwd` 把启动命令分派回接入的组件行**，且分派是**挪**不是抄。
//
// 用户 m14867 的场景：先部署后端仓库，再接入一个前端仓库。两仓在「我的项目」里是两条
// 登记行，但 `procs.json` 里两个进程的 `root` 恒为主项目根
// （`internal/tools/exec.go` 的 `backgroundStart` 写死 `ctx.Project.Root`），
// **只有 `cwd` 记得各自的真实工作目录**。
//
// 这一条**一个假件都不用**（判据必须落在文件上）：
//
//	① 组件行真的从"已接入，等待部署"变成有 `start_cmds` / `start_cwd` / 端口 / 访问地址；
//	② `source`（接入时记的**仓库地址**）没被回填的 `input.Location` 覆盖掉；
//	③ **主根那一行真的把前端命令摘掉了** —— 不摘的话卡片「一键启动」按依赖序逐行 start
//	   会把前端起两遍（第二个 dev server 端口冲突，用户看到的是"前端没起来"）。
//
// ③ 是这一条与 `TestBackfillWritesRealDeployedJSON` 的关键区别：那条没有组件，
// 主根那行的 `start_cmds` 照旧收全。
func TestBackfillDispatchesCommandsToAttachedComponent(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home

	// ① 布局照抄 `attach.go` 的 `componentRoot`：接入的仓库是主项目根的**同级目录**。
	parent := t.TempDir()
	root := filepath.Join(parent, "back")
	front := filepath.Join(parent, "front")
	for _, dir := range []string{root, front} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("建目录 %s 失败：%v", dir, err)
		}
	}

	// ② 先像 `registerAttachedComponent` 那样把组件行建出来：`source` = 仓库地址、
	//    `last_result` 留空、`last_message` = "已接入，等待部署"。
	//    （回填的合并路径对空 `Source` 不写 ⇒ 这一格必须活下来。）
	if _, err := deployed.Register(deployed.RegisterSystem(home), deployed.RegisterOptions{
		Root: front, Form: "local", Source: "https://github.com/x/front.git",
		SessionID: sessionID, LastMessage: "已接入，等待部署",
	}); err != nil {
		t.Fatalf("预置组件行失败：%v", err)
	}

	// ③ `procs.json`：两个进程的 `root` 都是主根（活着的真 pid，免得被 `ForRoot(_, true)`
	//    顺手 Forget 掉），只有 `cwd` 不同 —— 这正是现场的形态。
	pid := os.Getpid()
	if err := registry.Procs.Save(home, []*registry.Item{
		dispatchProcRow(pid, root, front, []string{"npm", "run", "dev"}, 5173),
		dispatchProcRow(pid, root, root, []string{"java", "-jar", "app.jar"}, 8080),
	}, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写 procs.json 失败：%v", err)
	}

	port := 8080
	profile := &models.ProjectProfile{
		Root: root, Stack: "node", DeployMethod: "local",
		HealthTargets: []models.HealthTarget{{Port: &port, Origin: "ports"}},
	}
	options, err := web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST",
		Summary: "前后端都起来了", SessionID: sessionID,
		Location: "/local/dir", // 与组件那格的 `source` 明显不同，用来抓"被覆盖"
		Components: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("role", "前端"), pyjson.F("root", front))},
	})
	if err != nil {
		t.Fatalf("回填报错：%v", err)
	}

	// ④ kwargs 那一层：主根那行只拿主根的命令，前端那条已经挪走了。
	if text := dispatchCommandsText(options.StartCmds); len(text) != 1 ||
		text[0] != "java -jar app.jar" {
		t.Errorf("主根那行的 start_cmds 应当只剩主根的命令，实际 %v", text)
	}
	if options.StartCwd != root {
		t.Errorf("主根那行的 start_cwd 应当还是主根 %q，实际 %q", root, options.StartCwd)
	}
	if options.Port != 8080 || len(options.Ports) != 1 || options.Ports[0] != 8080 {
		t.Errorf("主根那行的端口不该把前端的 5173 收进来，实际 port=%d ports=%v",
			options.Port, options.Ports)
	}

	// ⑤ 落点：`deployed.json` 里**两条行各自的七格事实**。
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("登记表应当有 2 条（主根 + 组件），实际 %d 条", len(rows))
	}
	mainRow, componentRow := rowByRoot(rows, root), rowByRoot(rows, front)
	if mainRow == nil || componentRow == nil {
		t.Fatalf("登记表里少了主根或组件那一行：%v", dispatchRowsText(rows))
	}

	// ⑤a 组件行：从"已接入，等待部署"变成一条真能一键启动的登记。
	if text := dispatchCommandsText(componentRow.StrLists("start_cmds")); len(text) != 1 ||
		text[0] != "npm run dev" {
		t.Errorf("组件行的 start_cmds 应当是跑在它目录下的那条命令，实际 %v", text)
	}
	if first := dispatchCommandsText([][]string{componentRow.StrList("start_cmd")}); len(first) != 1 ||
		first[0] != "npm run dev" {
		t.Errorf("组件行的 start_cmd 应当等于 start_cmds[0]，实际 %v", first)
	}
	if componentRow.Str("start_cwd") != front {
		t.Errorf("组件行的 start_cwd 应当是 %q，实际 %q", front, componentRow.Str("start_cwd"))
	}
	if componentRow.Int("port") != 5173 || componentRow.Str("url") != "http://localhost:5173" {
		t.Errorf("组件行该有自己的端口与访问地址，实际 port=%d url=%q",
			componentRow.Int("port"), componentRow.Str("url"))
	}
	if componentRow.Str("last_result") != "ok" || componentRow.Str("last_message") != "前后端都起来了" {
		t.Errorf("组件行该跟上这次会话的结论，实际 %q / %q",
			componentRow.Str("last_result"), componentRow.Str("last_message"))
	}
	// ⑤b **反证**：`source` 是接入时记的仓库地址，不许被 `input.Location` 覆盖
	//     （覆盖了，"我的项目"里这条组件的来源就变成主项目那个地址了）。
	if componentRow.Str("source") != "https://github.com/x/front.git" {
		t.Errorf("组件行的 source 该保住接入时记的仓库地址，实际 %q（被 input.Location 覆盖了？）",
			componentRow.Str("source"))
	}

	// ⑤c 主根那行：**前端那条命令真的不在里面**，端口也没被前端污染。
	if text := dispatchCommandsText(mainRow.StrLists("start_cmds")); len(text) != 1 ||
		text[0] != "java -jar app.jar" {
		t.Errorf("主根那行的 start_cmds 必须只留主根的命令（摘掉组件进程），实际 %v", text)
	}
	if mainRow.Str("start_cwd") != root {
		t.Errorf("主根那行的 start_cwd 应当是 %q，实际 %q", root, mainRow.Str("start_cwd"))
	}
	for _, value := range mainRow.List("ports") {
		if number, _ := registry.AsInt(value); number == 5173 {
			t.Errorf("主根那行的 ports 不该有前端的 5173：%v", mainRow.List("ports"))
		}
	}
}

func toString(value any) string {
	if err, ok := value.(error); ok {
		return err.Error()
	}
	text, _ := value.(string)
	return text
}

// TestBackfillEntryPortFallsBackToObservedAccessPoints —— v0.56.107（在册缺陷③）。
//
// 真机现场（LabSystem，会话 `s207ad403dd`）：`D:\LabSystem\docker-compose.yml` 里**只有**
// `mysql(127.0.0.1:3307:3306)` 与 `redis(6379)` —— 前端 80 与后端 8080 都是宿主进程、
// 根本不在 compose 里。于是健康目标只有基础设施，`intake.EntryPortFor` 宁可不动
// ⇒ 登记表的 `port` / `url` 记成 MySQL 的宿主端口（`http://localhost:3307`），
// 而那一格是「我的项目」卡片上的**访问地址**。
//
// 判据三层（缺一层就抓不住"改了但没接上"）：
//  1. kwargs 那一层（`options.Port` / `options.URL`）；
//  2. **落盘**那一层（`deployed.json` 的 `port` / `url` / `ports`）；
//  3. 判别性：**不给访问点**时原样保留 3307（老口径零行为变化），
//     且"健康目标里有业务服务"时入口端口仍由 `EntryPortFor` 定、访问点不许翻案。
func TestBackfillEntryPortFallsBackToObservedAccessPoints(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home
	root := t.TempDir()

	mysql, redis := 3307, 6379
	mysqlService, redisService := "mysql", "redis"
	profile := &models.ProjectProfile{
		Root: root, Stack: "unknown", DeployMethod: "compose",
		HealthTargets: []models.HealthTarget{
			{Port: &mysql, ComposeService: &mysqlService},
			{Port: &redis, ComposeService: &redisService},
		},
	}
	// 采集器里那一份（真机侧车 `access_points.json` 的形状）：3307 采集时还没认出是 mysql
	// ⇒ `label=""` / `kind="api"`，只有健康目标能判出它是基础设施。
	observed := []any{
		accessPointObject("", 3307, "api"),
		accessPointObject("", 8080, "frontend"),
		accessPointObject("", 80, "frontend"),
	}
	options, err := web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST", Summary: "ok",
		SessionID: "sentryport01", Location: root,
		AccessPoints: observed,
	})
	if err != nil {
		t.Fatalf("回填报错：%v", err)
	}
	// ① kwargs：入口换成前端类里端口最小的那个（80 < 8080，与界面同一套排序）。
	if options.Port != 80 || options.URL != "http://localhost:80" {
		t.Errorf("入口端口应当换成观测到的前端端口 80，实际 port=%d url=%q", options.Port, options.URL)
	}
	// ② 落盘：`deployed.json` 那一行真的改了（卡片与列表读的就是这三格）。
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("登记表应当 1 条，实际 %d 条", len(rows))
	}
	row := rows[0]
	if row.Int("port") != 80 || row.Str("url") != "http://localhost:80" {
		t.Errorf("落盘的 port/url 不对：%v", row.Dump())
	}
	// `ports` 仍以主端口打头（`applyPorts` 的口径：port 先、ports 补齐）。
	ports := registry.KnownPorts(row)
	if len(ports) == 0 || ports[0] != 80 {
		t.Errorf("落盘的 ports 应当以入口端口打头，实际 %v", ports)
	}

	// ③a 判别性：不给访问点 ⇒ 仍然是 3307（既有路径零行为变化）。
	if err := registry.Deployed.Save(home, nil, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("清登记表失败：%v", err)
	}
	options, err = web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: profile, Profile: profile, State: "HARVEST", Summary: "ok",
		SessionID: "sentryport02", Location: root,
	})
	if err != nil {
		t.Fatalf("第二次回填报错：%v", err)
	}
	if options.Port != 3307 {
		t.Errorf("没有观测到的访问点时应当保留 facts.port=3307，实际 %d", options.Port)
	}

	// ③b 判别性：健康目标里**有业务服务**时，入口端口由 `EntryPortFor` 定（80），
	//     观测到的 3000 不许翻案 —— 那一档的判据已经够硬，兜底不该抢。
	if err := registry.Deployed.Save(home, nil, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("清登记表失败：%v", err)
	}
	business := 48080
	server := "server"
	withBusiness := &models.ProjectProfile{
		Root: root, Stack: "unknown", DeployMethod: "compose",
		HealthTargets: []models.HealthTarget{
			{Port: &mysql, ComposeService: &mysqlService},
			{Port: &business, ComposeService: &server},
		},
	}
	options, err = web.BackfillDeployed(system.Backfill, web.BackfillInput{
		Project: withBusiness, Profile: withBusiness, State: "HARVEST", Summary: "ok",
		SessionID: "sentryport03", Location: root,
		AccessPoints: []any{accessPointObject("", 3000, "frontend")},
	})
	if err != nil {
		t.Fatalf("第三次回填报错：%v", err)
	}
	if options.Port != business {
		t.Errorf("有业务服务时入口应当是 %d（EntryPortFor 的结果），实际 %d", business, options.Port)
	}
}

// accessPointObject 造一条 `access_points` 元素（与 `accessPointsFor` 同形的四格）。
func accessPointObject(label string, port int, kind string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("label", label),
		pyjson.F("port", port),
		pyjson.F("url", "http://localhost:"+strconv.Itoa(port)),
		pyjson.F("kind", kind),
	)
}

// ── 上面那条分派用例用的小工具（`deployed` 只在这一条里用到）─────────────────────

// sessionID 是分派用例的会话号（`input.SessionID` 与 `procs.json` 那两行必须一致，
// 否则进程走不到 `mine` 那一档 —— 现场也一样：命令是这次会话起的）。
const sessionID = "sdispatch01"

// dispatchProcRow 造一条 `procs.json` 形状的行：`root` 恒为主根（现场的形态），
// `cwd` 才是归属依据。
func dispatchProcRow(pid int, root, cwd string, argv []string, port int) *registry.Item {
	row := registry.NewItem(registry.Procs)
	row.Set("pid", pid)
	row.Set("root", root)
	row.Set("cwd", cwd)
	row.Set("argv", stringsToAny(argv))
	row.Set("port", port)
	row.Set("session_id", sessionID)
	return row
}

func dispatchCommandsText(cmds [][]string) []string {
	out := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		text := ""
		for index, part := range cmd {
			if index > 0 {
				text += " "
			}
			text += part
		}
		out = append(out, text)
	}
	return out
}

func rowByRoot(rows []*registry.Item, root string) *registry.Item {
	for _, row := range rows {
		if row.Str("root") == root {
			return row
		}
	}
	return nil
}

func dispatchRowsText(rows []*registry.Item) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Str("root"))
	}
	return out
}
