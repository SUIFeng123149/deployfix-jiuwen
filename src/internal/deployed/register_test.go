package deployed

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// `deployed.Register` 是**写面**：金标里 `Load`/`Save`/`ExpandUser`/`NewRowID`/`Now` 全是注入的，
// 所以"生产装配漏一个"这类缺口金标完全看不见（与 `System()` 那次同一个坑，见 system_test.go）。
//
// 三条判据：
//   - 逐项非 nil（`Require()` 点名 panic）；
//   - 缺哪个点哪个的名（**不是**一句笼统的"装配不全"）；
//   - `RegisterSystem` 真的接上了生产实现（Home 落对、Save 真的写盘）。

func TestRegisterSystemWiresEveryInjectionPoint(t *testing.T) {
	home := t.TempDir()
	deps := RegisterSystem(home).Require() // 缺一个就 panic，这里跑得过去即全部非 nil
	if deps.Home != home {
		t.Fatalf("RegisterSystem.Home = %q，期望 %q", deps.Home, home)
	}
	if RegisterInjectionPointCount != 6 {
		t.Fatalf("注入点个数变了：常量 %d —— 单测与 Require() 都要同步",
			RegisterInjectionPointCount)
	}
	// 生产装配的 Load 真的读盘（**不是**静默空桩）：先写一行再读回来。
	row := registry.NewItem(registry.Deployed)
	row.Set("id", "dprobe")
	row.Set("root", "/probe-root")
	if err := deps.Save([]*registry.Item{row}); err != nil {
		t.Fatalf("RegisterSystem.Save 写盘失败：%v", err)
	}
	rows, err := deps.Load()
	if err != nil || len(rows) != 1 {
		t.Fatalf("RegisterSystem.Load 没读回刚写的那一行：rows=%d err=%v", len(rows), err)
	}
	if got, _ := rows[0].Get("id"); got != "dprobe" {
		t.Fatalf("读回来的行不对：%v", got)
	}
}

// TestRegisterRequireNamesEveryMissingPoint 逐项 drop → panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil**：这里逐项直接置零值再判（不能走 any 中转）。
func TestRegisterRequireNamesEveryMissingPoint(t *testing.T) {
	base := RegisterSystem(t.TempDir())
	drops := []struct {
		name string
		drop func(d *RegisterDeps)
	}{
		{"ExpandUser", func(d *RegisterDeps) { d.ExpandUser = nil }},
		{"NewRowID", func(d *RegisterDeps) { d.NewRowID = nil }},
		{"Now", func(d *RegisterDeps) { d.Now = nil }},
		{"Load", func(d *RegisterDeps) { d.Load = nil }},
		{"Save", func(d *RegisterDeps) { d.Save = nil }},
		{"Home", func(d *RegisterDeps) { d.Home = "" }},
	}
	if len(drops) != RegisterInjectionPointCount {
		t.Fatalf("逐项 drop 的条数（%d）与 RegisterInjectionPointCount（%d）不一致",
			len(drops), RegisterInjectionPointCount)
	}
	for _, item := range drops {
		func() {
			broken := base
			item.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", item.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, item.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", item.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// ── 行为判据（参考实现的三条"最容易顺手统一掉"的口径）────────────────────────

// fakeRegisterDeps 造一份"内存登记表"的注入面。
//
// `Load` 每次都返回**表当前的副本**（`Save` 会换掉整张表）—— 否则"第二次登记"读到的还是
// 第一次之前的旧表，去重判据会假绿。
func fakeRegisterDeps(rows ...*registry.Item) (*RegisterDeps, *[]*registry.Item, *int) {
	table := append([]*registry.Item{}, rows...)
	saved := &table
	saveCalls := new(int)
	deps := RegisterDeps{
		Home:       "/home",
		ExpandUser: func(text string) string { return text },
		NewRowID:   func() string { return "d0123456789" },
		Now:        func() string { return "2026-01-02T03:04:05Z" },
		Load: func() ([]*registry.Item, error) {
			return append([]*registry.Item{}, *saved...), nil
		},
		Save: func(got []*registry.Item) error {
			*saveCalls++
			*saved = got
			return nil
		},
	}
	return &deps, saved, saveCalls
}

func baseRegisterOptions() RegisterOptions {
	return RegisterOptions{
		Root: "/proj", Form: "compose", LastResult: "ok",
		LastMessage: "已确认部署",
	}
}

// TestRegisterDeduplicatesByRootAndTarget 去重键是 **`(root, target)`** ——
// 同一 root 重复登记必须是**更新**（表里仍然只有一条），而不是追加第二条。
//
// 这条判据是"我的项目"页面的地基：重复登记会让用户看到两条同名项目，
// 而且点「启动」只会起其中一条。
func TestRegisterDeduplicatesByRootAndTarget(t *testing.T) {
	deps, saved, saveCalls := fakeRegisterDeps()
	opts := baseRegisterOptions()
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("第一次登记失败：%v", err)
	}
	opts.Port = 8080
	opts.Source = "https://example.com/a.git"
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("第二次登记失败：%v", err)
	}
	if *saveCalls != 2 {
		t.Fatalf("两次登记应当写盘两次，实际 %d 次", *saveCalls)
	}
	if len(*saved) != 1 {
		t.Fatalf("同一 root 重复登记不该新增行：表里有 %d 条", len(*saved))
	}
	row := (*saved)[0]
	if got, _ := row.Get("port"); got != 8080 {
		t.Errorf("第二次的 port 没写进去：%v", got)
	}
	if got, _ := row.Get("source"); got != "https://example.com/a.git" {
		t.Errorf("第二次的 source 没写进去：%v", got)
	}
	// 去重键的另一半：**换了 target 就是另一条**（同一 root 的远程目标是独立登记）。
	opts.Target = "prod"
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("换 target 登记失败：%v", err)
	}
	if len(*saved) != 2 {
		t.Fatalf("换 target 应当新增一条：表里有 %d 条", len(*saved))
	}
}

