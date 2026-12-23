package deployed

import (
	"time"

	"deployfix/src/internal/compose"
)

// 本文件是 M2 · A5（compose profiles）/ A6（多 compose 文件）在**"我的项目"启停面**
// 的落点。
//
// # 为什么这一面也必须同 argv
//
// 卡里那句「`deployed` 的 `ComposeCommand` 那条路同样要带（否则「启动」与「验证」用的
// compose 工程不是同一套）」说的就是这里：界面上的「启动」跑 `compose up -d`、验证跑
// `compose ps`，两边要是各拼一份 argv / 各带一份环境，最典型的后果是 ——
// 启动时带了 `--profile frontend`、验证时没带 ⇒ `ps` 里看不到容器 ⇒ 判「没有容器在跑」；
// 或者多文件工程启动时只起了主文件、验证又按完整文件清单去查 ⇒ 缺的服务被报成"没起来"。
// 所以这一层与 `verify` **调同一个纯函数**（`compose.Invocation`），不各拼一份。
//
// # 默认逐字节不变
//
// 零值 `composeInvocation`（没有 discovery、没有 profile 选择）⇒
// `Invocation.Argv(base)` = `WithProfiles(WithFile(base, ""), nil)` = `base` 的副本，
// 而 `Env` 一个键都不加 ⇒ 启停面的 argv 与环境与今天**逐字节相同**。
//
// # 环境怎么传下去
//
// `Runner` 的签名是 `(argv, cwd, timeout)` —— **没有 env 参数**（与 `verify.RunFunc` 同族
// 的冻结形状，金标 `deployed` 域逐条冻着它的入参）。所以这条缝走**可选原语**
// `RunWithEnv`：nil ⇒ 回落 `Run`（行为逐字节不变）。`COMPOSE_FILE` 只在这一个
// 调用点、只对**本项目子进程**生效 —— 不改进程环境、不写配置文件。

// ComposeDiscovery 是"这个 compose 工程由哪几份文件组成 / 声明了哪些 profile"的
// **可空发现缝**（nil ⇒ 按单文件、无 profile 处理 = 今天的行为）。
//
// 生产装配（`deployed.System`）接 `compose.SystemDiscover`；金标/单测假件不设它 ⇒
// 一次 `os.Stat` 都不发生（`deployed` 金标冻的是"调了哪条命令、写了什么盘"，这一格
// 必须能整个关掉）。
type ComposeDiscovery func(primary string) compose.Project

// ComposeProfiles 是**用户显式选择的** compose profile（空 = 全不选 = 今天的行为）。
//
// 与 `verify` 那边同一个纪律：**不自动选 profile**。发现出来的 `Declared` 只回答
// "文件里有哪些 profile"，把"有哪些"当"选了哪些"会把用户只想跑默认档的项目起成全量。
type ComposeProfiles func(entry string) []string

// composeInvocationOf 把「登记行的 entry（主文件）」翻成 `compose.Invocation`。
//
// **与 `verify.composeInvocationOf` 是同一形状**：两个包都只依赖 `compose.Invocation`
// 这一个纯函数，谁也不许自己拼 `-f` / `--profile`。
func (e Env) composeInvocationOf(entry string) compose.Invocation {
	invocation := compose.Invocation{File: entry}
	if entry == "" {
		return invocation
	}
	if e.ComposeDiscovery != nil {
		project := e.ComposeDiscovery(entry)
		if len(project.Files) > 1 {
			invocation.Extras = append(invocation.Extras, project.Files[1:]...)
		}
	}
	if e.ComposeProfiles != nil {
		invocation.Profiles = e.ComposeProfiles(entry)
	}
	return invocation
}

// composeEntryHasFile 是既有那条条件的**具名化**（`composeArgv` 一直用的就是它）：
// 只有 `entry` 真是一个存在的文件时才带 `-f`。argv 与 env 两条路必须用**同一个**判据，
// 否则会出现"argv 不带 -f、env 却按多文件设了 COMPOSE_FILE"这种错配。
func composeEntryHasFile(entry string) bool {
	return entry != "" && fileExists(entry)
}

// composeArgvOf 是启停面**唯一**拼 compose argv 的地方（`composeArgv` 调到它）。
//
// 注意 `-f` 的既有条件：只有 `entry` 真是一个存在的文件时才带（老行为，见
// `composeArgv` 的 `fileExists` 那一判）。这里把"带不带 -f"原样保留 —— 只在其上叠
// `--profile`，并由 `Invocation` 顺带给出多文件清单（只进 env，不进 argv）。
func (e Env) composeArgvOf(entry string, withFile bool) []string {
	invocation := e.composeInvocationOf(entry)
	if !withFile {
		invocation.File = ""
	}
	return invocation.Argv(e.ComposeCommand(entry))
}

// composeEnvOf 返回这次启停的子进程该带的环境（**只有多文件时才非空**）。
//
// 三条纪律与 `verify.composeEnv` 逐字相同（**同一套口径，不是两份实现** ——
// `compose.Invocation.Env` 就是那个唯一实现）：
//  1. `EnvOf == nil` ⇒ nil（老路径：一个键都不加）；
//  2. 单文件 ⇒ nil（不设 `COMPOSE_FILE`，argv 与 env 都必须与今天逐字节相同）；
//  3. 多文件 ⇒ 真实环境 + `COMPOSE_FILE`（只对本项目子进程生效）。
//
// ⚠ 风险（卡里点名）：`COMPOSE_FILE` 一旦泄漏到用户其它 compose 调用就会改它们的工程
// ⇒ 只在**本项目确实有多份**时设，且只对**本项目子进程**生效。
func (e Env) composeEnvOf(entry string, withFile bool) map[string]string {
	if e.EnvOf == nil || entry == "" {
		return nil
	}
	invocation := e.composeInvocationOf(entry)
	if !withFile {
		invocation.File = ""
	}
	if invocation.EnvIsEmpty() {
		return nil
	}
	return invocation.Env(e.EnvOf())
}

// runCompose 是启停面"带 env 跑一条 compose 命令"的**唯一出口**。
//
// env 为空（单文件 / 没接 EnvOf）⇒ 走老 `runner()`（调用形状逐字节不变）；
// env 非空且接了 `RunWithEnv` ⇒ 走它；env 非空但没接 `RunWithEnv` ⇒ 仍然走老原语
// （宁可不设 `COMPOSE_FILE`，也不造"以为设了"的假象 —— 那条路在真机上会让多文件工程
// 只起主文件，然后状态/验证把缺失的服务报成"没起来"，比不设更难查）。
func (e Env) runCompose(argv []string, cwd string, env map[string]string,
	timeout time.Duration) (int, string) {
	if len(env) > 0 && e.RunWithEnv != nil {
		return e.RunWithEnv(argv, cwd, env, timeout)
	}
	return e.runner()(argv, cwd, timeout)
}
