package engine

import "deployfix/src/internal/pyjson"

// ── 对外（单测 / 验收 / 后续 CLI 接线）要用的薄封装 ─────────────────────────────
//
// 参考实现里这些是模块级私有函数（`_app_dir` / `_write_info` / `_cleanup_files` /
// `_log_tail` / `_occupant_note` / `_ready_reason`）；Go 侧把它们挂在 `Deps` 上导出，
// 这样金标重放与真机验收能逐条打到**同一个实现**（而不是测试自己重写一份判据）。

// DataRoot 数据根目录：`config["home"]` 显式覆盖 > `AppDir()`（对应 `_app_dir`）。
func (d Deps) DataRoot(config map[string]any) string { return d.appDir(config) }

// WriteInfo 原子写 `engine.json` + `engine.pid`（对应 `_write_info`）。
func (d Deps) WriteInfo(config map[string]any, info *Info) error { return d.writeInfo(config, info) }

// CleanupFiles 删 `engine.json` / `engine.pid`（对应 `_cleanup_files`）。
func (d Deps) CleanupFiles(config map[string]any) { d.cleanupFiles(config) }

// LogTail `engine.log` 末尾 limit 个码位（对应 `_log_tail`）。
func (d Deps) LogTail(config map[string]any, limit int) string { return d.logTail(config, limit) }

// OccupantNote 占用者归因（对应 `_occupant_note`）。
func (d Deps) OccupantNote(port int, info *Info) string { return d.occupantNote(port, info) }

// ReadyReason 就绪判定（对应 `_ready_reason`）。
func (d Deps) ReadyReason(info *Info, timeout float64) string {
	return d.readyReason(info, timeout)
}

// HealthOK `GET /api/v1/health` 是否 200（对应 `_health_ok`）。
func (d Deps) HealthOK(info *Info, timeout float64) bool { return d.healthOK(info, timeout) }

// TokenOK 当前 token 是否被引擎接受（对应 `_token_ok`）。
func (d Deps) TokenOK(info *Info, timeout float64) bool { return d.tokenOK(info, timeout) }

// ── 常量表（用户可见口径的单一出口）──────────────────────────────────────────
//
// 金标 `constants` 用例把它逐条冻住：**少一个就是一个漂移入口**（`prompt.md` §3.4 的
// 文件名与语义是冻结契约 —— 改名 = 破坏契约）。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("ENGINE_DIR_NAME", DirName),
		pyjson.F("DEFAULT_PORT", DefaultPort),
		pyjson.F("PORT_SCAN_LAST", PortScanLast),
		pyjson.F("HEALTH_PATH", HealthPath),
		pyjson.F("PROTOCOL_PATH", ProtocolPath),
		pyjson.F("TOKEN_HEADER", TokenHeader),
		pyjson.F("INFO_FILE", InfoFileName),
		pyjson.F("TOKEN_FILE", TokenFileName),
		pyjson.F("PID_FILE", PIDFileName),
		pyjson.F("LOG_FILE", LogFileName),
		pyjson.F("READY_INTERVAL_S", ReadyIntervalS),
		pyjson.F("READY_TIMEOUT_S", ReadyTimeoutS),
		pyjson.F("TOKEN_BYTES", TokenBytes),
	)
}

// 其余口径常量（模板 / 闸门 / 默认值）—— 也进 `Constants()` 之外的守卫：
// `assembly_test.go` 逐个断言它们非空且与参考实现逐字一致。
const (
	// TokenBytes `secrets.token_hex(16)` 的字节数（32 hex 字符）。
	TokenBytes = 16
	// GateNoteTemplate 闸门关着时那句如实措辞的模板（`%s` = 环境变量名）。
	GateNoteTemplate = "（未执行：闸门未开：%s=1）"
)
