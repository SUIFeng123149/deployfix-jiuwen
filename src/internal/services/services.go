// Package services 是**服务定义与资源表**（行为等价迁移自 src/deployfix/services/registry.py + 三个 TOML）。
//
// 为什么它是"单一事实来源"：`deps/`（给项目起依赖服务）与 `intake/scaffold`（生成可部署工程）
// 都要描述"同一个组件" —— 镜像与端口只在这里写一次，否则迟早漂移（工作区铁律 4）。
//
// 三个 TOML 由 regen 从 Python 侧**逐字节**拷进来 embed（`versions.toml` / `toolchains.toml` /
// `container_backends.toml`），sha256 写进金标 —— 升级镜像只改 `versions.toml` 一处。
package services

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
)

//go:embed versions.toml
var versionsTOML string

//go:embed toolchains.toml
var toolchainsTOML string

//go:embed container_backends.toml
var containerBackendsTOML string

// Resources 是三个嵌入资源表的原文（键 = 文件名）。
var Resources = map[string]string{
	"versions.toml":           versionsTOML,
	"toolchains.toml":         toolchainsTOML,
	"container_backends.toml": containerBackendsTOML,
}

// versions 是解析后的 versions.toml（缺 [images] 视为资源损坏）。
var versions = mustLoadVersions(versionsTOML)

var images = func() map[string]string {
	out := map[string]string{}
	if raw, ok := versions["images"].(map[string]any); ok {
		for key, value := range raw {
			out[key] = fmt.Sprintf("%v", value)
		}
	}
	return out
}()

func mustLoadVersions(text string) map[string]any {
	var out map[string]any
	if _, err := toml.Decode(text, &out); err != nil {
		panic("services: versions.toml 解析失败（资源表坏了）：" + err.Error())
	}
	if raw, ok := out["images"].(map[string]any); !ok || len(raw) == 0 {
		panic("services: versions.toml 缺少 [images]")
	}
	return out
}

// HealthCheck 是 compose healthcheck 定义。
//
// `Test` 里可用 `{ENV_VAR}` 引用 service_block 构造出的环境变量（如 MSSQL 的 sa 密码）；
// 其它花括号（mongo 的 `{ping:1}`、compose 的 `${VAR}`）由 RenderPlaceholders 原样保留。
type HealthCheck struct {
	Test     []string
	Interval string
	Timeout  string
	Retries  int
}

// ServiceSpec 是一个组件的静态事实。
type ServiceSpec struct {
	Key      string // 唯一标识（= 依赖 kind / 组件 key）
	Title    string
	Category string       // database | cache | queue | search | storage | compute | proxy | ai | ops | monitor | config | app
	Image    string       // 默认镜像（"" = 只做脚手架、不参与依赖编排）
	Ports    []int        // 容器内端口；第一个是主端口（宿主端口默认与它相同）
	Aliases  []string     // 自然语言别名（脚手架匹配用）
	Health   *HealthCheck // 就绪探测（nil = 端口可连即视为就绪）
	Dep      bool         // 是否参与依赖编排（deps/）；false = 仅脚手架组件
}

// 就绪探测（异构形态统一收在这里：shell 命令 / 多元素 CMD / 引用环境变量）。
//
// interval/timeout/retries 的默认值与 Python 的 HealthCheck 数据类一致（**必须显式写**：
// Go 的零值 0 不是 Python 的默认 20，漏一个就等于改行为）。
const (
	defaultInterval = "5s"
	defaultTimeout  = "3s"
	defaultRetries  = 20
)

// defaultHealth 走 Python 数据类的默认值（interval/retries 只有少数几个探测改过）。
func defaultHealth(test ...string) *HealthCheck {
	return &HealthCheck{Test: test, Interval: defaultInterval, Timeout: defaultTimeout, Retries: defaultRetries}
}

