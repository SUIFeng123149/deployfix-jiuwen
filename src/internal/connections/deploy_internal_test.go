package connections

import "testing"

func TestDeployDefaultsMatchReferenceDataClass(t *testing.T) {
	if got := maxReconnectsOf(DeployOptions{}); got != 2 {
		t.Errorf("`max_reconnects` 缺省必须与参考实现一致（2），拿到 %d", got)
	}
	if got := maxEventsOf(DeployOptions{}); got != 20000 {
		t.Errorf("`max_events` 缺省必须与参考实现一致（20000），拿到 %d", got)
	}
	zero := 0
	if got := maxReconnectsOf(DeployOptions{MaxReconnects: &zero}); got != 0 {
		t.Errorf("显式 `max_reconnects=0` 必须原样（= 掉线即停），拿到 %d", got)
	}
	if got := maxEventsOf(DeployOptions{MaxEvents: &zero}); got != 0 {
		t.Errorf("显式 `max_events=0` 必须原样（= 不限），拿到 %d", got)
	}

	options := NewDeployOptions("/srv/app")
	if options.Location != "/srv/app" || options.Mission != "bringup" {
		t.Errorf("`NewDeployOptions` 必须填好 location 与 mission=\"bringup\"，拿到 %q/%q",
			options.Location, options.Mission)
	}
	if options.AutoDeploy == nil || !*options.AutoDeploy {
		t.Errorf("`auto_deploy` 的默认是**真**（参考实现的数据类默认值），拿到 %v", options.AutoDeploy)
	}
	if options.MaxReconnects == nil || *options.MaxReconnects != 2 {
		t.Errorf("`NewDeployOptions` 没把 max_reconnects 填成 2：%v", options.MaxReconnects)
	}
	if options.MaxEvents == nil || *options.MaxEvents != 20000 {
		t.Errorf("`NewDeployOptions` 没把 max_events 填成 20000：%v", options.MaxEvents)
	}
}

func TestDeployResultViewMatchesReferenceShape(t *testing.T) {
	result := RemoteDeployResult{Name: "tester@box", SessionID: "s1", State: "DONE",
		Replayable: true}
	keys := []string{}
	for _, field := range result.ToDict().Fields() {
		keys = append(keys, field.Key)
	}
	want := []string{"name", "session_id", "location", "mission", "state", "summary",
		"event_count", "last_seq", "approvals", "reconnects", "replayed_events",
		"replayable", "bootstrap", "end_reason", "error", "elapsed_s", "ok"}
	if len(keys) != len(want) {
		t.Fatalf("键数变了：%d（期望 %d）—— %v", len(keys), len(want), keys)
	}
	for index, key := range want {
		if keys[index] != key {
			t.Errorf("第 %d 个键是 %q，期望 %q（`to_dict` 的键序是契约）", index, keys[index], key)
		}
	}
	if !result.OK() {
		t.Error("state=DONE 且无 error ⇒ ok 必须为真")
	}
	if result.SummaryLine() != "✓ tester@box 会话 s1 → DONE（0 事件、0 次重连、0.0s）" {
		t.Errorf("summary_line 文案与参考实现不一致：%q", result.SummaryLine())
	}
}
