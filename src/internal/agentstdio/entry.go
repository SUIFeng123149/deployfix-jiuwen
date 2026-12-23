package agentstdio

import (
	"io"

	"deployfix/src/internal/config"
)

// EntryOptions 是"入口那一步要的那几格"（`RunStdioIfRequested` 的入参）。
//
// 它是**入口形状**的参数，不是本层装配的参数：本层不知道也不关心 argv 是谁给的，
// 只知道"如果这一条 argv 是 `agent --stdio`，那么三条流必须原样是协议通道"。
type EntryOptions struct {
	// Version 由构建期注入（与 `cmd/deployfix` / `cmd/deployfix-client` 同一口径）。
	Version string
	// Environ 是启动那一刻的进程环境（读闸门用；与 `internal/cli` 的同一份快照）。
	Environ map[string]string
	// Home / ConfigFile 是数据目录与配置文件（`config.AppDirOf` / `config.ConfigPathOf` 的产物）。
	Home       string
	ConfigFile string
	// Stdin / Stdout / Stderr 三条流（nil → `os.Stdin` / `os.Stdout` / `os.Stderr`，见 `System`）。
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// RunStdioIfRequested 认出 `agent --stdio` 这一条 argv 并**当场跑掉**（handled=true + 退出码）。
//
// # 为什么这份"认出 + 跑掉"住在这一层（而不是各入口各抄一份）
//
// **两个入口都要它**：`cmd/deployfix`（控制台入口）与 `cmd/deployfix-client`（产品入口，
// 也就是装机后的 `DeployFix.exe`——安装器的装后自检、更新器的 `update --from`、
// 远程通道都会带命令字调它）。抄成两份必然分叉（D34：一处细节只有一份实现），
// 而分叉的后果是"stdout 被夹进一句人话，整条 NDJSON 流当场撕碎"这类**静默**故障。
//
// # 三条边界口径（与参考实现一致，别"顺手放宽"）
//
//   - **只有 `--stdio` 那一支**走这里：不带它时参考实现会往 stdout 打一句 yellow 提示
//     （`当前只支持 --stdio（常驻监听端口在 P2）`）然后**照样**起 agent —— 那一句是
//     "给人看的话"，派发它属于命令树（`internal/cli` 的账），本函数不复制它；
//   - **`-h` / `--help` 交回命令树**：帮助文本是 click 生成的（金标 `cli` 域冻着它）；
//   - 退出码 = `New(deps).Run()` 的返回值：**正常 EOF → 0**（参考实现里异常绝不冒到进程外）。
//
// `config load` 在**启动时**读一次（参考实现就是这么传进去的：`run_stdio_agent(config=load_config())`）；
// 读不到就按"没有用户配置"处理（与 `internal/cli` 的 `runWebAgent` 同一条口径 —— 那边是
// `deps.LoadConfig()` 报错就回业务失败，这里是**入口**、还没进命令树，所以按空表继续）。
func RunStdioIfRequested(argv []string, opts EntryOptions) (bool, int) {
	if len(argv) == 0 || argv[0] != "agent" {
		return false, 0
	}
	stdio := false
	for _, arg := range argv[1:] {
		switch arg {
		case "--stdio":
			stdio = true
		case "-h", "--help":
			return false, 0
		}
	}
	if !stdio {
		return false, 0
	}

	loaded := map[string]any{}
	if table, err := config.LoadConfig(opts.ConfigFile); err == nil && table != nil {
		loaded = table
	}
	environ := opts.Environ
	deps := System(SystemOptions{
		Version:    opts.Version,
		Stdin:      opts.Stdin,
		Stdout:     opts.Stdout,
		Stderr:     opts.Stderr,
		GateEnv:    func(key string) string { return environ[key] },
		Home:       opts.Home,
		ConfigPath: opts.ConfigFile,
		Config:     loaded,
	})
	return true, New(deps).Run()
}
