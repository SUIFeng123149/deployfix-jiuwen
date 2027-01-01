package web

import (
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func TestRecordProjectSnapshotPersistsMissionForResume(t *testing.T) {
	db := startedStore(t)
	session := NewLiveSession("smission001", "/proj", "bringup",
		pyjson.NewObject(), nil, fastTimeoutConfig())
	profile := &models.ProjectProfile{Root: "/proj", DeployMethod: "local", Stack: "python"}
	recordProjectSnapshot(db, session, profile)

	row, err := db.Get("smission001")
	if err != nil {
		t.Fatalf("读库失败: %v", err)
	}
	facts := factsOfRow(t, row, "facts")
	if facts == nil {
		t.Fatal("payload 缺失")
	}
	if mission := pyTextValue(mustField(t, facts, "mission")); mission != "bringup" {
		t.Fatalf("payload.facts.mission = %q, want bringup", mission)
	}
	if got := resumeMission(&Workers{}, "smission001", row); got != "bringup" {
		t.Fatalf("resumeMission = %q, want bringup", got)
	}
}
