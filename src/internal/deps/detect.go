package deps

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/services"
)

var (
	jdbcRe       = regexp.MustCompile(`(?i)jdbc:(mysql|postgresql|mariadb|sqlserver|clickhouse)://([^:/?#]+)(?::(\d+))?(?:/([^?]+))?`)
	oracleJDBCRe = regexp.MustCompile(`(?i)jdbc:oracle:(?:thin|oci):@(?://)?([^:/?#]+)(?::(\d+))?(?:/[^?#]+)?`)
	mssqlDBRe    = regexp.MustCompile(`(?i)databaseName=([^;?]+)`)
	mongoURIRe   = regexp.MustCompile(`(?i)mongodb(?:\+srv)?://([^:/?#]+)(?::(\d+))?`)
	esURIRe      = regexp.MustCompile(`(?i)https?://([^:/?#]+)(?::(\d+))?`)
	kvRe         = regexp.MustCompile(`^(\s*)([A-Za-z0-9_.\-]+)\s*[:=]\s*(.*)$`)
)

var mavenChecks = []struct {
	Kind    string
	Needles []string
}{
	{"mysql", []string{"com.mysql", "mysql-connector"}},
	{"mariadb", []string{"org.mariadb", "mariadb-java", "mariadb"}},
	{"postgres", []string{"org.postgresql", "postgresql"}},
	{"pgvector", []string{"pgvector", "com.pgvector"}},
	{"mssql", []string{"mssql-jdbc", "com.microsoft.sqlserver"}},
	{"oracle", []string{"ojdbc", "com.oracle.database"}},
	{"redis", []string{"spring-boot-starter-data-redis", "jedis"}},
	{"rabbitmq", []string{"spring-boot-starter-amqp", "rabbitmq-client"}},
	{"mongo", []string{"spring-boot-starter-data-mongodb", "mongodb-driver", "org.mongodb"}},
	{"elasticsearch", []string{"spring-boot-starter-data-elasticsearch",
		"elasticsearch-rest-high-level-client", "elasticsearch-java", "co.elastic.clients"}},
	{"opensearch", []string{"opensearch-java", "opensearch-rest-client", "opensearch-spring-boot"}},
	{"clickhouse", []string{"clickhouse-jdbc", "com.clickhouse"}},
	{"kafka", []string{"spring-kafka", "kafka-clients"}},
	{"memcached", []string{"spymemcached", "memcached-client"}},
	{"qdrant", []string{"qdrant", "io.qdrant"}},
}

var requirementsNeedles = []struct {
	Needle string
	Kind   string
}{
	{"pymysql", "mysql"}, {"mariadb", "mariadb"},
	{"pymongo", "mongo"}, {"psycopg", "postgres"},
	{"pgvector", "pgvector"}, {"pymssql", "mssql"},
	{"oracledb", "oracle"},
	{"redis", "redis"}, {"pika", "rabbitmq"},
	{"minio", "minio"}, {"elasticsearch", "elasticsearch"},
	{"opensearch-py", "opensearch"},
	{"clickhouse-driver", "clickhouse"},
	{"clickhouse-connect", "clickhouse"},
	{"kafka-python", "kafka"}, {"confluent-kafka", "kafka"},
	{"aiokafka", "kafka"}, {"pymemcache", "memcached"},
	{"qdrant-client", "qdrant"},
}

var nodeDepNeedles = []struct {
	Needle string
	Kind   string
}{
	{"mysql2", "mysql"}, {"mysql", "mysql"},
	{"mariadb", "mariadb"},
	{"pg", "postgres"}, {"pg-promise", "postgres"},
	{"@pgvector/pg", "pgvector"},
	{"mssql", "mssql"}, {"tedious", "mssql"},
	{"oracledb", "oracle"},
	{"mongoose", "mongo"}, {"mongodb", "mongo"},
	{"redis", "redis"}, {"ioredis", "redis"},
	{"amqplib", "rabbitmq"},
	{"@elastic/elasticsearch", "elasticsearch"},
	{"@opensearch-project/opensearch", "opensearch"},
	{"@clickhouse/client", "clickhouse"},
	{"kafkajs", "kafka"},
	{"memcached", "memcached"},
	{"@qdrant/js-client-rest", "qdrant"},
}

// ── Spring 配置探测 ────────────────────────────────────────────────────────

