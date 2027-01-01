package web

import (
	"path/filepath"
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

const middlewareProjectLabel = "com.docker.compose.project"

// middlewareProjectLabelPrefix 是"这个标签已经在 argv 里了"的判据前缀。
const middlewareProjectLabelPrefix = middlewareProjectLabel + "="

func (s *LiveSession) injectMiddlewareProjectLabel(toolName string, args *pyjson.Object) {
	if s == nil || args == nil || toolName != "exec_command" {
		return
	}
	argv := argvOfArgs(args)
	if !isDockerRunOrCreateArgv(argv) {
		return
	}
	if hasMiddlewareProjectLabel(argv) {
		return
	}
	if !s.dockerRunInSessionScope(args) {
		return
	}
	project := s.middlewareGroupNameForInjection()
	if project == "" {
		return
	}
	injected := make([]string, 0, len(argv)+1)
	injected = append(injected, argv[0], argv[1])
	injected = append(injected, middlewareProjectLabelFlag(project))
	injected = append(injected, argv[2:]...)
	args.Set("argv", pyjson.AsList(injected))
}

func middlewareProjectLabelFlag(project string) string {
	return "--label=" + middlewareProjectLabel + "=" + project
}

func isDockerRunOrCreateArgv(argv []string) bool {
	if len(argv) < 3 {
		return false
	}
	head := strings.ToLower(filepath.Base(argv[0]))
	if head != "docker" && head != "docker.exe" {
		return false
	}
	switch strings.ToLower(argv[1]) {
	case "run", "create":
		return true
	}
	return false
}

func hasMiddlewareProjectLabel(argv []string) bool {
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if token == "--label" || token == "-l" {
			if index+1 < len(argv) && strings.HasPrefix(argv[index+1], middlewareProjectLabelPrefix) {
				return true
			}
			continue
		}
		if value, ok := labelOptionValue(token); ok {
			if strings.HasPrefix(value, middlewareProjectLabelPrefix) {
				return true
			}
		}
	}
	return false
}

func labelOptionValue(token string) (string, bool) {
	if strings.HasPrefix(token, "--label=") {
		return strings.TrimPrefix(token, "--label="), true
	}
	if strings.HasPrefix(token, "-l") {
		rest := strings.TrimPrefix(token, "-l")
		rest = strings.TrimPrefix(rest, "=")
		if rest != "" {
			return rest, true
		}
	}
	return "", false
}

func (s *LiveSession) dockerRunInSessionScope(args *pyjson.Object) bool {
	root := s.ProjectRoot()
	if root == "" {
		return false
	}
	roots := s.rootSetHandle()
	if roots == nil {
		return false
	}
	base := hostpath.Resolve(root)
	cwd := base
	if raw := pyStrOr(objectField(args, "cwd")); raw != "" {
		cwd = hostpath.Resolve(hostpath.Concat(base, raw))
	}
	return roots.Contains(cwd)
}

func (s *LiveSession) middlewareGroupNameForInjection() string {
	root := s.ProjectRoot()
	if root == "" {
		return ""
	}
	return deployed.MiddlewareProjectNameForCommands("", root, s.observedComposeArgvs())
}

func (s *LiveSession) observedComposeArgvs() [][]string {
	collector := s.middlewareCollectorHandle()
	if collector == nil {
		return nil
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	out := make([][]string, 0, len(collector.specs))
	for _, spec := range collector.specs {
		if len(spec.argv) > 0 {
			out = append(out, spec.argv)
		}
	}
	return out
}
