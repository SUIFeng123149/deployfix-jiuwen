package deployed

import (
	"strings"

	"deployfix/src/internal/registry"
)

type layout struct {
	// middleware 是项目内 `.deployfix/middleware.json` 声明的那批中间件（没声明就是 nil）。
	middleware []middlewareDeps
	containers bool
	local      bool
}

func (l layout) pure() bool {
	return l.containers && !l.local && len(l.middleware) == 0
}

func (l layout) mixed() bool {
	faces := 0
	for _, on := range []bool{l.containers, l.local, len(l.middleware) > 0} {
		if on {
			faces++
		}
	}
	return faces > 1
}

func (e Env) layoutOf(item *registry.Item) layout {
	var out layout
	if item == nil {
		return out
	}
	out.containers = item.Str("form") == "compose"
	for _, argv := range registry.StartCommands(item) {
		if looksLikeContainerStart(argv) {
			continue
		}
		out.local = true
		break
	}
	out.middleware = middlewaresOf(item)
	return out
}

// containerClients 是会被 `looksLikeContainerStart` 认的容器命令。
var containerClients = map[string]bool{
	"docker": true, "podman": true, "nerdctl": true,
	"docker-compose": true, "podman-compose": true,
}

var containerVerbs = map[string]bool{
	"compose": true, "run": true, "up": true, "start": true, "create": true, "restart": true,
}

func looksLikeContainerStart(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	client := strings.ToLower(strings.TrimSuffix(baseNameWindows(argv[0]), ".exe"))
	if !containerClients[client] {
		return false
	}
	for _, arg := range argv[1:] {
		verb := strings.ToLower(arg)
		if strings.HasPrefix(verb, "-") {
			continue
		}
		return containerVerbs[verb]
	}
	return false
}

func baseNameWindows(arg string) string {
	if index := strings.LastIndexAny(arg, `/\`); index >= 0 {
		return arg[index+1:]
	}
	return arg
}
