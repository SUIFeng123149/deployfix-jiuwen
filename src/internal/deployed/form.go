package deployed

import (
	"strings"

	"deployfix/src/internal/registry"
)

// 本文件回答一个问题：**这一条登记实际有几个可操作的面？**
//
// 背景（v0.56.105，用户报的第 1 条）：`deployed.json` 的 `form` 这一格被迫同时回答两件事 ——
// 「怎么起」和「人该点哪里」。于是「中间件用 docker-compose 起、前后端是本地进程」这种**混合形态**
// 被 `form=="compose"` 一刀切成纯容器：`Start` 只跑 `compose up -d`、`Stop` 只跑 `compose stop`、
// `Status` 只看容器 —— 前后端两条本地命令一步都不执行，卡片还因为 mysql/redis 在跑而显示绿点。
//
// 真机现场（`D:\LabSystem`，会话 scdfe646662）：`docker-compose.yml` 里只有 mysql(3307)/redis(6379)，
// 前后端是 `start_cmds` 里的两条本地命令；部署当时一切正常，**再点「启动」只起了两个容器**，
// 后端 java 压根没被启动，前端 vite 的 `/captchaImage` 代理一路 `ECONNREFUSED`。
//
// 判据只认**运行时事实**，不加登记字段（`registry.DeployedFields` 是冻结的 22 格，见 `web/group.go`
// 文件头：加一格 = `deployed` 与 `backfill` 两域金标必红，且参考实现结构上吐不出新键）。
type layout struct {
	// middleware 是项目内 `.deployfix/middleware.json` 声明的那批中间件（没声明就是 nil）。
	middleware []middlewareDeps
	// containers 表示「这条登记有一个 compose 容器面」（`form=compose` 就是登记在说这件事）。
	//
	// **不拿 `fileExists(entry)` 当判据**：登记里的 `entry` 只是"用哪个 compose 文件"，
	// 老登记/判据机上的 fixture 里那个路径可能不在了，而 `docker compose` 自己会用
	// 默认的 `compose.yaml` 去找 —— 拿"文件在不在"当判据会把纯容器项目误判成本地项目
	// （`deployed` 金标域的 `stop_compose`/`restart_compose` 立刻红，就是这条踩出来的）。
	containers bool
	// local 表示「登记里真的有不止跑完就退的本地启动命令」。
	local bool
}

// pure 只做容器那一个面 —— 与 v0.56.104 之前的 `form=="compose"` 分支完全等价。
//
// 纯容器项目（芋道 yudao / faas-netes 这类）必须走这里，行为要**逐字节不变**：
// `start`→`compose up -d`、`stop`→`compose stop`、`restart`→`compose restart`，
// `deployed` 金标域（`actions_golden_test.go`）与 `TestPureComposeIsByteIdentical` 都盯着这一条。
func (l layout) pure() bool {
	return l.containers && !l.local && len(l.middleware) == 0
}

// mixed 三个面里不止一个在跑 —— 需要逐面合成，不能短路。
func (l layout) mixed() bool {
	faces := 0
	for _, on := range []bool{l.containers, l.local, len(l.middleware) > 0} {
		if on {
			faces++
		}
	}
	return faces > 1
}

// layoutOf 现算这条登记的面（不缓存：`middleware.json` 与 `procs.json` 都可能在两次点击之间变）。
func (e Env) layoutOf(item *registry.Item) layout {
	var out layout
	if item == nil {
		return out
	}
	out.containers = item.Str("form") == "compose"
	for _, argv := range registry.StartCommands(item) {
		// 「本身就是容器启动命令」的那些不算本地面：它们只是把 compose 面用命令再表述了一遍，
		// 计进来会让纯容器项目在 `docker compose up -d` 被后台跑过之后被误判成混合形态
		// （`backgroundStart` 会把 argv 记进 `procs.json`，`backfill` 再抄进 `start_cmds`）。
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

// containerVerbs 是容器客户端的「真的起东西」子命令。
//
// 只认这几个：`docker ps` / `docker images` / `docker exec` 这类查询**不是**启动面
// （把它们算成本地面会让「只查了一下 Docker」的项目凭空多出一条启动命令）。
var containerVerbs = map[string]bool{
	"compose": true, "run": true, "up": true, "start": true, "create": true, "restart": true,
}

// looksLikeContainerStart 判断一条 argv 是不是「用容器客户端起服务」。
//
// 参数可以为空（登记里手改坏的 `start_cmds`），空 => false。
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

// baseNameWindows 取路径的最后一段，**同时认 `/` 与 `\`**。
//
// `filepath.Base` 在 Linux 上不拆 `\`（那台机器上跑金标，argv 里可能带 Windows 路径），
// 在 Windows 上不拆 `/`。判据机与生产机的 argv 来源不同，所以两种都拆。
func baseNameWindows(arg string) string {
	if index := strings.LastIndexAny(arg, `/\`); index >= 0 {
		return arg[index+1:]
	}
	return arg
}
