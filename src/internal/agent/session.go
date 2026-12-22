package agent

// ── F1：CLI 侧「起会话 / 续诊」的装配面（`diagnose` / `up` / `ask` / `resume`）──────
//
// 参考实现（逐行对位，行号是 `src/deployfix/cli/main.py` @ v0.56.55）：
//
//	| 参考实现 | 干什么 | 本文件的对位 |
//	|---|---|---|
//	| `_run_diagnose:878` | `session_id = f"s{uuid.uuid4().hex[:10]}"` | `NewSessionID(uuidHex)` |
//	| `:879` | `session_dir = cfg.APP_DIR / "sessions" / session_id` | `SessionsDirOf` / `SessionDirOf` |
//	| `:880` | `session_dir.mkdir(parents=True, exist_ok=True)` | `StartSession`（写面**挂既有写闸门**） |
//	| `:881` | `store = SessionStore(cfg.APP_DIR / "sessions.db")` | `SessionDBOf` + `SessionDeps.OpenStore` |
//	| `:948-954` | `finally:` `write_bg_pids(...)` + `prune_sessions(...)` | `FinalizeSession` |
//	| `:814-818` | `resume` 读记录 / 打「会话不存在」/ 打「续诊自 …」 | `LoadSession` / `MissingSessionLine` / `ResumeLine` |
//	| `:768-790` | `ask` 进门那几行（意图判定 / 降级 / other / 非法路径） | `AskEntryLines` |
//
// **为什么不在这条链上另造一份**（用户的硬要求：Web 侧怎么起会话，CLI 侧就怎么起）：
//
//   - **会话本体**（`LiveSession` + `RunSession`）在 `internal/web`（batch 9 的 W7/W8），
//     CLI 侧照抄那次装配（`web.NewWorkers(home)` 起表、`Workers.NewSessionID` /
//     `Workers.SessionDir` / `Workers.DBPath` 三个访问器**与这里的三个函数必须逐字节同形**
//     —— 对账在真机验收 `acceptance/58` ③ 里现算：`agent.SessionDirOf(home,id) ==
//     web.NewWorkers(home).SessionDir(id)`）；
//   - **审计落库**在 `internal/store`（`Get` / `Commands` / `Patches`，本层只做接口收窄，不重写 SQL）；
//   - **收尾回收**在 `internal/gc`（`WriteBGPIDs` / `PruneSessions`，本层只把它们接进注入面）。
//
// 本文件**一个字节的 SQL、一个字节的 JSON 落盘都没有**：那两件事各有唯一的家。
//
// ── 闸门账（**先数原语、再定闸门数**：§10.4 第 176 / 193 条）────────────────────
//
// 本层碰机器的原语只有四条，逐条表态：
//
//	| 原语 | 危险吗 | 处置 |
//	|---|---|---|
//	| 建会话目录（`mkdir -p`） | **写盘** | **复用**本包既有的 `EnvAllowWrite`（`DEPLOYFIX_AGENT_ALLOW_WRITE`）—— 它本来就是"写会话目录"那道闸门，另造一个同名不同义的只会让用户开了一道漏另一道 |
//	| 打开会话库（sqlite） | 读 + 写 | 不新增：库的写面由 `internal/store` 自己的语义决定（`SessionStore` 在参考实现里也是无闸门的） |
//	| 写 `bg_pids.json` | 写盘（收尾回收要用） | 不新增：它是**回收自己刚起的后端进程**所必需的记账，闸门放在"起进程"那一侧（`EnvAllowSubprocess`），不在记账这一侧 |
//	| `stat`（transcript 是否存在） | 只读 | 不新增（给只读代码加闸门只会让"闸门"这个词贬值，第 105 条） |
//
// ⇒ **本层新增闸门 0 道**（与 `internal/ui` 的判据同一条口径：没有新原语就没有新闸门）。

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

// ── 会话 id 与目录布局（**纯函数**，逐条进金标域 `session`）────────────────────