// TestRegisterMergesEnvPatchesByKey 环境补丁**按 key 合并、新值优先** ——
// 整体替换会把上一次记的键丢掉（`JAVA_HOME` 与 `NODE_OPTIONS` 是分两次发现的）。
func TestRegisterMergesEnvPatchesByKey(t *testing.T) {
	deps, saved, _ := fakeRegisterDeps()
	opts := baseRegisterOptions()
	opts.EnvPatches = []any{pyjson.NewObjectFrom(
		pyjson.F("key", "JAVA_HOME"), pyjson.F("value", "/jdk21"),
		pyjson.F("source", "s1"))}
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("第一次登记失败：%v", err)
	}
	opts.EnvPatches = []any{
		pyjson.NewObjectFrom(pyjson.F("key", "JAVA_HOME"), pyjson.F("value", "/jdk22"),
			pyjson.F("source", "s2")),
		pyjson.NewObjectFrom(pyjson.F("key", "NODE_OPTIONS"),
			pyjson.F("value", "--openssl-legacy-provider"), pyjson.F("source", "s2")),
	}
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("第二次登记失败：%v", err)
	}
	if len(*saved) != 1 {
		t.Fatalf("补丁合并不该新增行：表里有 %d 条", len(*saved))
	}
	raw, _ := (*saved)[0].Get("env_patches")
	patches, _ := raw.([]any)
	if len(patches) != 2 {
		t.Fatalf("补丁应当按 key 合并成 2 条，实际 %d 条：%v", len(patches), raw)
	}
	seen := map[string]string{}
	for _, item := range patches {
		obj, _ := item.(*pyjson.Object)
		key, _ := obj.Get("key")
		value, _ := obj.Get("value")
		seen[asString(key)] = asString(value)
	}
	if seen["JAVA_HOME"] != "/jdk22" {
		t.Errorf("同一个 key 应当被新值覆盖：JAVA_HOME=%q", seen["JAVA_HOME"])
	}
	if seen["NODE_OPTIONS"] != "--openssl-legacy-provider" {
		t.Errorf("上一次记的键被丢掉了：NODE_OPTIONS=%q", seen["NODE_OPTIONS"])
	}
}

