// Package deps 是**依赖栈编排**（参考实现 `deps/detect.py` 322 行 + `deps/manager.py` 226 行）：
// 从项目配置里**静态**认出它需要哪些中间件（MySQL / Redis / Kafka / MinIO …），
// 生成随项目留存的 `deployfix-deps.yml`，把它 `compose up -d` 起来并等端口就绪，用完再 `down`。
//
// 它是 `prompt.md` §4.1 的 **P2** 表最后一项，也是 `internal/tools` 之外**唯一会起容器**的那一层。
//
// # 这一层回答的事
//
//	detect_dependencies(root, stack, deploy_method)  这个项目需要哪些依赖（只认本机指向的）
//	service_block / generate_deps_compose            生成 compose 片段与整份文件（**字节形状是契约**）
//	ensure_deps                                      compose up -d → 逐个端口等就绪（**端口递增在这里**）
//	down_deps                                        compose down
//
// # ⚠ 闸门（默认全关，挂在**生产原语**上；docs §10.4 第 55 / 108 条）
//
// 这一层的两头正是本机事故原型（"真起子进程 / 真探本机端口"）：
//
//	子进程   DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS   `docker compose up -d` / `docker compose down`
//	网络     DEPLOYFIX_VERIFY_ALLOW_NETWORK       `_wait_port` **真 TCP 探本机端口**（复用 verify 原语）
//	写盘     DEPLOYFIX_DEPS_ALLOW_WRITE           `deployfix-deps.yml`（写进**用户的项目目录**）
//
// 关着时：**进门第一步**就如实回"闸门未开 + 点名环境变量"，一个进程都不起、一次连接都不发、
// 一个字节都不写；**不返回**参考实现里"依赖栈启动失败: …"那个形状
// （那会让用户以为机器上真的试过了）。落痕哨兵 `ExternalCalls()` / `NetworkCalls()` /
// `WriteCalls()` 关着时恒 0。
//
// # 注入面
//
// `Deps` 的 7 个注入点（`Require()` 逐项点名，§10.4 第 69 条）把"读机器 / 写机器 / 起子进程 /
// 出网 / 读时钟"全部换成可替换件；**复用**已迁的层而不是重造判据：
//
//	internal/services   `SERVICES` 表（镜像 / 端口 / 健康检查 —— 单一事实来源）+ `RenderPlaceholders`
//	internal/compose    `WithFile`（`<compose 命令> [-f 文件]`）
//	internal/verify     `PortReachable`（**端口探测的口径只有那一份**，闸门也在那边）
//	internal/intake     `LocalSubdirs`（`backend` / `server` / … 的子目录布局）
//	internal/hostpath   `Path(x) / "n"` 的宿主路径词法（**别写第四份拷贝**）
//	internal/proc       子进程唯一入口 + 容错解码
package deps

import (
	"errors"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/services"
)

// ── 依赖类型表（`DEP_KINDS`，从 `services/registry.py` 派生）─────────────────

// DepKind 是一行依赖类型（`DEP_KINDS[kind] = (compose 服务名, 默认端口)`）。
type DepKind struct {
	Name string
	Port int
}

// DepKinds 复刻参考实现那句推导：
//
//	DEP_KINDS = {key: (key, spec.ports[0]) for key, spec in SERVICES.items()
//	             if spec.image and spec.ports and spec.dep}
//
// **顺序 = `Services` 的声明序**（`services.go` 的 `ServiceOrder`），这是契约：
// `generate_deps_compose` 的 `services` 段落顺序由依赖顺序决定，而不由这张表决定，
// 但 `DEP_KINDS` 的键序本身进金标 `constants`。
//
// **复用 `internal/services`**：镜像 / 端口 / `dep` 标志是**单一事实来源**，
// 重造一份必然与脚手架漂移（§10.4 第 133 条）。
var DepKinds = deriveDepKinds()

func deriveDepKinds() []string {
	out := []string{}
	for _, key := range services.ServiceOrder {
		spec, present := services.Services[key]
		if !present {
			continue
		}
		if spec.Image != "" && len(spec.Ports) > 0 && spec.Dep {
			out = append(out, key)
		}
	}
	return out
}

