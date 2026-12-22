package web

// v0.56.85：**让 `docker run` 起的容器也进"那个组"**。
//
// 用户原话：「docker 内可以将同一个路径下的容器放到一个类似文件夹中统一管理启动停止或者删除，
// 展开也可以单独管理具体的某个容器」。
//
// # 缺口
//
// v0.56.83 已经把**compose 那条路**修好了：每条 compose 调用都带显式 `-p <MiddlewareProjectName>`，
// 于是 compose 起的容器在 Docker Desktop 里归成一个**可展开的组**。但 agent 用 `docker run`
// 起的容器（现场那两条 `yudao-mysql` / `yudao-redis` 就是）**一个标签都没有** ⇒ 散在组外。
// 本轮**只补这一条**：`docker run`（以及同形的 `docker create`）。
//
// ⛔ 既有的那两条容器**不迁移**（用户明确说不用动；迁移要重建容器 = 数据风险）。
// ⛔ compose 那条路**一个字节都不动**（v0.56.83 刚修好，保持现状）。
//
// # 为什么只能"执行前把 label 注入 argv"（本轮唯一的可行性论证）
//
// ① **标签创建后不可改**（一手证据，本机 Docker CLI 29.7.2，见
//    `_scratch/round_v05685/evidence/dfxprobe2_run.log` 的 A 段）：
//    `docker update --help` 的完整选项表里**没有 `--label`**（只有 CPU / 内存 / pid / restart 那几项）；
//    `docker update --label foo=bar x` 直接回 `unknown flag: --label`。
//    ⇒ `docker update` 事后贴标签这条路**不存在**。
// ② 于是只剩两条：**执行前注入 argv**，或**重建容器**（`docker rm` + 重新 `run`）。
//    重建对我们关心的这些容器是**数据风险**（现场那两条的数据在**匿名卷**里，重建即换卷 ⇒
//    用户导入过的数据不再可达），而 `internal/deployed` 的中间件面明确**只 stop/start、绝不重建**
//    （`middlewareStopSubcommand` 那条判据 + `TestMiddlewareStopNeverUsesDown`）。
//    ⇒ 只剩"执行前注入"这一条。
//
// # 只读纪律的突破：这次为什么允许"改"
//
// v0.56.78 给 `portObserverRegistry.Execute` 定的纪律是"**只看不改、原样返回**"
// （`live.go` 里那段注释）。这一次必须在 **`inner.Execute` 之前**改 `args` —— 因为 Docker 标签
// 只在**容器创建那一刻**生效，"事后观察"永远来不及（这就是上面 ① 的直接推论）。
// 突破的代价与边界都写在下面，一条都不含糊：
//
//   - **只改 `exec_command` 的 `argv` 一格**：注入形状见下，且只在三条判据同时成立时改。
//   - 改的是**同一个 `*pyjson.Object`**（就是 `call.ParsedArguments`，`actions.go:141` 传下来的那一个）
//     ⇒ 用户看得见的是**改过之后的**：
//     ① **审批卡**上的命令由 `exec.go:132-137` 的 `analysis.Display()` 给出，而 `analysis` 是在注入
//     **之后**用真 argv 分析的 ⇒ 用户批准的就是真跑的那一条；
//     ② `transcript.jsonl` 的 **`tool` 记录**（`actions.go:148-157`）在 `executeTool` **返回之后**
//     序列化同一个对象 ⇒ 落盘的是注入后的 argv（`logTurn` 是立即序列化的，`agent.go:715-734`）；
//     ③ `transcript.jsonl` 的 **`llm` 记录**（`agent.go:375-384`）在**执行之前**就序列化了
//     ⇒ 它保留的是模型**原始**的 argv。这一格**故意不动**（`internal/agent/**` 是硬边界）——
//     结果是"模型提了什么"与"真跑了什么"两条都在，比只留一条更透明。
//   - **对金标安全**（三条各自查证过，不是推理）：
//     ① `internal/tools` 域的金标直接调真工具函数（`registry.Execute(...)`，
//     见 `internal/tools/golden_test.go:310/321/358`）—— **不经过**本层包装；
//     ② `internal/agent` 域用假注册表 / 假执行器（`internal/agent/golden_test.go`）—— 也不经过；
//     ③ 本层唯一的**生产装配点**是 `web.go:374` 的 `Registry: portObserverRegistry{…}`
//     （源码级判据在 `accesspoints_internal_test.go` 里；本轮再加一条**行为级**判据：
//     真的从 `portObserverRegistry.Execute` 走一遍，见 `middlewaregroup_internal_test.go`）。
//
// # 组名：**同一个** `MiddlewareProjectName`（单一事实来源）
//
// 注入的值一律由 `deployed.MiddlewareProjectNameForCommands` 算 —— 与
// `internal/web/middleware.go:651`（生成记录）和 `internal/deployed`（真启停）**同一个函数**。
// 这里**绝不另写一套名字**（两套名字 = 两个组，正是用户报的那种形态）。
//
// 顺序上的一致性（真机那次 `docker run` **先**于 compose）：`docker run` 先跑时，本函数按
// `MiddlewareProjectName` 的 ④（根下那份 compose 文件声明的 `name:`）或 ⑤（兜底
// `deployfix-<目录名>`）取名字；之后 compose 那条路算项目名时，优先级 ① 是"**沿用既有分组**"，
// 它读的正是容器上的 `com.docker.compose.project` 标签（`middleware_scan.go:65` 的字段注释 +
// `:117` 的赋值）⇒ 它会采用我们注入的那个名字，两条路**收敛到同一个组**。
//
// # 只注入 `project` 一个标签（依据）
//
// Docker Desktop 的分组认的就是 `com.docker.compose.project`（Docker 文档：Compose 应用在
// Containers 视图里是"带展开/收起控件的组"；compose 自己的容器发现过滤器 `projectFilter`
// 也只用这一个标签）。**故意不注入** `service` / `config-hash` / `oneoff`：
// 那三个一注，容器就进了 compose 的**生命周期发现面**（v5.4.0 的 `getDefaultFilters` 要求
// `config-hash` 存在 + `oneoff=False`），于是 `compose up` 会按配置哈希判它"不同步"而**重建**它
// —— 正是本轮明令不许的数据风险。
//
// 实测（`_scratch/round_v05685/evidence/dfxprobe2_run.log`）：
// 只有 `project` 标签的容器被 `docker ps --filter label=com.docker.compose.project=…` **看见**
// （= 分组认得），但 `docker compose -p <组> ps/stop` **一条都不认**它（因为缺 `config-hash` 与
// `oneoff=False`）⇒ 既拿到了分组，又没有把用户的中间件卷进 compose 的 stop/down 生命周期。
//
// # 注入形状：`--label=com.docker.compose.project=<名字>`（**一个 argv 元素**）
//
// 两个理由都是判据，不是为了好看：
//   - `middleware.go:283` 的 `parseMiddlewareDockerRun` 扫选项时只跳 `dockerRunFlagTakesValue`
//     里那 7 个短选项的值；两元素形状 `--label X` 会让标签值 `X` 被当成**镜像名** ⇒
//     镜像不再"像基础设施" ⇒ v0.56.83 那条 `docker run` 中间件**一条都收不到**（当场回退）。
//   - `internal/sandbox` 的 `FamilyOf(argv)` 取"第一个非选项参数"当族名；两元素形状会把标签值
//     当成族名 ⇒ 族名从 `docker run` 变成 `docker com.docker.compose.project=x` ⇒
//     "本会话同类命令都允许"的族记忆失效（每个标签值一个新族）。
//
// 注入位置固定为 `argv[2]`（紧跟在 `run` / `create` 子命令之后）：`docker run` 的选项必须排在
// 镜像之前，插在子命令后**一定**落在镜像之前，而镜像之后的部分一个字节都不动。
//
// # 如实报告：这些形态**仍然不成组**（不静默）
//
//   - `command` **命令串**形态（`{"command": "docker run -d nginx"}`）：本层**不分词**命令串
//     （与 `middleware.go:209-216` 同一条口径：宁可少给一条，也不给一条会跑偏的）⇒ 不注入；
//   - `docker --context X run …`（`run` 不在 `argv[1]`）：保守放过，不注入；
//   - `sudo docker run …`（`argv[0]` 不是 docker）：不注入（`sudo` 本来就被策略 deny）；
//   - `podman run` / `nerdctl run`：**故意**不注入（Docker Desktop 的分组是 Docker 的事；
//     要放宽得先有真机证据，本轮"窄而明确"）；
//   - `docker compose run <svc>` / `docker-compose run <svc>`：compose 的 one-off，
//     不是 `docker run` ⇒ 不注入；
//   - argv 里已经带了 `com.docker.compose.project`：**尊重调用方**，不重复注入；
//   - cwd 落在本会话根集合之外的 `docker run`：不属于本会话项目范围 ⇒ 一个字节都不动。
//
// 带 `--rm` 的 `docker run` **是**注入的（`--label` 与 `--rm` 不冲突，实测接受）——
// 只是那种容器随退出而消失，分组只在它活着的时候有意义。