// TestRegisterLoudlyRefusesURLRoot `root` 是仓库/网址 → **响亮报错**（不是静默登记）。
func TestRegisterLoudlyRefusesURLRoot(t *testing.T) {
	deps, saved, _ := fakeRegisterDeps()
	opts := baseRegisterOptions()
	opts.Root = "https://github.com/a/b.git"
	_, err := Register(*deps, opts)
	if err == nil {
		t.Fatal("root 是 git URL 时必须报错（登记表里只许放本机目录）")
	}
	if !strings.Contains(err.Error(), "不能是仓库/网址") {
		t.Errorf("报错文案没照抄参考实现：%v", err)
	}
	if len(*saved) != 0 {
		t.Error("报错之前不许写盘")
	}
}

// TestRegisterKeepsOldFieldsWhenNewIsEmpty `新值 or 旧值`：显式传空 = 保留旧值。
func TestRegisterKeepsOldFieldsWhenNewIsEmpty(t *testing.T) {
	existing := registry.NewItem(registry.Deployed)
	existing.Set("id", "dold")
	existing.Set("root", "/proj")
	existing.Set("name", "old-name")
	existing.Set("entry", "compose.yml")
	existing.Set("source", "https://old.example/x.git")
	existing.Set("start_cwd", "/old-cwd")
	existing.Set("log_hint", "/old/log")
	deps, saved, _ := fakeRegisterDeps(existing)
	opts := baseRegisterOptions()
	opts.LastMessage = "更新一次"
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	row := (*saved)[0]
	for _, pair := range [][2]string{
		{"entry", "compose.yml"}, {"source", "https://old.example/x.git"},
		{"start_cwd", "/old-cwd"}, {"log_hint", "/old/log"},
	} {
		if got, _ := row.Get(pair[0]); asString(got) != pair[1] {
			t.Errorf("%s 是空值时应当保留旧值，实际 %v", pair[0], got)
		}
	}
	// `form` 是**无条件覆盖**那一档（参考实现里没有 `or`）。
	if got, _ := row.Get("last_message"); asString(got) != "更新一次" {
		t.Errorf("last_message 没更新：%v", got)
	}
}

// TestRegisterKeepsLastResultWhenNewIsEmpty v0.56.99（P0-③）：合并路径上
// `last_result` 是**空则不覆盖** —— 与 `entry`/`source`/`log_hint` 同一档。
//
// 为什么这条非有不可：`ask.go` 那条"用户刚点了确认、**还没有部署**"的登记会把 `last_result`
// 传空（那一刻确实还没有结论）。改前它是无条件 `row.Set` ⇒ 用户重走一次确认流程，
// 反而把上一轮真跑出来的 `ok`/`failed` **抹掉**了：卡片上的「上次结果」变成空白，
// 而 `last_message` 还被无条件写成「已确认部署」—— 同一次登记里两格互相矛盾。
//
// 反证：把 `register.go` 合并路径的 `if opts.LastResult != ""` 改回无条件 ⇒ 本文件必红。
func TestRegisterKeepsLastResultWhenNewIsEmpty(t *testing.T) {
	existing := registry.NewItem(registry.Deployed)
	existing.Set("id", "dold")
	existing.Set("root", "/proj")
	existing.Set("last_result", "failed")
	existing.Set("last_message", "上次真的失败了")
	deps, saved, _ := fakeRegisterDeps(existing)

	// ① `ask.go` 那一档：结论传空 ⇒ 上一轮的结论必须活下来。
	opts := baseRegisterOptions()
	opts.LastResult = ""
	opts.LastMessage = "已确认部署"
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	row := (*saved)[0]
	if got := row.Str("last_result"); got != "failed" {
		t.Errorf("结论传空时不许抹掉上一轮的 `last_result`，实际 %q", got)
	}
	if got := row.Str("last_message"); got != "已确认部署" {
		t.Errorf("`last_message` 照旧无条件覆盖（它是「这一趟说了什么」），实际 %q", got)
	}

	// ② 判别性：**给了**结论就要覆盖 —— 包括 v0.56.99 新增的第三档 `partial`
	//    （交付对账没到齐：探测到、却从未进过用户眼前的交付单元）。
	opts.LastResult = "partial"
	opts.LastMessage = "⚠ 未完成：本次探测到 1 个交付单元从未进入部署范围（前端）\n\n后端已就绪"
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("第二次登记失败：%v", err)
	}
	row = (*saved)[0]
	if got := row.Str("last_result"); got != "partial" {
		t.Errorf("给了结论就必须覆盖（含 `partial` 这一档），实际 %q", got)
	}
	if got := row.Str("last_message"); !strings.HasPrefix(got, "⚠ 未完成") {
		t.Errorf("`last_message` 不许被截掉警示：%q", got)
	}
}

