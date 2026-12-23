// Package winservice 是 `winservice.py`（544 行）的 Go 实现 ——
// 「把项目装成**开机就在跑**的东西」的**全部机制**。
//
// 参考实现里这件事在两个平台上的正确做法完全不同，而且**都有一条免提权的路**：
//
//	POSIX（systemd）              Windows
//	系统级服务（开机即跑）  /etc/systemd/system/*.service + systemctl enable（要 root）   sc create（要管理员）
//	用户级持久化（免提权）  ~/.config/systemd/user/*.service + systemctl --user enable    启动文件夹（登录即运行）
//
// **本层只有一份实现**：`internal/verify/winservice.go` 里的那两个机制
// （`scm` / 启动文件夹）从 P2 起是"只迁了本层用到的两支"的局部实现 —— 本轮起改成
// **薄转发 + 结构守卫**（`verify.PlanInstall` 只做 `ServicePlan → WindowsPlan` 的映射，
// 判据全在本层）。
//
// **D4（提权步骤永不代跑）在本层是结构性事实**，不是一句纪律：
//
//	`ServicePlan.ElevatedSteps` 只会被 `ApplyPlan` **列进 `ServiceResult.Blocked`**
//	（唯一一处引用，见 `apply.go`），**从不交给任何执行原语**；
//	需要提权的路径一律给 `Manual`（可直接复制的完整命令）。
//	守卫 `guard_test.go` 用 `go/parser` **只扫代码不扫注释**钉住这条（外加"没有
//	sudo/runas/Start-Process 这类代跑路"）。
package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// FileSystem 是这一层用到的"读机器 / 写机器"原语（**比父层窄**：只列本层真的用到的）。
//
// **读面**：`IsFile`（`Path(p).is_file()` —— `status` 的三个 `exists` 与 `apply_plan` 的
// removals 判定）；**写面**：`MkdirAll` / `WriteText` / `Unlink`
// （生产实现**三个写面全部挂写闸门**，见 `gates.go`）。
type FileSystem interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（`_write_file` 的第一步）。
	MkdirAll(path string) error
	// WriteText `Path(p).write_text(text, encoding="utf-8", newline=…)`。
	//
	// `newline` 是**契约的一部分**：参考实现恒传 `"\n"`（Python 的 `newline="\n"`
	// = **不做平台换行翻译**）—— 少了它就等于在 Windows 上把启动文件夹的 `.cmd`
	// 的 CRLF 再翻一遍。所以它跟着路径一起进 `calls`。
	WriteText(path string, text string, newline string) error
	// Unlink `Path(p).unlink()`（卸载时删启动文件夹项 / autostart / 用户单元）。
	Unlink(path string) error
}

// ScState 是 `winhost.service_state(name)` 的三个取值（`status` 的 SCM 那一格）。
//
// 参考实现拿到的是一个 dict，用 `.get(...)` 取三个键；Go 侧折成一个值类型
// （缺键 = 零值，与 `.get(k)` 的缺省一致）。
type ScState struct {
	// Exists `bool(state.get("exists"))`。
	Exists bool
	// State `state.get("state", "")`。
	State string
	// RawState `state.get("raw_state", "")`。
	RawState string
}

