package deps

// 依赖探测（参考实现 `deps/detect.py`，322 行）：从项目配置**静态**提取部署所需的服务依赖。
//
// 四条探测路子（对应四种技术栈）：
//
//	Spring   `application*.yml|yaml|properties` 的 datasource URL + username/password（**精确参数**）
//	Maven    `pom.xml` 里的连接器依赖（mysql-connector / postgresql / spring-data-redis…）（类型提示）
//	Python   `requirements.txt` 驱动（pymysql / psycopg2 / redis…）（类型提示）
//	Node     `package.json` 的 dependencies/devDependencies（类型提示）
//
// 合并语义（`_merge_prefer_exact`，**一处历史 bug 的修法**）：同 kind 精确项优先，
// 提示项作补充 —— 原实现"spring 命中即返回"会让 Spring 项目 pom 里的其他依赖全部漏编。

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

// ── 正则（与参考实现逐条对齐）───────────────────────────────────────────────
//
// **登记在案**：Go 的 `\d` / `\s` / `\w` 只认 ASCII，Python 是 Unicode 语义
// （同 intake / sandbox / tools / verify / selfcheck 那几批）。下面几条都用了显式字符类，
// 所以这一档差异在这里不会显现。

var (
	// jdbcRe 复刻 `_JDBC_RE`。
	jdbcRe = regexp.MustCompile(`(?i)jdbc:(mysql|postgresql|mariadb|sqlserver|clickhouse)://([^:/?#]+)(?::(\d+))?(?:/([^?]+))?`)
	// oracleJDBCRe 复刻 `_ORACLE_JDBC_RE`（Oracle 风格与标准 JDBC URL 不同，单独解析）。
	oracleJDBCRe = regexp.MustCompile(`(?i)jdbc:oracle:(?:thin|oci):@(?://)?([^:/?#]+)(?::(\d+))?(?:/[^?#]+)?`)
	// mssqlDBRe 复刻 `_MSSQL_DB_RE`。
	mssqlDBRe = regexp.MustCompile(`(?i)databaseName=([^;?]+)`)
	// mongoURIRe 复刻 `_MONGO_URI_RE`。
	mongoURIRe = regexp.MustCompile(`(?i)mongodb(?:\+srv)?://([^:/?#]+)(?::(\d+))?`)
	// esURIRe 复刻 `_ES_URI_RE`。
	esURIRe = regexp.MustCompile(`(?i)https?://([^:/?#]+)(?::(\d+))?`)
	// kvRe 复刻 `_parse_simple_kv` 里那句 `re.match(r"(\s*)([A-Za-z0-9_.\-]+)\s*[:=]\s*(.*)$", s)`。
	kvRe = regexp.MustCompile(`^(\s*)([A-Za-z0-9_.\-]+)\s*[:=]\s*(.*)$`)
)

// mavenChecks 复刻 `scan_maven_pom` 里的 `checks` 字典（**顺序 = 声明序**，产物顺序由它决定）。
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

// requirementsNeedles 复刻 `scan_requirements` 里的那个元组（**顺序 = 声明序**）。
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

// nodeDepNeedles 复刻 `_NODE_DEP_NEEDLES`（Node 客户端库 → 依赖类型）。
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

// ScanSpringConfigs 复刻 `scan_spring_configs`：
// 解析 `application*.yml/properties` 的 `spring.datasource.url` / username / password，
// 以及 mongo / kafka / elasticsearch 连接。
//
// 三次 `rglob` 的**顺序**是契约（yml → yaml → properties），且都在任何一次 `read_text` 之前。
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
			// **登记在案（死分支）**：参考实现这里是 `int(m.group(3) or DEP_KINDS[kind][1])`
			// —— 驱动不在 `DEP_KINDS` 且 URL 里**没写端口**时会抛 `KeyError`。但 `_JDBC_RE`
			// 只认 `mysql|postgresql|mariadb|sqlserver|clickhouse` 五个驱动，而它们
			// **全部**在 `JDBC_KIND` → `DEP_KINDS` 里，所以那条 `KeyError` 走不到
			// （§10.4 第 118 条同族：参考实现里的死条目/死分支也要照抄并说明）。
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

