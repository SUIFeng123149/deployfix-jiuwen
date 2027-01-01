package engine

import (
	"os"
	"path/filepath"
	"strings"
)

func TokenOnDisk(home string) string {
	if home == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, "engine", TokenFileName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
