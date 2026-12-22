package setupwizard

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// 这一份是**闸门 / 落痕哨兵**（照 `internal/winservice` / `internal/install/win` 的模式）。
//
// **先数原语、再定闸门数**（`go-lessons` 第 176 / 193 条）。本层的生产原语只有两类：
//
//	起子进程（起容器后端 / 真执行安装命令：`apt-get` / `brew` / `winget` / `Start-Process`）
//	                                                DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（**复用**）
//	写盘（把用户粘贴的 API key 写进 `config.toml`）
//	                                                DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE（**本层新增**）
//
// ① **写盘闸门为什么是本层新增的一道**（而不是并进 `DEPLOYFIX_INSTALL_ALLOW_WRITE`）：
// 本层改的是**用户的配置文件**（`~/.config/deployfix/config.toml` 里的 `api_key`）——
// 与安装器的**安装根**是两种不同的机器状态、也是两种不同的后果（安装器铺的是它自己的文件；
// 这一笔改的是用户手写的配置，还带 `.bak`）。用户可能愿意让安装器铺文件、
// 但不愿意让向导静默改他的配置；合成一道就再也分不开了。
//
// ② **子进程闸门复用**：与 intake / deps / verify / selfcheck / release / linux_package /
// packaging / install / install-win / winservice **逐字节相同**（子进程原语是共用的那一套，
// 重写一个名字就是判据分叉）。
//
// ③ **本层没有出网面** ⇒ **不新增网络闸门**（第 176 条）：`apt-get` / `brew` / `winget`
// 自己会出网，但那走的是**子进程**这道闸门；本层没有任何 HTTP 原语。
// 造一道没有生产原语可挂的闸门 = 一条假的"已防护"证据。
//
// ④ 还有一条**宁可不做**的动作不靠闸门，靠**代码里根本没有这条路**（ADR-3/§3.1）：
// 需要提权（`sudo` / cask / Windows UAC）的安装命令**永不代跑** —— 只作为可复制文本交给用户
// （`ProvisioningPlan.NeedsElevation` 一为真，`ContainerStep` 连确认都不问）。
const (
	// EnvAllowWrite 闸门：**本层新增**——真写用户配置文件（API key）。
	EnvAllowWrite = "DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE"
	// EnvAllowSubprocess 闸门：真起子进程（起容器后端 / 真执行安装命令）。
	// **刻意与其它十层逐字节同名**。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

// GateNames 是本层用到的两道闸门（新增一道 + 复用一道），供守卫/验收逐条对账。
func GateNames() []string { return []string{EnvAllowWrite, EnvAllowSubprocess} }

// NewGateNames 是本层**新增**的闸门（复用的那道不在这里 —— 它已由各自的包声明）。
func NewGateNames() []string { return []string{EnvAllowWrite} }

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

// GateClosedError 是闸门关着时交回的 error（**点名环境变量**，措辞是"未执行"——
// **不是**参考实现里"命令跑失败了 / 文件写不了"那个"试过了但失败"的形状）。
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

// 两个单例（生产原语用）。
var (
	// ErrWriteGateClosed 写盘闸门关着（把 API key 写进用户配置）。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "把 API key 写进用户配置"}
	// ErrSubprocessGateClosed 子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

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
// 两个哨兵在**真写盘 / 真起子进程之前** +1。关着闸门时它们恒 0 ——
// 这是"闸门挂在生产原语上、而不是挂在业务层"的机械证据（§10.4 第 108 条）。

var (
	writeCalls    atomic.Int64
	externalCalls atomic.Int64
)

// WriteCalls 生产写盘原语真的写了几次（用户配置文件 + 备份）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程（安装命令 / 平台启动命令 / 容器探测）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetSentinels 把两个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	writeCalls.Store(0)
	externalCalls.Store(0)
}
