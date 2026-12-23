package deployed

// M3 · D3：**dockerfile 独立面** —— form=dockerfile 的登记有自己的容器面，
// 不再被折叠成 compose、也不再是「这一档不支持在界面里看状态」。
//
// # 病灶（M0 · P3 遗留的那一格）
//
// P3 把 dockerfile 从「假装 compose」改成「明说不支持」——那解决了「一按状态就跑
// docker compose ps、必然失败」的问题，但**代价是 dockerfile 项目在界面上永远没有状态**。
// 而 dockerfile 形态的容器是**真实存在**的（docker build + docker run），
// 只是没有 compose 工程文件。
//
// # 分流判据：有没有 compose 工程
//
// Status 的容器面按「是不是 compose 工程」分流（卡里点名的做法）：
//
//	form=compose     → 原来的 compose 面（compose ps，**逐字节不变**，金标盯着）
//	form=dockerfile  → 本文件：docker ps --filter label=<项目标签>
//	其余             → 原样走 M0 的「明说不支持」
//
// # 项目标签用的是**既有约定**，不新造
//
// 标签是 com.docker.compose.project —— 这个仓库里已经在用它做「同一个项目的容器归一组」：
//
//   - internal/web/middlewaregroup.go 在模型跑 docker run **之前**把
//     --label=com.docker.compose.project=<名字> 注入 argv；
//   - 注入的名字来自 deployed.MiddlewareProjectNameForCommands("", root, 已观察到的 compose argv)
//     —— **单一事实来源**，本文件调的是同一个函数（那段注释就是「绝不另写一套名字」）。
//
// 于是 dockerfile 形态起的容器（docker run）身上**本来就有**这个标签，按它筛即是「本项目」。
// 取不到名字（既没有根、也没有任何 compose 事实）⇒ **如实回「确认不了」**，不瞎筛：
// 筛一个空标签会把这台机器上**所有**容器都列进来，那比不给结论更糟。
//
// # 边界
//
//   - 只读：本文件只跑 docker ps，**一条写命令都没有**（启动/停止/日志仍走 M0 的
//     「不支持在界面管理，请用 CLI」—— 那三档要动容器生命周期，不在本卡范围）；
//   - 不动 ManageFaces（web/backfill_form_internal_test.go 冻着 form → 面 的映射）；
//   - 不起真子进程：走本包既有的 Env.Runner 注入点（生产 = defaultRunner → internal/proc）。

import (
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/registry"
)

// dockerfilePsTimeout docker ps 的上限：一次列表查询，30 秒足够（不能用 compose 的 60s）。
const dockerfilePsTimeout = 30 * time.Second

// dockerfileProjectLabel 是本层读的那个项目标签（与 internal/web 注入的是**同一个键**）。
//
// 声明成常量而不是从 web 包引：deployed 被 web 依赖，反向引用会成环；
// 而这个字符串是 Docker 的**外部约定**（compose spec 的标签名），两处都写常量是对的。
const dockerfileProjectLabel = "com.docker.compose.project"

// dockerfileFaceStatus 是 form=dockerfile 的状态面（handled=false = 不是这一档）。
//
// **绝不跑 compose**：这条判据就是 D3 的全部价值（M0 之前的病灶正是「一按状态就跑 compose ps」）。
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

// dockerfileFaceStatusWithProject 是**带已经算好的项目名**的那一版。
//
// 为什么拆开：那条「算不出名字 ⇒ 确认不了、一次 docker 都不许问」的判据要能**直接喂到** ——
// 算名字那一步依赖 `internal/intake` 与磁盘，而这条分支要断言的恰恰是"压根没去问 docker"。
func (e Env) dockerfileFaceStatusWithProject(item *registry.Item, project string) (map[string]any, bool) {
	if project == "" {
		// **不瞎筛**：空标签会把整台机器的容器都列出来，那是假结论。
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

// dockerfileFacePayload 把 docker ps 的输出折成状态载荷（**纯函数**，判据直接喂字符串）。
//
// 三种结局分开说，因为用户下一步完全不同：
//
//	一个容器都没有        ⇒ stopped（「这套 dockerfile 现在没起」）
//	有容器、有 running    ⇒ running / partial（几/几在跑）
//	有容器、全 exited     ⇒ stopped（「容器还在、但都停了」）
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

// parseDockerfileContainers 解析 名字|状态 行；字段不足或名字为空的行**整行丢掉**。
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

// dockerfileProjectOf 取这条 dockerfile 登记的**项目标签值**（与 web 注入侧同一个函数）。
//
// 与 internal/web/middlewaregroup.go 调的是 MiddlewareProjectNameForCommands ——
// 名字算出来一样，注入的标签与实际筛的标签才是同一个（两套名字 = 筛不到 = 假 stopped）。
// 算不出来 ⇒ 空串（调用方如实回「确认不了」，不编一个名字）。
func dockerfileProjectOf(item *registry.Item) string {
	if item == nil {
		return ""
	}
	return MiddlewareProjectNameForCommands("", item.Str("root"), registry.StartCommands(item))
}

// dockerfileFirstLine 取第一段非空内容（docker ps 的报错常有多行）。
func dockerfileFirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
