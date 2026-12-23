package registry_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// 不变量（金标之外的那一半）：金标钉"与参考实现一样"，这里钉**文件形状**与**容错纪律**
// —— 手改坏的表必须能读、写出去的表必须是 Python 那套格式。

func TestFormDefaultIsCompose(t *testing.T) {
	// Go 的零值不是 Python 的默认值：`form` 的默认是 "compose"（不是 ""）
	item := registry.NewItem(registry.Deployed)
	text := pyjson.CanonicalString(item.Dump())
	if !strings.Contains(text, `"form":"compose"`) {
		t.Fatalf("form 的默认值不对：%s", text)
	}
	// 22 个字段一个不少（Dump = asdict：缺的也要写出来）
	if item.Dump().Len() != len(registry.DeployedFields) {
		t.Fatalf("字段数不对：%d", item.Dump().Len())
	}
}

func TestIndentMatchesPythonFormat(t *testing.T) {
	obj := pyjson.NewObjectFrom(
		pyjson.F("schema", 1),
		pyjson.F("procs", []any{
			pyjson.NewObjectFrom(pyjson.F("pid", 4321), pyjson.F("argv", []any{"npm", "run"})),
		}),
		pyjson.F("empty_list", []any{}),
		pyjson.F("empty_obj", pyjson.NewObjectFrom()),
	)
	got, err := pyjson.Indent(obj, "  ")
	if err != nil {
		t.Fatalf("Indent 失败：%v", err)
	}
	want := `{
  "schema": 1,
  "procs": [
    {
      "pid": 4321,
      "argv": [
        "npm",
        "run"
      ]
    }
  ],
  "empty_list": [],
  "empty_obj": {}
}`
	if got != want {
		t.Fatalf("缩进格式与 Python 不一致\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestDedupeStartCommandsRealSite(t *testing.T) {
	// 真机形态：同一条命令跑了两次，一条带重定向 → 只留干净的那条，且保持首次出现顺序
	cmds := [][]string{
		{"cmd", "/c", "run.bat", ">", "log.txt", "2>&1"},
		{"cmd", "/c", "run.bat"},
		{"npm", "run", "dev", "--", "--port", "9527"},
	}
	got := registry.DedupeStartCommands(cmds)
	if len(got) != 2 {
		t.Fatalf("去重后应有 2 条，得到 %d：%q", len(got), got)
	}
	if strings.Join(got[0], " ") != "cmd /c run.bat" {
		t.Fatalf("应保留不带重定向的那条：%q", got[0])
	}
	if strings.Join(got[1], " ") != "npm run dev -- --port 9527" {
		t.Fatalf("顺序应保持首次出现顺序：%q", got[1])
	}
	// 空命令丢弃
	if len(registry.DedupeStartCommands([][]string{{}, {"  "}})) != 0 {
		t.Fatal("空命令应被丢弃")
	}
}

func TestDedupeStartCommandsIgnoresTheInjectedPortTail(t *testing.T) {
	// 真机现场（se10b382021 / LabSystem 前端）：同一服务记成两条，只差末尾的端口注入尾巴。
	// 两条一起起 → 第二个 vite 抢不到端口就一路退让（8081 → 8082 → 8083）。
	cmds := [][]string{
		{"cmd", "/c", "npm", "run", "dev"},
		{"cmd", "/c", "npm", "run", "dev", "--", "--port", "8081"},
	}
	got := registry.DedupeStartCommands(cmds)
	if len(got) != 1 {
		t.Fatalf("同一服务只该留一条，得到 %d：%q", len(got), got)
	}
	// 留下的是**带端口尾巴**的那条：端口是用户指定端口这个硬要求，丢了它服务就起在别的端口上。
	if strings.Join(got[0], " ") != "cmd /c npm run dev -- --port 8081" {
		t.Fatalf("应留带端口尾巴的那条：%q", got[0])
	}

	// 顺序反过来也一样（先见带尾巴的，后见不带尾巴的）
	got = registry.DedupeStartCommands([][]string{
		{"npm", "run", "dev", "--", "--port=9527"},
		{"npm", "run", "dev"},
	})
	if len(got) != 1 || strings.Join(got[0], " ") != "npm run dev -- --port=9527" {
		t.Fatalf("`--port=<端口>` 单 token 形态也要认：%q", got)
	}
	got = registry.DedupeStartCommands([][]string{
		{"node", "server.js"},
		{"node", "server.js", "--port", "3010"},
	})
	if len(got) != 1 || strings.Join(got[0], " ") != "node server.js --port 3010" {
		t.Fatalf("不带 `--` 分隔符的形态也要认：%q", got)
	}

	// 反证：认不出来的一律不动（宁缺勿滥）
	got = registry.DedupeStartCommands([][]string{
		{"npm", "run", "dev"},
		{"npm", "run", "dev", "--", "--port", "abc"},
		{"npm", "run", "dev", "--", "--host", "0.0.0.0"},
	})
	if len(got) != 3 {
		t.Fatalf("非数字端口 / 别的尾巴不算同一条：%q", got)
	}
	// 端口尾巴不在末尾（后面还跟了别的参数）也不动
	got = registry.DedupeStartCommands([][]string{
		{"npm", "run", "dev"},
		{"npm", "run", "dev", "--port", "8081", "--host", "0.0.0.0"},
	})
	if len(got) != 2 {
		t.Fatalf("只认末尾的端口尾巴：%q", got)
	}
	// 只有带尾巴的那条时，原样保留（不许把它"还原"成不带端口的）
	got = registry.DedupeStartCommands([][]string{{"npm", "run", "dev", "--", "--port", "9527"}})
	if len(got) != 1 || strings.Join(got[0], " ") != "npm run dev -- --port 9527" {
		t.Fatalf("单独一条必须原样保留：%q", got)
	}
}

func TestStartCommandsLegacyFallback(t *testing.T) {
	item := registry.NewItem(registry.Deployed)
	item.Set("start_cmd", []any{"run.sh"})
	got := registry.StartCommands(item)
	if len(got) != 1 || got[0][0] != "run.sh" {
		t.Fatalf("老登记只有 start_cmd 时也要能起：%q", got)
	}
	// start_cmds 一旦有内容就优先（不再看 start_cmd）
	item.Set("start_cmds", []any{[]any{"a"}, []any{"b"}})
	got = registry.StartCommands(item)
	if len(got) != 2 || got[0][0] != "a" || got[1][0] != "b" {
		t.Fatalf("start_cmds 优先：%q", got)
	}
}

func TestKnownPortsTolerance(t *testing.T) {
	item := registry.NewItem(registry.Deployed)
	item.Set("port", "8080") // 手改成字符串也要认（Python 是 int("8080")）
	item.Set("ports", []any{9527, "abc", 0, -1, 70000, 8080, 9527.9})
	got := registry.KnownPorts(item)
	want := []int{8080, 9527}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("已知端口不对：%v（期望 %v）", got, want)
	}
}

func TestLoadToleratesGarbage(t *testing.T) {
	home := t.TempDir()
	path := registry.Deployed.Path(home)

	// 文件不存在 → 空表、不报错
	items, err := registry.Deployed.Load(home)
	if err != nil || len(items) != 0 {
		t.Fatalf("文件不存在应回空表：%v %v", items, err)
	}
	// 坏 JSON → 空表、不报错
	writeFile(t, path, "{ 坏的")
	if items, _ := registry.Deployed.Load(home); len(items) != 0 {
		t.Fatal("坏 JSON 应回空表")
	}
	// 裸列表 + 非 dict 行 + 未知键 + 不校验类型
	writeFile(t, path, `[{"id":"a","port":"8080","unknown":1,"form":"local"}, "脏行", 42]`)
	items, err = registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(items) != 1 {
		t.Fatalf("非 dict 行应跳过：%d", len(items))
	}
	if value, ok := items[0].Get("port"); !ok || value != "8080" {
		t.Fatalf("不该做类型转换（Python 也不转）：%v", value)
	}
	if items[0].Has("unknown") {
		t.Fatal("未知键应丢掉")
	}
}

func TestSaveProcsIsAtomicAndFormatIsPython(t *testing.T) {
	home := t.TempDir()
	item := registry.NewItem(registry.Procs)
	item.Set("pid", 4321)
	item.Set("argv", []any{"npm", "run", "dev"})
	if err := registry.Procs.Save(home, []*registry.Item{item}, "2026-09-18T00:00:00Z"); err != nil {
		t.Fatalf("save 失败：%v", err)
	}
	// 原子替换：不留 .json.tmp
	tmp := filepath.Join(home, "procs.json.tmp")
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("procs 应走原子替换（tmp 不该留下）：%v", err)
	}
	text := string(readFile(t, registry.Procs.Path(home)))
	if !strings.HasPrefix(text, "{\n  \"schema\": 1,\n  \"updated_at\": ") {
		t.Fatalf("文件格式不对（应 ensure_ascii=False + indent=2）：\n%s", text)
	}
	if strings.HasSuffix(text, "\n") {
		t.Fatal("Python 的 json.dumps 不带末尾换行：写出来也不该有")
	}
	// deployed 则是就地覆盖（Python 侧就是这两种不同写法，别"顺手统一"）
	item2 := registry.NewItem(registry.Deployed)
	if err := registry.Deployed.Save(home, []*registry.Item{item2}, "2026-09-18T00:00:00Z"); err != nil {
		t.Fatalf("save 失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "deployed.json.tmp")); !os.IsNotExist(err) {
		t.Fatal("deployed 不该产生 .tmp（Python 侧是就地覆盖）")
	}
}
