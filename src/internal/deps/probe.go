package deps

// 「这个工程还需要哪些外部服务」的**只读探测**（P0-②，v0.56.103）。
//
// # 它解决什么（两次真实事故的共同根因）
//
// 会话 `se10b382021`（2026-09-30）与 `s9a53d4386f`（2026-10-16）是同一个形状：用户给一个仓库
// 地址、要求"前后端全量部署"，引擎把前端起了起来、`http_probe` 回 200，就（或试图）宣判成功
// —— 而**后端与 MySQL / Redis 一个都没配**。
//
// 探测能力一直都在（`DeepSpringConfigs` / `ScanMavenPom` / `ScanRequirements` / `ScanNodeDeps`
// 全都在本包里，判据也是全的），拦住它的是**两道 `deploy_method == "local"` 的门**：
//
//	caller  `internal/web/run.go`：`if profile.DeployMethod == "local" { …DetectDependencies… }`
//	callee  本包 `DetectDependencies`：第一句就是 `if deployMethod != "local" { return 空 }`
//
// 于是 `unknown`（空目录 clone 那一刻算出来的形态）与 `compose` 这两种形态下，**整个产品没有
// 任何一条路会去问"这个工程依赖什么服务"**。
//
// # 为什么不直接拆 `DetectDependencies` 的那道门（**登记在案的有意取舍**）
//
// `DetectDependencies` 是**金标逐字冻结**的契约面（`deps` 域的 `detect_non_local_empty`
// 用例把"compose ⇒ 空且一次读盘都没有"冻成了 `{deps: [], calls: []}`），而且它现在的语义
// 是"**要不要自动编排**"—— `EnsureDeps` 会真起容器、真写 `deployfix-deps.yml`。
// compose 工程本就不该被自动起中间件（编排文件已经声明了服务），所以那道门对**编排**
// 是对的，错的是它顺带把**探测**也锁死了。
//
// 于是本文件就是那句原则的落点：**探测只读、不受形态限制；编排才有闸门**。
//
//	ProbeServices   新增：只读、不落盘、不起子进程、不受 `deploy_method` 限制（本文件）
//	DetectDependencies 不动：继续管"local 形态下**自动编排**哪些"（`EnsureDeps` 那一侧）
//
// # 与 `DetectDependencies` 的另一处**有意的**不同：四路全扫，不看 `stack`
//
// `DetectDependencies` 按 `switch stack` 只扫一路（java→pom / python→requirements /
// node→package.json），`stack == "unknown"` 时**一路都不扫**（只剩 Spring 配置那一句）。
// 可这个 `stack` 正是"源码还没落地时"算出来的（`BuildProfile` 在空目录 clone 那一刻跑的），
// 而**漏扫的代价**是"以为不需要中间件 ⇒ 中间件一个都不配"（本文件要解决的那件事）。
//
// 所以这里**故意不收 `stack`**：四路都扫一遍（每路各自先在 root + 常见子目录里找自己的清单
// 文件，找不到就是一个 `is_file` 的开销）。多扫一路只是多读一个文件；漏扫一路等于把
// "前后端分离（后端在 `backend/` 下、形态还是 unknown）"这种**最常见的形状**判成"没有依赖"。
//
// # 第三道门：`stack == "go"` 曾经一路都没有
//
// `DetectDependencies` 的 `switch stack` 里**没有 `case "go"`** ⇒ Go 后端（go.mod +
// `github.com/go-sql-driver/mysql`）一个依赖都探不出来。本文件补上 `ScanGoMod`。
//
// 闸门：**一个都不需要**。本文件只调 `Deps.FS` 的读面（`IsFile` / `ReadText` / `Rglob`），
// 与 `intake` 的只读探测同性质 —— 不落盘、不起子进程、不出网。

import (
	"strings"

	"deployfix/src/internal/hostpath"
)

// DetectedService 是只读探测到的一行外部服务（`ProbeServices` 的出参）。
//
// 字段与 `internal/agent.DetectedService` **逐字对齐**（那个包不 import 本包，由 web 侧负责
// 折过去）—— 形状故意保持这么小：`agent.RequiredServices` 只认这三格 + 证据来源。
type DetectedService struct {
	// Kind 依赖类型（`mysql` / `redis` / `kafka` / …，取值域 = `services` 的 `DepKinds`）。
	Kind string
	// Port 生效端口（0 = 表里没有这个类型 ⇒ 照实写 0，**不猜**）。
	Port int
	// Database 库名（只有 Spring 配置那种精确项才给）。
	Database string
	// Source 证据来自哪个文件（`application.yml` / `pom.xml` / `requirements.txt` /
	// `package.json` / `go.mod` —— 与 `Dependency.Source` 同口径，是**文件名**）。
	Source string
}

// goModNeedles 是 `go.mod` / `go.sum` 里的模块名 → 依赖类型（**顺序 = 声明序**，产物顺序由它定）。
//
// 只收**带方言的驱动 / 客户端**：`gorm.io/gorm` 本身判不出方言（它需要 `gorm.io/driver/*`），
// 收了它等于猜。与 `nodeDepNeedles` 同一条纪律（`pg` 收、`sequelize` 不收）。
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

// ScanGoMod 扫 `[root] + 存在的 LOCAL_SUBDIRS` 里的 `go.mod`（形状与 `ScanRequirements` 一致：
// **文件存在才算候选** —— Go 项目的后端常落在 `backend/`、`server/` 这些子目录里）。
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

// ProbeServices 只读探测这个工程需要哪些外部服务（**不受 `deploy_method` 限制**）。
//
// 四路全扫后合并（`MergePreferExact`：同 kind 精确项覆盖提示项，跨源按 `kind:port:database`
// 保序去重）。返回值**保序**、可为空切片（**不是 nil**，长度是契约）。
//
// 失败一律静默跳过（读不了的文件 = 没有这一条证据），与 `ScanSpringConfigs` / `ScanMavenPom`
// 的既有纪律一致：探测错一个文件不该让整条链炸掉。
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
