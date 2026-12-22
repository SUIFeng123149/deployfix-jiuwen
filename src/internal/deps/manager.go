package deps

// 依赖栈编排（参考实现 `deps/manager.py`，226 行）。
//
// 原则（参考实现原话）：生成 `deployfix-deps.yml` 随项目留存（可提交、可复用、跨项目命中模板），
// 不满足"一次性容器"式补丁。
//
// # 端口递增（**用户可见的行为**，§ `GenerateDepsCompose`）
//
// 同一个 kind 出现多次时，宿主端口必须**逐个 +1**：
//
//	mysql  + mysql  →  mysql  → "3306:3306"
//	                   mysql1 → "3307:3306"      （原来两实例都映射 3306 → 真端口冲突）
//
// 容器内端口固定不变；kafka 的 `KAFKA_ADVERTISED_LISTENERS` 要**跟着宿主端口走**
// （否则客户端被告知连 9092 而实际映射在 9093 → 连不上）。

import (
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/services"
)

// UpTimeoutSeconds / DownTimeoutSeconds 是两条 compose 命令的超时（参考实现写死）。
const (
	UpTimeoutSeconds   = 300
	DownTimeoutSeconds = 180
	// WaitPortTimeoutSeconds 是 `_wait_port` 的默认等待窗口（`timeout_s=90.0`）。
	WaitPortTimeoutSeconds = 90.0
	// WaitPortProbeTimeoutSeconds 是每次端口探测的超时（参考实现 `timeout=2`）。
	WaitPortProbeTimeoutSeconds = 2.0
	// WaitPortSleepSeconds 是两次探测之间的间隔（参考实现 `time.sleep(2)`）。
	WaitPortSleepSeconds = 2.0
	// EnsureDepsWaitSeconds 是 `ensure_deps` 给的等待窗口（`timeout_s=120`）。
	EnsureDepsWaitSeconds = 120.0
)

// HealthcheckBlock 复刻 `_healthcheck_block`：把 `ServiceSpec` 里的健康检查渲染成
// compose healthcheck（支持 `{ENV_VAR}` 占位 —— `render_placeholders` 是**复用**的那一份）。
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

// ServiceBlock 复刻 `service_block`：单服务 compose 块。
//
// `hostBase`：本实例的宿主端口基数（多实例自动递增）。镜像与容器端口来自
// `internal/services`（单一事实来源）；环境变量与健康检查留在本层（依赖 dep 的密码/库名上下文）。
//
// 第二个返回值是"这个 kind 认不认识"：`(block, false)` = 参考实现那两处**未捕获异常**
// （`spec is None or not spec.image` → `ValueError("未知依赖类型: …")`；
// `dep=False` 的脚手架组件 → `KeyError`）。Go 侧如实交回错误，**不返回一个空壳块**。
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
			// 参考实现：`host_base = int(host_base if host_base is not None else
			// (dep.port or DEP_KINDS[kind][1]))` → 这里就是那个 KeyError。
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
		// KRaft 单节点（apache/kafka 官方镜像）；ADVERTISED 指向宿主端口（host_base）——
		// 多实例时映射端口会递增（9093…），advertised 必须同步（否则客户端被告知连 9092 不通）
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
		// 单节点开发模式：关闭安全插件与演示初始化（与 ES 模板语义对齐，但缺省会
		// 弹初始密码/证书流程 —— 必须显式关闭）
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
	// 就绪探测来自 ServiceSpec（v0.10.1：原先 10 段 if/elif 已收进注册表）
	if spec.Health != nil {
		block.Set("healthcheck", HealthcheckBlock(spec.Health, environment))
	}
	// memcached / redis / rabbitmq / qdrant：镜像无内置探测工具，端口可连即视为就绪
	return block, nil
}

// UnknownKindError 是参考实现那两处未捕获异常的对位（`ValueError` / `KeyError`）。
type UnknownKindError struct {
	Kind   string
	Reason string
}

func (e *UnknownKindError) Error() string { return e.Reason + ": " + e.Kind }

// GenerateDepsCompose 复刻 `generate_deps_compose`：写 `deployfix-deps.yml`。
//
// **多实例宿主端口递增（+n）在这里**：`host_base = int(dep.port or DEP_KINDS[dep.kind][1]) + n`。
// 服务名：第一个实例用 `kind`，之后是 `kind1` / `kind2`…
//
// 第二个返回值是落盘的**完整文本**（字节形状是契约）；错误来自原语（写盘失败）或未捕获异常。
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
			// 参考实现：`DEP_KINDS[dep.kind][1]` → KeyError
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

// WaitPort 复刻 `_wait_port`：复用验证引擎的双栈端口探测（IPv4 失败补试 `::1`，
// 与 `verify/checker` 口径一致）。
//
// **假时钟把轮询次数冻进契约**：每次 `monotonic` 读数与每次 `sleep` 都进 `calls`。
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

// EnsureDeps 复刻 `ensure_deps`：确保依赖栈运行（**只编排本机指向的依赖**）。
//
// 返回已就绪服务的描述行；项目目录中已有同名 docker-compose 定义的依赖则跳过
// （参考实现这里没有实现那句"跳过"—— 它只编排本机指向的依赖，注释里的"跳过"由
// `needed` 这一层过滤承担）。
//
// # 闸门关着时的措辞（本层新增的一段，**进门第一步**就回）
//
//	子进程闸门关着 → 一条 "依赖栈启动未执行（未执行：闸门未开：…=1）"，**连 compose 文件都不生成**
//	写闸门关着     → 一条 "deployfix-deps.yml 未生成（…）"
//	端口闸门关着   → 每个依赖一条 "…（未探测就绪：闸门未开：…=1）"
//
// **不返回** "依赖栈启动失败: …" / "（等待超时，请查 deployfix-deps.yml）" 那两个形状
// —— 那会让用户以为机器上真的试过了（§10.4 第 55 / 82 条）。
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

// DownDeps 复刻 `down_deps`。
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
