package sandbox

import (
	"path/filepath"
	"slices"
	"strings"
)

var gitDirectoryReadOnlyCommands = []string{
	"status", "log", "diff", "show", "branch", "rev-parse", "stash",
	"remote", "tag", "describe", "ls-files", "blame", "shortlog", "reflog",
	"grep", "ls-tree", "cat-file",
}

// gitDirectoryArgs returns only project-local -C targets for commands from
// the existing T0 Git read-only rule. Mutating commands retain normal rules.
func gitDirectoryArgs(argv []string) []string {
	if !slices.Contains(gitDirectoryReadOnlyCommands, gitDirectoryTerminal(argv)) {
		return nil
	}
	var directories []string
	for index := 1; index+1 < len(argv); index++ {
		if argv[index] != "-C" {
			continue
		}
		directories = append(directories, argv[index+1])
		index++
	}
	return directories
}

func classifyGitDirectory(segment []string) (int, string, error) {
	if len(segment) < 4 || !strings.EqualFold(filepath.Base(segment[0]), "git") {
		return classifyRule(segment)
	}
	var roots []string
	for index := 1; index+1 < len(segment); index++ {
		if segment[index] != "-C" {
			continue
		}
		roots = append(roots, segment[index+1])
		index++
	}
	if len(roots) == 0 || !slices.Contains(gitDirectoryReadOnlyCommands, gitDirectoryTerminal(segment)) {
		return classifyRule(segment)
	}
	return classifyRule(removeGitDirectoryArgs(segment))
}

func gitDirectoryRoots(argv []string) []string {
	if len(argv) < 4 || !strings.EqualFold(filepath.Base(argv[0]), "git") {
		return nil
	}
	var roots []string
	for index := 1; index+1 < len(argv); index++ {
		if argv[index] != "-C" {
			continue
		}
		if root := strings.TrimSpace(argv[index+1]); root != "" {
			roots = append(roots, root)
		}
		index++
	}
	return roots
}

func gitDirectoryTerminal(argv []string) string {
	withValue := []string{
		"-c", "--config-env", "--exec-path", "--git-dir", "--work-tree",
		"--namespace", "--super-prefix", "--config",
	}
	for index := 1; index < len(argv); index++ {
		if argv[index] == "-C" && index+1 < len(argv) {
			index++
			continue
		}
		if slices.Contains(withValue, argv[index]) {
			index++
			continue
		}
		if !strings.HasPrefix(argv[index], "-") {
			return argv[index]
		}
	}
	return ""
}

func removeGitDirectoryArgs(argv []string) []string {
	command := []string{argv[0]}
	for index := 1; index < len(argv); index++ {
		if argv[index] == "-C" && index+1 < len(argv) {
			index++
			continue
		}
		command = append(command, argv[index])
	}
	return command
}

func isGitPathOptionValue(argv []string, index int) bool {
	if index == 0 || index >= len(argv) || !strings.EqualFold(filepath.Base(argv[0]), "git") {
		return false
	}
	return slices.Contains([]string{
		"--git-dir", "--work-tree",
	}, argv[index-1])
}
