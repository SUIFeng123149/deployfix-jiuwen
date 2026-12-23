// Package engine 是**引擎生命周期管理**（参考实现 `src/deployfix/engine.py`，621 行）：
// 客户端壳 / CLI 通过这一层**拉起、探活、停止**引擎；引擎自身的前台入口是 `Serve`
// （被 `Start` 以子进程方式拉起）。`deployfix engine start|stop|status` 直接接到这里。
//
//	$DEPLOYFIX_HOME/engine/
//	├── engine.json      # 非机密连接信息 {host,port,pid,started_at,version,home}（pid 的唯一事实来源）
//	├── token            # 0600，32 hex；HTTP 头 X-DeployFix-Token（每次 start 重发，旧 token 立即失效）
//	├── engine.log       # 引擎 stdout/stderr（append；stop 时保留）
//	└── engine.pid       # 冗余 pid（以 engine.json 为准）
//
// # 冻住的四条语义（`prompt.md` §3.4「引擎生命周期（文件名与语义冻结）」）
//
//   - **`engine.json` 是唯一 pid 事实来源**，**原子写**（先写 `.tmp` 再 `replace`），
//     且**不含 token**（token 是 0600 单独文件 —— 机密不在权限更松的文件里出现第二份）；
//   - **幂等 start**：`engine.json` 存在 + pid 存活 + `/api/v1/health` 200 + **当前 token 被接受**
//     → 直接复用既有实例（**不**重启、**不**换 token）；
//   - **端口顺延**：默认 8988，被占用则在 8988..8998 内顺延（实际端口写入 `engine.json`），
//     顺延**不静默**（每个被占端口记一行 WARNING，并区分"本机引擎实例"与"未知进程"）；
//     显式指定（既非 0 也非 8988）却被占用 → 报错，**绝不静默换端口**；
//   - **stop**：SIGTERM → 等待 → SIGKILL（Windows 走 `taskkill`）；清 `engine.json` / `engine.pid`，
//     **保留** `token` 与 `engine.log`；没有实例 → False（幂等）；
//     **僵死处理**：pid 活但 health 不通 → 报"不可用"但**保留** `engine.json`（后续按 pid 精确回收）。
//
// 就绪 = health 200 **且** token 可用：仅 health 通不算就绪 —— 端到端联调出现过
// "start 报成功、带 token 的请求却 401"（端口被别的实例 / 旧 token 进程占用）的窗口。
// 关键区分：**就绪 = `health 200 且 token 可用`**，而 `is_alive` 是它的同义词（`prompt.md` §3.4 的
// "幂等 start"与 `engine.py` 的 `is_alive` 在这里合流）。
//
// # ⚠ 闸门（默认全关，挂在**生产原语**上；§10.4 第 55 / 108 条）
//
//	子进程   DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS   拉起 `engine serve` 子进程
//	网络     DEPLOYFIX_ENGINE_ALLOW_NETWORK      `socket.bind` 探端口 + `httpx.get` 探活
//	写盘     DEPLOYFIX_ENGINE_ALLOW_WRITE        `engine.json` / `engine.pid` / `token` / 建目录
//
// 关着时：**进门第一步**就如实回"闸门未开 + 点名环境变量"，一个进程都不起、一次连接都不发、
// 一个字节都不写；**不返回**参考实现里"引擎启动超时 / 端口被占用"那个形状。落痕哨兵
// `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。
//
// # 注入面
//
// `Deps` 的 **21 个注入点**（`Require()` 逐项点名）把"读机器 / 写机器 / 起子进程 / 探测 /
// 读时钟"全部换成可替换件；**复用**已迁的层而不是重造判据：
//
//	internal/config    数据根目录（`APP_DIR` / `bootstrap_home`）
//	internal/proc      子进程唯一入口（容错解码 + 隐藏控制台 + 超时）
//	internal/winhost   `pid_alive` / `kill_pid` / `process_command` / `ensure_hidden_console`
//	internal/hostpath  宿主路径词法（**别写第四份拷贝**）
//	internal/pyjson    保序对象 + Python 兼容的 `indent=2` 序列化（`engine.json` 的字节形状）
package engine

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// ── 常量（用户可见口径；进金标 `constants` 用例，缺一个就是一个漂移入口）──────────
const (
	// DirName 数据目录下引擎子目录的名字（`docs/dev/client-roadmap.md` §2.5）。
	DirName = "engine"
	// DefaultPort 默认端口；`PortScanLast` 是顺延上限（含）：8988..8998 共 11 个候选。
	DefaultPort  = 8988
	PortScanLast = 8998

	// HealthPath 免鉴权探活；ProtocolPath **需要 token**（用作"当前 token 被接受"的判定）。
	HealthPath   = "/api/v1/health"
	ProtocolPath = "/api/v1/protocol"
	// TokenHeader HTTP 头名。
	TokenHeader = "X-DeployFix-Token"

	// InfoFileName / TokenFileName / PIDFileName / LogFileName 是四个文件名（**改名就是改契约**）。
	InfoFileName  = "engine.json"
	TokenFileName = "token"
	PIDFileName   = "engine.pid"
	LogFileName   = "engine.log"

	// ReadyIntervalS / ReadyTimeoutS 是就绪轮询的节奏与单次探测超时。
	ReadyIntervalS = 0.3
	ReadyTimeoutS  = 1.0

	// DefaultWaitS 是 `start()` 的默认等待秒数（CLI `--wait` 的默认值）。
	DefaultWaitS = 30.0
	// DefaultStopTimeoutS 是 `stop()` 的默认优雅等待秒数（CLI `--timeout` 的默认值）。
	DefaultStopTimeoutS = 10.0
	// LogTailLimitBytes 是失败信息里 `engine.log` 尾部的字符数（不是字节 —— 见 `logTail`）。
	LogTailLimit = 2000
)

