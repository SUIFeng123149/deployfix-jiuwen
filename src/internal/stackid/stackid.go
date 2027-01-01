package stackid

import (
	"slices"
	"strings"

	"deployfix/src/internal/pyjson"
)

type Evidence struct {
	Images  []string // 编排声明里的镜像（原样，保序去重）
	Stacks  []string // 由镜像白名单映射出来的展示名（既有栈名 / 镜像族名）
	Sources []string
}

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

var imageFamilies = map[string]string{
	"node": "node", "python": "python", "golang": "go", "go": "go",
	"openjdk": "java", "eclipse-temurin": "java", "amazoncorretto": "java",
	"adoptopenjdk": "java", "maven": "java", "gradle": "java",
	// 微软官方仓库的"最后两段"形态（`mcr.microsoft.com/openjdk/jdk`、`…/dotnet/sdk`）
	"openjdk/jdk": "java", "jdk": "java",
	"dotnet/sdk": "dotnet", "dotnet/runtime": "dotnet", "dotnet/aspnet": "dotnet",
	"rust": "rust", "dotnet": "dotnet", "ruby": "ruby", "php": "php",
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
