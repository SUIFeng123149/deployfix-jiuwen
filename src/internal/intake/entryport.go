package intake

import (
	"strings"

	"deployfix/src/internal/models"
)

// 本文件是**入口端口判定**（v0.56.59，用户报的第 8 条）。
//
// # 为什么需要它（一手现场）
//
// 参考实现（与 Go 侧）取主端口的判据是"**健康目标里第一条有端口的**"，而健康目标按
// **compose 声明序**生成（`internal/intake/health.go`）⇒ 谁写在最前面就选谁。
// 真机现场（会话 `s69fe71c9e7`，芋道 yudao）：compose 声明序是 `mysql → redis → server`，
// 端口 `13306:3306` / `6379:6379` / `48080:48080` ⇒ 登记表里 `port=13306`、
// `url=http://localhost:13306` —— **访问地址指向 MySQL**，用户点开必然连不上。
//
// # 判定口径（三条，都可测）
//
//  1. **排除基础设施服务**（名字命中 `infraServiceHints`：数据库 / 缓存 / 消息队列 / 注册中心…）；
//  2. 剩下的**按声明序**取第一条（compose 里业务服务的书写顺序就是人心里那个顺序）；
//  3. **全是基础设施、或一个都没有 ⇒ 回 0**（调用方回落到参考实现那条老口径，
//     并在卡片上如实说"没识别出面向用户的入口"—— **不许静默挑一个**）。
//
// ⚠ 这一层**只判定、不改 `facts.port`**：`FactsOf` 那条口径被 `detect` / `webapi` 金标
// 逐字节冻着（且那几个域的允许差异是**整用例跳过**的粗粒度机制，改它等于把判据丢掉）。
// 需要"给人点的那个端口"的地方（登记表的 `port` / `url`、界面上的访问地址）走本函数。
func infraServiceHints() []string {
	return []string{
		"mysql", "mariadb", "postgres", "pgsql", "sqlserver", "mssql", "oracle", "tidb",
		"database", "redis", "keydb", "mongo", "memcached",
		"kafka", "zookeeper", "rabbitmq", "rocketmq", "activemq", "nats", "pulsar",
		"elasticsearch", "opensearch", "kibana", "logstash",
		"nacos", "eureka", "consul", "etcd", "sentinel", "seata", "zipkin", "jaeger",
		"minio", "clickhouse", "influxdb", "prometheus", "grafana",
	}
}

// InfraServiceHints 是判定表的**只读副本**（界面那份 JS 表要与它对账，见
// `tests/test_ui_views.py::test_entry_port_table_matches_backend`）。
func InfraServiceHints() []string { return append([]string{}, infraServiceHints()...) }

// IsInfraService 判断一个服务名是不是基础设施（大小写不敏感、子串命中）。
func IsInfraService(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, hint := range infraServiceHints() {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

// EntryPort 挑"给用户点的那个端口"：返回 `(端口, 服务名)`。
//
//	端口 0   = 这份事实里一个端口都没有（调用方自己兜底）
//	服务名 "" = **没识别出业务服务**（返回的是"第一条有端口的"，与参考实现的老口径一致）——
//	            调用方据此如实说明"没识别出面向用户的入口"，而不是假装挑对了
//
// 服务名只用于**如实说明**（卡片/日志里写清"入口是哪个服务"），不参与别的判断。
func EntryPort(targets []models.HealthTarget) (int, string) {
	fallback := 0
	for _, target := range targets {
		if target.Port == nil || *target.Port == 0 {
			continue
		}
		name := ""
		if target.ComposeService != nil {
			name = *target.ComposeService
		}
		if fallback == 0 {
			fallback = *target.Port // 全是基础设施时给调用方一个"参考实现口径"的兜底
		}
		if IsInfraService(name) {
			continue
		}
		return *target.Port, name
	}
	return fallback, ""
}

// EntryPortFor 是**给调用方用的那一档**：只有"当前主端口确实落在基础设施服务上"时才改用
// 入口端口，其余情形**原样返回 `current`**。
//
// 为什么必须这么窄（金标当场教的一课）：`backfill` 的 `port_from_facts_wins_over_procs` 冻着
// "`facts.port` 优先于进程端口"这条契约 —— 第一版无条件用 `EntryPort` 覆盖，那条立刻红
// （`port 7777` 被换成了 3000）。改成"只修**已知错**的那一种"之后：
//
//	· yudao 现场（`facts.port=13306`，服务名 `mysql` 命中基础设施）⇒ 改成 `48080` ✅
//	· 普通项目（`facts.port` 落在业务服务上、或那个端口找不到归属）⇒ **一个字不动** ✅
func EntryPortFor(targets []models.HealthTarget, current int) int {
	if current != 0 && !currentIsInfra(targets, current) {
		return current
	}
	entry, service := EntryPort(targets)
	if entry == 0 || service == "" {
		return current // 没识别出业务服务 ⇒ 宁可不动，也不静默换一个
	}
	return entry
}

// EntryPortIsInfra 判断"这个端口在健康目标里挂在基础设施服务上"（薄转发 `currentIsInfra`）。
//
// v0.56.107（在册缺陷③）：`web` 那一层需要**同一个判据**来裁决"登记表的入口端口该不该换"，
// 而那张表只在这里有一份 —— 导出的是**判据**，不是第二张表（同 `IsInfraService` 的理由）。
// **找不到归属 ⇒ false**（说不清就不算基础设施，调用方据此保持原值）。
func EntryPortIsInfra(targets []models.HealthTarget, port int) bool {
	return currentIsInfra(targets, port)
}

// currentIsInfra 判断"当前这个主端口"挂在哪个服务上、那个服务是不是基础设施。
// **找不到归属就不算基础设施**（保守：说不清就照旧）。
func currentIsInfra(targets []models.HealthTarget, current int) bool {
	for _, target := range targets {
		if target.Port == nil || *target.Port != current {
			continue
		}
		if target.ComposeService == nil {
			return false
		}
		return IsInfraService(*target.ComposeService)
	}
	return false
}
