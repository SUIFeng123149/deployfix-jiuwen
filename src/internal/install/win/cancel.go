package win

import (
	"errors"
	"sync/atomic"
)

// 取消面（P1 新增的**真原语**）—— Setup GUI 的 `Actions.Cancel` 要接的东西。
//
// # 为什么"取消"必须是一个真原语，而不是一个标志位
//
// `PerformInstall`（`setup.go`）是**阻塞式**的一段编排：铺文件 → 登记 ARP → 拷引擎包 →
// 引导 Docker → 前置检查。在它跑的过程中，读它的那一侧**不能**去改它的局部变量，
// 唯一的正解是"**两边都看得见的一个令牌**"：调用方（goroutine 里跑安装的那一侧）把它交给
// `PerformInstallOptions.Cancelled`，HTTP 那侧调 `Cancel()` 翻它 —— 于是 `PerformInstall`
// 在**下一个步骤边界**上自己看见、自己收尾。
//
// # 诚实边界（**哪些步骤不可取消**）
//
// `internal/proc` 本轮**不许动**（它没有"杀一个正在跑的 `RunText`"的出口）⇒ 本原语**杀不掉**
// 已经在跑的那一个步骤。取消落在**步骤边界**上：
//
//	可取消（边界）  准备安装（铺文件）/ 登记到「应用和功能」/ 铺开引擎分发包 /
//	                处理 Docker / 装完前置检查
//	不可取消（原子）`install.ClientInstall`（铺文件 + 装后自检 + **失败回滚**）/
//	                写 ARP 注册表 / `winget`|安装器子进程 / 下载安装器 / 前置检查四项
//
// **已完成的步骤不回滚**（回滚是 `ClientInstall` 自己的事，且只在它失败时做）——
// 这句话写在 `InstallCancelledError.Error()` 里，用户看到的是实话，不是"已取消"三个字。
type CancelToken struct {
	flag atomic.Bool
}

// NewCancelToken 造一个取消令牌（零值也可用；`*CancelToken` 的 nil 接收者安全）。
func NewCancelToken() *CancelToken { return &CancelToken{} }

// Cancel 置位并回答"**这一次调用**是不是真的把它翻过来了"。
//
// 语义与 `setupinstall.Actions.Cancel` 的 `bool` 同形（参考实现那侧是"返回真的取消了没有"）：
// 第一次 `true`、之后 `false`（已经取消了）—— 绝不"每次都回 true"（那是假的取消成功）。
func (t *CancelToken) Cancel() bool {
	if t == nil {
		return false
	}
	return t.flag.CompareAndSwap(false, true)
}

// Cancelled 是**给安装编排查的**那一侧（`PerformInstallOptions.Cancelled` 直接接它）。
func (t *CancelToken) Cancelled() bool { return t != nil && t.flag.Load() }

// InstallCancelledError 是"安装按取消收尾"的**响亮**结论（类型可断言，文本会漂）。
type InstallCancelledError struct {
	// Step 是被取消时**正要开始**的那一步（步骤边界名，见 `CancellableSteps()`）。
	Step string
	// Done 是取消生效前**已经做完**的那几步（人话，给用户看"什么已经改了"）。
	Done []string
}

func (e *InstallCancelledError) Error() string {
	done := "还没有任何步骤完成"
	if len(e.Done) > 0 {
		done = "已完成且**不回滚**的步骤：" + joinSteps(e.Done)
	}
	return "已取消：在「" + e.Step + "」之前停下（" + done + "；" +
		InstallCancelBoundary + "）"
}

// InstallCancelBoundary 是"取消落在哪一层"的**一句话口径**（护栏 / 单测 / 验收共用一份）。
const InstallCancelBoundary = "运行中的子进程杀不掉（`internal/proc` 本轮不许动），" +
	"取消落在步骤边界，下一步不再开始"

// IsInstallCancelled 认出"按取消收尾"这一类错误。
func IsInstallCancelled(err error) bool {
	var typed *InstallCancelledError
	return err != nil && errors.As(err, &typed)
}

// CancellableSteps 是**可取消**的步骤边界（顺序即安装次序；`PerformInstall` 在每一步之前查一次）。
//
// 这份清单是**契约**（要如实告诉用户"取消能停在哪"），所以它必须**可断言**：
// `docker_assembly_test.go` 的 `TestCancelBoundariesAreCoveredByPerformInstall` 拿它逐条去
// `setup.go` 的源码里找对应调用点 —— 少一个边界就是"页面上说能取消、其实那一步不停"。
func CancellableSteps() []string {
	return []string{
		"准备安装（铺文件）",
		"登记到「应用和功能」",
		"铺开引擎分发包",
		"处理 Docker",
		"装完前置检查",
	}
}

// NonCancellableSteps 是**不可取消**（原子）的步骤 —— 如实登记，别让用户以为"点一下立刻停"。
func NonCancellableSteps() []string {
	return []string{
		"铺文件 + 装后自检 + 失败回滚（`install.ClientInstall`）",
		"写 ARP 注册表（`SetRegistryValues`）",
		"`winget install` 或官方安装器（子进程）",
		"下载 Docker Desktop 安装器（出网）",
		"装完前置检查的四项探测",
	}
}

// joinSteps 把步骤名折成一行（人话）。
//
// 用 `、` 而不是 `, `：这一行会出现在用户能看到的 `reason` 里（与仓库里其余文案同气质）。
func joinSteps(steps []string) string {
	out := ""
	for index, step := range steps {
		if index > 0 {
			out += "、"
		}
		out += step
	}
	return out
}
