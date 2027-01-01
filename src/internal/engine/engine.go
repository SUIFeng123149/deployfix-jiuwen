package engine

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

const (
	DirName = "engine"
	// DefaultPort 默认端口；`PortScanLast` 是顺延上限（含）：8988..8998 共 11 个候选。
	DefaultPort  = 8988
	PortScanLast = 8998

	HealthPath   = "/api/v1/health"
	ProtocolPath = "/api/v1/protocol"
	// TokenHeader HTTP 头名。
	TokenHeader = "X-DeployFix-Token"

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
	LogTailLimit        = 2000
)

const (
	// PortOccupiedTemplate 顺延时的 WARNING（`%s` = 已占端口清单，`%d` = 最终选中的端口）。
	PortOccupiedTemplate       = "端口被占用 —— %s → 引擎改用 %d（实际端口以 engine.json 为准）"
	ExplicitPortBusyTemplate   = explicitPortBusyFirstLine + explicitPortReservedLikely
	ExplicitPortDeniedTemplate = explicitPortBusyFirstLine + explicitPortReservedConfirmed
	AllPortsBusyTemplate       = allPortsBusyFirstLine + allPortsReservedLikely
	AllPortsBusyDeniedTemplate = allPortsBusyFirstLine + allPortsReservedConfirmed
	explicitPortBusyFirstLine  = "端口 %d 已被占用（host=%s）：请释放该端口，" +
		"或省略 --port 让 DeployFix 在 %d-%d 内自动选一个\n"
	allPortsBusyFirstLine = "端口 %d-%d 全部被占用（host=%s）：%s。" +
		"请用 --port 指定空闲端口，或先停止占用者（ss -tlnp | grep %d）\n"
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
	OccupantNoInfo = "未知进程（没有 engine.json，或已被清理）"
	OccupantOther  = "未知进程（engine.json 指向的是另一实例/该进程已退出）"

	// SpawnFailedTemplate 子进程拉不起来（`%s` = 解释器/产物路径）。
	SpawnFailedTemplate  = "引擎进程拉起失败（%s）：%s"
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
	Pid   int
	Token string
	// StartedAt ISO8601 UTC（`2026-01-02T03:04:05Z`）。
	StartedAt string
	// Version 引擎版本（拉起时父进程的 `__version__`）。
	Version string
	// Home 数据目录（引擎与客户端壳必须同一个家）。
	Home string
}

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

func (d Deps) WriteToken(config map[string]any) (string, error) {
	path := d.TokenPath(config)
	token := d.TokenHex(16)
	if err := d.FS.WriteFileMode(path, token, 0o600); err != nil {
		return "", err
	}
	_ = d.FS.Chmod(path, 0o600)
	return token, nil
}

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

func (d Deps) cleanupFiles(config map[string]any) {
	infoPath := d.InfoPath(config)
	pidPath := d.PIDPath(config)
	_ = d.FS.Unlink(infoPath)
	_ = d.FS.Unlink(pidPath)
}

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

func (d Deps) IsAlive(info *Info, timeout float64) bool {
	if info == nil || !d.PidAlive(info.Pid) {
		return false
	}
	return d.readyReason(info, timeout) == ""
}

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

func pyOrStr(value any, fallback string) string {
	if !truthy(value) {
		return fallback
	}
	return pyStr(value)
}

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
