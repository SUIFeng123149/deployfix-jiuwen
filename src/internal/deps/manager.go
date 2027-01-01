package deps

import (
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/services"
)

const (
	UpTimeoutSeconds   = 300
	DownTimeoutSeconds = 180
	// WaitPortTimeoutSeconds 是 `_wait_port` 的默认等待窗口（`timeout_s=90.0`）。
	WaitPortTimeoutSeconds      = 90.0
	WaitPortProbeTimeoutSeconds = 2.0
	WaitPortSleepSeconds        = 2.0
	// EnsureDepsWaitSeconds 是 `ensure_deps` 给的等待窗口（`timeout_s=120`）。
	EnsureDepsWaitSeconds = 120.0
)

func HealthcheckBlock(health *services.HealthCheck, environment *pyjson.Object) *pyjson.Object {
	tests := []any{}
	for _, item := range health.Test {
		tests = append(tests, services.RenderPlaceholders(item, objectToMap(environment)))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("test", tests),
		pyjson.F("interval", health.Interval),
		pyjson.F("timeout", health.Timeout),
		pyjson.F("retries", health.Retries),
	)
}

func ServiceBlock(kind string, dep Dependency, serviceName string,
	hostBase *int) (*pyjson.Object, error) {
	spec := services.ServiceSpecFor(kind)
	if spec == nil || spec.Image == "" {
		return nil, &UnknownKindError{Kind: kind, Reason: "未知依赖类型"}
	}
	base := 0
	switch {
	case hostBase != nil:
		base = *hostBase
	default:
		row, present := DepKindOf(kind)
		if !present {
			return nil, &UnknownKindError{Kind: kind, Reason: "依赖编排表里没有这个类型"}
		}
		base = pyOrInt(dep.Port, row.Port)
	}

	environment := pyjson.NewObject()
	switch kind {
	case "mysql":
		// MySQL 8 官方镜像禁止 `MYSQL_USER=root`（入口脚本直接拒绝，容器崩溃循环）
		environment = pyjson.NewObjectFrom(
			pyjson.F("MYSQL_ROOT_PASSWORD", pyOr(dep.Password, "deployfix-root")),
			pyjson.F("MYSQL_DATABASE", pyOr(dep.Database, "app")),
		)
		if dep.User != "" && dep.User != "root" {
			environment.Set("MYSQL_USER", dep.User)
			environment.Set("MYSQL_PASSWORD", pyOr(dep.Password, "deployfix-pass"))
		}
	case "postgres", "pgvector":
		environment = pyjson.NewObjectFrom(
			pyjson.F("POSTGRES_PASSWORD", pyOr(dep.Password, "deployfix-pass")),
			pyjson.F("POSTGRES_USER", pyOr(dep.User, "postgres")),
			pyjson.F("POSTGRES_DB", pyOr(dep.Database, "app")),
		)
	case "redis", "memcached", "qdrant":
		environment = pyjson.NewObject()
	case "rabbitmq":
		environment = pyjson.NewObjectFrom(
			pyjson.F("RABBITMQ_DEFAULT_USER", pyOr(dep.User, "guest")),
			pyjson.F("RABBITMQ_DEFAULT_PASS", pyOr(dep.Password, "guest")),
		)
	case "mongo":
		environment = pyjson.NewObjectFrom(
			pyjson.F("MONGO_INITDB_ROOT_USERNAME", pyOr(dep.User, "root")),
			pyjson.F("MONGO_INITDB_ROOT_PASSWORD", pyOr(dep.Password, "deployfix-pass")),
		)
	case "minio":
		environment = pyjson.NewObjectFrom(
			pyjson.F("MINIO_ROOT_USER", pyOr(dep.User, "minioadmin")),
			pyjson.F("MINIO_ROOT_PASSWORD", pyOr(dep.Password, "minioadmin")),
		)
	case "elasticsearch":
		// 单节点开发模式；禁用安全插件（本地编排，避免证书/密钥负担）
		environment = pyjson.NewObjectFrom(
			pyjson.F("discovery.type", "single-node"),
			pyjson.F("xpack.security.enabled", "false"),
			pyjson.F("xpack.security.enrollment.enabled", "false"),
			pyjson.F("ES_JAVA_OPTS", "-Xms512m -Xmx512m"),
		)
	case "kafka":
		environment = pyjson.NewObjectFrom(
			pyjson.F("CLUSTER_ID", "4L6g3nShT-eMCtK--X86sw"),
			pyjson.F("KAFKA_NODE_ID", "1"),
			pyjson.F("KAFKA_PROCESS_ROLES", "broker,controller"),
			pyjson.F("KAFKA_LISTENERS", "PLAINTEXT://:9092,CONTROLLER://:9093"),
			pyjson.F("KAFKA_ADVERTISED_LISTENERS", "PLAINTEXT://localhost:"+itoa(base)),
			pyjson.F("KAFKA_LISTENER_SECURITY_PROTOCOL_MAP", "CONTROLLER:PLAINTEXT,PLAINTEXT:PLAINTEXT"),
			pyjson.F("KAFKA_CONTROLLER_QUORUM_VOTERS", "1@deployfix-kafka:9093"),
			pyjson.F("KAFKA_CONTROLLER_LISTENER_NAMES", "CONTROLLER"),
			pyjson.F("KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR", "1"),
			pyjson.F("KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR", "1"),
			pyjson.F("KAFKA_TRANSACTION_STATE_LOG_MIN_ISR", "1"),
			pyjson.F("KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS", "0"),
		)
	case "mariadb":
		environment = pyjson.NewObjectFrom(
			pyjson.F("MARIADB_ROOT_PASSWORD", pyOr(dep.Password, "deployfix-root")),
			pyjson.F("MARIADB_DATABASE", pyOr(dep.Database, "app")),
		)
		if dep.User != "" && dep.User != "root" {
			environment.Set("MARIADB_USER", dep.User)
			environment.Set("MARIADB_PASSWORD", pyOr(dep.Password, "deployfix-pass"))
		}
	case "mssql":
		// SQL Server 密码策略：≥8 位 + 三类字符（否则容器直接启动失败）
		environment = pyjson.NewObjectFrom(
			pyjson.F("ACCEPT_EULA", "Y"),
			pyjson.F("MSSQL_SA_PASSWORD", pyOr(dep.Password, "DeployfixPass1!")),
			pyjson.F("MSSQL_PID", "Developer"),
		)
	case "oracle":
		environment = pyjson.NewObjectFrom(
			pyjson.F("ORACLE_PASSWORD", pyOr(dep.Password, "oracle-pass-2024")),
			pyjson.F("ORACLE_DATABASE", strings.ToUpper(pyOr(dep.Database, "FREEPDB1"))),
		)
	case "clickhouse":
		environment = pyjson.NewObjectFrom(
			pyjson.F("CLICKHOUSE_DB", pyOr(dep.Database, "app")),
		)
	case "opensearch":
		environment = pyjson.NewObjectFrom(
			pyjson.F("discovery.type", "single-node"),
			pyjson.F("plugins.security.disabled", "true"),
			pyjson.F("DISABLE_INSTALL_DEMO_CONFIG", "true"),
			pyjson.F("DISABLE_SECURITY_PLUGIN", "true"),
			pyjson.F("OPENSEARCH_JAVA_OPTS", "-Xms512m -Xmx512m"),
		)
	default:
		return nil, &UnknownKindError{Kind: kind, Reason: "未知依赖类型"}
	}

	block := pyjson.NewObjectFrom(
		pyjson.F("image", spec.Image),
		pyjson.F("container_name", "deployfix-"+serviceName),
		pyjson.F("restart", "unless-stopped"),
	)
	if environment.Len() > 0 {
		block.Set("environment", environment)
	}
	// 宿主端口 = host_base + 该端口在 spec 里的次序（多实例自动递增；容器内端口固定）
	ports := []any{}
	for index, port := range spec.Ports {
		ports = append(ports, itoa(base+index)+":"+itoa(port))
	}
	block.Set("ports", ports)
	if spec.Health != nil {
		block.Set("healthcheck", HealthcheckBlock(spec.Health, environment))
	}
	// memcached / redis / rabbitmq / qdrant：镜像无内置探测工具，端口可连即视为就绪
	return block, nil
}