// 用户可见的文案模板（**逐字**照参考实现；反证会改字验证它被冻住）。
const (
	// PortOccupiedTemplate 顺延时的 WARNING（`%s` = 已占端口清单，`%d` = 最终选中的端口）。
	PortOccupiedTemplate = "端口被占用 —— %s → 引擎改用 %d（实际端口以 engine.json 为准）"
	// ExplicitPortBusyTemplate 显式端口被占用时的报错（**绝不静默换端口**）。
	//
	// v0.56.131 补了第二行，理由与 AllPortsBusyTemplate 相同：单端口 bind 失败也**不一定是**
	// 有人在听 —— Windows 的 TCP 排除段会整段保留，自己 bind 报的是「访问权限不允许」。
	// 首句逐字不动（用户照着 `--port` 反复试同一个段的入口）；解释追加在后面。
	ExplicitPortBusyTemplate = explicitPortBusyFirstLine + explicitPortReservedLikely
	// ExplicitPortDeniedTemplate 显式端口报错，但**已经问出来**是系统拒绝的（v0.56.133）。
	//
	// 与上面只差第二段：不再说「多半」，而是把 `bind` 的错误码当成证据（WSAEACCES）。
	// 首句仍逐字相同（`acceptance/33` 与 `assembly_test.go` 按它断言走的是真实分支）。
	ExplicitPortDeniedTemplate = explicitPortBusyFirstLine + explicitPortReservedConfirmed
	// AllPortsBusyTemplate 11 个候选全被占用时的报错。
	//
	// v0.56.122 补了第二行：这句「全部被占用」以前是**唯一**的解释，而 Windows 上最常
	// 见的情形恰恰**没有人占用** —— TCP 排除段（excluded port range）会把整段端口保留
	// 起来，`net.Listen` 报的是「访问权限不允许」（WSAEACCES），于是一个进程都找不到，
	// 用户照着 `ss -tlnp | grep 8988` 查也查不出东西。首句保持逐字不变（`acceptance/33`
	// 与 `assembly_test.go` 都按这句断言「走的是真实分支」）。
	AllPortsBusyTemplate = allPortsBusyFirstLine + allPortsReservedLikely
	// AllPortsBusyDeniedTemplate 同上，但**已经问出来**是系统拒绝的（v0.56.133）。
	AllPortsBusyDeniedTemplate = allPortsBusyFirstLine + allPortsReservedConfirmed
	// explicitPortBusyFirstLine / allPortsBusyFirstLine 是**被断言冻住**的首句，只能原样。
	explicitPortBusyFirstLine = "端口 %d 已被占用（host=%s）：请释放该端口，" +
		"或省略 --port 让 DeployFix 在 %d-%d 内自动选一个\n"
	allPortsBusyFirstLine = "端口 %d-%d 全部被占用（host=%s）：%s。" +
		"请用 --port 指定空闲端口，或先停止占用者（ss -tlnp | grep %d）\n"
	// 首句之后的解释分两档：…Likely（没问出来，按经验说）/ …Confirmed（问出来了，点名证据）。
	explicitPortReservedLikely = "  若这个端口上其实没有进程在听，多半是系统把这段端口保留起来了：" +
		"Windows 的 TCP 排除段会整段罩住它（netsh interface ipv4 show excludedportrange protocol=tcp 能看到，" +
		"自己 bind 也会报「访问权限不允许」）—— 这种情况找不到「占用者」是正常的：" +
		"换一个明显在保留段之外的端口即可，例如 --port 19188。"
	explicitPortReservedConfirmed = "  刚刚又绑了一次：**不是有人占用** —— 绑定被系统拒绝了（「访问权限不允许」），" +
		"系统把这段端口保留起来了（Windows 的 TCP 排除段；netsh interface ipv4 show excludedportrange protocol=tcp 能看到）。" +
		"换一个明显在保留段之外的端口即可，例如 --port 19188。"
	allPortsReservedLikely = "  若这些端口上其实没有进程在听，多半是系统把这段端口保留起来了：Windows 的 TCP 排除段会整段罩住它" +
		"（netsh interface ipv4 show excludedportrange protocol=tcp 能看到，自己 bind 也会报「访问权限不允许」）。" +
		"这种情况找不到「占用者」是正常的 —— 直接换一个明显在保留段之外的端口，例如 --port 19188。"
	allPortsReservedConfirmed = "  刚刚又绑了一次：**不是有人占用** —— 绑定被系统拒绝了（「访问权限不允许」），" +
		"系统把这段端口保留起来了（Windows 的 TCP 排除段；netsh interface ipv4 show excludedportrange protocol=tcp 能看到）。" +
		"直接换一个明显在保留段之外的端口即可，例如 --port 19188。"
	// OccupantNoInfo / OccupantOther 是占用者归因的后两档（第一档带 pid，见 `occupantNote`）。
	//
	// v0.56.122 只给「11 个候选全被占」那条报错加了复位口径；这两个**单端口**归因字符串不动 ——
	// 它们会被金标逐字比对（`testdata/golden/engine`），而且单个端口被占时我们并不知道原因。
	OccupantNoInfo = "未知进程（没有 engine.json，或已被清理）"
	OccupantOther  = "未知进程（engine.json 指向的是另一实例/该进程已退出）"

	// SpawnFailedTemplate 子进程拉不起来（`%s` = 解释器/产物路径）。
	SpawnFailedTemplate = "引擎进程拉起失败（%s）：%s"
	// StartTimeoutTemplate 启动超时（含 engine.log 尾部 —— 客户端壳会把它原样展示给用户）。
	StartTimeoutTemplate = "引擎启动超时（等待 %.0fs 仍未就绪）：%s\n" +
		"  探测：%s%s（免鉴权）+ %s%s（带 %s）\n" +
		"  pid=%d port=%d\n" +
		"  引擎日志尾部（%s）：\n%s"
	// LogEmpty 日志读不到时的占位。
	LogEmpty = "（日志为空）"
	// ReadyReasonHealth / ReadyReasonToken 是两条未就绪原因。
	ReadyReasonHealth = HealthPath + " 未返回 200"
	// ReadyReasonTokenTemplate `%d` = 端口。
	ReadyReasonTokenTemplate = HealthPath + " 通了但当前 token 不被接受（" + ProtocolPath +
		" 非 200）：端口 %d 上可能是别的引擎实例（或陈旧实例仍在监听）"
	// ProcessExitedEarly 子进程中途退出（启动即失败）。
	ProcessExitedEarly = "引擎进程已退出（启动即失败，通常是端口被抢占或依赖导入失败）"
	// PidReuseTemplate pid 复用防护的报错。
	PidReuseTemplate = "pid %d（%s）不是 DeployFix 引擎，拒绝终止（可能是 pid 复用）。\n" +
		"  已知连接信息：%s\n" +
		"  确认可杀时手动执行：kill %d"
	// KillFailedTemplate SIGTERM/SIGKILL 之后仍存活。
	KillFailedTemplate = "pid %d 在 SIGTERM/SIGKILL 后仍存活：可能处于不可中断的 IO。\n" +
		"  请人工确认后执行：ps -p %d -o pid,stat,cmd"
	// CreateAppNotMigrated 生产装配里"App 层还没迁"的如实措辞。
	CreateAppNotMigrated = "引擎 App 未迁移（web/app.py::create_app 与 internal/httpapi 的生产装配面）"
)

