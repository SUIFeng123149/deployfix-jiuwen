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

// RunResult 对应 `subprocess.CompletedProcess` 的那三个字段。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

type RunFunc func(argv []string, timeoutSeconds int) (*RunResult, error)

type SnapshotFS interface {
	Mkdir(path string, parents bool, existOK bool) error
	Exists(path string) bool
	IsFile(path string) bool
	ReadText(path string) (string, error)
	AppendText(path string, text string) error
	Copy2(src string, dst string) error
	Unlink(path string) error
}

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

type SnapshotEntry struct {
	Kind       string
	Path       string
	BackupPath string
	Payload    *pyjson.Object
	TS         string
}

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

type SnapshotManager struct {
	SessionDir  string
	ProjectRoot string
	BackupDir   string
	StateFile   string
	deps        SnapshotDeps
}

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

func (m *SnapshotManager) Deps() SnapshotDeps { return m.deps }

func hostJoin(base string, name string) string {
	separator := string(osPathSeparator)
	trimmed := strings.TrimRight(base, `/\`)
	if trimmed == "" {
		trimmed = separator
	}
	return hostPathStr(trimmed + separator + name)
}

func (m *SnapshotManager) Append(entry *SnapshotEntry) error {
	text, err := pyjson.Serialize(entry.ToDict())
	if err != nil {
		return err
	}
	return m.deps.FS.AppendText(m.StateFile, text+"\n")
}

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

func hostPathIsRelativeTo(path string, root string) bool {
	return hostpath.IsRelativeTo(path, root)
}

func hostPathRelativeTo(path string, root string) string {
	return hostpath.RelativeTo(path, root)
}

func hostPathEqual(left string, right string) bool { return hostpath.Equal(left, right) }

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

type RollbackAction struct {
	Path string
	Kind RollbackActionKind
	// Backup 只在 restore 时有意义（从哪个备份恢复）；delete 时为空。
	Backup string
}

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

func RelativeTo(path string, root string) string { return hostPathRelativeTo(path, root) }

func objStr(obj *pyjson.Object, key string) string {
	value, ok := obj.Get(key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

func FormatISOUTC(now time.Time) string {
	utc := now.UTC()
	if utc.Nanosecond()/1000 == 0 {
		return utc.Format("2006-01-02T15:04:05") + "+00:00"
	}
	return utc.Format("2006-01-02T15:04:05.000000") + "+00:00"
}