func ScanSpringConfigs(d Deps, root string) []Dependency {
	out := []Dependency{}
	files := []string{}
	files = append(files, d.FS.Rglob(root, "application*.yml")...)
	files = append(files, d.FS.Rglob(root, "application*.yaml")...)
	files = append(files, d.FS.Rglob(root, "application*.properties")...)
	for _, path := range files {
		raw, err := d.FS.ReadText(path)
		if err != nil {
			continue // `except OSError: continue`
		}
		name := hostpath.Name(path)
		pairs := ParseSimpleKV(raw)
		table := func(key string) string {
			for _, pair := range pairs {
				if pair[0] == key {
					return pair[1]
				}
			}
			return ""
		}
		// ── 关系型数据库（原有）──
		url := trimQuotes(pyOr(pyOr(table("spring.datasource.url"), table("datasource.url")), ""))
		if match := jdbcRe.FindStringSubmatch(url); match != nil {
			kind := JDBCKindOf(match[1])
			database := match[4]
			if kind == "mssql" && database == "" {
				if dbMatch := mssqlDBRe.FindStringSubmatch(url); dbMatch != nil {
					database = dbMatch[1]
				}
			}
			defaults, _ := DepKindOf(kind)
			port := defaults.Port
			if match[3] != "" {
				port = atoiOr(match[3], defaults.Port)
			}
			out = append(out, Dependency{
				Kind: kind, Port: port, Database: database,
				User:     trimQuotes(table("spring.datasource.username")),
				Password: trimQuotes(table("spring.datasource.password")),
				Source:   name, Host: match[2],
			})
		}
		// ── Oracle：`jdbc:oracle:thin:@//host:1521/service`（非标准 JDBC URL）──
		if match := oracleJDBCRe.FindStringSubmatch(url); match != nil {
			defaults, _ := DepKindOf("oracle")
			port := defaults.Port
			if match[2] != "" {
				port = atoiOr(match[2], defaults.Port)
			}
			parts := strings.Split(url, "/")
			last := parts[len(parts)-1]
			last = strings.Split(last, "?")[0]
			out = append(out, Dependency{
				Kind: "oracle", Port: port, Database: last,
				User:     trimQuotes(table("spring.datasource.username")),
				Password: trimQuotes(table("spring.datasource.password")),
				Source:   name, Host: match[1],
			})
		}
		// ── MongoDB `spring.data.mongodb.uri` ──
		mongoURI := trimQuotes(pyOr(pyOr(table("spring.data.mongodb.uri"),
			table("spring.data.mongodb.host")), ""))
		if match := mongoURIRe.FindStringSubmatch(mongoURI); match != nil {
			defaults, _ := DepKindOf("mongo")
			port := defaults.Port
			if match[2] != "" {
				port = atoiOr(match[2], defaults.Port)
			}
			database := ""
			if strings.Contains(mongoURI, "/") {
				database = pytext.TruncateRunes(lastSegment(mongoURI, "/", 3), 40)
			}
			out = append(out, Dependency{
				Kind: "mongo", Port: port,
				User:     trimQuotes(table("spring.data.mongodb.username")),
				Password: trimQuotes(table("spring.data.mongodb.password")),
				Database: database, Source: name, Host: match[1],
			})
		}
		// ── Kafka `spring.kafka.bootstrap-servers` ──
		for _, pair := range pairs {
			if strings.Contains(pair[0], "bootstrap-servers") && strings.TrimSpace(pair[1]) != "" {
				hostPort := trimQuotes(strings.TrimSpace(strings.Split(pair[1], ",")[0]))
				host, portPart := partition(hostPort, ":")
				if host != "" {
					defaults, _ := DepKindOf("kafka")
					port := defaults.Port
					if isASCIIDigits(portPart) {
						port = atoiOr(portPart, defaults.Port)
					}
					out = append(out, Dependency{
						Kind: "kafka", Port: port, Source: name,
						Host: strings.Trim(host, "[]"),
					})
				}
				break
			}
		}
		// ── Elasticsearch `spring.elasticsearch.uris` ──
		for _, pair := range pairs {
			if strings.Contains(pair[0], "elasticsearch") && strings.Contains(pair[1], "http") {
				if match := esURIRe.FindStringSubmatch(pair[1]); match != nil {
					defaults, _ := DepKindOf("elasticsearch")
					port := defaults.Port
					if match[2] != "" {
						port = atoiOr(match[2], defaults.Port)
					}
					out = append(out, Dependency{Kind: "elasticsearch", Port: port,
						Source: name, Host: match[1]})
				}
				break
			}
		}
	}
	return out
}