// ── 连接信息（`@dataclass EngineInfo`）──────────────────────────────────────

// Info 是引擎连接信息（`engine.json` + token 文件的合并视图）。
type Info struct {
	// Host 绑定地址（默认 127.0.0.1）。
	Host string
	// Port 实际端口（写进 engine.json 的就是它）。
	Port int
	// Pid 引擎进程号（`engine.json` 是唯一事实来源）。
	Pid int
	// Token 当前 token（**不落 engine.json**；0600 单独文件）。
	Token string
	// StartedAt ISO8601 UTC（`2026-01-02T03:04:05Z`）。
	StartedAt string
	// Version 引擎版本（拉起时父进程的 `__version__`）。
	Version string
	// Home 数据目录（引擎与客户端壳必须同一个家）。
	Home string
}

// BaseURL `http://host:port`（**IPv6 字面量自动加方括号**）。
func (i *Info) BaseURL() string {
	if i == nil {
		return ""
	}
	host := i.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, i.Port)
}

// AsDict 全字段（含 token）—— 供客户端壳 / CLI 直接消费；**落盘的 engine.json 不含 token**。
//
// 键序是契约（`host, port, pid, token, started_at, version, home`）。
func (i *Info) AsDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("host", i.Host),
		pyjson.F("port", i.Port),
		pyjson.F("pid", i.Pid),
		pyjson.F("token", i.Token),
		pyjson.F("started_at", i.StartedAt),
		pyjson.F("version", i.Version),
		pyjson.F("home", i.Home),
	)
}

