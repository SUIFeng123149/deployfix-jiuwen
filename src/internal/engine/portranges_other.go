//go:build !windows

package engine

func excludedTCPRanges() ([]PortRange, error) { return nil, nil }

func ReadPortExclusions() (string, error) { return "", nil }

func ReservedPort(int) (PortRange, bool) { return PortRange{}, false }

func PendingPort(config map[string]any) int {
	if cfg, ok := config["engine"].(map[string]any); ok {
		if raw, present := cfg["port"]; present {
			if port, ok := pyInt(raw); ok {
				return port
			}
		}
	}
	return 0
}

func SuggestPortWithExclusions(string) (int, bool) { return 0, false }
