package ui

import (
	"io"
	"os"
	"time"
)

// SystemOptions 是生产装配的**落点**（不是"机器事实"：机器事实由平台原语自己读）。
type SystemOptions struct {
	// Stdout 是 `safe_print` / `make_console()` 的缺省落点（nil ⇒ `os.Stdout`）。
	// CLI 与客户端壳可以把它换成自己的通道（例如捕获到日志里）——**判据不变**。
	Stdout io.Writer
}

// System 构造**生产装配**：五个注入点逐项指向真实现。
//
// **没有闸门**（本层没有原语）：这里唯一的副作用是"往 `Stdout` 写字"与一次
// `time.Sleep`；代码页 / 编解码器查询是**只读**。见包注释的"闸门账"。
func System(opts SystemOptions) Deps {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	deps := Deps{
		TargetEncoding: systemTargetEncoding,
		CanEncode:      systemCanEncode,
		ReadFile:       os.ReadFile,
		Sleep: func(seconds float64) {
			time.Sleep(time.Duration(seconds * float64(time.Second)))
		},
		Stdout: func() io.Writer { return stdout },
	}
	deps.Require()
	return deps
}