// infoPayload 是**落盘**的形状：`as_dict()` 去掉 `token`（键序不变）。
func infoPayload(info *Info) *pyjson.Object {
	out := pyjson.NewObject()
	for _, field := range info.AsDict().Fields() {
		if field.Key == "token" {
			continue
		}
		out.Set(field.Key, field.Value)
	}
	return out
}

// ── 目录与文件（`_app_dir` / `engine_dir` / …）──────────────────────────────

// appDir `config["home"]` 显式覆盖 > `deployfix.config.APP_DIR`（`$DEPLOYFIX_HOME`）。
func (d Deps) appDir(config map[string]any) string {
	if config != nil {
		if home, present := config["home"]; present && truthy(home) {
			return d.Paths.ExpandUser(pyStr(home))
		}
	}
	return d.AppDir()
}

// EngineDir `$DEPLOYFIX_HOME/engine`（不存在则创建）。
//
// **登记在案（有意差异）**：参考实现的 `Path.mkdir` 失败会抛 `OSError`（`engine_dir` 因此
// 会冒泡），Go 侧**吞掉**这个 error 并把路径交出去 —— 后续真正要用它的那一步会失败
// （`read_text` → 无实例、`os.open` → 写不进去），于是"写闸门关着 ⇒ 一个字节都不写"这条
// 纪律在**不改变任何用户可见结论**的前提下成立（§10.4 第 105 条同族：差异收在只有生产实现
// 才有的那一层）。
func (d Deps) EngineDir(config map[string]any) string {
	path := d.Paths.Join(d.appDir(config), DirName)
	_ = d.FS.MkdirAll(path)
	return path
}