import (
	"path/filepath"
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

// middlewareProjectLabel 是 Docker 的 compose 项目标签 —— **Docker Desktop 分组认的就是它**。
const middlewareProjectLabel = "com.docker.compose.project"

// middlewareProjectLabelPrefix 是"这个标签已经在 argv 里了"的判据前缀。
const middlewareProjectLabelPrefix = middlewareProjectLabel + "="

// injectMiddlewareProjectLabel 在 `docker run` / `docker create` **执行之前**把 compose 项目标签
// 注入 argv（**就地改 `args`**；为什么允许改见本文件头那段）。
//
// 三条判据同时成立才注入（少一条就一个字节都不动）：
//  1. 工具是 `exec_command`，且 argv 是 **argv 数组形态**的 `docker run` / `docker create`；
//  2. argv 里**还没有** `com.docker.compose.project` 标签；
//  3. **属于本会话的项目范围**：命令的 cwd（默认项目根）落在本会话的根集合里。
//
// 不适用 / 算不出名字一律**静默返回**（工具行为照旧，不新增错误面）。
func (s *LiveSession) injectMiddlewareProjectLabel(toolName string, args *pyjson.Object) {
	if s == nil || args == nil || toolName != "exec_command" {
		return
	}
	// 只认 argv 数组形态：`argvOfArgs` 对命令串形态返回 nil（与采集那一层同一条口径）。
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
		// 项目名算不出来（既没有根、也没有任何 compose 事实）⇒ **不编一个名字出来**
		// （与 `MiddlewareProjectName` 第 ⑤ 条"两样都没有就别编"同一口径）。
		return
	}
	injected := make([]string, 0, len(argv)+1)
	injected = append(injected, argv[0], argv[1])
	injected = append(injected, middlewareProjectLabelFlag(project))
	injected = append(injected, argv[2:]...)
	// **一次成型再落**：先算完整个 argv 再 `Set`，避免"改到一半"被 panic 打断（见 `Execute` 的 recover）。
	args.Set("argv", pyjson.AsList(injected))
}

