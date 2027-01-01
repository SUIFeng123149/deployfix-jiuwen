package deployed

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/registry"
)

func TestLifecyclePersistsRealOutcome(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	rows := []*registry.Item{registry.NewItem(registry.Deployed)}
	rows[0].Set("id", "p1")
	rows[0].Set("root", root)
	rows[0].Set("last_result", "ok")
	if err := registry.Deployed.Save(home, rows, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	item := rows[0]
	saves := 0
	env := Env{Deps: Deps{Home: home, Listeners: func() []Listener { return nil }}, PersistLifecycle: true,
		SaveFn: func(got []*registry.Item) error {
			saves++
			return registry.Deployed.Save(home, got, "2026-01-02T00:00:00Z")
		}}
	out := env.persistLifecycleOutcome(item, "stop", map[string]any{"ok": true, "message": "已停止真实进程"})
	if saves != 1 || out["persisted_result"] != "stopped" {
		t.Fatalf("stop persistence failed: saves=%d out=%+v", saves, out)
	}
	loaded, _ := registry.Deployed.Load(home)
	if loaded[0].Str("last_result") != "stopped" || !strings.Contains(loaded[0].Str("last_message"), "已停止真实进程") {
		t.Fatalf("deployed.json not updated: %+v", loaded[0].Dump())
	}
	out = env.persistLifecycleOutcome(item, "start", map[string]any{"ok": true, "message": "已启动"})
	if out["persisted_result"] != "running" {
		t.Fatalf("start state=%+v", out)
	}
	out = env.persistLifecycleOutcome(item, "down", map[string]any{"ok": false, "requires_confirmation": true, "message": "等待确认"})
	if out["persisted_result"] != "unknown" {
		t.Fatalf("confirmation state=%+v", out)
	}
	out = env.persistLifecycleOutcome(item, "stop", map[string]any{"ok": false, "message": "进程停不掉"})
	if out["persisted_result"] != "failed" {
		t.Fatalf("failure state=%+v", out)
	}
}

func TestLifecycleSaveFailureIsReportedNotFaked(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	rows := []*registry.Item{registry.NewItem(registry.Deployed)}
	rows[0].Set("id", "p2")
	rows[0].Set("root", root)
	if err := registry.Deployed.Save(home, rows, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	env := Env{Deps: Deps{Home: home}, PersistLifecycle: true,
		SaveFn: func([]*registry.Item) error { return errors.New("disk read-only") }}
	out := env.persistLifecycleOutcome(rows[0], "restart", map[string]any{"ok": true, "message": "restarted"})
	if !strings.Contains(strOf(out["status_write_error"]), "disk read-only") {
		t.Fatalf("write error hidden: %+v", out)
	}
}