// TokenPath `engine/token`（0600）。
func (d Deps) TokenPath(config map[string]any) string {
	return d.Paths.Join(d.EngineDir(config), TokenFileName)
}

// LogPath `engine/engine.log`（引擎 stdout/stderr，append）。
func (d Deps) LogPath(config map[string]any) string {
	return d.Paths.Join(d.EngineDir(config), LogFileName)
}

// PIDPath `engine/engine.pid`（冗余 pid；以 engine.json 为准）。
func (d Deps) PIDPath(config map[string]any) string {
	return d.Paths.Join(d.EngineDir(config), PIDFileName)
}

// InfoPath `engine/engine.json`。
func (d Deps) InfoPath(config map[string]any) string {
	return d.Paths.Join(d.EngineDir(config), InfoFileName)
}

// WriteToken 重新生成 32 hex token 并以 0600 落盘（**覆盖旧值**：旧 token 立即失效）。
func (d Deps) WriteToken(config map[string]any) (string, error) {
	path := d.TokenPath(config)
	token := d.TokenHex(16)
	if err := d.FS.WriteFileMode(path, token, 0o600); err != nil {
		return "", err
	}
	// 已存在的旧文件权限可能更松（`O_CREAT` 不改已存在文件的 mode）→ 必须显式收紧；
	// 参考实现是 `contextlib.suppress(OSError)` —— 收紧失败不阻断（token 已经写下去了）。
	_ = d.FS.Chmod(path, 0o600)
	return token, nil
}

