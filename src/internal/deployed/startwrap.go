package deployed

import (
	"os"
	"strings"
)

const startWrapperOffEnv = "DEPLOYFIX_NO_START_STRIP"

func StripStartWrapper(argv []string) ([]string, bool) {
	if len(argv) < 4 {
		return argv, false
	}
	if strings.TrimSpace(os.Getenv(startWrapperOffEnv)) == "1" {
		return argv, false
	}
	client := strings.ToLower(strings.TrimSuffix(baseNameWindows(argv[0]), ".exe"))
	if client != "cmd" || !strings.EqualFold(argv[1], "/c") || !strings.EqualFold(argv[2], "start") {
		return argv, false
	}
	rest := argv[3:]
	if len(rest) > 0 && rest[0] == "" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return argv, false
	}
	if strings.HasPrefix(rest[0], "/") || strings.HasPrefix(rest[0], "-") {
		return argv, false
	}
	return rest, true
}