// Deps 是这一层的注入面（**10 个注入点**）。
//
// 每一条都对应参考实现里一个"读机器 / 写机器 / 起子进程 / 读时钟"的模块级名字
// 或函数参数。**Require() 逐项点名**（§10.4 第 69 条）。
type Deps struct {
	// Platform 复刻 `sys.platform`（`is_windows` 的兜底入径；Windows 上是 `win32`）。
	Platform func() string
	// Which `shutil.which(name)`（找 `nssm`；`describe` 的四个工具）。
	Which func(name string) string
	// Environ 读环境（`APPDATA` / `HOME` / `XDG_CONFIG_HOME`）。
	// **不进契约**（取值原语是输入）—— 契约由结果证明。
	Environ func(name string) string
	// Getcwd 复刻 `os.getcwd()`（`nssm` 那一支的 `AppDirectory` 兜底）。
	Getcwd func() string
	// HomeDir 复刻 `Path.home()`（`APPDATA`/`HOME`/`XDG_CONFIG_HOME` 都缺时的兜底）。
	// **单独一条缝**，否则金标会跟着"跑 regen 那台机器"变。
	HomeDir func() string
	// FS 读 / 写这台机器（**写面生产实现挂写闸门**）。
	FS FileSystem
	// Run 子进程原语（`subprocess.run`；**生产实现挂子进程闸门**）。
	//
	// 对应参考实现里 `_default_run(argv, timeout=120)` 的那一步 —— 生产实现薄转发
	// `internal/proc.RunText`（子进程只有那一个入口）。
	Run func(argv []string, timeoutSeconds int) (int, string)
	// ServiceState `winhost.service_state(name)`（`status` 的 SCM 那一格）。
	ServiceState func(name string) ScState
	// TokenElevation `is_elevated()` 的 token 检查（**只在 Windows 上被调用**）。
	//
	// 回 `(值, 拿得到吗)` 两个值 —— 对应参考实现的 `bool | None`：
	// 非 Windows / 拿不到 token → `(false, false)`（**如实说不知道**，
	// 由调用方按"未提权"处置，不冒充管理员）。
	TokenElevation func() (bool, bool)
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Platform == nil, "Platform")
	add(d.Which == nil, "Which")
	add(d.Environ == nil, "Environ")
	add(d.Getcwd == nil, "Getcwd")
	add(d.HomeDir == nil, "HomeDir")
	add(d.FS == nil, "FS")
	add(d.Run == nil, "Run")
	add(d.ServiceState == nil, "ServiceState")
	add(d.TokenElevation == nil, "TokenElevation")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("winservice: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Platform 会认不出 Windows、把机制选成 XDG autostart；" +
			"缺 Which 找不到 nssm 却报成「本机没有」、describe 的四个工具全空；" +
			"缺 Environ 算错启动文件夹 / autostart / 用户单元的落点；" +
			"缺 Getcwd 的 nssm 计划会把 AppDirectory 写成空串；" +
			"缺 HomeDir 在 APPDATA/HOME 缺失时算出错误位置；" +
			"缺 FS 认不出启动项在不在、也写不出任何自启文件；" +
			"缺 Run 计划里那两条 systemctl 永远跑不了、status 查不出计划任务；" +
			"缺 ServiceState 会把「服务在不在」永远报成不在；" +
			"缺 TokenElevation 会把「不认识的提权状态」与「确实没提权」混成一句话；" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 10 }

// ── 路径词法（**唯一一份**：`internal/hostpath`）─────────────────────────────
//
// 口径：**一律归一成 posix**（与 `internal/install` / `internal/install/win` 同一口径，
// §10.4 第 123 条）。`calls` 与结果里的每一次路径都是**路径文本**，金标在 Linux 上生成、
// 也要能在 Windows 上重放。Python 参考实现在 Windows 上给 `C:\…` —— 这是**已登记**的
// 有意差异（父层 `§13.6` ⑤ / `§13.16` ⑥ 第 3 条同一口径）。

// joinPath 复刻 `Path(base) / name / …`（纯拼接语义，**不吃 `..`**）。
func joinPath(base string, names ...string) string {
	out := base
	for _, name := range names {
		out = concatPath(out, name)
	}
	return posix(out)
}

// parentOf 取父目录（`Path(p).parent`）。
func parentOf(path string) string { return posix(hostpathParent(path)) }

// ── 只读的小工具（不碰机器）────────────────────────────────────────────────

// pyTruthy 复刻 Python 的 `or` 链里那一档"非空即真"（本层只用于字符串）。
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// argvList 把 `[][]string` 折成 JSON 数组的数组（空表也是 `[]`，不是 `null`）。
func argvList(steps [][]string) []any {
	out := make([]any, 0, len(steps))
	for _, step := range steps {
		item := make([]any, 0, len(step))
		for _, part := range step {
			item = append(item, part)
		}
		out = append(out, item)
	}
	return out
}

// filesObject 复刻 `dict(self.files)`（nil → 空表，**保序**）。
func filesObject(files *pyjson.Object) *pyjson.Object {
	if files == nil {
		return pyjson.NewObject()
	}
	out := pyjson.NewObject()
	for _, field := range files.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

// filesKeys 复刻 `for path in self.files`（Python 迭代 dict 的**键**，保插入序）。
func filesKeys(files *pyjson.Object) []string {
	out := []string{}
	if files == nil {
		return out
	}
	for _, field := range files.Fields() {
		out = append(out, field.Key)
	}
	return out
}
