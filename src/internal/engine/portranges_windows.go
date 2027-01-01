package engine

import (
	"net"
	"os"
	"strconv"

	"deployfix/src/internal/proc"
)

func excludedTCPRanges() ([]PortRange, error) {
	if path := os.Getenv("DEPLOYFIX_NETSH_EXCLUSIONS_FILE"); path != "" {
		text, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return ParseExcludedRanges(string(text)), nil
	}
	out, err := proc.Output("netsh", "interface", "ipv4", "show", "excludedportrange", "protocol=tcp")
	if err != nil {
		return nil, err
	}
	return ParseExcludedRanges(out), nil
}

func ReadPortExclusions() (string, error) {
	if path := os.Getenv("DEPLOYFIX_NETSH_EXCLUSIONS_FILE"); path != "" {
		text, err := os.ReadFile(path)
		return string(text), err
	}
	return proc.Output("netsh", "interface", "ipv4", "show", "excludedportrange", "protocol=tcp")
}

// excludedTCPRange returns the Windows reservation containing port.
func excludedTCPRange(port int) (PortRange, bool) {
	ranges, err := excludedTCPRanges()
	if err != nil {
		return PortRange{}, false
	}
	for _, item := range ranges {
		if item.Covers(port) {
			return item, true
		}
	}
	return PortRange{}, false
}

func ReservedPort(port int) (PortRange, bool) { return excludedTCPRange(port) }

func PendingPort(config map[string]any) int {
	if raw := os.Getenv("DEPLOYFIX_ENGINE_PORT"); raw != "" {
		if port, err := strconv.Atoi(raw); err == nil {
			return port
		}
	}
	if cfg, ok := config["engine"].(map[string]any); ok {
		if raw, present := cfg["port"]; present {
			if port, ok := pyInt(raw); ok {
				return port
			}
		}
	}
	return 0
}

// SuggestPortWithExclusions binds a loopback port outside the supplied
// Windows reservation table.
func SuggestPortWithExclusions(text string) (int, bool) {
	ranges := ParseExcludedRanges(text)
	for port := 19188; port <= 65535; port++ {
		reserved := false
		for _, item := range ranges {
			if item.Covers(port) {
				reserved = true
				break
			}
		}
		if reserved {
			continue
		}
		listener, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			_ = listener.Close()
			return port, true
		}
	}
	return 0, false
}
