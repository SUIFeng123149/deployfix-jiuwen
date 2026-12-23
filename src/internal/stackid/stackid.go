// Package stackid 是**编排声明层**（L2）的技术栈/镜像识别 —— 用户第 2 条
// 「部署成功卡中的技术栈和镜像依然没有数据填充，技术栈的识别方案需要重新设计」。
//
// # 为什么要另起一层（而不是改 L1）
//
// L1（`internal/intake.DetectStacks`）只认仓库里的**依赖清单**（8 类）与 7 个写死的子目录名，
// `detect` 金标域有 313 例逐例冻着 `calls`。对**纯 compose 工程**（内置模板生成的
// redis/flink/grafana 就是）它恒为 `unknown` ⇒ 卡片上「技术栈」画 `—`。
// 所以这一批**一个字都不动 L1**，另起一层看**编排声明**：
//
//	compose 的 `image:`（复用 `selfcheck.ComposeFacts` 的第二个返回值）
//	Dockerfile 的 `FROM`（复用 `intake.ImageKind` 那张表的同一口径）
//
// # 两条硬纪律
//
//   - **只许映射到既有名字**：`models.StackPriority` 被 `models` 金标域冻着（不能新增栈名），
//     所以白名单里的值是"既有 8 类栈名"或"镜像族名"（`redis:7-alpine` → `redis`，§5 Q12）。
//   - **认不出就只留镜像**：绝不硬猜（`unknown` 一词不进这一层 —— 它属于 L1 的口径）。
package stackid

import (
	"slices"
	"strings"

	"deployfix/src/internal/pyjson"
)

// Evidence 是 L2 的证据包（进终局 payload 的新顶层键；**不许写进 `facts_of`**，
// `detect` 域 6 处 `facts_of` 与 `webapi` 的逐字节键序都冻着）。
type Evidence struct {
	Images  []string // 编排声明里的镜像（原样，保序去重）
	Stacks  []string // 由镜像白名单映射出来的展示名（既有栈名 / 镜像族名）
	Sources []string // 每条证据的来源（人看的：`compose:<路径>` / `dockerfile:<路径>`）
}

// Empty 空证据（没有任何编排声明时用它，而不是 nil —— 形状稳定）。
func Empty() Evidence { return Evidence{Images: []string{}, Stacks: []string{}, Sources: []string{}} }

// IsEmpty 有没有东西（`stack_evidence` 那一格要不要带内容）。
func (e Evidence) IsEmpty() bool { return len(e.Images) == 0 && len(e.Stacks) == 0 }

// Add 收一批镜像（`source` 是来源标签）；保序去重、空串不算。
func (e *Evidence) Add(source string, images []string) {
	added := false
	for _, raw := range images {
		image := strings.TrimSpace(raw)
		if image == "" || slices.Contains(e.Images, image) {
			continue
		}
		e.Images = append(e.Images, image)
		if name, ok := Family(image); ok && !slices.Contains(e.Stacks, name) {
			e.Stacks = append(e.Stacks, name)
		}
		added = true
	}
	if added && source != "" && !slices.Contains(e.Sources, source) {
		e.Sources = append(e.Sources, source)
	}
}

// Object 折成 payload 里的那一格（键序固定，前端按它读）。
func (e Evidence) Object() *pyjson.Object {
	images := e.Images
	if images == nil {
		images = []string{}
	}
	stacks := e.Stacks
	if stacks == nil {
		stacks = []string{}
	}
	sources := e.Sources
	if sources == nil {
		sources = []string{}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("images", pyjson.AsList(images)),
		pyjson.F("stacks", pyjson.AsList(stacks)),
		pyjson.F("sources", pyjson.AsList(sources)),
	)
}

