package web_test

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

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "start.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("写启动脚本失败：%v", err)
	}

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

	if options.Form != "local" || options.Port != port || options.URL != "http://localhost:8080" {
		t.Errorf("形态/端口/URL 不对：%+v", options)
	}
	if options.Entry != filepath.Join(root, "start.sh") {
		t.Errorf("本地形态的 entry 应当是项目自带的启动脚本，实际 %q", options.Entry)
	}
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
	if got := rows[0].Str("last_message"); !strings.HasPrefix(got, "⚠ 未完成") {
		t.Errorf("警示必须在 last_message 开头（否则被 400 字符截掉）：%q", got)
	}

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
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
	if deps.Commands != nil {
		t.Error("生产装配**不该**预填 Commands：它按会话注入（`run.go` 的 `backfillSafely`）")
	}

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

func TestBackfillDispatchesCommandsToAttachedComponent(t *testing.T) {
	system := buildTestSystem(t, nil)
	home := system.Options.Home

	parent := t.TempDir()
	root := filepath.Join(parent, "back")
	front := filepath.Join(parent, "front")
	for _, dir := range []string{root, front} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("建目录 %s 失败：%v", dir, err)
		}
	}

	if _, err := deployed.Register(deployed.RegisterSystem(home), deployed.RegisterOptions{
		Root: front, Form: "local", Source: "https://github.com/x/front.git",
		SessionID: sessionID, LastMessage: "已接入，等待部署",
	}); err != nil {
		t.Fatalf("预置组件行失败：%v", err)
	}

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
	if componentRow.Str("source") != "https://github.com/x/front.git" {
		t.Errorf("组件行的 source 该保住接入时记的仓库地址，实际 %q（被 input.Location 覆盖了？）",
			componentRow.Str("source"))
	}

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
	if options.Port != 80 || options.URL != "http://localhost:80" {
		t.Errorf("入口端口应当换成观测到的前端端口 80，实际 port=%d url=%q", options.Port, options.URL)
	}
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
	ports := registry.KnownPorts(row)
	if len(ports) == 0 || ports[0] != 80 {
		t.Errorf("落盘的 ports 应当以入口端口打头，实际 %v", ports)
	}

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