// ReadToken 读 token；无文件 / 空文件 → `("", false)`。
func (d Deps) ReadToken(config map[string]any) (string, bool) {
	text, err := d.FS.ReadText(d.TokenPath(config))
	if err != nil {
		return "", false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	return trimmed, true
}

// ReadInfo 读 `engine.json`；缺失 / 损坏 / 字段不全 → `nil`（调用方按"无实例"处理）。
//
// **§10.4 第 158 条（json.Number 那一档）**：`pyjson.Decode` 把数字一律解成 `json.Number`
// （与真 `json.loads` 同侧），所以 `pyInt` 必须逐档写 `case`（`json.Number` 的整数形与
// 指数/小数形、`string`、`int`、`float64`）—— **漏一档 = 静默变成"无实例"**。
func (d Deps) ReadInfo(config map[string]any) *Info {
	text, err := d.FS.ReadText(d.InfoPath(config))
	if err != nil {
		return nil
	}
	decoded, err := pyjson.Decode([]byte(text))
	if err != nil {
		return nil
	}
	raw, ok := decoded.(*pyjson.Object)
	if !ok {
		return nil
	}
	hostValue, hasHost := raw.Get("host")
	portValue, hasPort := raw.Get("port")
	pidValue, hasPid := raw.Get("pid")
	if !hasHost || !hasPort || !hasPid {
		return nil
	}
	port, portOK := pyInt(portValue)
	pid, pidOK := pyInt(pidValue)
	if !portOK || !pidOK {
		return nil
	}
	token, _ := d.ReadToken(config)
	startedAt, _ := raw.Get("started_at")
	version, _ := raw.Get("version")
	home, _ := raw.Get("home")
	homeText := pyOrStr(home, d.appDir(config))
	return &Info{
		Host:      pyStr(hostValue),
		Port:      port,
		Pid:       pid,
		Token:     token,
		StartedAt: pyOrStr(startedAt, ""),
		Version:   pyOrStr(version, ""),
		Home:      homeText,
	}
}

// writeInfo 原子写 `engine.json`（先写 `.tmp` 再 `replace`，避免读到半截文件）。
//
// token **不落** `engine.json`。
func (d Deps) writeInfo(config map[string]any, info *Info) error {
	path := d.InfoPath(config)
	text, err := pyjson.Indent(infoPayload(info), "  ")
	if err != nil {
		return err
	}
	tmp := d.Paths.Join(d.Paths.Parent(path), d.Paths.Name(path)+".tmp")
	if err := d.FS.WriteText(tmp, text+"\n"); err != nil {
		return err
	}
	if err := d.FS.Replace(tmp, path); err != nil {
		return err
	}
	return d.FS.WriteText(d.PIDPath(config), strconv.Itoa(info.Pid)+"\n")
}

// cleanupFiles 删 `engine.json` / `engine.pid`（**保留** token 与 log：排查与复用都用得上）。
func (d Deps) cleanupFiles(config map[string]any) {
	// **先算两条路径、再逐个删** —— 参考实现是
	// `for path in (info_path(config), pid_path(config)):`，元组要先求值：
	// 于是 `calls` 里是 `mkdir, mkdir, unlink, unlink`（不是 `mkdir, unlink, mkdir, unlink`）。
	// 这处次序进金标（`start_fresh_ready` / `status_dead_pid_cleans_files` 等）。
	infoPath := d.InfoPath(config)
	pidPath := d.PIDPath(config)
	_ = d.FS.Unlink(infoPath)
	_ = d.FS.Unlink(pidPath)
}

// logTail `engine.log` 末尾 limit **个码位**（读不到 → ""）。
//
// Python 的 `text[-limit:]` 数的是码点，不是字节 —— Go 侧必须走 rune
// （§10.4 第 159 条同族：凡"按长度切"的地方先问切的是码位还是格/字节）。
func (d Deps) logTail(config map[string]any, limit int) string {
	text, err := d.FS.ReadText(d.LogPath(config))
	if err != nil {
		return ""
	}
	if limit <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[len(runes)-limit:])
}

// ── 探活 ────────────────────────────────────────────────────────────────────

// healthOK `GET /api/v1/health` 是否 200（`trust_env=False`：不受代理环境影响）。
func (d Deps) healthOK(info *Info, timeout float64) bool {
	code, err := d.HTTPGet(info.BaseURL()+HealthPath, timeout, false, nil)
	if err != nil {
		return false
	}
	return code == 200
}

// tokenOK 当前 token 是否被引擎接受（`/api/v1/protocol` 需 `X-DeployFix-Token`）。
//
// 这一步把"起来了但 token 不匹配"（端口被别的实例占用、陈旧实例仍在监听、token 文件被换过）
// 从用户侧的 401 变成可诊断的启动失败。
func (d Deps) tokenOK(info *Info, timeout float64) bool {
	if info.Token == "" {
		return false
	}
	code, err := d.HTTPGet(info.BaseURL()+ProtocolPath, timeout, false,
		map[string]string{TokenHeader: info.Token})
	if err != nil {
		return false
	}
	return code == 200
}

// readyReason 就绪判定：`""` = 就绪；否则返回未就绪原因（直接进错误信息/日志）。
func (d Deps) readyReason(info *Info, timeout float64) string {
	if !d.healthOK(info, timeout) {
		return ReadyReasonHealth
	}
	if !d.tokenOK(info, timeout) {
		return fmt.Sprintf(ReadyReasonTokenTemplate, info.Port)
	}
	return ""
}

// IsAlive 引擎是否**可用**：pid 存活 + health 200 + 当前 token 被接受（三者缺一即不可用）。
//
// 比"pid 活着"更严是刻意的：客户端壳假定"start 成功 / status 有值 ⇒ 立刻能带 token 调 v1
// 接口"，所以 token 不被接受的实例应当被当作不可用（随后由 `Start` 重启换 token）。
func (d Deps) IsAlive(info *Info, timeout float64) bool {
	if info == nil || !d.PidAlive(info.Pid) {
		return false
	}
	return d.readyReason(info, timeout) == ""
}