// Family 镜像引用 → 展示名（白名单；认不出 → `false`，**只留镜像**）。
//
// 口径：先取"仓库名"（去掉 registry host / 命名空间 / tag / digest），再查表；
// 查不到就用"最后两段"再查一次（`mcr.microsoft.com/mssql/server` ⇒ `mssql/server`）。
func Family(image string) (string, bool) {
	for _, candidate := range candidates(image) {
		if name, ok := imageFamilies[candidate]; ok {
			return name, true
		}
	}
	return "", false
}

// candidates 逐级放宽的候选键（都小写）。
func candidates(image string) []string {
	text := strings.ToLower(strings.TrimSpace(image))
	if text == "" {
		return nil
	}
	// 去掉 digest（`@sha256:…`）与 tag（**注意别把 registry 的端口当 tag**）
	if index := strings.Index(text, "@"); index >= 0 {
		text = text[:index]
	}
	parts := strings.Split(text, "/")
	last := parts[len(parts)-1]
	if index := strings.LastIndex(last, ":"); index >= 0 {
		last = last[:index]
	}
	out := []string{last}
	if len(parts) >= 2 {
		// 最后两段（`mssql/server`、`clickhouse/clickhouse-server` 这类）
		prev := parts[len(parts)-2]
		if index := strings.LastIndex(prev, ":"); index >= 0 {
			prev = prev[:index] // `localhost:5000/foo` 这种端口写法
		}
		out = append(out, prev+"/"+last)
	}
	return out
}

// imageFamilies 是白名单。**值只有两种**：`models.StackPriority` 里已有的 8 类栈名，
// 或者镜像族名（§5 Q12：`redis:7-alpine` → `redis`；纯 compose 工程至少要看得见"是什么"）。
//
// ⚠ 加条目之前先问：这是在**认栈**（8 类之一）还是在**报镜像族**？两者都不许硬猜 ——
// 认不出就让它只出现在「镜像」那一行。
var imageFamilies = map[string]string{
	// 8 类技术栈的官方/常见基础镜像 → **既有栈名**
	"node": "node", "python": "python", "golang": "go", "go": "go",
	"openjdk": "java", "eclipse-temurin": "java", "amazoncorretto": "java",
	"adoptopenjdk": "java", "maven": "java", "gradle": "java",
	// 微软官方仓库的"最后两段"形态（`mcr.microsoft.com/openjdk/jdk`、`…/dotnet/sdk`）
	"openjdk/jdk": "java", "jdk": "java",
	"dotnet/sdk": "dotnet", "dotnet/runtime": "dotnet", "dotnet/aspnet": "dotnet",
	"rust": "rust", "dotnet": "dotnet", "ruby": "ruby", "php": "php",
	// 纯 compose 工程常见的中间件/服务镜像族 → **镜像族名**（不是技术栈）
	"redis": "redis", "mysql": "mysql", "mariadb": "mariadb", "postgres": "postgres",
	"pgvector": "pgvector", "memcached": "memcached", "rabbitmq": "rabbitmq",
	"kafka": "kafka", "mongo": "mongo", "elasticsearch": "elasticsearch",
	"opensearch": "opensearch", "clickhouse-server": "clickhouse",
	"clickhouse/clickhouse-server": "clickhouse",
	"minio":                        "minio", "minio/minio": "minio", "qdrant": "qdrant", "qdrant/qdrant": "qdrant",
	"nginx": "nginx", "grafana": "grafana", "grafana/grafana": "grafana",
	"nacos-server": "nacos", "nacos/nacos-server": "nacos",
	"wordpress": "wordpress", "ollama": "ollama", "ollama/ollama": "ollama",
	"portainer-ce": "portainer", "portainer/portainer-ce": "portainer",
	"flink": "flink", "apache/flink": "flink",
	"oracle-free": "oracle", "gvenzl/oracle-free": "oracle",
	"mssql/server": "mssql",
	"etcd":         "etcd", "zookeeper": "zookeeper", "cassandra": "cassandra",
	"influxdb": "influxdb", "prometheus": "prometheus", "jenkins": "jenkins",
}