func ParseSimpleKV(raw string) [][2]string {
	kv := [][2]string{}
	type frame struct {
		indent int
		name   string
	}
	stack := []frame{}
	indexOf := func(key string) int {
		for index, pair := range kv {
			if pair[0] == key {
				return index
			}
		}
		return -1
	}
	for _, line := range strings.Split(raw, "\n") {
		example := strings.TrimRight(line, " \t\n\v\f\r")
		if strings.TrimSpace(example) == "" || strings.HasPrefix(strings.TrimLeft(example, " \t"), "#") {
			continue
		}
		match := kvRe.FindStringSubmatch(example)
		if match == nil {
			continue
		}
		indent := len([]rune(match[1]))
		name := match[2]
		value := trimQuotes(strings.TrimSpace(match[3]))
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		key := name
		if len(stack) > 0 {
			parts := make([]string, 0, len(stack)+1)
			for _, item := range stack {
				parts = append(parts, item.name)
			}
			parts = append(parts, name)
			key = strings.Join(parts, ".")
		}
		if value != "" {
			if at := indexOf(key); at >= 0 {
				kv[at][1] = value
			} else {
				kv = append(kv, [2]string{key, value})
			}
		} else {
			stack = append(stack, frame{indent: indent, name: name})
		}
	}
	return kv
}

// ── pom / requirements / package.json ──────────────────────────────────────

func ScanMavenPom(d Deps, root string) []Dependency {
	found := []Dependency{}
	for _, base := range candidateBases(d, root) {
		pom := hostpath.Concat(base, "pom.xml")
		if !d.FS.IsFile(pom) {
			continue
		}
		text, err := d.FS.ReadText(pom)
		if err != nil {
			continue
		}
		for _, check := range mavenChecks {
			if containsAny(text, check.Needles) {
				defaults, _ := DepKindOf(check.Kind)
				found = append(found, Dependency{Kind: check.Kind, Port: defaults.Port,
					Source: hostpath.Name(pom)})
			}
		}
	}
	return found
}

func ScanRequirements(d Deps, root string) []Dependency {
	found := []Dependency{}
	bases := []string{root}
	for _, name := range LocalSubdirs {
		sub := hostpath.Concat(root, name)
		if d.FS.IsFile(hostpath.Concat(sub, "requirements.txt")) {
			bases = append(bases, sub)
		}
	}
	for _, base := range bases {
		path := hostpath.Concat(base, "requirements.txt")
		text, err := d.FS.ReadText(path)
		if err != nil {
			continue
		}
		for _, row := range requirementsNeedles {
			if strings.Contains(text, row.Needle) {
				defaults, _ := DepKindOf(row.Kind)
				found = append(found, Dependency{Kind: row.Kind, Port: defaults.Port,
					Source: hostpath.Name(path)})
			}
		}
	}
	return found
}

func ScanNodeDeps(d Deps, root string) ([]Dependency, error) {
	found := []Dependency{}
	files := []string{hostpath.Concat(root, "package.json")}
	for _, name := range LocalSubdirs {
		candidate := hostpath.Concat(hostpath.Concat(root, name), "package.json")
		if d.FS.IsFile(candidate) {
			files = append(files, candidate)
		}
	}
	for _, path := range files {
		text, err := d.FS.ReadText(path)
		if err != nil {
			continue
		}
		var data any
		if err := json.Unmarshal([]byte(text), &data); err != nil {
			continue // `except (OSError, ValueError): continue`
		}
		table, ok := data.(map[string]any)
		if !ok {
			return nil, &NonMappingJSONError{Path: path, What: "顶层 JSON 不是对象"}
		}
		merged := map[string]any{}
		for _, section := range []string{"dependencies", "devDependencies"} {
			raw, present := table[section]
			if !present || pyFalsy(raw) {
				continue
			}
			sectionTable, ok := raw.(map[string]any)
			if !ok {
				return nil, &NonMappingJSONError{Path: path,
					What: section + " 不是映射"}
			}
			for key, value := range sectionTable {
				merged[key] = value
			}
		}
		for _, row := range nodeDepNeedles {
			if _, present := merged[row.Needle]; present {
				defaults, _ := DepKindOf(row.Kind)
				found = append(found, Dependency{Kind: row.Kind, Port: defaults.Port,
					Source: hostpath.Name(path)})
			}
		}
	}
	return found, nil
}

