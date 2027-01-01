package agent

import (
	"errors"
	"os"
	"strings"
	"time"

	"deployfix/src/internal/gc"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

const (
	// SessionIDPrefix 是会话 id 的前缀（`f"s{uuid…}"` 的那个 `s`）。
	SessionIDPrefix = "s"
	// SessionIDHexLen 是 `uuid.uuid4().hex[:10]` 里那个 `10`。
	SessionIDHexLen = 10
	// SessionsDirName 是会话目录的目录名（`cfg.APP_DIR / "sessions"`）。
	SessionsDirName = "sessions"
	// SessionDBName 是会话库的文件名（`cfg.APP_DIR / "sessions.db"`）。
	SessionDBName   = "sessions.db"
	PruneKeep       = 20
	PruneMaxAgeDays = 14
)

func NewSessionID(uuidHex string) string {
	runes := []rune(uuidHex)
	if len(runes) > SessionIDHexLen {
		runes = runes[:SessionIDHexLen]
	}
	return SessionIDPrefix + string(runes)
}

// SessionsDirOf 是 `<home>/sessions`（`cfg.APP_DIR / "sessions"`）。
func SessionsDirOf(home string) string { return hostpath.Concat(home, SessionsDirName) }

func SessionDirOf(home string, sessionID string) string {
	return hostpath.Concat(SessionsDirOf(home), sessionID)
}

// SessionDBOf 是会话库路径（`cfg.APP_DIR / "sessions.db"`）。
func SessionDBOf(home string) string { return hostpath.Concat(home, SessionDBName) }

func SessionConstants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("session_id_prefix", SessionIDPrefix),
		pyjson.F("session_id_hex_len", SessionIDHexLen),
		pyjson.F("sessions_dir_name", SessionsDirName),
		pyjson.F("session_db_name", SessionDBName),
		pyjson.F("prune_keep", PruneKeep),
		pyjson.F("prune_max_age_days", PruneMaxAgeDays),
		pyjson.F("write_gate_env", EnvAllowWrite),
	)
}

var ErrSessionMissing = errors.New("会话不存在")

type SessionStore interface {
	Get(sessionID string) (*pyjson.Object, error)
	// Commands 命令审计（`deployfix report` 的表格用它）。
	Commands(sessionID string) ([]*pyjson.Object, error)
	// Patches 补丁审计。
	Patches(sessionID string) ([]*pyjson.Object, error)
	// Close 释放连接。
	Close() error
}

func LoadSession(reader SessionStore, sessionID string) (*pyjson.Object, error) {
	if reader == nil {
		return nil, ErrSessionMissing
	}
	record, err := reader.Get(sessionID)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, ErrSessionMissing
	}
	return record, nil
}

// MissingSessionLine 是 `console.print(f"[red]会话不存在: {session_id}[/red]")` 那一行。
func MissingSessionLine(sessionID string) string {
	return "[red]会话不存在: " + sessionID + "[/red]"
}

func ResumeLine(sessionID string, record *pyjson.Object) (string, error) {
	if record == nil {
		return "", ErrSessionMissing
	}
	state, ok := record.Get("state")
	if !ok {
		return "", errMissingKey("state")
	}
	projectRoot, ok := record.Get("project_root")
	if !ok {
		return "", errMissingKey("project_root")
	}
	return "[dim]续诊自 " + sessionID + "（" + pyStr(state) + "）—— 项目: " +
		pyStr(projectRoot) + "[/dim]", nil
}

func errMissingKey(key string) error {
	return errors.New("agent: 会话记录缺键 " + key + "（参考实现在这里抛 KeyError）")
}

// ── `ask` 进门那几行（`main.py:768-790`）──────────────────────────────────────

type AskEntry struct {
	Lines []string
	Stop  bool
	// Location 归一后的项目定位（"" = 没有；`--project` 那一路由 `hasProject` 表达）。
	Location string
	Branch   string
	Mission  string
}

