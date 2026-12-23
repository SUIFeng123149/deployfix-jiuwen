package install

import (
	"errors"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// 这一份是**闸门 / 落痕哨兵**（照 `internal/release` / `internal/install/linux` 的模式）。
//
// 本层有**三道**闸门（第十二批 V 轨从两道扩到三道，另一道是"子进程"，见下）：
//
//	写盘（安装 / 卸载 / 回滚 / 清单 / 启动器）  DEPLOYFIX_INSTALL_ALLOW_WRITE
//	子进程（自检 `version`/`templates --json`、运行时探测、uv 自举、powershell 建捷径）
//	                                            DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	**安装根之外建捷径**（桌面 / 开始菜单的 `.lnk`）  DEPLOYFIX_INSTALL_ALLOW_SHORTCUT
//
// **为什么第三道是这一批新加的**（§10.4 第 176 条的正面用法：**能分开的两层机器状态
// 不许合成一道闸门**）：用户的**桌面 / 开始菜单**与我们的**安装根**是两种不同的机器状态 ——
// 前者不在我们自己的目录里，用户从没同意过"安装一下就在桌面上多一个图标"。所以
// `ShortcutWrite` 这条生产原语**两道都得开**（捷径闸门 + 子进程闸门；写动作发生在
// powershell 子进程里面），"只开本层"必须点名另一道并且**零落点**（真机判据在 `acceptance/64`）。
//
// **仍然不新增网络闸门**：参考实现里那条要出网的路径（`installer.provision_runtime_with_uv`，
// uv 自举 CPython 约 30MB）这一批已经落地，但它的"出网"与"起 `uv` 子进程"**不可分**
// （下载发生在那个子进程里面）⇒ 它挂的就是上面那道子进程闸门。凭空再加一道网络闸门
// 就是一条假的"已防护"证据（§10.4 第 176 条：先数原语、再定闸门数；能分开的才分开）。
//
// 另外两条**宁可不做**的动作（用户环境）不靠闸门，靠**代码里根本没有这条路**：
// 本层**不写 PATH、不改注册表**（README 里只给用户可复制的命令，D4）。

const (
	// EnvAllowWrite 闸门：真写盘（安装根 / 清单 / 启动器 / 卸载脚本 / 回滚删目录）。
	// **本层新增的同类命名**（与 selfcheck / deps / release / linux_package / packaging
	// 的写闸门**都不同名** —— 撞名 = 用户开一道连带开了另一道）。
	EnvAllowWrite = "DEPLOYFIX_INSTALL_ALLOW_WRITE"
	// EnvAllowSubprocess 闸门：真起子进程（`<runtime> -c "import sys…"` 探版本、
	// 安装后自检 `<exe> version` / `<exe> templates --json`、`uv python install/find 3.12`、
	// 建捷径那一次 `powershell -Command …`）。
	//
	// 与 intake / compose / reuse / envfingerprint / sandbox / tools / verify / k8senv /
	// selfcheck / deps / release / linux_package / packaging **逐字节相同**
	// （子进程原语是共用的那一套，重写一个名字就是判据分叉）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowShortcut 闸门：**在安装根之外**写一条 `.lnk`（用户的桌面 / 开始菜单）。
	//
	// 命名沿用家族（`DEPLOYFIX_*_ALLOW_*`）、且与全仓库既有闸门**都不重名**
	// （装配守卫 `TestGateConstantsAreFamilyAndDistinct` 有相等断言）—— 这条闸门守的是
	// 本层**唯一一处越界写**：桌面/开始菜单不在安装根里，安装不该顺手改用户的桌面。
	EnvAllowShortcut = "DEPLOYFIX_INSTALL_ALLOW_SHORTCUT"
)

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string {
	return "（未执行：闸门未开：" + env + "=1）"
}

// GateClosedError 是闸门关着时交回的 error（**点名环境变量**，措辞是"未执行"——
// **不是**参考实现里"目录已存在且不是本安装器的目录" / "自检失败" 那个形状）。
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
	// ErrWriteGateClosed 写盘的闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
	// ErrSubprocessGateClosed 子进程的闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	// ErrShortcutGateClosed 建捷径的闸门关着（**写在安装根之外**的那一道）。
	ErrShortcutGateClosed = GateClosedError{Env: EnvAllowShortcut, What: "在桌面 / 开始菜单建快捷方式"}
)

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedShortcut 如实回答"建捷径的闸门是不是关着"。
func GateClosedShortcut(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowShortcut)
}

