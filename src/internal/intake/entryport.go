package intake

import (
	"strings"

	"deployfix/src/internal/models"
)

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
			fallback = *target.Port
		}
		if IsInfraService(name) {
			continue
		}
		return *target.Port, name
	}
	return fallback, ""
}

func EntryPortFor(targets []models.HealthTarget, current int) int {
	if current != 0 && !currentIsInfra(targets, current) {
		return current
	}
	entry, service := EntryPort(targets)
	if entry == 0 || service == "" {
		return current
	}
	return entry
}

func EntryPortIsInfra(targets []models.HealthTarget, port int) bool {
	return currentIsInfra(targets, port)
}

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