var (
	healthSQLPing    = defaultHealth("CMD", "sh", "-c", "mysqladmin ping -h localhost")
	healthPGPing     = defaultHealth("CMD", "sh", "-c", "pg_isready -U postgres")
	healthMongo      = defaultHealth("CMD", "mongosh", "--quiet", "--eval", "db.runCommand({ping:1}).ok")
	healthES         = &HealthCheck{Test: []string{"CMD", "curl", "-sf", "http://localhost:9200/_cluster/health"}, Interval: "10s", Timeout: "5s", Retries: 30}
	healthKafka      = &HealthCheck{Test: []string{"CMD", "/opt/kafka/bin/kafka-broker-api-versions.sh", "--bootstrap-server", "localhost:9092"}, Interval: "10s", Timeout: "10s", Retries: 30}
	healthMinio      = &HealthCheck{Test: []string{"CMD", "curl", "-sf", "http://localhost:9000/minio/health/live"}, Interval: "10s", Timeout: "5s", Retries: 12}
	healthClickhouse = defaultHealth("CMD", "clickhouse-client", "--query", "SELECT 1")
	healthMSSQL      = &HealthCheck{Test: []string{"CMD", "/opt/mssql-tools18/bin/sqlcmd", "-S", "localhost", "-U", "sa", "-P", "{MSSQL_SA_PASSWORD}", "-C", "-Q", "SELECT 1"}, Interval: "10s", Timeout: "5s", Retries: 30}
	healthOracle     = &HealthCheck{Test: []string{"CMD", "healthcheck.sh", "--basic"}, Interval: "10s", Timeout: "5s", Retries: 30}
)

func spec(key, title, category string, ports []int, aliases []string, health *HealthCheck, dep bool) ServiceSpec {
	if aliases == nil {
		aliases = []string{}
	}
	return ServiceSpec{
		Key: key, Title: title, Category: category, Image: images[key],
		Ports: ports, Aliases: aliases, Health: health, Dep: dep,
	}
}

// ServiceOrder 是组件的**声明顺序**（= Python dict 的插入序；`DEP_KEYS` 与界面展示都依赖它）。
var ServiceOrder = []string{
	"mysql", "mariadb", "postgres", "pgvector", "mssql", "oracle", "redis", "memcached",
	"rabbitmq", "kafka", "mongo", "elasticsearch", "opensearch", "clickhouse", "minio",
	"qdrant", "flink", "nginx", "ollama", "portainer", "grafana", "nacos", "wordpress",
}

// Services 是 23 个组件（16 类依赖 + 7 个脚手架专用）。
var Services = map[string]ServiceSpec{
	"mysql":         spec("mysql", "MySQL", "database", []int{3306}, nil, healthSQLPing, true),
	"mariadb":       spec("mariadb", "MariaDB", "database", []int{3306}, nil, healthSQLPing, true),
	"postgres":      spec("postgres", "PostgreSQL", "database", []int{5432}, nil, healthPGPing, true),
	"pgvector":      spec("pgvector", "pgvector", "database", []int{5432}, nil, healthPGPing, true),
	"mssql":         spec("mssql", "SQL Server", "database", []int{1433}, nil, healthMSSQL, true),
	"oracle":        spec("oracle", "Oracle Free", "database", []int{1521}, nil, healthOracle, true),
	"redis":         spec("redis", "Redis", "cache", []int{6379}, []string{"redis", "缓存服务"}, nil, true),
	"memcached":     spec("memcached", "Memcached", "cache", []int{11211}, nil, nil, true),
	"rabbitmq":      spec("rabbitmq", "RabbitMQ", "queue", []int{5672, 15672}, []string{"rabbitmq", "amqp"}, nil, true),
	"kafka":         spec("kafka", "Apache Kafka", "queue", []int{9092}, []string{"apache kafka", "kafka", "消息队列"}, healthKafka, true),
	"mongo":         spec("mongo", "MongoDB", "database", []int{27017}, []string{"mongo", "mongodb"}, healthMongo, true),
	"elasticsearch": spec("elasticsearch", "Elasticsearch", "search", []int{9200}, []string{"elasticsearch", "全文检索"}, healthES, true),
	"opensearch":    spec("opensearch", "OpenSearch", "search", []int{9200}, nil, healthES, true),
	"clickhouse":    spec("clickhouse", "ClickHouse", "database", []int{8123, 9000}, nil, healthClickhouse, true),
	"minio":         spec("minio", "MinIO", "storage", []int{9000, 9001}, []string{"minio", "对象存储"}, healthMinio, true),
	"qdrant":        spec("qdrant", "Qdrant", "search", []int{6333, 6334}, []string{"qdrant", "向量数据库"}, nil, true),
	// ── 脚手架专用（dep=false：可生成工程，但不进依赖编排） ──
	"flink":     spec("flink", "Apache Flink", "compute", []int{8081}, []string{"apache flink", "flink", "实时计算", "流计算"}, nil, false),
	"nginx":     spec("nginx", "Nginx", "proxy", []int{80}, []string{"nginx", "反向代理", "静态站点"}, nil, false),
	"ollama":    spec("ollama", "Ollama", "ai", []int{11434}, []string{"ollama", "本地大模型", "大模型"}, nil, false),
	"portainer": spec("portainer", "Portainer", "ops", []int{9443}, []string{"portainer", "容器管理", "容器面板"}, nil, false),
	"grafana":   spec("grafana", "Grafana", "monitor", []int{3000}, []string{"grafana", "监控面板"}, nil, false),
	"nacos":     spec("nacos", "Nacos", "config", []int{8848, 9848}, []string{"nacos", "配置中心", "注册中心"}, nil, false),
	"wordpress": spec("wordpress", "WordPress", "app", []int{8080}, []string{"wordpress", "博客系统"}, nil, false),
}