// ParseSimpleKV 复刻 `_parse_simple_kv`：properties 与 YAML 嵌套风格通用解析
// （按缩进拼出点分键，两种写法产出同一个键）。
//
// 返回**保序**的键值对（Python 的 dict 保序；§10.4 第 128 条：顺序类契约要编码进数组）。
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

// ScanMavenPom 复刻 `scan_maven_pom`：`[root] + 存在的 LOCAL_SUBDIRS` 各看一个 `pom.xml`。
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

// ScanRequirements 复刻 `scan_requirements`。
//
// **注意子目录那一句与 pom 不同**：参考实现判的是 `(root / n / "requirements.txt").is_file()`
// —— 也就是"**这个文件存在**才算候选"，而 pom 判的是 `(root / n).is_dir()`（§10.4 第 140 条同族）。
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

// ScanNodeDeps 复刻 `scan_node_deps`：从 `package.json` 的 dependencies/devDependencies 探测。
//
// **两条"未捕获异常"的对位**（参考实现会崩，Go 如实交回 error，不静默跳过）：
//   - 顶层 JSON 不是对象 → 参考实现 `data.get(...)` 抛 `AttributeError`；
//   - `dependencies` / `devDependencies` 是**真值但不是映射** → `{**x}` 抛 `TypeError`
//     （空列表 / `null` / `""` 是假值，会走 `or {}` 那条路，不报错）。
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

// pyFalsy 复刻 Python 的真值判定（`None` / `False` / `0` / `""` / 空容器都是假）。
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

// DetectDependencies 复刻 `detect_dependencies`（聚合探测）。
//
// `deploy_method != "local"` → 空（**只给本机直跑的项目编排依赖**）；
// 否则：Spring 配置（精确参数）与 pom/requirements/package.json（类型提示）**全量扫描后合并**。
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

// MergePreferExact 复刻 `_merge_prefer_exact`：同 kind 合并，精确项覆盖同 kind 提示项；
// 跨源按 `kind:port:database` 去重（**保序**）。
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

// Dedupe 复刻 `_dedupe`（参考实现里目前**没有读者** —— 死代码也照抄，§10.4 第 118 条同族）。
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

// DeepSpringConfigs 复刻 `_deep_spring_configs`：Spring 配置可能在任何子目录（backend/server…）。
//
// **两次 `is_dir()` 是两条不同的判据**（§10.4 第 120 条"调用次数本身是契约"）：
// 列表推导里那次决定"要不要把这个子目录算作候选"，循环体里那次决定"要不要真的扫它"。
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

// ComposePathFor 复刻 `compose_path_for(root)`。
func ComposePathFor(root string) string { return hostpath.Concat(root, DepsFileName) }

// ── 常量表（进金标 `constants`）────────────────────────────────────────────

// Constants 把本层的常量表折成保序对象（金标 `constants` 段对账用）。
//
// **形状照抄 Python 的 dict**：`DEP_KINDS` 是"保序 dict，值是二元组"，而保序对象里的
// 键序在 `CanonicalString` 下会被抹平（§10.4 第 128 条）—— 所以这里折成
// `[[kind, [name, port]], …]` 的**数组**，让键序本身进契约。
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

// candidateBases 复刻 `[root] + [root / n for n in LOCAL_SUBDIRS if (root / n).is_dir()]`。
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

// trimQuotes 复刻 `.strip("'\"")`（**只去首尾**，不是去全部）。
func trimQuotes(text string) string {
	return strings.Trim(text, "'\"")
}

// containsAny 复刻 `any(n in text for n in needles)`。
func containsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// partition 复刻 `str.partition(":")`（返回 (head, sep, tail)，无分隔符时 tail 为空）。
func partition(text string, sep string) (string, string) {
	index := strings.Index(text, sep)
	if index < 0 {
		return text, ""
	}
	return text[:index], text[index+len(sep):]
}

// lastSegment 复刻 `s.split("/", n)[-1]`。
func lastSegment(text string, sep string, limit int) string {
	parts := strings.SplitN(text, sep, limit+1)
	return parts[len(parts)-1]
}

// isASCIIDigits 复刻 `str.isdigit()` 的 ASCII 那一档（§10.4 第 119 条同族：Python 认 Unicode 数字）。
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

// itoa 复刻 `str(int)`（本层要它进 `kind:port:database` 那个去重键与 compose 端口串）。
func itoa(value int) string { return strconv.Itoa(value) }