func AskEntryLines(decision intake.IntentDecision, project string,
	looksLike func(string) bool, scaffolded string, prompted string) AskEntry {
	hasProject := project != ""
	lines := make([]string, 0, 4)
	entry := AskEntry{}

	head := "[dim]意图判定：" + decision.Label() + "（" + decision.Confidence + "）"
	if decision.Location != nil && *decision.Location != "" {
		head += "｜项目：" + *decision.Location
	}
	lines = append(lines, head+"[/dim]")

	if decision.Degraded() {
		reason := decision.DegradeReason
		if reason == "" {
			reason = "模型不可用"
		}
		lines = append(lines, "[yellow]⚠ 意图判定已降级为关键词规则（"+reason+
			"）——结果可能不准，可用 --project / --template 明确指定[/yellow]")
	}

	if decision.Intent == "other" && !hasProject {
		lines = append(lines, "[yellow]这句话看不出是部署还是排障诉求；请说清目标，或用 "+
			"`deployfix ask \"...\" --project <路径>` 直接指定项目。[/yellow]")
		entry.Lines = lines
		entry.Stop = true
		return entry
	}

	location := ""
	if project == "" && decision.Location != nil {
		location = *decision.Location
	} else {
		location = project
	}
	if location != "" && project == "" && (looksLike == nil || !looksLike(location)) {
		lines = append(lines, "[dim]「"+location+"」不是有效项目路径，按新建部署工程处理[/dim]")
		location = ""
	}
	if location == "" {
		location = scaffolded
		if location == "" {
			location = prompted
		}
		if location == "" {
			entry.Lines = lines
			entry.Stop = true
			return entry
		}
	}

	switch decision.Intent {
	case "deploy":
		entry.Branch, entry.Mission = "deploy", "bringup"
	case "preflight":
		entry.Branch, entry.Mission = "preflight", ""
	default:
		entry.Branch, entry.Mission = "debug", ""
	}
	entry.Location = location
	if entry.Branch == "debug" && decision.Note != "" {
		// `_run_diagnose(...)` 之后那一行（顺序是契约：注释在会话之后才打）。
		lines = append(lines, "[dim]用户诉求注释："+pySliceHeadRunes(decision.Note, 200)+"[/dim]")
	}
	entry.Lines = lines
	return entry
}