// DepKeys 是参与依赖编排的组件（有镜像 **且** dep=true），顺序 = 声明序。
var DepKeys = func() []string {
	out := []string{}
	for _, key := range ServiceOrder {
		spec := Services[key]
		if spec.Image != "" && spec.Dep {
			out = append(out, key)
		}
	}
	return out
}()

var placeholderRe = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// RenderPlaceholders 只替换 `{IDENT}` 形式的占位符，其余花括号原样保留。
//
// 不能用 Go 的 fmt 或 Python 的 `str.format_map`：它们会把 mongo 探测里的 `{ping:1}` 当成
// "带格式说明的占位符"处理，也会动 `${VAR}` 里的部分。
func RenderPlaceholders(text string, values map[string]any) string {
	return placeholderRe.ReplaceAllStringFunc(text, func(match string) string {
		key := placeholderRe.FindStringSubmatch(match)[1]
		if value, ok := values[key]; ok {
			return pyStr(value)
		}
		return match
	})
}

// pyStr 复刻 Python 的 `str(value)`（占位符替换与 version/default 取的就是它）。
//
// 两个易错点（docs/dev/go-architecture.md §10.4）：浮点要按 Python 的 repr（`1.0` 不是 `1`）；
// JSON 解出来的数字是 json.Number，不能落到 `%v` 的默认分支（会变成 `{8080}` 之类的怪东西）。
func pyStr(value any) string {
	switch x := value.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		return x.String()
	case float64:
		return pyjson.FormatFloat(x)
	case float32:
		return pyjson.FormatFloat(float64(x))
	case int:
		return strconv.Itoa(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint:
		return strconv.FormatUint(uint64(x), 10)
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	default:
		return fmt.Sprintf("%v", value)
	}
}

// isFalsy 复刻 Python 的 `if value:`（`x or default` 的语义）。
//
// 存在的意义：`str(entry.get("default") or "")` —— 表里写了 `default = 0` 或 `default = ""`
// 时 Python 给的是 `""`，Go 的 `!= nil` 判断会给出 `"0"`。
func isFalsy(value any) bool {
	switch x := value.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case json.Number:
		f, err := x.Float64()
		return err == nil && f == 0
	case float64:
		return x == 0
	case float32:
		return x == 0
	case int:
		return x == 0
	case int32:
		return x == 0
	case int64:
		return x == 0
	case uint:
		return x == 0
	case uint32:
		return x == 0
	case uint64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	case *pyjson.Object:
		return x == nil || x.Len() == 0
	default:
		return value == nil
	}
}

