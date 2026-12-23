package deployed

import (
	"net"
	"strconv"
	"time"
)

// PortOpen 端口有没有人应（对应 Python 的 `_port_open(port, timeout=0.3)`：连一下 127.0.0.1）。
//
// 这是**唯一**会真发起网络动作的判据，所以它也必须可注入（金标里给确定性结果）：
// "端口有人应"是分叉点 —— 没人应就不存在占用者，也就不会去查命令行。
func PortOpen(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
