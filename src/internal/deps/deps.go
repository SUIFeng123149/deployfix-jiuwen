package deps

import (
	"errors"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/services"
)

// DepKind 是一行依赖类型（`DEP_KINDS[kind] = (compose 服务名, 默认端口)`）。
type DepKind struct {
	Name string
	Port int
}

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

func DepKindOf(kind string) (DepKind, bool) {
	spec := services.ServiceSpecFor(kind)
	if spec == nil || spec.Image == "" || len(spec.Ports) == 0 || !spec.Dep {
		return DepKind{}, false
	}
	return DepKind{Name: spec.Key, Port: spec.Ports[0]}, true
}

var JDBCKind = []struct{ Driver, Kind string }{
	{"mysql", "mysql"},
	{"postgresql", "postgres"},
	{"mariadb", "mariadb"},
	{"sqlserver", "mssql"},
	{"clickhouse", "clickhouse"},
}

func JDBCKindOf(driver string) string {
	lowered := strings.ToLower(driver)
	for _, row := range JDBCKind {
		if row.Driver == lowered {
			return row.Kind
		}
	}
	return lowered
}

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
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowNetwork    = "DEPLOYFIX_VERIFY_ALLOW_NETWORK"
	EnvAllowWrite      = "DEPLOYFIX_DEPS_ALLOW_WRITE"
)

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
	Version  string
	// Source 定位来源（`application.yml` / `pom.xml` / `requirements.txt` / `package.json`）。
	Source string
	Host   string
}

func (d Dependency) HostIsLocal() bool {
	switch strings.ToLower(d.Host) {
	case "", "localhost", "127.0.0.1", "0.0.0.0", "::1", "[::1]", "127.0.0.2":
		return true
	}
	return false
}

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

const DepsFileName = "deployfix-deps.yml"

// ── 注入面 ──────────────────────────────────────────────────────────────────

// RunResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout/stderr 文本）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

type RunFunc func(argv []string, timeoutSeconds int) (*RunResult, error)

type FS interface {
	Rglob(root string, pattern string) []string
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// IsDir `Path(p).is_dir()`。
	IsDir(path string) bool
	Exists(path string) bool
	// ReadText `Path(p).read_text(encoding="utf-8", errors="ignore")`。
	ReadText(path string) (string, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8")`（生产实现挂写闸门）。
	WriteText(path string, text string) error
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（生产实现挂写闸门）。
	MkdirAll(path string) error
}

type Deps struct {
	FS  FS
	Run RunFunc
	// ResolveCompose `services.compose.resolve_compose()`（复用 `internal/compose` 的 TTL 缓存那一份）。
	ResolveCompose func() []string
	PortReachable  func(port int, timeoutSeconds float64) bool
	// Sleep `time.sleep`（假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// Monotonic `time.monotonic`（等待窗口的判据）。
	Monotonic func() float64
	GateEnv   func(string) string
}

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
