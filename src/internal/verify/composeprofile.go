package verify

import (
	"deployfix/src/internal/compose"
)

// 本文件是 M2 · A5（compose profiles）/ A6（多 compose 文件）在**验证层**的落点。
//
// # 一个共用入口，三处调用点
//
// `VerifyCompose` 里跟 compose 打交道的命令只有三条：`up` / `ps --format` /
// `ps -q`（最后这条喂 `docker inspect`，inspect 本身**不是** compose 子命令，不带
// `--profile`）。这三条**必须同 argv、同 env** —— 否则启动带 profile、验证不带，`ps` 里
// 看不到那个服务的容器，验证就判「没有容器在跑」：现场最典型的一种假红。
//
// 所以这里收出两个函数：
//
//	composeArgv(deps, root, composeFile) []string         ← 完整命令前缀（含 -f 与 --profile）
//	composeEnv(deps, root, composeFile)  map[string]string ← 只有多文件时才非空（COMPOSE_FILE）
//
// # 发现结论从哪来
//
// 只从 `compose.SystemDiscover`（**单一实现**）：`intake` 那层拿它出只读画像，这里拿它出
// 文件清单。**不在这里再解析一遍 compose 文件** —— 两份解析器就是两份口径。
//
// # 默认（不选 profile / 单文件）逐字节不变
//
//   - 没选 profile ⇒ `compose.Invocation.Argv` 走 `WithProfiles(WithFile(...), nil)`，
//     而 `WithProfiles` 对空选择返回**逐字节相同**的副本 ⇒ argv 与今天一模一样；
//   - 单文件 ⇒ `composeEnv` 返回 nil（一个键都不加）⇒ 调用点走老 `Run` ⇒ 金标 `calls`
//     台账一个字节都不多。
//
// # 为什么 env 走"可选原语"而不是改 RunFunc
//
// `RunFunc(argv, cwd, timeoutSeconds)` 是**冻结契约**（二十多条金标 `calls` 逐条冻着它的
// 入参形状）。带 env 的那一次走 `Deps.RunWithEnv`（nil ⇒ 回落 `Run`），于是"没接这格"
// 的装配行为逐字节不变，接了的那一份才多传环境。

// ComposeDiscovery 是"这个 compose 工程由哪几份文件组成 / 文件里声明了哪些 profile"的
// **发现结论来源**（可空缝：nil ⇒ 按"单文件、无 profile"处理，即今天的行为）。
//
// 生产装配（`System`）接 `compose.SystemDiscover`；金标假件不设它 ⇒ 一次读盘都不多、
// 一次 `os.Stat` 都不发生（金标冻的是"读了哪些机器"，这一格必须能整个关掉）。
type ComposeDiscovery func(primary string) compose.Project

// composeSelectedProfiles 是**用户显式选择的** profile 列表。
//
// 为什么是一个包级函数而不是 `Deps` 上的字段：它目前只能来自"调用方显式指定"
// （本卡边界：**不自动选 profile**，默认全不选 = 今天的行为），而"选择"这件事还没有
// 产品面（不在本卡写入范围内）。留这一个函数当**唯一入口**：将来接产品面时只改这里，
// 三条命令的 argv 不会各拼一份。
//
// **返回值恒为 nil 的那一天，argv 必须与 WithFile 逐字节相同**（有测试钉着）。
var composeSelectedProfiles = func(root string, composeFile *string) []string {
	// 本卡不做产品面（写入范围不含 tools/ 与 web/）：**默认全不选**。
	// 将来接「用户显式选择」时在这里接，三条命令自动同步（它们都读这一个函数）。
	return nil
}

// composeInvocationOf 是**唯一**把「root + 主文件 + 用户选择」翻成 `compose.Invocation`
// 的地方（部署侧 `deployed` 也调同一个形状，见那里的 `composeInvocation`）。
func composeInvocationOf(deps Deps, root string, composeFile *string) compose.Invocation {
	primary := ""
	if composeFile != nil {
		primary = *composeFile
	}
	invocation := compose.Invocation{File: primary}
	if primary == "" {
		// 没有主文件 ⇒ 没有可发现的工程（不猜、不扫目录）。
		return invocation
	}
	if deps.ComposeDiscovery != nil {
		project := deps.ComposeDiscovery(primary)
		extras := []string{}
		if len(project.Files) > 1 {
			extras = append(extras, project.Files[1:]...)
		}
		invocation.Extras = extras
	}
	// profile 选择：只有"用户显式选了"才非空（见 `composeSelectedProfiles` 的注释）。
	invocation.Profiles = composeSelectedProfiles(root, composeFile)
	return invocation
}

// composeArgv 返回这次验证要用的 compose 命令前缀（`<base> [-f 主文件] [--profile …]`）。
func composeArgv(deps Deps, root string, composeFile *string) []string {
	return composeInvocationOf(deps, root, composeFile).Argv(deps.ResolveCompose())
}

// composeEnv 返回这次验证的子进程该带的环境（**只有多文件时才非空**）。
//
// 三条纪律（卡里点名）：
//  1. `Deps.EnvOf == nil` ⇒ nil（**老路径：一个键都不加**，连"多算一次环境"都不发生）；
//  2. 单文件 ⇒ nil（不设 `COMPOSE_FILE`；argv 与 env 都必须与今天逐字节相同）；
//  3. 多文件 ⇒ 真实环境 + `COMPOSE_FILE`（**只对本项目子进程生效** —— 因为我们只把它交给
//     这一次 `RunWithEnv` 调用，不改进程环境、不写配置文件）。
//
// ⚠ 风险（卡里点名）：`COMPOSE_FILE` 是**环境变量**，一旦泄漏到用户其它 compose 调用就会
// 改它们的工程 ⇒ 只在**本项目确实有多个文件**时设，且只对**本项目子进程**生效。
func composeEnv(deps Deps, root string, composeFile *string) map[string]string {
	if deps.EnvOf == nil {
		return nil
	}
	invocation := composeInvocationOf(deps, root, composeFile)
	if invocation.EnvIsEmpty() {
		return nil
	}
	return invocation.Env(deps.EnvOf())
}

// runCompose 是"带 env 跑一条 compose 命令"的**唯一出口**。
//
// env 为空（单文件 / 没接 EnvOf）⇒ **走老原语 `Run`**（调用形状逐字节不变）；
// env 非空且接了 `RunWithEnv` ⇒ 走它；env 非空但没接 `RunWithEnv` ⇒ 仍然走 `Run`
// （**宁可不设 `COMPOSE_FILE`，也不造一个"以为设了"的假象** —— 那条路在真机上会让
// 多文件工程只起主文件，然后验证把缺失的服务报成"没起来"，比不设更难查）。
func runCompose(deps Deps, cwd string, argv []string, env map[string]string,
	timeoutSeconds int) (*RunResult, error) {
	if len(env) > 0 && deps.RunWithEnv != nil {
		return deps.RunWithEnv(argv, cwd, env, timeoutSeconds)
	}
	return deps.Run(argv, cwd, timeoutSeconds)
}
