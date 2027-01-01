package selfcheck

import "strings"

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

func RegistryUnreachable(output string) bool {
	for _, marker := range unreachableMarkers {
		if strings.Contains(output, marker) {
			return true
		}
	}
	return false
}
