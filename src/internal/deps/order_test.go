package deps_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

// 顺序类契约（§10.4 第 49 / 107 / 128 条）。
//
// `pyjson.CanonicalString` 会**按 key 排序**，所以"保序对象里的键序"在金标比对里是隐形的
// —— 必须单独钉。本域有三处进用户视野的顺序：
//
//  1. `ServiceBlock` 的键序（生成的 compose 文件里"image → container_name → restart →
//     environment → ports → healthcheck"就是用户读到的顺序）；
//  2. `healthcheck` 块的键序（`test → interval → timeout → retries`）；
//  3. `Constants()` 的键序。
//
// 数组里的顺序（依赖列表 / `service_order` / `ready` 行 / `calls`）由金标自己冻住，
// 这里只补"键序"这一维。

func assertDepsFieldOrder(t *testing.T, label string, obj *pyjson.Object, want []string) {
	t.Helper()
	got := []string{}
	for _, field := range obj.Fields() {
		got = append(got, field.Key)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s 的键序变了：\n  got  %v\n  want %v", label, got, want)
	}
}

// TestServiceBlockKeyOrder 六个键的声明序（= compose 文件里用户读到的顺序）。
func TestServiceBlockKeyOrder(t *testing.T) {
	block, err := deps.ServiceBlock("mysql", deps.Dependency{Kind: "mysql", User: "app"},
		"mysql", nil)
	if err != nil {
		t.Fatalf("ServiceBlock 报错：%v", err)
	}
	assertDepsFieldOrder(t, "ServiceBlock(mysql)", block,
		[]string{"image", "container_name", "restart", "environment", "ports", "healthcheck"})

	// 没有环境变量 / 没有健康检查的 kind（redis）少两个键，但**剩下的顺序不变**。
	redis, err := deps.ServiceBlock("redis", deps.Dependency{Kind: "redis"}, "redis", nil)
	if err != nil {
		t.Fatalf("ServiceBlock 报错：%v", err)
	}
	assertDepsFieldOrder(t, "ServiceBlock(redis)", redis,
		[]string{"image", "container_name", "restart", "ports"})
}

// TestHealthcheckBlockKeyOrder 四个键的声明序。
func TestHealthcheckBlockKeyOrder(t *testing.T) {
	block := deps.HealthcheckBlock(services.Services["mssql"].Health,
		pyjson.NewObjectFrom(pyjson.F("MSSQL_SA_PASSWORD", "pw")))
	assertDepsFieldOrder(t, "HealthcheckBlock", block,
		[]string{"test", "interval", "timeout", "retries"})
	// `{MSSQL_SA_PASSWORD}` 必须被**渲染**（复用 `services.RenderPlaceholders` 的那一份）。
	raw, _ := block.Get("test")
	items, _ := raw.([]any)
	found := false
	for _, item := range items {
		if item == "pw" {
			found = true
		}
		if item == "{MSSQL_SA_PASSWORD}" {
			t.Errorf("占位符没被渲染：%v", items)
		}
	}
	if !found {
		t.Errorf("渲染后的健康检查里没有口令：%v", items)
	}
}

// TestConstantsKeyOrder 常量表的五个键。
func TestConstantsKeyOrder(t *testing.T) {
	assertDepsFieldOrder(t, "Constants", deps.Constants(),
		[]string{"DEP_KINDS", "JDBC_KIND", "_URL_PORTS", "LOCAL_SUBDIRS", "DEP_KEYS"})
}

// TestDatabaseKeyOrderSurvives 环境变量块的键序（mysql 的 root 与非 root 两档）。
func TestDatabaseKeyOrderSurvives(t *testing.T) {
	block, err := deps.ServiceBlock("mysql",
		deps.Dependency{Kind: "mysql", User: "app", Password: "p", Database: "d"}, "mysql", nil)
	if err != nil {
		t.Fatalf("ServiceBlock 报错：%v", err)
	}
	raw, _ := block.Get("environment")
	environment, _ := raw.(*pyjson.Object)
	if environment == nil {
		t.Fatal("environment 不是保序对象")
	}
	assertDepsFieldOrder(t, "mysql environment", environment,
		[]string{"MYSQL_ROOT_PASSWORD", "MYSQL_DATABASE", "MYSQL_USER", "MYSQL_PASSWORD"})

	// root 用户那一档**没有** MYSQL_USER / MYSQL_PASSWORD（MySQL 8 入口脚本会拒绝）。
	rootBlock, err := deps.ServiceBlock("mysql",
		deps.Dependency{Kind: "mysql", User: "root", Password: "p"}, "mysql", nil)
	if err != nil {
		t.Fatalf("ServiceBlock 报错：%v", err)
	}
	raw, _ = rootBlock.Get("environment")
	rootEnv, _ := raw.(*pyjson.Object)
	if _, present := rootEnv.Get("MYSQL_USER"); present {
		t.Error("MYSQL_USER=root 必须被吃掉（MySQL 8 镜像入口脚本直接拒绝）")
	}
	assertDepsFieldOrder(t, "mysql environment(root)", rootEnv,
		[]string{"MYSQL_ROOT_PASSWORD", "MYSQL_DATABASE"})
}

// TestServiceOrderFollowsInputOrder `services` 段的服务顺序 = **输入依赖的顺序**
// （不是 `DEP_KINDS` 的顺序），多实例按出现次序追加 `1` / `2`…
func TestServiceOrderFollowsInputOrder(t *testing.T) {
	items := []deps.Dependency{
		{Kind: "redis", Port: 6379},
		{Kind: "mysql", Port: 3306},
		{Kind: "redis", Port: 6379},
		{Kind: "kafka", Port: 9092},
		{Kind: "redis", Port: 6379},
	}
	text, err := deps.GenerateDepsCompose(emptyDepsFake().deps(), items, "/proj/deployfix-deps.yml")
	if err != nil {
		t.Fatalf("GenerateDepsCompose 报错：%v", err)
	}
	want := []string{"redis:", "mysql:", "redis1:", "kafka:", "redis2:"}
	for _, name := range want {
		if !strings.Contains(text, "\n  "+name+"\n") {
			t.Errorf("落盘文本里缺少服务 %q：\n%s", name, text)
		}
	}
	// 顺序：redis 出现在 mysql 之前、redis1 出现在 kafka 之前。
	if strings.Index(text, "\n  redis:") > strings.Index(text, "\n  mysql:") {
		t.Error("服务顺序没有跟随输入顺序")
	}
	if strings.Index(text, "\n  redis1:") > strings.Index(text, "\n  kafka:") {
		t.Error("多实例的服务名没有跟在第一次出现的位置之后")
	}
	// 端口递增：redis(6379) / redis1(6380) / redis2(6381)，容器内端口固定 6379。
	for _, pair := range []string{"- 6379:6379", "- 6380:6379", "- 6381:6379"} {
		if !strings.Contains(text, pair) {
			t.Errorf("端口递增结果里缺少 %q：\n%s", pair, text)
		}
	}
}