const (
	// SessionIDPrefix 是会话 id 的前缀（`f"s{uuid…}"` 的那个 `s`）。
	SessionIDPrefix = "s"
	// SessionIDHexLen 是 `uuid.uuid4().hex[:10]` 里那个 `10`。
	SessionIDHexLen = 10
	// SessionsDirName 是会话目录的目录名（`cfg.APP_DIR / "sessions"`）。
	SessionsDirName = "sessions"
	// SessionDBName 是会话库的文件名（`cfg.APP_DIR / "sessions.db"`）。
	SessionDBName = "sessions.db"
	// PruneKeep / PruneMaxAgeDays 是 `gc.prune_sessions` 的两个默认值
	// （参考实现 `gc.py:81`：`keep: int = 20, max_age_days: int = 14`）。
	PruneKeep       = 20
	PruneMaxAgeDays = 14
)

// NewSessionID 复刻 `f"s{uuid.uuid4().hex[:10]}"`（`main.py:878`）。
//
// `uuid4().hex` 永远是 32 个小写十六进制字符，`[:10]` 是**按码点**取前十个（Python 的
// 切片语义）—— 短于十个字符时 Python 原样返回，这里照抄（**不补零、不报错**：
// 那是"随机源坏了"，由 `Deps.UUID` 的生产实现（`randomHex`）在那一侧响亮 panic）。
func NewSessionID(uuidHex string) string {
	runes := []rune(uuidHex)
	if len(runes) > SessionIDHexLen {
		runes = runes[:SessionIDHexLen]
	}
	return SessionIDPrefix + string(runes)
}

// SessionsDirOf 是 `<home>/sessions`（`cfg.APP_DIR / "sessions"`）。
func SessionsDirOf(home string) string { return hostpath.Concat(home, SessionsDirName) }

// SessionDirOf 是单条会话的目录（`cfg.APP_DIR / "sessions" / session_id`）。
//
// **用 `hostpath.Concat`（pathlib 的 `/` 纯拼接语义）而不是 `filepath.Join`**：
// 后者会顺手 Clean（吃掉 `..`、吞掉多余分隔符），与参考实现分叉（§10.4 第 109 条）。
func SessionDirOf(home string, sessionID string) string {
	return hostpath.Concat(SessionsDirOf(home), sessionID)
}

// SessionDBOf 是会话库路径（`cfg.APP_DIR / "sessions.db"`）。
func SessionDBOf(home string) string { return hostpath.Concat(home, SessionDBName) }

// SessionConstants 把这一层会被用户/调用方看见的口径常量折成保序对象
// （金标域 `session` 的 `constants` 用例逐项对账；缺一项就是一个漂移入口）。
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

// ── 续诊的加载口径（`resume`：`main.py:807-819`）───────────────────────────────

// ErrSessionMissing 对应 `resume` / `report` / `rollback` 那条「会话不存在」分支
// （参考实现在那里 `console.print("[red]…")` 之后 `raise typer.Exit(code=1)`）。
var ErrSessionMissing = errors.New("会话不存在")

// SessionStore 是会话库在这一层的**全部**要求（读面三项 + 收尾 `Close`）。
//
// `*store.Store` 天然满足它；金标/单测给假件即可（不必起 sqlite）。
// **不在这里写 SQL**：真相那一份在 `internal/store`（P3 第十四块）。
type SessionStore interface {
	// Get 读一条会话（不存在 → `(nil, nil)`，与 `internal/store` 同口径）。
	Get(sessionID string) (*pyjson.Object, error)
	// Commands 命令审计（`deployfix report` 的表格用它）。
	Commands(sessionID string) ([]*pyjson.Object, error)
	// Patches 补丁审计。
	Patches(sessionID string) ([]*pyjson.Object, error)
	// Close 释放连接。
	Close() error
}

// LoadSession 复刻 `rec = store.get(session_id)` 之后那一句 `if not rec:`：
// **读不到 = 「会话不存在」**（不是空对象、不是零值记录）。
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

// ResumeLine 是 `console.print(f"[dim]续诊自 {session_id}（{rec['state']}）—— 项目: {rec['project_root']}[/dim]")`。
//
// ⚠ **两个键是硬取的**（参考实现写的是 `rec['state']` / `rec['project_root']`，不是 `.get`）
// ⇒ 缺键在 Python 里抛 `KeyError`。Go 侧**如实回 error**，不静默打 `None`
// （静默 = "用户看到一条像模像样的续诊行"，而参考实现是崩在那儿）。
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

// errMissingKey 复刻参考实现在硬取键失败时抛的 `KeyError` 那一档（金标掩码成 `<EXC>`）。
func errMissingKey(key string) error {
	return errors.New("agent: 会话记录缺键 " + key + "（参考实现在这里抛 KeyError）")
}

