package sandbox

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 快照与回滚（设计文档 §5.3）：写操作前的审计快照。
//
// M2 版本：patch 前把原始文件备份到会话目录 `backup/`；T2/T3 命令前记录 git HEAD /
// 工作区状态摘要；`RollbackFiles()` 提供文件级恢复（git 整体回滚在 M4 完善）。
//
// # 注入面（**写入面也进注入清单**）
//
// 这一层是**唯一会真写盘的迁移件**，所以两个原语都显式注入并被金标记录：
//
//	SnapshotDeps.FS   读写这台机器的文件（`mkdir` / `exists` / `is_file` / `read_text` /
//	                  `open("a")` / `shutil.copy2` / `unlink`）
//	SnapshotDeps.Run  `git -C <root> rev-parse HEAD` 与 `git status --porcelain`（子进程）
//	SnapshotDeps.Now  `datetime.now(timezone.utc).isoformat()`（进 `SnapshotEntry.ts`）
//
// 生产装配 `System()` 的 `Run` **自己挂** `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（默认关着）；
// 关着时 `git_head` / `git_status` 如实为空（参考实现在"不是 git 仓库"时同形），
// 而**文件备份/回滚照常工作**（它们不碰子进程，是功能本身）。

// RunResult 对应 `subprocess.CompletedProcess` 的那三个字段。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunFunc 是 `subprocess.run([...], capture_output=True, timeout=15, check=False)` 的注入点。
//
// `err` 非 nil = 那次调用**没成**（超时 / 起不来）—— 参考实现把这两种折成 `pass`
// （`except (OSError, subprocess.TimeoutExpired)`）。
type RunFunc func(argv []string, timeoutSeconds int) (*RunResult, error)

// SnapshotFS 是快照层的文件原语（**读写两面都在这里**：这一层的职责就是写备份）。
//
// `Mkdir` 的 `parents` / `existOK` 是 `Path.mkdir(..., parents=True, exist_ok=True)` 的调用约定；
// `AppendText` 是 `state_file.open("a", encoding="utf-8")` + `write(json.dumps(entry) + "\n")`；
// `Copy2` 是 `shutil.copy2`。
type SnapshotFS interface {
	Mkdir(path string, parents bool, existOK bool) error
	Exists(path string) bool
	IsFile(path string) bool
	ReadText(path string) (string, error)
	AppendText(path string, text string) error
	Copy2(src string, dst string) error
	Unlink(path string) error
}

// SnapshotDeps 快照层的注入点（**逐个点名**，`Require()` 缺哪个 panic 哪个）。
type SnapshotDeps struct {
	FS  SnapshotFS
	Run RunFunc
	Now func() string
}

// Require 逐个点名缺的注入点。
func (d SnapshotDeps) Require() {
	missing := []string{}
	if d.FS == nil {
		missing = append(missing, "FS")
	}
	if d.Run == nil {
		missing = append(missing, "Run")
	}
	if d.Now == nil {
		missing = append(missing, "Now")
	}
	if len(missing) > 0 {
		panic("sandbox: SnapshotDeps 缺少注入点 " + strings.Join(missing, "、") +
			"（缺 FS 会静默不备份、缺 Run 会静默没 git 事实、缺 Now 会把真时钟冻进快照文件）")
	}
}

// SnapshotEntry 复刻 `snapshot.SnapshotEntry`（dataclass 字段序 = `_append` 写出的键序）。
type SnapshotEntry struct {
	Kind       string
	Path       string
	BackupPath string
	Payload    *pyjson.Object
	TS         string
}

// ToDict 把条目折成**保序对象**（`entry.__dict__` 的键序：kind / path / backup_path /
// payload / ts）—— 它会被 `json.dumps(..., ensure_ascii=False)` 写进 `snapshots.jsonl`。
func (e *SnapshotEntry) ToDict() *pyjson.Object {
	payload := e.Payload
	if payload == nil {
		payload = pyjson.NewObjectFrom()
	}
	return pyjson.NewObjectFrom(
		pyjson.F("kind", e.Kind),
		pyjson.F("path", e.Path),
		pyjson.F("backup_path", e.BackupPath),
		pyjson.F("payload", payload),
		pyjson.F("ts", e.TS),
	)
}