// Status 可用则返回连接信息；不可用则返回 `nil`（**陈旧文件**会被清理）。
//
// "陈旧" = pid 已死（进程没了，文件是残留）。若 pid 还活着但 token 不被接受（或 health 不通），
// 只报 `nil` 而**保留** `engine.json` —— 这样后续 `Start` 能按 pid 精确收掉它，
// 而不是留下一个仍在监听、却拿不到 token 的孤儿引擎（§10.4 第 55 条的事故形状）。
func (d Deps) Status(config map[string]any) *Info {
	info := d.ReadInfo(config)
	if info == nil {
		return nil
	}
	if d.IsAlive(info, ReadyTimeoutS) {
		return info
	}
	if !d.PidAlive(info.Pid) {
		d.cleanupFiles(config)
	}
	return nil
}

// ── 端口 ────────────────────────────────────────────────────────────────────

// occupantNote 占用者归因（日志/错误信息用）：`engine.json` 记录的本实例 vs 未知进程。
func (d Deps) occupantNote(port int, info *Info) string {
	if info != nil && info.Port == port && d.PidAlive(info.Pid) {
		return fmt.Sprintf("本机 DeployFix 引擎实例 pid=%d", info.Pid)
	}
	if info == nil {
		return OccupantNoInfo
	}
	return OccupantOther
}

// occupiedNote 复刻 `"；".join(f"{p}：{note}" for p, note in occupied)`。
func occupiedNote(rows []portNote) string {
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, strconv.Itoa(row.port)+"："+row.note)
	}
	return strings.Join(parts, "；")
}

type portNote struct {
	port int
	note string
}

// PickPort 选端口：0/8988 = 自动（8988..8998 顺延）；其它 = 显式指定（占用即报错）。
//
// portRangesNote 在**已经问出**「是系统拒绝」之后，把「换端口吧」说成「换到这一段之外」（v0.56.134）。
//
// 为什么值得多跑一条命令：确认版只说「系统把这段保留起来了」，用户照提示换到 19100，很可能又落在
// 另一个排除段里 —— 于是同一句话再来一遍，而他并不知道键盘上还有哪几个数能试。这一段把区间摊开，
// 并给一个**确实不在任何保留段里**的候选（不是硬编码 19188，而是查过表之后挑的）。
//
// 读不到（非 Windows / 命令失败 / 空表）⇒ 回空串，调用方保持 v0.56.133 的措辞 ——
// **不知道就说不知道**，别拿空表说「没有任何段被保留」。
func portRangesNote(d Deps, tried int) string {
	ranges, err := d.PortRanges()
	if err != nil || len(ranges) == 0 {
		return ""
	}
	desc := DescribeRanges(ranges, 4)
	if desc == "" {
		return ""
	}
	if suggestion, ok := SuggestPortOutside(ranges, 200); ok {
		return "\n  系统当前保留的 TCP 段：" + desc + "（联网查一次就知道，netsh interface ipv4 show " +
			"excludedportrange protocol=tcp 可复核）—— 挑段外的端口一定不会踩这个坑；例如 --port " +
			strconv.Itoa(suggestion) + "。"
	}
	return "\n  系统当前保留的 TCP 段：" + desc + "（netsh interface ipv4 show excludedportrange protocol=tcp 可复核）。"
}

