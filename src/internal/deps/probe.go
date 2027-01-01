package deps

import (
	"strings"

	"deployfix/src/internal/hostpath"
)

type DetectedService struct {
	// Kind 依赖类型（`mysql` / `redis` / `kafka` / …，取值域 = `services` 的 `DepKinds`）。
	Kind string
	Port int
	// Database 库名（只有 Spring 配置那种精确项才给）。
	Database string
	Source   string
}

var goModNeedles = []struct {
	Needle string
	Kind   string
}{
	{"github.com/go-sql-driver/mysql", "mysql"},
	{"gorm.io/driver/mysql", "mysql"},
	{"github.com/jackc/pgx", "postgres"},
	{"github.com/lib/pq", "postgres"},
	{"gorm.io/driver/postgres", "postgres"},
	{"github.com/jackc/pgvector", "pgvector"},
	{"github.com/microsoft/go-mssqldb", "mssql"},
	{"github.com/denisenkom/go-mssqldb", "mssql"},
	{"github.com/sijms/go-ora", "oracle"},
	{"github.com/godror/godror", "oracle"},
	{"github.com/redis/go-redis", "redis"},
	{"github.com/gomodule/redigo", "redis"},
	{"github.com/bradfitz/gomemcache", "memcached"},
	{"github.com/rabbitmq/amqp091-go", "rabbitmq"},
	{"github.com/streadway/amqp", "rabbitmq"},
	{"go.mongodb.org/mongo-driver", "mongo"},
	{"github.com/elastic/go-elasticsearch", "elasticsearch"},
	{"github.com/opensearch-project/opensearch-go", "opensearch"},
	{"github.com/ClickHouse/clickhouse-go", "clickhouse"},
	{"github.com/segmentio/kafka-go", "kafka"},
	{"github.com/IBM/sarama", "kafka"},
	{"github.com/Shopify/sarama", "kafka"},
	{"github.com/minio/minio-go", "minio"},
	{"github.com/qdrant/go-client", "qdrant"},
}

func ScanGoMod(d Deps, root string) []Dependency {
	found := []Dependency{}
	bases := []string{root}
	for _, name := range LocalSubdirs {
		sub := hostpath.Concat(root, name)
		if d.FS.IsFile(hostpath.Concat(sub, "go.mod")) {
			bases = append(bases, sub)
		}
	}
	for _, base := range bases {
		path := hostpath.Concat(base, "go.mod")
		text, err := d.FS.ReadText(path)
		if err != nil {
			continue
		}
		for _, row := range goModNeedles {
			if strings.Contains(text, row.Needle) {
				defaults, _ := DepKindOf(row.Kind)
				found = append(found, Dependency{Kind: row.Kind, Port: defaults.Port,
					Source: hostpath.Name(path)})
			}
		}
	}
	return found
}

func ProbeServices(d Deps, root string) []DetectedService {
	exact := DeepSpringConfigs(d, root)
	hints := []Dependency{}
	hints = append(hints, ScanMavenPom(d, root)...)
	hints = append(hints, ScanRequirements(d, root)...)
	if nodeDeps, err := ScanNodeDeps(d, root); err == nil {
		hints = append(hints, nodeDeps...)
	}
	hints = append(hints, ScanGoMod(d, root)...)

	merged := MergePreferExact(exact, hints)
	out := make([]DetectedService, 0, len(merged))
	for _, item := range merged {
		port := item.Port
		if port == 0 {
			// 提示项给的 Port 已经是表里的默认值（`DEP_KINDS[kind][1]`）；精确项若没写端口，
			// 这里补齐一次。补不出（表里没这个类型）就照实写 0。
			if row, present := DepKindOf(item.Kind); present {
				port = row.Port
			}
		}
		out = append(out, DetectedService{Kind: item.Kind, Port: port,
			Database: item.Database, Source: item.Source})
	}
	return out
}