// DepKindOf 拿一行依赖类型的 `(name, port)`（等价于 `DEP_KINDS[kind]`）。
//
// `(DepKind{}, false)` = 这个 kind **不在** `DEP_KINDS` 里 —— 参考实现在那处是
// `KeyError`（例如 `dep=False` 的脚手架组件 `nginx` 有镜像却没有依赖编排条目）。
func DepKindOf(kind string) (DepKind, bool) {
	spec := services.ServiceSpecFor(kind)
	if spec == nil || spec.Image == "" || len(spec.Ports) == 0 || !spec.Dep {
		return DepKind{}, false
	}
	return DepKind{Name: spec.Key, Port: spec.Ports[0]}, true
}

// JDBCKind 是 JDBC 子协议 → 依赖类型（`JDBC_KIND`，逐字照抄）。
var JDBCKind = []struct{ Driver, Kind string }{
	{"mysql", "mysql"},
	{"postgresql", "postgres"},
	{"mariadb", "mariadb"},
	{"sqlserver", "mssql"},
	{"clickhouse", "clickhouse"},
}

// JDBCKindOf 复刻 `JDBC_KIND.get(driver.lower(), driver.lower())`。
func JDBCKindOf(driver string) string {
	lowered := strings.ToLower(driver)
	for _, row := range JDBCKind {
		if row.Driver == lowered {
			return row.Kind
		}
	}
	return lowered
}

// URLPorts 是"从 URI 拿不到端口时的默认值"（`_URL_PORTS`，逐字照抄；参考实现里目前没有读者
// —— **死条目也照抄**，§10.4 第 118 条同族）。
var URLPorts = []struct {
	Kind string
	Port int
}{
	{"mongo", 27017},
	{"elasticsearch", 9200},
	{"kafka", 9092},
	{"minio", 9000},
}

// LocalSubdirs 是"后端/服务在子目录"的常见布局（复用 `internal/intake` 的那一份）。
var LocalSubdirs = intake.LocalSubdirs

// ── 闸门（默认全关；命名沿用既有家族）───────────────────────────────────────