func pySliceHeadRunes(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ── 注入面：会话装配要碰的四样机器 + 两个"调用方决定"的输入 ─────────────────────

type SessionDeps struct {
	UUID     func() string
	MkdirAll func(path string) error
	// OpenStore 打开会话库（`SessionStore(cfg.APP_DIR / "sessions.db")`）。
	OpenStore func(path string) (SessionStore, error)
	// WriteBGPIDs 收尾落后台进程清单（`gc.write_bg_pids`；生产接 `gc.WriteBGPIDs`）。
	WriteBGPIDs func(sessionDir string, pids []int)
	// PruneSessions 收尾回收过期会话（`gc.prune_sessions`；生产接 `gc.PruneSessions`）。
	PruneSessions func(db gc.SessionLister, sessionsDir string,
		keep int, maxAgeDays int, now time.Time) []string
	// Stat 只读探测（`Path.exists()`；`replay` 那一条"轨迹不存在"用它）。
	Stat    func(path string) (bool, bool)
	GateEnv func(string) string
}

func SessionInjectionPointCount() int { return 7 }

func (d SessionDeps) Require() SessionDeps {
	missing := make([]string, 0, SessionInjectionPointCount())
	if d.UUID == nil {
		missing = append(missing, "UUID")
	}
	if d.MkdirAll == nil {
		missing = append(missing, "MkdirAll")
	}
	if d.OpenStore == nil {
		missing = append(missing, "OpenStore")
	}
	if d.WriteBGPIDs == nil {
		missing = append(missing, "WriteBGPIDs")
	}
	if d.PruneSessions == nil {
		missing = append(missing, "PruneSessions")
	}
	if d.Stat == nil {
		missing = append(missing, "Stat")
	}
	if d.GateEnv == nil {
		missing = append(missing, "GateEnv")
	}
	if len(missing) > 0 {
		panic("agent: SessionDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 UUID 会话 id 不可复现、缺 MkdirAll 会话目录不存在⇒轨迹写不进去、" +
			"缺 OpenStore 续诊读不到上一会话、缺 WriteBGPIDs 后台进程无人回收、" +
			"缺 PruneSessions 会话目录无限膨胀、缺 Stat 回放判定失效、" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// SessionOptions 是会话装配里"由调用方决定"的部分。
type SessionOptions struct {
	GateEnv func(string) string
}

func SessionSystem(opts SessionOptions) SessionDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	deps := SessionDeps{
		UUID: randomHex,
		MkdirAll: func(path string) error {
			if GateClosedWrite(getenv) {
				return ErrWriteGateClosed
			}
			addSentinel(&writeCalls)
			return os.MkdirAll(path, 0o755)
		},
		OpenStore: func(path string) (SessionStore, error) {
			return store.Open(path)
		},
		WriteBGPIDs:   gc.WriteBGPIDs,
		PruneSessions: gc.PruneSessions,
		Stat: func(path string) (bool, bool) {
			info, err := os.Stat(path)
			if err != nil {
				return false, false
			}
			return true, info.IsDir()
		},
		GateEnv: getenv,
	}
	return deps.Require()
}

// ── 装配：起会话 / 续诊 / 收尾 ────────────────────────────────────────────────

// SessionBoot 是一次会话装配的结果（接线方拿它去起 `LiveSession` + `RunSession`）。
type SessionBoot struct {
	// Home 数据目录（`cfg.APP_DIR`）：目录布局与回收都以它为根。
	Home string
	// ID 新会话 id（`s{10 hex}`）。
	ID string
	// Dir 新会话目录（已 `mkdir -p`；写面挂闸门）。
	Dir string
	// DBPath 会话库路径。
	DBPath string
	// Resumed 这一条是不是续诊。
	Resumed  bool
	ResumeOf *pyjson.Object
}

func StartSession(deps SessionDeps, home string, resumeID string) (SessionBoot, error) {
	boot := SessionBoot{Home: home, DBPath: SessionDBOf(home)}
	if resumeID != "" {
		handle, err := deps.OpenStore(boot.DBPath)
		if err != nil {
			return SessionBoot{}, err
		}
		record, err := LoadSession(handle, resumeID)
		closeErr := handle.Close()
		if err != nil {
			return SessionBoot{}, err
		}
		if closeErr != nil {
			return SessionBoot{}, closeErr
		}
		boot.Resumed = true
		boot.ResumeOf = record
	}
	boot.ID = NewSessionID(deps.UUID())
	boot.Dir = SessionDirOf(home, boot.ID)
	if err := deps.MkdirAll(boot.Dir); err != nil {
		return SessionBoot{}, err
	}
	return boot, nil
}

func FinalizeSession(deps SessionDeps, boot SessionBoot, pids []int,
	lister gc.SessionLister, now time.Time) []string {
	deps.WriteBGPIDs(boot.Dir, pids)
	if lister == nil {
		return nil
	}
	return deps.PruneSessions(lister, SessionsDirOf(boot.Home), PruneKeep, PruneMaxAgeDays, now)
}

func TranscriptPath(sessionDir string) string {
	return hostpath.Concat(sessionDir, "transcript.jsonl")
}

// TranscriptMissing 是 `replay` 命令体进门那一句
// `if not (session_dir / "transcript.jsonl").exists():` 的判定。
func TranscriptMissing(deps SessionDeps, sessionDir string) bool {
	exists, isDir := deps.Stat(TranscriptPath(sessionDir))
	return !exists || isDir
}

// MissingTranscriptLine 是 `console.print(f"[red]会话轨迹不存在: {session_id}[/red]")`。
func MissingTranscriptLine(sessionID string) string {
	return "[red]会话轨迹不存在: " + sessionID + "[/red]"
}

func SessionSmoke() error {
	deps := SessionSystem(SessionOptions{GateEnv: func(string) string { return "" }})
	if count := SessionInjectionPointCount(); count != 7 {
		return errors.New("agent: 会话注入点个数变了（单测/验收的表要同步）")
	}
	_ = deps.Require()
	return nil
}