// NonMappingJSONError 是那两处 `AttributeError` / `TypeError` 的对位。
type NonMappingJSONError struct {
	Path string
	What string
}

func (e *NonMappingJSONError) Error() string {
	return e.What + "：" + e.Path
}

func pyFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case float64:
		return typed == 0
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	}
	return false
}

// ── 聚合 ────────────────────────────────────────────────────────────────────

func DetectDependencies(d Deps, root string, stack string, deployMethod string) ([]Dependency, error) {
	if deployMethod != "local" {
		return []Dependency{}, nil
	}
	exact := DeepSpringConfigs(d, root)
	found := []Dependency{}
	switch stack {
	case "java":
		found = append(found, ScanMavenPom(d, root)...)
	case "python":
		found = append(found, ScanRequirements(d, root)...)
	case "node":
		nodeDeps, err := ScanNodeDeps(d, root)
		if err != nil {
			return nil, err
		}
		found = append(found, nodeDeps...)
	}
	return MergePreferExact(exact, found), nil
}

func MergePreferExact(exact []Dependency, hints []Dependency) []Dependency {
	exactKinds := map[string]bool{}
	for _, item := range exact {
		exactKinds[item.Kind] = true
	}
	merged := []Dependency{}
	seen := map[string]bool{}
	appendOne := func(item Dependency) {
		key := item.Kind + ":" + itoa(item.Port) + ":" + item.Database
		if !seen[key] {
			seen[key] = true
			merged = append(merged, item)
		}
	}
	for _, item := range exact {
		appendOne(item)
	}
	for _, item := range hints {
		if !exactKinds[item.Kind] {
			appendOne(item)
		}
	}
	return merged
}

func Dedupe(items []Dependency) []Dependency {
	seen := map[string]bool{}
	out := []Dependency{}
	for _, item := range items {
		key := item.Kind + ":" + itoa(item.Port) + ":" + item.Database
		if !seen[key] {
			seen[key] = true
			out = append(out, item)
		}
	}
	return out
}

func DeepSpringConfigs(d Deps, root string) []Dependency {
	out := []Dependency{}
	for _, base := range candidateBases(d, root) {
		if !d.FS.IsDir(base) {
			continue
		}
		out = append(out, ScanSpringConfigs(d, base)...)
	}
	return out
}

func ComposePathFor(root string) string { return hostpath.Concat(root, DepsFileName) }

func Constants() *pyjson.Object {
	kinds := []any{}
	for _, kind := range DepKinds {
		row, _ := DepKindOf(kind)
		kinds = append(kinds, []any{kind, []any{row.Name, row.Port}})
	}
	jdbc := []any{}
	for _, row := range JDBCKind {
		jdbc = append(jdbc, []any{row.Driver, row.Kind})
	}
	urlPorts := []any{}
	for _, row := range URLPorts {
		urlPorts = append(urlPorts, []any{row.Kind, row.Port})
	}
	subdirs := []any{}
	for _, name := range LocalSubdirs {
		subdirs = append(subdirs, name)
	}
	depKeys := []any{}
	for _, key := range services.DepKeys {
		depKeys = append(depKeys, key)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("DEP_KINDS", kinds),
		pyjson.F("JDBC_KIND", jdbc),
		pyjson.F("_URL_PORTS", urlPorts),
		pyjson.F("LOCAL_SUBDIRS", subdirs),
		pyjson.F("DEP_KEYS", depKeys),
	)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func candidateBases(d Deps, root string) []string {
	bases := []string{root}
	for _, name := range LocalSubdirs {
		sub := hostpath.Concat(root, name)
		if d.FS.IsDir(sub) {
			bases = append(bases, sub)
		}
	}
	return bases
}

func trimQuotes(text string) string {
	return strings.Trim(text, "'\"")
}

func containsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func partition(text string, sep string) (string, string) {
	index := strings.Index(text, sep)
	if index < 0 {
		return text, ""
	}
	return text[:index], text[index+len(sep):]
}

func lastSegment(text string, sep string, limit int) string {
	parts := strings.SplitN(text, sep, limit+1)
	return parts[len(parts)-1]
}

func isASCIIDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func atoiOr(text string, fallback int) int {
	if !isASCIIDigits(text) {
		return fallback
	}
	value, err := strconv.Atoi(text)
	if err != nil {
		return fallback
	}
	return value
}

func itoa(value int) string { return strconv.Itoa(value) }