// 顺延不静默：每个被占的候选端口都记一行 WARNING（"避免装了却起不来"，但排障时
// 必须能看出"为什么不是 8988"）。**闸门关着时 `PortFree` 一律回 false** ——
// 于是这里得到的是"11 个候选全被占用"的那条**真实分支**（不是伪造的成功值）。
func (d Deps) PickPort(host string, port int, config map[string]any) (int, error) {
	if port != 0 && port != DefaultPort {
		if !d.PortFree(host, port) {
			if d.PortDenied(host, port) {
				return 0, fmt.Errorf("%s%s", fmt.Sprintf(ExplicitPortDeniedTemplate,
					port, host, DefaultPort, PortScanLast), portRangesNote(d, port))
			}
			return 0, fmt.Errorf(ExplicitPortBusyTemplate, port, host, DefaultPort, PortScanLast)
		}
		return port, nil
	}
	info := d.ReadInfo(config)
	occupied := []portNote{}
	for candidate := DefaultPort; candidate <= PortScanLast; candidate++ {
		if d.PortFree(host, candidate) {
			if len(occupied) > 0 {
				d.Warn(fmt.Sprintf(PortOccupiedTemplate, occupiedNote(occupied), candidate))
			}
			return candidate, nil
		}
		occupied = append(occupied, portNote{port: candidate, note: d.occupantNote(candidate, info)})
	}
	if d.PortDenied(host, DefaultPort) {
		return 0, fmt.Errorf("%s%s", fmt.Sprintf(AllPortsBusyDeniedTemplate, DefaultPort, PortScanLast, host,
			occupiedNote(occupied), DefaultPort), portRangesNote(d, DefaultPort))
	}
	return 0, fmt.Errorf(AllPortsBusyTemplate, DefaultPort, PortScanLast, host,
		occupiedNote(occupied), DefaultPort)
}

// ── Python 值语义（这一层从 JSON / config 取值必须按 Python 的口径）─────────────

// pyStr 复刻 Python 的 `str(value)`。
//
// **§10.4 第 173 条（"值 → 文本"要显式分档）**：`json.Number` / `int` / `float64` /
// `bool` / `None` 是五档不同的输出，漏一档文案就悄悄变形。
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None" // Python 的 `str(None)` 就是这四个字母（不是空串）
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case json.Number:
		// 保留 JSON 里的**字面**：`json.loads` 把 `8988` 解成 `int`（`str` → `8988`），
		// 把 `8988.0` 解成 `float`（`str` → `8988.0`）—— 字面正好是这两档的文本
		// （§10.4 第 158 / 173 条：这一档漏了就会打出 `8988.0` 那种变形）。
		return typed.String()
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return pyjson.FormatFloat(typed)
	}
	return fmt.Sprintf("%v", value)
}

// pyOrStr 复刻 `str(value or fallback)`（**假值表**：`None` / `""` / `0` / `False` 都算假）。
func pyOrStr(value any, fallback string) string {
	if !truthy(value) {
		return fallback
	}
	return pyStr(value)
}

// truthy 复刻 Python 的真值判定（空串 / 0 / 空容器 / None 都算假）。
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		return typed.String() != "" && numberToFloat(typed) != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case *pyjson.Object:
		return typed != nil && typed.Len() > 0
	case []any:
		return len(typed) > 0
	}
	return true
}

// pyInt 复刻 Python 的 `int(value)`（**成功/失败两态**，失败时参考实现会抛
// `ValueError`/`TypeError` → `read_info` 折成"无实例"）。
//
// 逐档写 `case`（§10.4 第 158 条 · 开工前硬检查项）：
// `json.Number`（`8988` 与 `8988.0` 两种字面）、`string`（带空白/正负号）、
// `int` / `int64` / `float64`（Python 允许 `int(8988.0)` 截断）。
func pyInt(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return int(integer), true
		}
		if number, err := typed.Float64(); err == nil {
			return int(number), true
		}
		return 0, false
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		if integer, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return int(integer), true
		}
		if number, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return int(number), true
		}
		return 0, false
	}
	return 0, false
}

// numberToFloat 把 `json.Number` 折成 float（`str()` 的口径用得上）。
func numberToFloat(number json.Number) float64 {
	if integer, err := number.Int64(); err == nil {
		return float64(integer)
	}
	parsed, err := number.Float64()
	if err != nil {
		return 0
	}
	return parsed
}
