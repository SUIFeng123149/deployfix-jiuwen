package engine

import "deployfix/src/internal/proc"

// excludedTCPRanges 读 Windows 的 TCP 排除段（`netsh interface ipv4 show excludedportrange protocol=tcp`）。
//
// 为什么要 shell 出去：排除段只存在于 Windows 的网络栈配置里，没有 Win32 API 直接枚举它
// （`GetTcpTable2` 只给已绑定的连接，不给保留区间）。命令是只读的、参数固定、不需要管理员。
//
// 走 `internal/proc` 而不是裸 `os/exec`（守卫 TestNoBareExecOutsideProcPackage 钉着）：
// 它自带 `CREATE_NO_WINDOW`（引擎是 GUI 形态时不会闪黑框）、超时与 GBK 容错解码。
func excludedTCPRanges() ([]PortRange, error) {
	out, err := proc.Output("netsh", "interface", "ipv4", "show", "excludedportrange", "protocol=tcp")
	if err != nil {
		return nil, err
	}
	return ParseExcludedRanges(out), nil
}
