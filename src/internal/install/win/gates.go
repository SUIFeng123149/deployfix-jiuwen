package win

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// 这一份是**闸门 / 落痕哨兵**（照 `internal/install` / `internal/install/linux` 的模式）。
//
// **本层只新增一道闸门**（第 176 / 193 条：没有生产原语就不新增闸门）：
//
//	注册表（HKCU 的 ARP 条目：写 8 个值 / 删一个键）  DEPLOYFIX_WININSTALL_ALLOW_REGISTRY
//
// 另外两类**复用**既有那两道（为什么是复用而不是再造一道，逐条写清）：
//
//	写盘（`%LOCALAPPDATA%` 下的结果 JSON / engine.zip 拷贝 / 临时目录）  DEPLOYFIX_INSTALL_ALLOW_WRITE
//	子进程（`winget validate|install`、`<exe> version` 探版本）           DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//
// ① **写盘**：本层与 `internal/install` 是**同一层**（同一个安装根、同一批文件），
//
//	写盘原语就是那一份。再造一个 `DEPLOYFIX_WININSTALL_ALLOW_WRITE` 会让"开一道闸门"
//	变成"必须同时开两道"，而两道里漏开一道的后果与没有闸门**长得一样** —— 那不是防护，
//	是一条假的"已防护"证据（`gate_test.go` 的 `TestReusedGatesAreByteIdentical` 钉住这三个名字）。
//
// ② **子进程**：与 intake / deps / verify / selfcheck / release / linux_package / packaging
//
//	**逐字节相同**（子进程原语是共用的那一套，重写一个名字就是判据分叉）。
//
// ③ **本层没有出网面**：`winget` 自己会出网，但本层起的是**子进程**、走的是子进程闸门；
//
//	这里没有 HTTP 原语 ⇒ **不新增网络闸门**。
//
//	> **订正（P4 第八块，2026-09-22）**：上面那一句在**入口面**仍然成立，但 `docker_setup`
//	> 那一族**有**进程内 HTTP 原语（下载 Docker Desktop 安装器）⇒ 它自己新增了一道
//	> `DEPLOYFIX_WININSTALL_ALLOW_NETWORK`，账在 `docker_gates.go`（两张表判据不同、不合并）。
//
// 还有两条**宁可不做**的动作（用户环境）不靠闸门，靠**代码里根本没有这条路**：
// 本层**不写 PATH、不装服务、不改系统级注册表**（只写 HKCU，D4：优先免提权路径）。
const (
	// EnvAllowRegistry 闸门：**本层新增**——真写 / 真删 HKCU 下的 ARP 条目。
	//
	// 为什么单独一道（而不是并进写盘闸门）：注册表与文件系统是**两种不同的机器状态**，
	// 用户可能愿意让安装器铺文件、但不愿意让它碰注册表；合成一道就再也分不开了。
	EnvAllowRegistry = "DEPLOYFIX_WININSTALL_ALLOW_REGISTRY"
	// EnvAllowWrite 闸门：真写盘。**刻意与 `internal/install` 逐字节同名**（见文件头 ①）。
	EnvAllowWrite = "DEPLOYFIX_INSTALL_ALLOW_WRITE"
	// EnvAllowSubprocess 闸门：真起子进程（`winget`、`<exe> version`）。
	// **刻意与 intake / deps / verify / selfcheck / release / linux_package / packaging 逐字节同名**。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

// GateNames 是本层用到的三道闸门（新增一道 + 复用两道），供守卫/验收逐条对账。
func GateNames() []string {
	return []string{EnvAllowRegistry, EnvAllowWrite, EnvAllowSubprocess}
}

// NewGateNames 是本层**新增**的闸门（复用那两道不在这里 —— 它们已由各自的包声明）。
func NewGateNames() []string { return []string{EnvAllowRegistry} }

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

// GateClosedError 是闸门关着时交回的 error（**点名环境变量**，措辞是"未执行"——
// **不是**参考实现里"不是 Windows" / "本机没有 winget" 那个"试过了但失败"的形状）。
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
	// ErrRegistryGateClosed 注册表闸门关着。
	ErrRegistryGateClosed = GateClosedError{Env: EnvAllowRegistry, What: "写注册表"}
	// ErrWriteGateClosed 写盘闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
	// ErrSubprocessGateClosed 子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
)

// GateClosedRegistry 如实回答"注册表闸门是不是关着"。
func GateClosedRegistry(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowRegistry)
}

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
// 三个哨兵在**真写注册表 / 真写盘 / 真起子进程之前** +1。关着闸门时它们恒 0 ——
// 这是"闸门挂在生产原语上、而不是挂在业务层"的机械证据（§10.4 第 108 条）。

var (
	registryCalls atomic.Int64
	writeCalls    atomic.Int64
	externalCalls atomic.Int64
)

// RegistryCalls 生产注册表原语真的写了几次（新增哨兵）。
func RegistryCalls() int64 { return registryCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（结果 JSON / engine.zip 拷贝 / 临时目录）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程（`winget` / `<exe> version`）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetSentinels 把四个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
//
// 第四个（`NetCalls`）是 docker 族新增的那道出网闸门的哨兵，见 `docker_gates.go`。
func ResetSentinels() {
	registryCalls.Store(0)
	writeCalls.Store(0)
	externalCalls.Store(0)
	netCalls.Store(0)
}