// SnapshotManager 复刻 `snapshot.SnapshotManager`（会话目录 + 项目根的审计快照）。
type SnapshotManager struct {
	SessionDir  string
	ProjectRoot string
	BackupDir   string
	StateFile   string
	deps        SnapshotDeps
}

// NewSnapshotManager 复刻 `SnapshotManager.__init__`：算三个落点并**建出 backup 目录**
// （`mkdir(parents=True, exist_ok=True)` —— 这一步会真写盘，是功能本身）。
func NewSnapshotManager(deps SnapshotDeps, sessionDir string, projectRoot string) (*SnapshotManager, error) {
	deps.Require()
	manager := &SnapshotManager{
		SessionDir:  hostPathStr(sessionDir),
		ProjectRoot: hostPathStr(projectRoot),
		deps:        deps,
	}
	manager.BackupDir = hostJoin(manager.SessionDir, "backup")
	manager.StateFile = hostJoin(manager.SessionDir, "snapshots.jsonl")
	if err := deps.FS.Mkdir(manager.BackupDir, true, true); err != nil {
		return nil, err
	}
	return manager, nil
}

// Deps 暴露注入点（验收程序要单独换原语时用）。
func (m *SnapshotManager) Deps() SnapshotDeps { return m.deps }

// hostJoin 复刻 `PurePath(base) / name` 的词法拼接（宿主分隔符）。
func hostJoin(base string, name string) string {
	separator := string(osPathSeparator)
	trimmed := strings.TrimRight(base, `/\`)
	if trimmed == "" {
		trimmed = separator
	}
	return hostPathStr(trimmed + separator + name)
}

// Append 复刻 `_append(entry)`：`json.dumps(entry.__dict__, ensure_ascii=False) + "\n"` 追加。
func (m *SnapshotManager) Append(entry *SnapshotEntry) error {
	text, err := pyjson.Serialize(entry.ToDict())
	if err != nil {
		return err
	}
	return m.deps.FS.AppendText(m.StateFile, text+"\n")
}

// BackupFile 复刻 `backup_file(path)`：写入前备份文件；文件不存在时记录占位（用于新文件创建）。
//
// 两处照抄：① 相对路径取不到时回落 `path.name`（不在项目树里的文件）；② 备份名是
// `<sha1(rel)[:8]>-<name>`。
func (m *SnapshotManager) BackupFile(path string) (*SnapshotEntry, error) {
	normalized := hostPathStr(path)
	relative := hostPathName(normalized)
	if hostPathIsRelativeTo(normalized, m.ProjectRoot) {
		relative = hostPathRelativeTo(normalized, m.ProjectRoot)
	}
	digest := sha1.Sum([]byte(relative))
	prefix := hex.EncodeToString(digest[:])[:8]
	backupPath := hostJoin(m.BackupDir, prefix+"-"+hostPathName(normalized))
	if m.deps.FS.Exists(normalized) {
		if err := m.deps.FS.Copy2(normalized, backupPath); err != nil {
			return nil, err
		}
	}
	entry := &SnapshotEntry{Kind: "patch_backup", Path: normalized,
		BackupPath: backupPath, TS: m.deps.Now()}
	if err := m.Append(entry); err != nil {
		return nil, err
	}
	return entry, nil
}

// hostPathIsRelativeTo 复刻 `Path(p).is_relative_to(root)`（**纯词法**，不碰文件系统）。
func hostPathIsRelativeTo(path string, root string) bool {
	return hostpath.IsRelativeTo(path, root)
}

// hostPathRelativeTo 复刻 `Path(p).relative_to(root)`。
func hostPathRelativeTo(path string, root string) string {
	return hostpath.RelativeTo(path, root)
}

// hostPathEqual 复刻 `PurePath.__eq__`（Windows 上大小写不敏感）。
func hostPathEqual(left string, right string) bool { return hostpath.Equal(left, right) }

// RecordExecPre 复刻 `record_exec_pre(argv)`：执行写命令前记录 git/docker 状态摘要（回滚依据）。
//
// 两条 `git` 命令的 argv 与 `timeout=15` 逐字照抄；**异常只吞那两种**（超时 / 起不来），
// 且第二次调用抛异常时**第一次的结果已经写进 payload**（照抄 Python 的 try 边界）。
func (m *SnapshotManager) RecordExecPre(argv []string) *SnapshotEntry {
	payload := pyjson.NewObjectFrom(pyjson.F("argv", pyjson.AsList(argv)))
	head, err := m.deps.Run([]string{"git", "-C", m.ProjectRoot, "rev-parse", "HEAD"}, 15)
	if err == nil {
		if head != nil && head.Code == 0 {
			payload.Set("git_head", strings.TrimSpace(head.Stdout))
		} else {
			payload.Set("git_head", nil)
		}
		status, statusErr := m.deps.Run(
			[]string{"git", "-C", m.ProjectRoot, "status", "--porcelain"}, 15)
		if statusErr == nil {
			if status != nil && status.Code == 0 {
				payload.Set("git_status", pytext.TruncateRunes(strings.TrimSpace(status.Stdout), 4000))
			} else {
				payload.Set("git_status", nil)
			}
		}
	}
	entry := &SnapshotEntry{Kind: "exec_pre", Payload: payload, TS: m.deps.Now()}
	_ = m.Append(entry)
	return entry
}

// Entries 复刻 `entries()`：读 `snapshots.jsonl` 的每一行 → `SnapshotEntry`。
//
// 状态文件不存在 → 空表（参考实现 `if not self.state_file.exists(): return []`）。
// **登记在案**：某一行不是合法 JSON / 缺字段时参考实现直接抛（`SnapshotEntry(**…)`），
// Go 侧回 error（调用方如实处理，不静默跳过）。
func (m *SnapshotManager) Entries() ([]*SnapshotEntry, error) {
	if !m.deps.FS.Exists(m.StateFile) {
		return []*SnapshotEntry{}, nil
	}
	text, err := m.deps.FS.ReadText(m.StateFile)
	if err != nil {
		return nil, err
	}
	out := []*SnapshotEntry{}
	for _, line := range pytext.SplitLines(text) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parsed, err := pyjson.DecodeObject([]byte(line))
		if err != nil {
			return nil, fmt.Errorf("snapshots.jsonl 里有读不出来的行：%w", err)
		}
		entry := &SnapshotEntry{
			Kind:       objStr(parsed, "kind"),
			Path:       objStr(parsed, "path"),
			BackupPath: objStr(parsed, "backup_path"),
			TS:         objStr(parsed, "ts"),
		}
		if payload, ok := parsed.Get("payload"); ok {
			if table, isTable := payload.(*pyjson.Object); isTable {
				entry.Payload = table
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

// RollbackActionKind 是回滚计划里一条文件动作的方向。
type RollbackActionKind string

const (
	// RollbackRestore 用备份把文件还原成会话开始前的样子。
	RollbackRestore RollbackActionKind = "restore"
	// RollbackDelete 删除"会话期间新建"的文件（没有备份可还原）。
	RollbackDelete RollbackActionKind = "delete"
)

// RollbackAction 是回滚计划里的一条文件动作（**只描述，不执行**）。
type RollbackAction struct {
	Path string
	Kind RollbackActionKind
	// Backup 只在 restore 时有意义（从哪个备份恢复）；delete 时为空。
	Backup string
}

// RollbackPlan 回答「如果现在回滚，会动哪些文件」—— **只读**：不建目录、不拷贝、不删除。
//
// 与 `RollbackFiles` 用**同一条判据**（`rollbackActionFor`），所以"预览会做什么"与
// "真做时会做什么"不会漂：判据只有一份，两边各自遍历自己的顺序（都是逆序）。
// 阅读顺序仍然是"后改的先还原"，与快照顺序相反 —— 用户看到的第一条就是最后那次修改。
func (m *SnapshotManager) RollbackPlan() ([]RollbackAction, error) {
	entries, err := m.Entries()
	if err != nil {
		return nil, err
	}
	out := []RollbackAction{}
	for index := len(entries) - 1; index >= 0; index-- {
		if action, ok := m.rollbackActionFor(entries[index]); ok {
			out = append(out, action)
		}
	}
	return out, nil
}

// rollbackActionFor 是"这一条快照会做什么"的**唯一判据**（`RollbackPlan` / `RollbackFiles` 共用）。
//
//   - 有备份 ⇒ 还原目标文件；
//   - 没备份（= 会话期间新建的文件）且目标还存在 ⇒ 删除；
//   - 没备份且目标已不在 ⇒ 什么都不做（早就被删了，不必记账）。
func (m *SnapshotManager) rollbackActionFor(entry *SnapshotEntry) (RollbackAction, bool) {
	if entry.Kind != "patch_backup" {
		return RollbackAction{}, false
	}
	if m.deps.FS.Exists(entry.BackupPath) {
		return RollbackAction{Path: entry.Path, Kind: RollbackRestore, Backup: entry.BackupPath}, true
	}
	if m.deps.FS.Exists(entry.Path) && m.deps.FS.IsFile(entry.Path) {
		return RollbackAction{Path: entry.Path, Kind: RollbackDelete}, true
	}
	return RollbackAction{}, false
}

// RollbackFiles 复刻 `rollback_files()`：按快照顺序**逆序**恢复被 patch 备份过的文件。
//
// 返回恢复清单（恢复的文件路径；新建文件那条是 `删除新建文件 <path>`）。
//
// 注意：判据在 `rollbackActionFor`（与 `RollbackPlan` 共用），但**存在性是在执行时逐个判的**
// —— 与参考实现同序，别改成"先算全表再执行"（那样同一路径出现两条快照时结果会变）。
func (m *SnapshotManager) RollbackFiles() ([]string, error) {
	entries, err := m.Entries()
	if err != nil {
		return nil, err
	}
	restored := []string{}
	for index := len(entries) - 1; index >= 0; index-- {
		action, ok := m.rollbackActionFor(entries[index])
		if !ok {
			continue
		}
		switch action.Kind {
		case RollbackRestore:
			if err := m.deps.FS.Mkdir(hostPathParent(action.Path), true, true); err != nil {
				return nil, err
			}
			if err := m.deps.FS.Copy2(action.Backup, action.Path); err != nil {
				return nil, err
			}
			restored = append(restored, action.Path)
		case RollbackDelete:
			if err := m.deps.FS.Unlink(action.Path); err != nil {
				return nil, err
			}
			restored = append(restored, "删除新建文件 "+action.Path)
		}
	}
	return restored, nil
}

// RelativeTo 是 `hostPathRelativeTo` 的导出入口（验收/别的包要对同一份口径做断言）。
func RelativeTo(path string, root string) string { return hostPathRelativeTo(path, root) }

func objStr(obj *pyjson.Object, key string) string {
	value, ok := obj.Get(key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// FormatISOUTC 复刻 `datetime.now(timezone.utc).isoformat()`（**微秒为 0 时不带小数部分**）。
func FormatISOUTC(now time.Time) string {
	utc := now.UTC()
	if utc.Nanosecond()/1000 == 0 {
		return utc.Format("2006-01-02T15:04:05") + "+00:00"
	}
	return utc.Format("2006-01-02T15:04:05.000000") + "+00:00"
}
