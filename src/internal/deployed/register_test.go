package deployed

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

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
	opts.Target = "prod"
	if _, err := Register(*deps, opts); err != nil {
		t.Fatalf("换 target 登记失败：%v", err)
	}
	if len(*saved) != 2 {
		t.Fatalf("换 target 应当新增一条：表里有 %d 条", len(*saved))
	}
}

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
	if got, _ := row.Get("last_message"); asString(got) != "更新一次" {
		t.Errorf("last_message 没更新：%v", got)
	}
}

func TestRegisterKeepsLastResultWhenNewIsEmpty(t *testing.T) {
	existing := registry.NewItem(registry.Deployed)
	existing.Set("id", "dold")
	existing.Set("root", "/proj")
	existing.Set("last_result", "failed")
	existing.Set("last_message", "上次真的失败了")
	deps, saved, _ := fakeRegisterDeps(existing)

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
		_ = got
	}
	if got, _ := row.Get("id"); asString(got) != "d0123456789" {
		t.Errorf("新行 id 应当来自注入的 NewRowID：%v", got)
	}
	if got, _ := row.Get("root"); asString(got) != "/b" {
		t.Errorf("新行 root 不对：%v", got)
	}
	portsRaw, _ := row.Get("ports")
	ports, _ := portsRaw.([]any)
	if len(ports) != 2 {
		t.Fatalf("非法/重复端口应当丢掉，剩 [9090 8080]：%v", portsRaw)
	}
	if got, _ := row.Get("port"); got != 9090 {
		t.Errorf("port 应当等于 known[0]：%v", got)
	}
}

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
