package win

import (
	"errors"
	"sync/atomic"
)

type CancelToken struct {
	flag atomic.Bool
}

// NewCancelToken 造一个取消令牌（零值也可用；`*CancelToken` 的 nil 接收者安全）。
func NewCancelToken() *CancelToken { return &CancelToken{} }

func (t *CancelToken) Cancel() bool {
	if t == nil {
		return false
	}
	return t.flag.CompareAndSwap(false, true)
}

func (t *CancelToken) Cancelled() bool { return t != nil && t.flag.Load() }

type InstallCancelledError struct {
	Step string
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

const InstallCancelBoundary = "运行中的子进程杀不掉（`internal/proc` 本轮不许动），" +
	"取消落在步骤边界，下一步不再开始"

// IsInstallCancelled 认出"按取消收尾"这一类错误。
func IsInstallCancelled(err error) bool {
	var typed *InstallCancelledError
	return err != nil && errors.As(err, &typed)
}

func CancellableSteps() []string {
	return []string{
		"准备安装（铺文件）",
		"登记到「应用和功能」",
		"铺开引擎分发包",
		"处理 Docker",
		"装完前置检查",
	}
}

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
