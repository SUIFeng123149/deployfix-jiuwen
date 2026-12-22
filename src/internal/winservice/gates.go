package winservice

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// 这一份是**闸门 / 落痕哨兵**（照 `internal/install` / `internal/install/win` 的模式）。
//
// **先数原语、再定闸门数**（第 176 / 193 条）。本层的生产原语只有两类：
//
//	写盘（启动文件夹 `.cmd` / XDG autostart `.desktop` / 用户 systemd 单元 / 删自启项）
//	                                                      DEPLOYFIX_WINSERVICE_ALLOW_WRITE（**本层新增**）
//	子进程（`systemctl --user …` / `schtasks /query`）       DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（**复用**）
//
// ① **写盘闸门为什么是本层新增的一道**（而不是并进 `DEPLOYFIX_INSTALL_ALLOW_WRITE`）：
// 本层写的是**用户登录自启面**（`%APPDATA%\…\Startup` / `~/.config/autostart` /
// `~/.config/systemd/user`）—— 与安装器的**安装根**是两种不同的机器状态、也是两种不同的
// 后果（安装器铺的是自己的文件；自启项是"每次登录都替你起一个进程"）。用户可能愿意让安装
// 器铺文件、但不愿意让它写登录自启项；合成一道就再也分不开了。
//
// ② **注册表：本层没有这条原语** ⇒ **不新增注册表闸门**（第 176 条）。
// `status` 的 SCM 那一格走的是 `winhost.service_state` → 一条 `sc query` **子进程**
// （走子进程闸门），不碰注册表；`is_elevated` 读的是**进程 token**，不是注册表。
// 凭空造一道没有原语挂着的注册表闸门 = 一条假的"已防护"证据。
//
// ③ **子进程闸门复用**：与 intake / deps / verify / selfcheck / release / linux_package /
// packaging / install / install-win **逐字节相同**（子进程原语是共用的那一套，重写一个
// 名字就是判据分叉）。
//
// ④ **本层没有出网面** ⇒ 不新增网络闸门。
//
// ⑤ 还有一条**宁可不做**的动作不靠闸门，靠**代码里根本没有这条路**（D4）：
// 提权命令（`sc` / `schtasks` / `nssm`）**永不代跑** —— 只作为可复制文本交给用户。
const (
	// EnvAllowWrite 闸门：**本层新增**——真写 / 真删用户登录自启面。
	EnvAllowWrite = "DEPLOYFIX_WINSERVICE_ALLOW_WRITE"
	// EnvAllowSubprocess 闸门：真起子进程。**刻意与其它九层逐字节同名**。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
)

// GateNames 是本层用到的两道闸门（新增一道 + 复用一道），供守卫/验收逐条对账。
func GateNames() []string { return []string{EnvAllowWrite, EnvAllowSubprocess} }

// NewGateNames 是本层**新增**的闸门（复用的那道不在这里 —— 它已由各自的包声明）。
func NewGateNames() []string { return []string{EnvAllowWrite} }

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string { return "（未执行：闸门未开：" + env + "=1）" }

// GateClosedError 是闸门关着时交回的 error（**点名环境变量**，措辞是"未执行"——
// **不是**参考实现里"权限不够 / 文件写不了"那个"试过了但失败"的形状）。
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
	// ErrWriteGateClosed 写盘闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写登录自启项"}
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

// WriteCalls 生产写盘原语真的写了几次（自启项文件 / 目录 / 删除）。
func WriteCalls() int64 { return writeCalls.Load() }

// ExternalCalls 生产子进程原语真的起了几次进程（`systemctl --user` / `schtasks`）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetSentinels 把两个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	writeCalls.Store(0)
	externalCalls.Store(0)
}
