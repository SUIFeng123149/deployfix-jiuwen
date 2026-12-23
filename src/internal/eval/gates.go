package eval

import (
	"errors"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// 这一份是**闸门 / 落痕哨兵**（照 `internal/setupwizard` / `internal/winservice` 的模式）。
//
// **先数原语、再定闸门数**（`go-lessons` 第 176 / 193 条）。本层真碰机器的原语有四类：
//
//	起子进程（docker / docker compose / pkill / fuser / taskkill / sleep / netstat）
//	                                            DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（**复用**）
//	写盘·删盘（把场景 copytree 进工作目录 / rmtree / mkdir）
//	                                            DEPLOYFIX_EVAL_ALLOW_WRITE（**本层新增**）
//	占本机端口（socket bind+listen，或 `docker run -p`）
//	                                            DEPLOYFIX_EVAL_ALLOW_PORT_OCCUPY（**本层新增**）
//	杀进程（`os.kill(pid, 15)` / `winhost.kill_pid`）
//	                                            **不造闸门** —— 见下面 ④
//
// ① **子进程闸门复用**：与 intake / deps / verify / selfcheck / release / linux_package /
// packaging / install / install-win / winservice / setupwizard **逐字节相同**（子进程原语是
// 共用的那一套，重写一个名字就是判据分叉）。
//
// ② **写盘闸门为什么是本层新增的一道**（而不是并进 `DEPLOYFIX_INSTALL_ALLOW_WRITE`）：
// 这一笔写的是**用户自己挑的评测工作目录**（`~/.deployfix/eval-work/`，含每个场景的整棵
// 项目副本与会话库），而且它会**删**（`clean` 时整目录 rmtree）。安装器铺的是它自己的文件、
// 从不动用户的目录树 —— 两种不同的机器状态、两种不同的后果，合成一道就再也分不开了。
//
// ③ **占端口闸门为什么是本层新增的一道**：`_DockerPortOccupier` 会**占住宿主端口**
// （`docker run -p <port>:80`），`_PortOccupier` 会 `bind + listen`。这与"起一个短命子进程"
// 是两种原语：**它会挡住别人**（参考实现自己的 docstring 记着一次真事故 ——
// 上一轮残留的 java 进程占着 5089 导致下轮 BindException）。用户可能愿意让评测起容器，
// 但不愿意让它把自己的端口占掉。
//
// ④ **为什么没有"杀进程"闸门**（本轮**刻意不造**，`go-lessons` 第 176 条）：
// 本仓库四处会杀进程的层 —— `internal/gc`（`Deps.KillPID`）、`internal/procs`、
// `internal/deployed`、以及本层 —— 都把它当**注入点**而不是闸门；给本层单独造一道
// 就是**没有先例的分叉**。闸门默认关着时杀进程这一路本来也走不到（工作目录压根没建起来）。
//
// ⑤ **本层没有出网面** ⇒ **不新增网络闸门**：`LLMGateway` 是**注入的**（出网闸门在
// `internal/llm` 那一层：`DEPLOYFIX_LLM_ALLOW_NETWORK`），本层一行 HTTP 都没有。
//
// ⑥ **提权步骤永不代跑**：参考实现里没有任何 `sudo` / `su` / UAC 面。
const (
	// EnvAllowWrite 闸门：**本层新增**——真写 / 真删评测工作目录。
	EnvAllowWrite = "DEPLOYFIX_EVAL_ALLOW_WRITE"
	// EnvAllowPortOccupy 闸门：**本层新增**——真占本机端口。
	EnvAllowPortOccupy = "DEPLOYFIX_EVAL_ALLOW_PORT_OCCUPY"
	// EnvAllowSubprocess 闸门：真起子进程。**刻意与其它十一层逐字节同名**。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

// GateNames 是本层用到的三道闸门（新增两道 + 复用一道），供守卫/验收逐条对账。
func GateNames() []string { return []string{EnvAllowWrite, EnvAllowPortOccupy, EnvAllowSubprocess} }

// EnvWithKB 是 `kb_search` 进评测的**显式开关**（2026-10-09 新增）。
//
// 为什么需要它：评测原先**写死** `build_default_registry(include_kb=False)`
// （`eval.go` 的 `deps.BuildRegistry(false)`），这是参考实现的刻意选择 ——
// 评测要可复现、不依赖 embedding 模型。代价是**检索层从来没被评测覆盖过**：
// 改检索算法，`success_rate` 一个数都不会动。
//
// 所以这一档**不改默认行为**（缺省仍然是关，金标 `evalrun` 里 18 处
// `"registry": false` 逐字不变），只在显式要求时把 `kb_search` 放回工具集：
//
//	DEPLOYFIX_EVAL_WITH_KB=1 deployfix eval run --filter compose-
//
// ⚠ 它**刻意不叫 `..._ALLOW_...`、也不进 `GateNames()`**：那两道闸门管的是
// "真写盘 / 真占端口"这类**副作用**，而这一条只是"多给模型一个工具"，
// 性质不同 —— 混进 ALLOW_* 家族会让 `TestGateNamesAreNewAndFamilyShaped`
// 的"家族形状"判据失去意义（第 189 条）。
const EnvWithKB = "DEPLOYFIX_EVAL_WITH_KB"

// WithKBRequested 读 `EnvWithKB` 的真值（`1` / `true` / `yes` / `on`，与其它闸门同口径）。
func WithKBRequested(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv(EnvWithKB))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// NewGateNames 是本层**新增**的闸门（复用的那道不在这里 —— 它已由各自的包声明）。
func NewGateNames() []string { return []string{EnvAllowWrite, EnvAllowPortOccupy} }

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

// GateClosedError 是闸门关着时交回的 error（**点名环境变量**，措辞是"未执行"——
// **不是**参考实现里"命令跑失败了 / 目录写不了"那个"试过了但失败"的形状）。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// Is 让 `errors.Is` 按**闸门名**判等（值类型）。
func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

// 三个单例（生产原语用）。
var (
	// ErrWriteGateClosed 写盘闸门关着（copytree / rmtree / mkdir）。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "评测工作目录的写入"}
	// ErrPortGateClosed 占端口闸门关着。
	ErrPortGateClosed = GateClosedError{Env: EnvAllowPortOccupy, What: "本机端口占位"}
	// ErrSubprocessGateClosed 子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

// GateClosedPortOccupy 如实回答"占端口闸门是不是关着"。
func GateClosedPortOccupy(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowPortOccupy)
}

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// IsGateClosed 认出"闸门关着"这一类错误。
func IsGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}

// ── 落痕哨兵 ────────────────────────────────────────────────────────────────
//
// 三个哨兵在**真写盘 / 真起子进程 / 真占端口之前** +1。关着闸门时它们恒 0 ——
// 这是"闸门挂在生产原语上、而不是挂在业务层"的机械证据（§10.4 第 108 条）。

var (
	writeCalls      atomic.Int64
	externalCalls   atomic.Int64
	portOccupyCalls atomic.Int64
)

// WriteCalls 生产写盘原语真的写了几次（copytree / rmtree / mkdir）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// PortOccupyCalls 生产占端口原语真的占了几次。
func PortOccupyCalls() int64 { return portOccupyCalls.Load() }

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	writeCalls.Store(0)
	externalCalls.Store(0)
	portOccupyCalls.Store(0)
}