// TestRegisterAppendsNewRowAtTheEnd 新增行 **append 在最后**，且 `port` 取归一化后的第一个。
func TestRegisterAppendsNewRowAtTheEnd(t *testing.T) {
	first := registry.NewItem(registry.Deployed)
	first.Set("id", "d1")
	first.Set("root", "/a")
	deps, saved, _ := fakeRegisterDeps(first)
	opts := baseRegisterOptions()
	opts.Root = "/b"
	opts.Ports = []int{9090, 0, 70000, 8080, 9090}
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	if len(*saved) != 2 {
		t.Fatalf("应当 append 一行：表里有 %d 条", len(*saved))
	}
	row := (*saved)[1]
	if got, _ := row.Get("id"); asString(got) != "d1" {
		// 注意：新行的 id 来自 NewRowID（"d0123456789"），第一行保持不变。
		_ = got
	}
	if got, _ := row.Get("id"); asString(got) != "d0123456789" {
		t.Errorf("新行 id 应当来自注入的 NewRowID：%v", got)
	}
	if got, _ := row.Get("root"); asString(got) != "/b" {
		t.Errorf("新行 root 不对：%v", got)
	}
	// 非法值（0 / 70000）与重复值丢掉；`port` = 第一个合法值。
	portsRaw, _ := row.Get("ports")
	ports, _ := portsRaw.([]any)
	if len(ports) != 2 {
		t.Fatalf("非法/重复端口应当丢掉，剩 [9090 8080]：%v", portsRaw)
	}
	if got, _ := row.Get("port"); got != 9090 {
		t.Errorf("port 应当等于 known[0]：%v", got)
	}
}

// TestRegisterKeepsStartCmdsCoherent `start_cmds` 是全量、`start_cmd` 始终等于第一条；
// 给了 `start_cmds` 就不再单独看 `start_cmd`（参考实现是 `elif`）。
func TestRegisterKeepsStartCmdsCoherent(t *testing.T) {
	deps, saved, _ := fakeRegisterDeps()
	opts := baseRegisterOptions()
	opts.StartCmd = []string{"ignored"}
	opts.StartCmds = [][]string{{"node", "server.js"}, {}, {"npm", "run", "dev"}}
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	row := (*saved)[0]
	first, _ := row.Get("start_cmd")
	tokens, _ := first.([]any)
	if len(tokens) != 2 || asString(tokens[0]) != "node" {
		t.Fatalf("start_cmd 应当等于 start_cmds 的第一条（且空命令丢掉）：%v", first)
	}
	allRaw, _ := row.Get("start_cmds")
	all, _ := allRaw.([]any)
	if len(all) != 2 {
		t.Fatalf("start_cmds 应当只剩两条（空命令丢掉）：%v", allRaw)
	}
}

// TestRegisterLoadFailureIsNotSwallowed `Load` 报错 → 登记**响亮失败**
// （调用方按"登记失败不影响部署"包着，但**不能**在这里吞成成功 —— 那会让用户看不到 warning）。
func TestRegisterLoadFailureIsNotSwallowed(t *testing.T) {
	deps, saved, _ := fakeRegisterDeps()
	deps.Load = func() ([]*registry.Item, error) { return nil, errors.New("boom") }
	if _, err := Register(*deps, baseRegisterOptions()); err == nil {
		t.Fatal("Load 报错时 Register 必须把错误交回调用方（否则用户看不到『登记失败』warning）")
	}
	if len(*saved) != 0 {
		t.Error("Load 报错之后不许写盘")
	}
}

// TestRegisterSaveFailureIsNotSwallowed 同上，`Save` 那条。
func TestRegisterSaveFailureIsNotSwallowed(t *testing.T) {
	deps, _, _ := fakeRegisterDeps()
	deps.Save = func([]*registry.Item) error { return errors.New("disk full") }
	if _, err := Register(*deps, baseRegisterOptions()); err == nil {
		t.Fatal("Save 报错时 Register 必须把错误交回调用方")
	}
}

func asString(value any) string {
	text, _ := value.(string)
	return text
}
