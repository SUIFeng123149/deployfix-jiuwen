package cli

import "sort"

var notMigrated = map[string]struct {
	Module string
	What   string
}{}

func NotMigratedCommands() []string {
	out := make([]string, 0, len(notMigrated))
	for path := range notMigrated {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func notMigratedFor(path string) (module string, what string, found bool) {
	candidate := path
	for candidate != "" {
		if entry, ok := notMigrated[candidate]; ok {
			return entry.Module, entry.What, true
		}
		if index := lastSpace(candidate); index >= 0 {
			candidate = candidate[:index]
			continue
		}
		break
	}
	return "", "", false
}

func lastSpace(text string) int {
	for index := len(text) - 1; index >= 0; index-- {
		if text[index] == ' ' {
			return index
		}
	}
	return -1
}
