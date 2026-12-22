package selfcheck

import "strings"

// 2026-10-25 真机复测 compose 线（awesome-compose/prometheus-grafana）：三个镜像源全拉不下来，
// 而本机**早就有**加速源名字下的那份镜像 —— 只要把它打回原始标签，部署本来就能继续。
//
// 当时的报错（docker 原话）：
//
//	Error response from daemon: failed to resolve reference "docker.1panel.live/prom/prometheus:latest":
//	  failed to do request: Head "https://docker.1panel.live/v2/prom/prometheus/manifests/latest":
//	  context deadline exceeded
//	dialing registry-1.docker.io:443 container via direct connection because Docker Desktop has no
//	  HTTPS proxy: ... dial tcp 108.160.166.9:443: connectex: A connection attempt failed ...
//	tls: failed to verify certificate: x509: certificate is valid for localhost ...
//
// 判据只认**传输层**的证据（超时 / 连不上 / 域名解析不了 / TLS 握手失败）。
// 刻意**不收** "failed to resolve reference"：它在 manifest unknown / not found 这类
// 「源是通的，只是没有这个标签」里也会出现 —— 那种情况不该拿本地旧镜像顶上去。
var unreachableMarkers = []string{
	"context deadline exceeded",
	"i/o timeout",
	"dial tcp",
	"no such host",
	"connection refused",
	"connection reset",
	"network is unreachable",
	"server misbehaving",
	"tls handshake timeout",
	"tls: failed",
	"x509:",
	"proxyconnect",
	"connectex",
	"unexpected EOF",
	"failed to do request",
}

// RegistryUnreachable 判断一次拉取失败是不是「根本连不上镜像源」。
//
// 只在它为真时才去翻本地镜像库（见 PullImage）：金标里的拉取失败用例拿不到真 stderr
// （Run 只会回占位串），这里恒为假 ⇒ 不产生额外子进程调用，金标的 calls 序列一个字不动。
func RegistryUnreachable(output string) bool {
	for _, marker := range unreachableMarkers {
		if strings.Contains(output, marker) {
			return true
		}
	}
	return false
}