// middlewareProjectLabelFlag 拼那**一个** argv 元素（形状理由见本文件头）。
func middlewareProjectLabelFlag(project string) string {
	return "--label=" + middlewareProjectLabel + "=" + project
}

// isDockerRunOrCreateArgv 判一条 argv 是不是"会创建容器的 `docker run` / `docker create`"。
//
// 只认 `docker`（含 `docker.exe`）：`podman` / `nerdctl` 刻意不算（见文件头"仍然不成组"那段）。
// `len < 3` ⇒ 连镜像都没有，那种形状起不了容器（也不值得为它改 argv）。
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

// hasMiddlewareProjectLabel argv 里是不是已经有 `com.docker.compose.project` 标签。
//
// 认三种写法（`--label k=v`、`--label=k=v`、`-l k=v` / `-lk=v`；`-l` 是 `--label` 的短选项）。
// ⚠ `--label-file <path>` 里的内容**读不到**（本层不碰文件系统）⇒ 那种情况仍会注入一次；
// Docker 侧同名标签后者生效，最坏情况是"文件里的值赢"，不会报错（已在报告里写明）。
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

// labelOptionValue 取"黏写"标签选项的值（`--label=v` / `-lv` / `-l=v` ⇒ `v`）。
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

// dockerRunInSessionScope 判这次调用**属不属于本会话的项目范围**（第 3 条判据）。
//
// 口径与 `exec_command` 自己的 cwd 白名单**逐字一致**（`exec.go:88-101`）：cwd 默认项目根，
// 相对的 cwd 按项目根解析，然后必须落在本会话的根集合里。会话还没接入项目（没有根 / 没有
// 根集合）⇒ 一律不算 —— 于是"用户无关的 `docker run`"（别的目录、别的会话）一个字节都不动。
//
// ⚠ 不在这里做 `ExpandUser`（`internal/tools` 的 `Deps` 不在本层）：带 `~` 的 cwd 会判成
// 范围外 ⇒ 不注入；而那条命令本来就会被 `exec_command` 的 cwd 白名单拒掉，结论一致。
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

// middlewareGroupNameForInjection 取"该注入哪个组名" —— **同一个单一事实来源**：
// `deployed.MiddlewareProjectNameForCommands`（与 `middleware.go:651` 生成记录、
// 与 `internal/deployed` 真启停用的是同一个函数）。
//
// 第二个入参带的是**本会话已经观察到的 compose argv**（可能为空）：它们让
// `MiddlewareProjectName` 的 ② 显式 `-p` / ③ compose 文件里的 `name:` 两档生效 ——
// 于是"先 compose 后 docker run"的顺序也能拿到同一个名字。
func (s *LiveSession) middlewareGroupNameForInjection() string {
	root := s.ProjectRoot()
	if root == "" {
		return ""
	}
	return deployed.MiddlewareProjectNameForCommands("", root, s.observedComposeArgvs())
}

// observedComposeArgvs 本会话已采集到的**可重放 compose argv**（`docker run` 那一档没有 argv ⇒ 天然排除）。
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
