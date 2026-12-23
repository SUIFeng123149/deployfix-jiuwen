package compose

import (
	"runtime"
	"strings"
)

// 本文件是 M2 · A5 / A6 的**纯函数层**：把「compose 命令 + 文件清单 + profile 选择」收成
// **一个**可以逐字节断言的对象，部署侧（`internal/deployed`）与验证侧（`internal/verify`）
// 都只许调它 —— 这就是卡上那句「部署与验证必须用同一份 argv」的落点。
//
// # 为什么不能两边各拼一份
//
// 现场最典型的假红：启动时带了 `--profile frontend`、验证时没带 ⇒ `compose ps` 里看不到
// 那个服务的容器 ⇒ 验证判「没有容器在跑」⇒ 用户被告知"部署失败"，而服务其实好好跑着。
// 只要两边调同一个纯函数，这种错配在类型上就写不出来（要错必须两边都改）。

// ComposeEnvName 是 compose 自己认的「多文件」环境变量。
//
// ⚠ **它改的是 compose 的工程定义**：一旦泄漏到用户其它 compose 调用（同一个 shell 里的
// 下一条命令、同一个进程环境里的下一份子进程），会把这些调用也带到本项目的文件清单上。
// 所以本仓库只在**本项目子进程**的 env 里注入它，且只在**本项目确实有多份** compose 文件时
// 注入（见 `Invocation.Env`）。
const ComposeEnvName = "COMPOSE_FILE"

// ComposeFileSeparator 返回本平台下 `COMPOSE_FILE` 的分隔符（**compose 的规矩**：
// Windows 是 `;`，其余是 `:`）。
//
// 为什么用 `runtime.GOOS` 而不是"看路径里有没有反斜杠"：分隔符是**运行平台**的规矩，
// 不是路径的写法 —— 在 Windows 上跑 WSL 里的路径也仍然是 `;`。
func ComposeFileSeparator() string {
	if runtime.GOOS == "windows" {
		return ";"
	}
	return ":"
}

// ComposeFileList 把文件清单拼成 `COMPOSE_FILE` 的值（**保序**，空项跳过）。
//
// 单文件时也照拼（调用方不该在单文件时调它 —— 见 `Invocation.Env`：单文件根本不设这个变量）。
func ComposeFileList(files []string, separator string) string {
	kept := make([]string, 0, len(files))
	for _, file := range files {
		file = strings.TrimSpace(file)
		if file == "" {
			continue
		}
		kept = append(kept, file)
	}
	return strings.Join(kept, separator)
}

// Invocation 是「这一次 compose 调用要按哪个工程跑」的全部输入。
//
// 零值 = **今天的行为**：没有额外文件、没有选 profile ⇒ `Argv` 与 `WithFile` 逐字节相同、
// `Env` 一个键都不加。
type Invocation struct {
	// File 主文件（`profile.ComposeFile` 是契约；空串 = 不带 `-f`）。
	File string
	// Extras 主文件之外的 compose 文件（A6；**只经环境变量生效，不进 argv**）。
	//
	// 为什么必须是语言层面的"只进 env"：这份清单来自 `intake.ComposeFilesOf` 的发现
	// （主文件 + compose 自己会自动加载的那几份覆盖文件）。把它拼成 `-f a -f b` 会改变
	// **每一份已冻结的 argv 金标**，而 compose 原生就支持用 `COMPOSE_FILE` 表达同一件事。
	Extras []string
	// Profiles **用户显式选择**的 profile（A5；空 = 全不选 = 今天的行为）。
	//
	// **不自动填**：`intake` 读出来的"文件里声明了哪些 profile"是**只读画像**，不是选择。
	// 自动全选会把"用户只想起默认档"变成"起全部"，那是另一种假红。
	Profiles []string
}

// Argv 返回这次调用的 compose 命令前缀：`<base> [-f 主文件] [--profile p …]`。
//
// 与 `WithFile` 的关系：先走 `WithFile`（**逐字节不变**），再走 `WithProfiles`
// （空选择时也返回逐字节相同的副本）。这样"没选 profile"那条老路径连一个 token 都不多。
func (i Invocation) Argv(base []string) []string {
	return WithProfiles(WithFile(base, i.File), i.Profiles)
}

// HasMultipleFiles 报告这次调用是不是**多文件**工程（主文件 + 至少一份额外文件）。
func (i Invocation) HasMultipleFiles() bool {
	if strings.TrimSpace(i.File) == "" {
		return false
	}
	for _, extra := range i.Extras {
		extra = strings.TrimSpace(extra)
		if extra == "" || extra == i.File {
			continue
		}
		return true
	}
	return false
}

// Files 返回这次调用的完整文件清单（主文件在第一位，**只在多文件时才有意义**）。
func (i Invocation) Files() []string {
	files := []string{}
	if file := strings.TrimSpace(i.File); file != "" {
		files = append(files, file)
	}
	for _, extra := range i.Extras {
		extra = strings.TrimSpace(extra)
		if extra == "" || extra == i.File {
			continue
		}
		files = append(files, extra)
	}
	return files
}

// Env 把「这次调用该带的环境变量」摊在 base 之上（**不改 base**，返回新表）。
//
// 三条纪律（卡里点名）：
//  1. **单文件 ⇒ 什么都不加**（不设 `COMPOSE_FILE`；一个键都不多）——单文件工程的 argv 与
//     env 都必须与今天逐字节相同；
//  2. 多文件 ⇒ **只**加 `COMPOSE_FILE`，argv 一个字节都不动；
//  3. 调用方给什么 base 就是什么 base（生产传真实环境；金标/单测传空表 ⇒ 只有那一个键）。
func (i Invocation) Env(base map[string]string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for key, value := range base {
		out[key] = value
	}
	if !i.HasMultipleFiles() {
		return out
	}
	out[ComposeEnvName] = ComposeFileList(i.Files(), ComposeFileSeparator())
	return out
}

// EnvIsEmpty 报告 `Env` 在给定 base 下会不会**一个键都不加**（调用方据此决定走老原语）。
func (i Invocation) EnvIsEmpty() bool { return !i.HasMultipleFiles() }

// SameArgv 报告两次调用会不会拼出**逐字节相同**的 argv（部署侧/验证侧的判据函数）。
func SameArgv(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
