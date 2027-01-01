package deployed

import (
	"net"
	"strconv"
	"time"
)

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