type UnknownKindError struct {
	Kind   string
	Reason string
}

func (e *UnknownKindError) Error() string { return e.Reason + ": " + e.Kind }

func GenerateDepsCompose(d Deps, items []Dependency, outPath string) (string, error) {
	svcs := pyjson.NewObject()
	counts := map[string]int{}
	for _, dep := range items {
		n := counts[dep.Kind]
		counts[dep.Kind] = n + 1
		serviceName := dep.Kind
		if n != 0 {
			serviceName = dep.Kind + itoa(n)
		}
		row, present := DepKindOf(dep.Kind)
		if !present {
			return "", &UnknownKindError{Kind: dep.Kind, Reason: "依赖编排表里没有这个类型"}
		}
		base := pyOrInt(dep.Port, row.Port) + n
		block, err := ServiceBlock(dep.Kind, dep, serviceName, &base)
		if err != nil {
			return "", err
		}
		svcs.Set(serviceName, block)
	}
	composeDoc := pyjson.NewObjectFrom(pyjson.F("services", svcs))
	text := DumpYAML(composeDoc)
	if err := d.FS.MkdirAll(hostpath.Parent(outPath)); err != nil {
		return "", err
	}
	if err := d.FS.WriteText(outPath, text); err != nil {
		return "", err
	}
	return text, nil
}

