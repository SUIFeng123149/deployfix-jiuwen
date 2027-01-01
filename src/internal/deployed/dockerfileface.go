package deployed

import (
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/registry"
)

// dockerfilePsTimeout docker ps 的上限：一次列表查询，30 秒足够（不能用 compose 的 60s）。
const dockerfilePsTimeout = 30 * time.Second

const dockerfileProjectLabel = "com.docker.compose.project"

func (e Env) dockerfileFaceStatus(item *registry.Item) (map[string]any, bool) {
	if item == nil || item.Str("form") != "dockerfile" {
		return nil, false
	}
	root := item.Str("root")
	if strings.TrimSpace(root) == "" || !isDir(root) {
		return map[string]any{
			"state": "unknown",
			"detail": "确认不了 dockerfile 形态的状态：工程目录不在了（" + root +
				"）—— 请用 CLI：docker ps --filter label=" + dockerfileProjectLabel,
		}, true
	}
	project := dockerfileProjectOf(item)
	return e.dockerfileFaceStatusWithProject(item, project)
}

func (e Env) dockerfileFaceStatusWithProject(item *registry.Item, project string) (map[string]any, bool) {
	if project == "" {
		return map[string]any{
			"state": "unknown",
			"detail": "确认不了 dockerfile 形态的状态：算不出这套部署的项目标签（" +
				dockerfileProjectLabel + "）—— 请用 CLI：docker ps，或 docker ps --filter name=<容器名> 自己核对",
		}, true
	}
	argv := []string{"docker", "ps", "-a",
		"--filter", "label=" + dockerfileProjectLabel + "=" + project,
		"--format", "{{.Names}}|{{.State}}"}
	code, out := e.runner()(argv, "", dockerfilePsTimeout)
	switch {
	case code == -1:
		return map[string]any{
			"state": "unknown",
			"detail": "确认不了 dockerfile 形态的状态：本机找不到 docker（不在 PATH 上，或远程目标上没装）；" +
				"请用 CLI：" + strings.Join(argv, " ") + "（妙手不会把「看不见」当成结论）",
		}, true
	case code == -2:
		return map[string]any{"state": "unknown",
			"detail": "确认不了 dockerfile 形态的状态：docker ps 超时（30s）"}, true
	case code != 0:
		return map[string]any{"state": "unknown", "detail": "确认不了 dockerfile 形态的状态：docker ps 退出码 " +
			fmt.Sprintf("%d", code) + "（" + headChars(dockerfileFirstLine(out), 160) + "）"}, true
	}
	return dockerfileFacePayload(project, out), true
}

func dockerfileFacePayload(project string, output string) map[string]any {
	rows := parseDockerfileContainers(output)
	if len(rows) == 0 {
		return map[string]any{
			"state": "stopped",
			"detail": "按项目标签 " + dockerfileProjectLabel + "=" + project +
				" 没有找到容器（未启动、已清理，或这些容器不是妙手起的 —— 那种情况标签上不会有本项目名）",
		}
	}
	running := 0
	for _, row := range rows {
		if strings.HasPrefix(strings.ToLower(row.state), "running") {
			running++
		}
	}
	switch {
	case running == len(rows):
		return map[string]any{"state": "running",
			"detail": fmt.Sprintf("%d/%d 个容器在跑（项目标签 "+
				dockerfileProjectLabel+"=%s）", running, len(rows), project)}
	case running == 0:
		return map[string]any{"state": "stopped",
			"detail": fmt.Sprintf("0/%d 在跑（容器都在、但都停了；项目标签 "+
				dockerfileProjectLabel+"=%s）", len(rows), project)}
	default:
		return map[string]any{"state": "partial",
			"detail": fmt.Sprintf("%d/%d 个容器在跑（项目标签 "+
				dockerfileProjectLabel+"=%s）", running, len(rows), project)}
	}
}

// dockerfileContainer 是 docker ps --format "{{.Names}}|{{.State}}" 的一行。
type dockerfileContainer struct {
	name  string
	state string
}

func parseDockerfileContainers(output string) []dockerfileContainer {
	out := []dockerfileContainer{}
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		name, state, found := strings.Cut(trimmed, "|")
		name = strings.TrimSpace(name)
		if !found || name == "" {
			continue
		}
		out = append(out, dockerfileContainer{name: name, state: strings.TrimSpace(state)})
	}
	return out
}

func dockerfileProjectOf(item *registry.Item) string {
	if item == nil {
		return ""
	}
	return MiddlewareProjectNameForCommands("", item.Str("root"), registry.StartCommands(item))
}

func dockerfileFirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