// IsGateClosed 认出"闸门关着"这一类错误。
func IsGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}

// FillGateDefaults 给点名的那几道闸门补**缺省值**，返回**真的补了**哪几个。
//
// # 为什么机制只有一份、名单由调用方给
//
// "用户走的那条路"（双击 / 人执行一条命令）与"自动化那条路"（单测 / 验收 / CI）要的是
// 相反的东西：前者要"开箱即用"，后者要"一个原语都不许碰"。**参考实现
// （`src/deployfix/**`）里根本没有闸门这一族**（已核实：全树 grep 不到任何
// `DEPLOYFIX_*_ALLOW_*`）—— 它是 Go 迁移期给自动化通路加的保险 ⇒ **产品入口必须把它
// 补回"用户点了一下就等于同意"那个语义**，否则装出来的产品比 Python 版**少做一截**。
// 实测形状（第十六条轨道块 1，一手）：向导里点安装回
// `写盘未执行（闸门未开：DEPLOYFIX_INSTALL_ALLOW_WRITE=1）`；
// `update --from` 回 `未执行（闸门未开：DEPLOYFIX_RELEASE_ALLOW_WRITE=1）`。
//
// 名单**必须由入口自己给**：本包只认得自己那三道 —— `internal/install` 不许 import
// `internal/release` / `internal/install/win`（release 反过来 import 本包，会成环）。
//
// # 三条口径（照 `internal/clientshell` 那条既有先例：宿主进程 = "用户点了一下"的结果，不挂闸门）
//
//   - **只在环境里没有这个变量时**补 `=1`（`lookup` 要能分开"没设"与"设成空"）；
//   - 用户设过就**一个字都不动** —— 想关掉的人（自动化、排查）照旧关得掉；
//   - 补了哪几个**如实交回**（调用方负责打一行；绝不静默开闸门）。
//
// 两个函数入参（而不是直接 `os.Setenv`）是为了让"补了哪些 / 没动哪些"能被**真跑一次**地判
// （入口单测注入假件，不去改测试进程自己的环境）。
//
// **去重是必须的**：同一道闸门在多个层里是同名的（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 就是
// 引擎 / 安装 / 发布 / intake 共用的那一道）—— 名单里列两遍会让"补了哪几个"把同一个变量
// 报两次，用户读到的是"补了 8 道"而实际只有 7 个变量。
func FillGateDefaults(names []string, lookup func(string) (string, bool),
	set func(string, string) error) []string {
	opened := []string{}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if _, present := lookup(name); present {
			continue
		}
		if err := set(name, "1"); err == nil {
			opened = append(opened, name)
		}
	}
	return opened
}

// ── 落痕哨兵 ────────────────────────────────────────────────────────────────
//
// 三个哨兵在**真写盘 / 真起子进程 / 真建捷径之前** +1。关着闸门时它们恒 0 —— 这是
// "闸门挂在生产原语上、而不是挂在业务层"的机械证据（§10.4 第 108 条）。

var (
	externalCalls atomic.Int64
	writeCalls    atomic.Int64
	shortcutCalls atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（安装 / 清单 / 启动器 / 回滚删目录）。
func WriteCalls() int64 { return writeCalls.Load() }

// ShortcutCalls 生产捷径原语真的去建了几条 `.lnk`（**安装根之外**那一次写）。
func ShortcutCalls() int64 { return shortcutCalls.Load() }

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	writeCalls.Store(0)
	shortcutCalls.Store(0)
}