func WaitPort(d Deps, port int, timeoutSeconds float64) bool {
	deadline := d.Monotonic() + timeoutSeconds
	for d.Monotonic() < deadline {
		if d.PortReachable(port, WaitPortProbeTimeoutSeconds) {
			return true
		}
		d.Sleep(WaitPortSleepSeconds)
	}
	return false
}

func EnsureDeps(d Deps, items []Dependency, projectRoot string) ([]string, error) {
	ready := []string{}
	needed := []Dependency{}
	for _, item := range items {
		if item.HostIsLocal() {
			needed = append(needed, item)
		}
	}
	if len(needed) == 0 {
		return ready, nil
	}
	if GateClosedSubprocess(d.GateEnv) {
		return []string{"依赖栈启动未执行" + GateNote(EnvAllowSubprocess) +
			"：未生成 " + DepsFileName + "、未起容器"}, nil
	}
	if GateClosedWrite(d.GateEnv) {
		return []string{DepsFileName + " 未生成" + GateNote(EnvAllowWrite)}, nil
	}
	composePath := ComposePathFor(projectRoot)
	if _, err := GenerateDepsCompose(d, needed, composePath); err != nil {
		return nil, err
	}

	argv := compose.WithFile(d.ResolveCompose(), composePath)
	argv = append(argv, "up", "-d")
	up, err := d.Run(argv, UpTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	if up.Code != 0 {
		return []string{"依赖栈启动失败: " + pytext.TruncateRunes(up.Stderr, 200)}, nil
	}
	networkClosed := GateClosedNetwork(d.GateEnv)
	for _, dep := range needed {
		port, present := dep.EffectivePort()
		if !present {
			return nil, &UnknownKindError{Kind: dep.Kind, Reason: "依赖编排表里没有这个类型"}
		}
		if networkClosed {
			ready = append(ready, dep.Kind+":"+itoa(port)+"（未探测就绪"+
				GateNote(EnvAllowNetwork)+"）")
			continue
		}
		if WaitPort(d, port, EnsureDepsWaitSeconds) {
			ready = append(ready, dep.Kind+":"+itoa(port)+"（"+pyOr(dep.Database, dep.Kind)+"）")
		} else {
			ready = append(ready, dep.Kind+":"+itoa(port)+"（等待超时，请查 "+DepsFileName+"）")
		}
	}
	return ready, nil
}

func DownDeps(d Deps, projectRoot string) (string, error) {
	composePath := ComposePathFor(projectRoot)
	if !d.FS.Exists(composePath) {
		return "无 " + DepsFileName, nil
	}
	if GateClosedSubprocess(d.GateEnv) {
		return "依赖栈下线未执行" + GateNote(EnvAllowSubprocess), nil
	}
	argv := compose.WithFile(d.ResolveCompose(), composePath)
	argv = append(argv, "down")
	result, err := d.Run(argv, DownTimeoutSeconds)
	if err != nil {
		return "", err
	}
	if result.Code == 0 {
		return "依赖栈已下线", nil
	}
	return "下线失败: " + pytext.TruncateRunes(result.Stderr, 150), nil
}

// objectToMap 把保序对象折成 `map[string]any`（`render_placeholders` 的入参形状）。
func objectToMap(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}