// ── `ask` 进门那几行（`main.py:768-790`）──────────────────────────────────────

// AskEntry 是 `ask` 命令体进门那一段的判定结果。
//
// **只包含"判定 + 要打印哪些行"**：真正跑会话（`_run_diagnose`）由接线层照
// `Branch` / `Mission` 去调 —— 那是 CLI 层的装配，不是这一层的判据。
//
// `Stop = true` 的两条路（`other` 且没给项目 / 两条交互流都没结果）**不设**
// `Branch` / `Mission` / `Location`（参考实现是在任何分支被选中**之前**就退出了）。
type AskEntry struct {
	// Lines 要按顺序打印的 markup 原文（`AskEntryLines` 的返回值**逐字**来自参考实现）。
	Lines []string
	// Stop 参考实现在这里 `raise typer.Exit(code=1)`（"other 且没给项目"）。
	Stop bool
	// Location 归一后的项目定位（"" = 没有；`--project` 那一路由 `hasProject` 表达）。
	Location string
	// Branch `deploy` | `preflight` | `debug`（参考实现的三个分支）。
	Branch string
	// Mission 交给会话层的那一格（`deploy` → `"bringup"`；`debug` → `""`）。
	Mission string
}

// AskEntryLines 复刻 `ask` 进门那一段（`main.py:768-802`）的**全部可见行为**：
//
//  1. `意图判定：{label}（{confidence}）` + 有项目时的 `｜项目：{location}`；
//  2. 降级必须可见（`⚠ 意图判定已降级为关键词规则（{reason or '模型不可用'}）…`）；
//  3. `intent == "other"` 且没给项目 ⇒ 打一行黄的、`Exit(1)`（**在定位之前**）；
//  4. 定位优先级 `--project` > 自然语言提取（`hasProject` = `project is not None`）；
//  5. 有 location、没给 `--project`、且 `looks_like_project` 为假 ⇒ 打一行 dim、
//     把 location 折成"没有"（走新建部署工程那条路）。
//
// `project` 是 `--project` 的取值（`""` = 没给）—— 参考实现的
// `_resolve_location(decision.location, project)` 就是 `project or decision.location`。
//
// `scaffolded` / `prompted` 是两条**交互流**（`_scaffold_flow` / `_prompt_project_path`）
// 的返回值：它们在参考实现里是"问用户"，在这一层是**调用方给的输入**
// （本层不问任何问题 —— 那会让单测与金标变成交互式的）。两者都是 `""` 表示"没拿到"，
// 此时照参考实现 `Exit(1)`（`Stop = true`）。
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
		// 没给 `--project`、也没提取到有效路径 ⇒ 参考实现进"新建部署工程"两条流。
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

// pySliceHeadRunes 是 Python 的 `text[:limit]`（**按码点**）。
func pySliceHeadRunes(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ── 注入面：会话装配要碰的四样机器 + 两个"调用方决定"的输入 ─────────────────────

// SessionDeps 是 CLI 侧会话装配的注入面（**7 个注入点**）。
//
// 与 `Deps`（Agent 主循环 19 个）分开的理由：这是**会话生命周期**那一层，
// 它比主循环更早发生、也更晚结束（主循环看不见 `mkdir` 与 `prune_sessions`）。
type SessionDeps struct {
	// UUID `uuid.uuid4().hex`（会话 id 的随机源；金标用假件让它可复现）。
	UUID func() string
	// MkdirAll 建会话目录（`session_dir.mkdir(parents=True, exist_ok=True)`）——
	// **写盘原语**，生产实现挂本包既有的写闸门 `EnvAllowWrite` + 落痕哨兵。
	MkdirAll func(path string) error
	// OpenStore 打开会话库（`SessionStore(cfg.APP_DIR / "sessions.db")`）。
	OpenStore func(path string) (SessionStore, error)
	// WriteBGPIDs 收尾落后台进程清单（`gc.write_bg_pids`；生产接 `gc.WriteBGPIDs`）。
	WriteBGPIDs func(sessionDir string, pids []int)
	// PruneSessions 收尾回收过期会话（`gc.prune_sessions`；生产接 `gc.PruneSessions`）。
	PruneSessions func(db gc.SessionLister, sessionsDir string,
		keep int, maxAgeDays int, now time.Time) []string
	// Stat 只读探测（`Path.exists()`；`replay` 那一条"轨迹不存在"用它）。
	Stat func(path string) (bool, bool)
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// SessionInjectionPointCount 是 `SessionDeps` 的注入点个数
// （装配守卫与真机验收 `acceptance/58` 都拿它逐项对账；改一个要同步改三处）。
func SessionInjectionPointCount() int { return 7 }

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**（不许装箱进 `any` 再判空，§10.4 第 69 条）。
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
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以只跑闸门关着的那条路。
	GateEnv func(string) string
}

// SessionSystem 是**生产用**的 `SessionDeps`（7 个注入点全部接上真实现）。
//
// **一新增闸门都没有**：`MkdirAll` 复用本包既有的 `EnvAllowWrite`
// （它就是"写会话目录"那道闸门，见文件头的闸门账）。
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
	Resumed bool
	// ResumeOf 上一会话记录（非续诊 = nil）—— 接线方把它交给
	// `web.NewLiveSession(..., resumeOf, ...)`，续诊种子文本由**那一层**算
	// （`web/run.go::resumeInfo`，与参考实现 `main.py:918` 同一条路），本层**不重造**。
	ResumeOf *pyjson.Object
}

