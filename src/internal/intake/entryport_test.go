package intake_test

import (
	"testing"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

// 本文件钉 **入口端口判定**（v0.56.59，用户报的第 8 条）。
//
// 一手现场（会话 `s69fe71c9e7`，芋道 yudao）：compose 声明序 `mysql → redis → server`，
// 端口 `13306:3306` / `6379:6379` / `48080:48080` ⇒ 登记表 `port=13306`、
// `url=http://localhost:13306` —— **访问地址指向 MySQL**，用户点开必然连不上。

func target(service string, port int) models.HealthTarget {
	return models.HealthTarget{ComposeService: strPtr(service), Origin: "ports", Port: intPtr(port)}
}

func strPtr(v string) *string { return &v }
func intPtr(v int) *int       { return &v }

func TestIsInfraService(t *testing.T) {
	for _, name := range []string{"mysql", "yudao-mysql", "Redis", "kafka", "nacos",
		"postgres", "minio", "elasticsearch"} {
		if !intake.IsInfraService(name) {
			t.Errorf("%q 应当判成基础设施", name)
		}
	}
	for _, name := range []string{"server", "yudao-server", "web", "api", "frontend",
		"ui", "gateway", ""} {
		if intake.IsInfraService(name) {
			t.Errorf("%q 不该判成基础设施", name)
		}
	}
}

// TestEntryPortPicksTheAppService 是**真机现场的回归夹具**：入口必须是 48080（不是 mysql 的 13306）。
func TestEntryPortPicksTheAppService(t *testing.T) {
	yudao := []models.HealthTarget{
		target("mysql", 13306), target("redis", 6379), target("server", 48080),
	}
	port, service := intake.EntryPort(yudao)
	if port != 48080 || service != "server" {
		t.Fatalf("入口端口 = %d(%s)，期望 48080(server)", port, service)
	}
	// 全是基础设施 ⇒ 回"第一条有端口的"并把服务名留空（调用方据此如实说明）
	onlyInfra := []models.HealthTarget{target("mysql", 13306), target("redis", 6379)}
	port, service = intake.EntryPort(onlyInfra)
	if port != 13306 || service != "" {
		t.Fatalf("全基础设施时应当回落第一条并留空服务名，实际 %d(%s)", port, service)
	}
	if port, _ := intake.EntryPort(nil); port != 0 {
		t.Fatalf("没有目标时应当回 0，实际 %d", port)
	}
}

// TestEntryPortForOnlyFixesKnownWrong：**窄口径**——只有"当前主端口落在基础设施上"才换。
//
// 这一条是被金标逼出来的：`backfill` 的 `port_from_facts_wins_over_procs` 冻着
// "`facts.port` 优先于进程端口"，第一版无条件覆盖当场把那条打红。
func TestEntryPortForOnlyFixesKnownWrong(t *testing.T) {
	yudao := []models.HealthTarget{
		target("mysql", 13306), target("redis", 6379), target("server", 48080),
	}
	if got := intake.EntryPortFor(yudao, 13306); got != 48080 {
		t.Errorf("主端口落在 mysql 上时应当换成 48080，实际 %d", got)
	}
	// 主端口本来就落在业务服务上 ⇒ **一个字不动**
	if got := intake.EntryPortFor(yudao, 48080); got != 48080 {
		t.Errorf("主端口已经在业务服务上时不许改，实际 %d", got)
	}
	// 找不到归属（比如端口来自进程而不是健康目标）⇒ 保守不动
	if got := intake.EntryPortFor(yudao, 7777); got != 7777 {
		t.Errorf("说不清归属时不许改，实际 %d", got)
	}
	// 没有名字的健康目标（script/local 形态）⇒ 不算基础设施、不动
	anon := []models.HealthTarget{{Origin: "script", Port: intPtr(3000)},
		target("server", 48080)}
	if got := intake.EntryPortFor(anon, 3000); got != 3000 {
		t.Errorf("无名目标不许被判成基础设施，实际 %d", got)
	}
}

// TestEntryPortIsInfra —— v0.56.107（在册缺陷③）导出的判据，与 `EntryPortFor` 同一条口径。
//
// 为什么要导出：`web` 那层要裁决"登记表的入口端口该不该换"，而"这个端口挂在哪个服务上、
// 那个服务是不是基础设施"只在 `entryport.go` 有一份。导出**判据**、不导出第二张表。
func TestEntryPortIsInfra(t *testing.T) {
	onlyInfra := []models.HealthTarget{target("mysql", 3307), target("redis", 6379)}
	if !intake.EntryPortIsInfra(onlyInfra, 3307) {
		t.Error("3307 挂在 mysql 上，应当判成基础设施")
	}
	if !intake.EntryPortIsInfra(onlyInfra, 6379) {
		t.Error("6379 挂在 redis 上，应当判成基础设施")
	}
	// 业务服务 ⇒ 不是基础设施
	mixed := []models.HealthTarget{target("mysql", 3307), target("server", 48080)}
	if intake.EntryPortIsInfra(mixed, 48080) {
		t.Error("48080 挂在 server 上，不许判成基础设施")
	}
	// **找不到归属 ⇒ false**（保守：说不清就不算基础设施，调用方据此保持原值）
	if intake.EntryPortIsInfra(mixed, 7777) {
		t.Error("7777 在健康目标里找不到归属，应当回 false")
	}
	// 没有 compose 服务名的目标（script/local 形态）⇒ 也不算基础设施
	anon := []models.HealthTarget{{Origin: "script", Port: intPtr(3000)}}
	if intake.EntryPortIsInfra(anon, 3000) {
		t.Error("无名目标不许被判成基础设施")
	}
	if intake.EntryPortIsInfra(nil, 3307) {
		t.Error("没有健康目标时一律 false")
	}
}