// pyStrList 复刻 `tuple(str(v) for v in (x or ()))`。
func pyStrList(value any) []string {
	out := []string{}
	switch x := value.(type) {
	case []any:
		for _, item := range x {
			out = append(out, pyStr(item))
		}
	case []string:
		out = append(out, x...)
	}
	return out
}

// ServiceSpecFor 按 key 取组件（strip + lower；找不到返回 nil）。
func ServiceSpecFor(key string) *ServiceSpec {
	spec, ok := Services[strings.ToLower(strings.TrimSpace(key))]
	if !ok {
		return nil
	}
	return &spec
}

// PrimaryPort 返回主端口（spec 的 ports[0]；找不到返回 nil）。
func PrimaryPort(key string) *int {
	spec := ServiceSpecFor(key)
	if spec == nil || len(spec.Ports) == 0 {
		return nil
	}
	return &spec.Ports[0]
}

// SpecImage 返回 spec 声明的镜像（找不到返回 ""）。
func SpecImage(key string) string {
	spec := ServiceSpecFor(key)
	if spec == nil {
		return ""
	}
	return spec.Image
}

// ImageFor 返回 versions.toml 里声明的镜像（**不要求**有 ServiceSpec）。
func ImageFor(key string) string {
	return images[strings.ToLower(strings.TrimSpace(key))]
}

// VersionChoices 是多版本组件的可选版本（versions.toml 的 `[<key>].versions`）。
func VersionChoices(key string) []string {
	entry, _ := versions[strings.ToLower(strings.TrimSpace(key))].(map[string]any)
	if entry == nil || isFalsy(entry["versions"]) {
		return []string{}
	}
	return pyStrList(entry["versions"])
}

// DefaultVersion 是多版本组件的默认版本（缺省返回 ""）。
func DefaultVersion(key string) string {
	entry, _ := versions[strings.ToLower(strings.TrimSpace(key))].(map[string]any)
	if entry == nil || isFalsy(entry["default"]) {
		return ""
	}
	return pyStr(entry["default"])
}

// Images 返回 versions.toml 的 [images] 表（只读副本）。
func Images() map[string]string {
	out := make(map[string]string, len(images))
	for key, value := range images {
		out[key] = value
	}
	return out
}

// ParsedResource 解析任一嵌入的资源表（供 toolchain/capabilities 等后续包使用）。
func ParsedResource(name string) (map[string]any, error) {
	text, ok := Resources[name]
	if !ok {
		return nil, fmt.Errorf("services: 没有这个资源表 %q", name)
	}
	var out map[string]any
	if _, err := toml.Decode(text, &out); err != nil {
		return nil, fmt.Errorf("services: 解析 %s 失败: %w", name, err)
	}
	return out, nil
}

// SpecDump 把 spec 折成"可跨语言比对"的对象（金标与诊断用；键序 = Python 侧的字段序）。
func SpecDump(spec ServiceSpec) *pyjson.Object {
	ports := make([]any, len(spec.Ports))
	for i, port := range spec.Ports {
		ports[i] = port
	}
	aliases := make([]any, len(spec.Aliases))
	for i, alias := range spec.Aliases {
		aliases[i] = alias
	}
	var health any
	if spec.Health != nil {
		test := make([]any, len(spec.Health.Test))
		for i, item := range spec.Health.Test {
			test[i] = item
		}
		health = pyjson.NewObjectFrom(
			pyjson.F("test", test),
			pyjson.F("interval", spec.Health.Interval),
			pyjson.F("timeout", spec.Health.Timeout),
			pyjson.F("retries", spec.Health.Retries),
		)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("key", spec.Key),
		pyjson.F("title", spec.Title),
		pyjson.F("category", spec.Category),
		pyjson.F("image", spec.Image),
		pyjson.F("ports", ports),
		pyjson.F("aliases", aliases),
		pyjson.F("health", health),
		pyjson.F("dep", spec.Dep),
	)
}
