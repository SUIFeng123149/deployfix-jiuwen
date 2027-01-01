package intake_test

import (
	"testing"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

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

func TestEntryPortPicksTheAppService(t *testing.T) {
	yudao := []models.HealthTarget{
		target("mysql", 13306), target("redis", 6379), target("server", 48080),
	}
	port, service := intake.EntryPort(yudao)
	if port != 48080 || service != "server" {
		t.Fatalf("入口端口 = %d(%s)，期望 48080(server)", port, service)
	}
	onlyInfra := []models.HealthTarget{target("mysql", 13306), target("redis", 6379)}
	port, service = intake.EntryPort(onlyInfra)
	if port != 13306 || service != "" {
		t.Fatalf("全基础设施时应当回落第一条并留空服务名，实际 %d(%s)", port, service)
	}
	if port, _ := intake.EntryPort(nil); port != 0 {
		t.Fatalf("没有目标时应当回 0，实际 %d", port)
	}
}

func TestEntryPortForOnlyFixesKnownWrong(t *testing.T) {
	yudao := []models.HealthTarget{
		target("mysql", 13306), target("redis", 6379), target("server", 48080),
	}
	if got := intake.EntryPortFor(yudao, 13306); got != 48080 {
		t.Errorf("主端口落在 mysql 上时应当换成 48080，实际 %d", got)
	}
	if got := intake.EntryPortFor(yudao, 48080); got != 48080 {
		t.Errorf("主端口已经在业务服务上时不许改，实际 %d", got)
	}
	if got := intake.EntryPortFor(yudao, 7777); got != 7777 {
		t.Errorf("说不清归属时不许改，实际 %d", got)
	}
	anon := []models.HealthTarget{{Origin: "script", Port: intPtr(3000)},
		target("server", 48080)}
	if got := intake.EntryPortFor(anon, 3000); got != 3000 {
		t.Errorf("无名目标不许被判成基础设施，实际 %d", got)
	}
}

func TestEntryPortIsInfra(t *testing.T) {
	onlyInfra := []models.HealthTarget{target("mysql", 3307), target("redis", 6379)}
	if !intake.EntryPortIsInfra(onlyInfra, 3307) {
		t.Error("3307 挂在 mysql 上，应当判成基础设施")
	}
	if !intake.EntryPortIsInfra(onlyInfra, 6379) {
		t.Error("6379 挂在 redis 上，应当判成基础设施")
	}
	mixed := []models.HealthTarget{target("mysql", 3307), target("server", 48080)}
	if intake.EntryPortIsInfra(mixed, 48080) {
		t.Error("48080 挂在 server 上，不许判成基础设施")
	}
	if intake.EntryPortIsInfra(mixed, 7777) {
		t.Error("7777 在健康目标里找不到归属，应当回 false")
	}
	anon := []models.HealthTarget{{Origin: "script", Port: intPtr(3000)}}
	if intake.EntryPortIsInfra(anon, 3000) {
		t.Error("无名目标不许被判成基础设施")
	}
	if intake.EntryPortIsInfra(nil, 3307) {
		t.Error("没有健康目标时一律 false")
	}
}
