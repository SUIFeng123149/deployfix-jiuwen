package compose

import "strings"

func BackendName(composeCmd []string) string {
	if len(composeCmd) == 0 {
		return ""
	}
	switch strings.TrimSpace(composeCmd[0]) {
	case "docker", "docker-compose":
		return "docker"
	case "podman":
		return "podman"
	case "nerdctl":
		return "nerdctl"
	}
	return ""
}
