package deployed

import (
	"os"
	"strings"
)

// 本文件处理「启动命令外面那层窗口包装」。
//
// 用户报的第 1 条里有一半是**看不见**：现场 `start_cmds` 的第二条是
//
//	["cmd","/c","start","","java","-jar","ruoyi-admin.jar"]
//
// `cmd /c start` 会**另起一个控制台窗口**，那个窗口的 stdout 不接我们的管道 ⇒
// `~/.deployfix/sessions/scdfe646662/logs/bg-cmd-8fa119.tmp` 是 **0 字节**。
// 后端起不来时界面上「日志」一个字都没有，用户只能自己去 `D:\home\ruoyi\logs\` 翻 —— 等于没有排障能力。
// 折掉这层包装之后 java 是本进程的直接子进程：输出走管道、退出码也看得见。

// startWrapperOffEnv 是这条改动的**退路**：`DEPLOYFIX_NO_START_STRIP=1` 时原样返回。
//
// 留着它是因为"折掉"改变了进程形态（不再有独立控制台窗口），万一某个项目的启动脚本
// 依赖那个窗口（比如 `start` 之后紧跟一条需要交互的命令），用户能一行环境变量退回去。
const startWrapperOffEnv = "DEPLOYFIX_NO_START_STRIP"

// StripStartWrapper 折掉「开新窗口」这层包装，返回 (折叠后的 argv, 是否真的折了)。
//
// 认得准的两种形状（其余一律原样返回 —— 宁可少折，也不要折错）：
//
//	cmd /c start "" <prog> <args...>   → <prog> <args...>     （空标题，规范写法）
//	cmd /c start <prog> <args...>      → <prog> <args...>     （`start` 把第一个 token 当命令）
//
// 为什么判据是 `cmd` + `/c` + `start`：别的 `cmd` 用法（`cmd /c npm run dev`、
// `cmd /c mvn ...`）本来就是**同步跑**的，折了反而会改变语义。
func StripStartWrapper(argv []string) ([]string, bool) {
	if len(argv) < 4 {
		return argv, false
	}
	if strings.TrimSpace(os.Getenv(startWrapperOffEnv)) == "1" {
		return argv, false
	}
	client := strings.ToLower(strings.TrimSuffix(baseNameWindows(argv[0]), ".exe"))
	if client != "cmd" || !strings.EqualFold(argv[1], "/c") || !strings.EqualFold(argv[2], "start") {
		return argv, false
	}
	rest := argv[3:]
	// 规范写法是 `start "" <prog>` —— 那个空串是**窗口标题**，不是命令的一部分。
	if len(rest) > 0 && rest[0] == "" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return argv, false
	}
	// 剩下第一个 token 是 `start` 的开关（`/b`、`/min`、`/wait`、`/D <path>` …）⇒ 认不准，不动。
	if strings.HasPrefix(rest[0], "/") || strings.HasPrefix(rest[0], "-") {
		return argv, false
	}
	return rest, true
}