const (
	// EnvAllowSubprocess 闸门：真起子进程（`docker compose up -d` / `down`）。
	// 与 intake / compose / reuse / envfingerprint / sandbox / tools / verify / k8senv /
	// selfcheck **逐字节相同**（装配守卫里有相等断言）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真探本机端口（`_wait_port`）。
	// 它就是 `internal/verify.EnvAllowNetwork` —— 端口探测的口径与闸门**只有那一份**
	// （本层通过 `internal/verify.PortReachable` 复用它，不重写一个探测）。
	EnvAllowNetwork = "DEPLOYFIX_VERIFY_ALLOW_NETWORK"
	// EnvAllowWrite 闸门：写 `deployfix-deps.yml`（**本层新增的同类命名**）。
	EnvAllowWrite = "DEPLOYFIX_DEPS_ALLOW_WRITE"
)

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string {
	return "（未执行：闸门未开：" + env + "=1）"
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// Is 让 `errors.Is(err, ErrSubprocessGateClosed)` 按**闸门名**判等（值类型）。
func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

// 三个单例（生产原语用；`errors.Is` 按闸门名判等）。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "端口探测"}
	ErrWriteGateClosed      = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"端口探测闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// ── 依赖项（`@dataclass Dependency`）────────────────────────────────────────

// Dependency 是一条被探测到的依赖（字段名与默认值 = 参考实现的数据类）。
type Dependency struct {
	// Kind `mysql | postgres | redis | rabbitmq | …`。
	Kind string
	// Port 端口（0 = 用 `DEP_KINDS` 的默认）。
	Port int
	// Database 库名。
	Database string
	// User 用户名。
	User string
	// Password 口令。
	Password string
	// Version 版本（参考实现里目前没有写入点）。
	Version string
	// Source 定位来源（`application.yml` / `pom.xml` / `requirements.txt` / `package.json`）。
	Source string
	// Host 从 URL 解析出的原始 host（用于判断是否指向本机；非本机 → 不自动编排）。
	Host string
}

// HostIsLocal 复刻 `Dependency.host_is_local`：`_host.lower()` 落在那一组"本机"取值里。
//
// 大小写 / IPv6 变体都算本机（`LOCALHOST` / `[::1]` / `::1`）。
func (d Dependency) HostIsLocal() bool {
	switch strings.ToLower(d.Host) {
	case "", "localhost", "127.0.0.1", "0.0.0.0", "::1", "[::1]", "127.0.0.2":
		return true
	}
	return false
}

// EffectivePort 复刻 `int(dep.port or DEP_KINDS[dep.kind][1])`（`or` 的假值语义：
// **端口 0 算"没给"**，§10.4 第 127 条）。第二个返回值是"这个 kind 有没有编排条目"。
func (d Dependency) EffectivePort() (int, bool) {
	if d.Port != 0 {
		return d.Port, true
	}
	row, present := DepKindOf(d.Kind)
	if !present {
		return 0, false
	}
	return row.Port, true
}

// ComposePathFor 复刻 `compose_path_for(root)`：依赖编排文件落在项目根下。
//
// 常量名与参考实现一致（`deployfix-deps.yml`）—— 用户会提交它，改名就是改契约。
const DepsFileName = "deployfix-deps.yml"

// ── 注入面 ──────────────────────────────────────────────────────────────────

// RunResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout/stderr 文本）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunFunc 是子进程原语（对应 `subprocess.run(argv, capture_output=True, text=True,
// errors="replace", timeout=N, check=False)`）。生产实现挂子进程闸门。
//
// **登记在案**：参考实现在这两处**没有**传 `cwd` / `env`，所以本层也不传
// （假件里 `cwd` / `env` 记 `None` —— §10.4 第 136 条：没有对应物的调用选项照参考实现写死）。
type RunFunc func(argv []string, timeoutSeconds int) (*RunResult, error)

// FS 是这一层用到的"读机器 / 写机器"原语。
//
// 枚举面：`Rglob`（`Path(root).rglob(pattern)`）；读面：`IsFile` / `IsDir` / `Exists` / `ReadText`；
// 写面：`WriteText` / `MkdirAll`（生产实现挂**写闸门**）。
//
// **枚举顺序不是契约，但"参考实现按它给的顺序处理"是**：`rglob` 返回什么顺序，
// `scan_spring_configs` 就按什么顺序 append（金标里假件按声明序返回）。
type FS interface {
	// Rglob `Path(root).rglob(pattern)`（返回**完整路径**；顺序即处理顺序）。
	Rglob(root string, pattern string) []string
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// IsDir `Path(p).is_dir()`。
	IsDir(path string) bool
	// Exists `Path(p).exists()`（**目录也算**）。
	Exists(path string) bool
	// ReadText `Path(p).read_text(encoding="utf-8", errors="ignore")`。
	ReadText(path string) (string, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8")`（生产实现挂写闸门）。
	WriteText(path string, text string) error
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（生产实现挂写闸门）。
	MkdirAll(path string) error
}

// Deps 是这一层的注入面（**7 个注入点**，对应参考实现里那些"读机器 / 写机器 / 起子进程 /
// 出网 / 读时钟"的模块级名字与函数参数）。
type Deps struct {
	// FS 读/写这台机器（写面**生产实现挂写闸门**）。
	FS FS
	// Run 子进程原语（`subprocess.run`；**生产实现挂子进程闸门**）。
	Run RunFunc
	// ResolveCompose `services.compose.resolve_compose()`（复用 `internal/compose` 的 TTL 缓存那一份）。
	ResolveCompose func() []string
	// PortReachable `verify.engine._port_reachable(port, timeout=2)` —— **只给端口与超时**
	// （参考实现就是这么调的，host 默认 `127.0.0.1`；§10.4 第 138 条：参考实现把什么当参数
	// 传进来，那就是一条缝）。
	PortReachable func(port int, timeoutSeconds float64) bool
	// Sleep `time.sleep`（假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// Monotonic `time.monotonic`（等待窗口的判据）。
	Monotonic func() float64
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（docs §10.4 第 69 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.Run == nil, "Run")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.PortReachable == nil, "PortReachable")
	add(d.Sleep == nil, "Sleep")
	add(d.Monotonic == nil, "Monotonic")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("deps: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 连项目里有没有 pom.xml 都判不出来、缺 FS 的写面等于 compose 文件静默不生成、" +
			"缺 Run 一个容器都起不来、缺 ResolveCompose 会拿一个空 argv 去起进程、" +
			"缺 PortReachable 会把「就绪」判成永远等不到、缺 Sleep/Monotonic 的等待窗口会立刻超时、" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 7 }

// ── 小工具 ──────────────────────────────────────────────────────────────────

// isGateClosed 认出"闸门关着"这一类错误。
func isGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}

// pyOr 复刻 Python 的 `x or fallback`（**假值表**：空串 / 0 / 空容器都算假）。
func pyOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// pyOrInt 同上，整数版（`dep.port or default`）。
func pyOrInt(value int, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}