// StartSession 复刻 `_run_diagnose:878-881` 的会话装配：
//
//	session_id = f"s{uuid.uuid4().hex[:10]}"
//	session_dir = cfg.APP_DIR / "sessions" / session_id
//	session_dir.mkdir(parents=True, exist_ok=True)
//
// `resumeID` 非空 = 续诊：先按 `resume` 命令的口径读上一会话记录
// （读不到 → `ErrSessionMissing`，调用方据此打「会话不存在」并 `Exit(1)`），
// 再建新会话目录 —— **顺序与 CLI 的可见顺序一致**（先读旧记录，再建新目录）。
//
// 目录创建**进门第一步就查闸门**：关着时回 `ErrWriteGateClosed`（点名
// `DEPLOYFIX_AGENT_ALLOW_WRITE`），**不碰文件系统**、也**不返回**一个"目录已建"的假结论。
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

// FinalizeSession 复刻 `_run_diagnose:948-954` 的 `finally`：
//
//	write_bg_pids(session_dir, list(getattr(ctx, "bg_pids", [])))
//	prune_sessions(store, cfg.APP_DIR / "sessions")
//
// **两条都要发生**，与"这次会话成功还是失败"无关（参考实现写在 `finally` 里，
// 教训 228：每条路径都要发生的那一步不许放在分支里）⇒ 本函数没有任何分支能把
// `WriteBGPIDs` 吃掉。
//
// `lister` 为 nil（库打开失败）时**只跳过回收**，进程清单照样落盘。
func FinalizeSession(deps SessionDeps, boot SessionBoot, pids []int,
	lister gc.SessionLister, now time.Time) []string {
	deps.WriteBGPIDs(boot.Dir, pids)
	if lister == nil {
		return nil
	}
	return deps.PruneSessions(lister, SessionsDirOf(boot.Home), PruneKeep, PruneMaxAgeDays, now)
}

// TranscriptPath 是回放要读的那一条轨迹（`session_dir / "transcript.jsonl"`）。
//
// **为什么在这里而不是 `internal/ui`**：依赖方向是 `ui → agent`（`ui.RenderReport` 收
// `agent.Report`），所以"会话目录 → 轨迹路径"这一条只能住在本包；`internal/ui` 的
// `ReplayTranscript` **调这一个函数**（原来是它自己 `pytext.PosixPathJoin` 拼的 ——
// 那是 POSIX 词法，而参考实现的 `Path(session_dir) / …` 在 Windows 上是 `\`，
// 两平台会分叉）。一处拼接，`replay` 命令的存在性预检与回放本体读的是同一个文件。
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

// SessionSmoke 是装配自检：`SessionSystem(...)` 建出来的表逐项非 nil
// （装配守卫与真机验收 `acceptance/58` 都调它 —— 两处同一份清单）。
//
// 它**不碰任何机器**：`SessionSystem` 里没有任何"导入期就发生的"动作。
func SessionSmoke() error {
	deps := SessionSystem(SessionOptions{GateEnv: func(string) string { return "" }})
	if count := SessionInjectionPointCount(); count != 7 {
		return errors.New("agent: 会话注入点个数变了（单测/验收的表要同步）")
	}
	_ = deps.Require()
	return nil
}
