package panel_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/panel"
)

func TestReadEventsMapsRecordedWorkflowSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents.json")
	payload := map[string]any{
		"recorded_at": "2026-12-22T10:00:00Z",
		"results": []any{map[string]any{
			"scenario": "compose-unhealthy",
			"success":  true,
			"steps": []any{
				map[string]any{
					"seq": 1, "ts": 1766397600000,
					"agent": "IntakeScout", "action": "侦察 compose.yml",
					"handoff_to": "DependencyPlanner", "reason": "形态识别完成",
				},
				map[string]any{
					"seq": 2, "ts": 1766397601000,
					"agent": "DependencyPlanner", "action": "编排依赖",
					"handoff_to": "Diagnoser", "reason": "启动顺序已给出",
				},
			},
		}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(snap.Events))
	}
	first := snap.Events[0]
	if first.Agent != "IntakeScout" || first.TS != 1766397600000 ||
		first.Scenario != "compose-unhealthy" {
		t.Fatalf("首事件 = %#v", first)
	}
	if len(snap.Digest) != 64 {
		t.Errorf("来源摘要不是 SHA-256: %q", snap.Digest)
	}
	if !strings.Contains(snap.Status.Path, "agents.json") {
		t.Errorf("来源状态没有原始路径: %q", snap.Status.Path)
	}
}

func TestAppendWatcherFeedsEverySSEClient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	first := `{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}`
	if err := os.WriteFile(path, []byte(first+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	appends := snapshot.WatchAppends(ctx)
	oneSub := appends.Subscribe()
	twoSub := appends.Subscribe()
	defer oneSub.Close()
	defer twoSub.Close()
	one := oneSub.Events()
	two := twoSub.Events()
	time.Sleep(300 * time.Millisecond)

	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	second := `{"seq":2,"ts":1700000001000,"agent":"DependencyPlanner","action":"编排","handoff_to":"DIAGNOSE","reason":"外部追加"}`
	_, writeErr := file.WriteString(second + "\n")
	closeErr := file.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	for index, subscriber := range []<-chan panel.Event{one, two} {
		select {
		case event := <-subscriber:
			if event.Seq != 2 {
				t.Fatalf("客户端 %d 收到 seq=%d", index+1, event.Seq)
			}
		case <-ctx.Done():
			t.Fatalf("客户端 %d 没收到外部追加", index+1)
		}
	}
}

func TestAppendWatcherPublishesRepeatedAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	first := `{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}`
	if err := os.WriteFile(path, []byte(first+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	appends := snapshot.WatchAppends(ctx)
	subscription := appends.Subscribe()
	defer subscription.Close()
	subscriber := subscription.Events()
	for seq := 2; seq <= 4; seq++ {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		row := `{"seq":` + fmt.Sprint(seq) + `,"ts":` +
			fmt.Sprint(1700000000000+seq) +
			`,"agent":"DependencyPlanner","action":"编排","handoff_to":"DIAGNOSE","reason":"外部追加"}`
		if _, err := file.WriteString(row + "\n"); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-subscriber:
			if event.Seq != seq {
				t.Fatalf("收到 seq=%d, want %d", event.Seq, seq)
			}
		case <-ctx.Done():
			t.Fatalf("第 %d 次追加没有广播", seq)
		}
	}
}

func TestAppendWatcherToleratesSkippedSlowSubscriber(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	first := `{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}`
	if err := os.WriteFile(path, []byte(first+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	appends := snapshot.WatchAppends(ctx)
	slow := appends.Subscribe()
	healthy := appends.Subscribe()
	defer slow.Close()
	defer healthy.Close()
	fastStream := healthy.Events()
	time.Sleep(300 * time.Millisecond)

	appendEvent := func(seq int) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		row := `{"seq":` + fmt.Sprint(seq) + `,"ts":` +
			fmt.Sprint(1700000000000+seq) +
			`,"agent":"DependencyPlanner","action":"编排","handoff_to":"DIAGNOSE","reason":"外部追加"}`
		if _, err := file.WriteString(row + "\n"); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(2)
	select {
	case event := <-fastStream:
		if event.Seq != 2 {
			t.Fatalf("healthy subscriber received seq=%d, want 2", event.Seq)
		}
	case <-ctx.Done():
		t.Fatal("healthy subscriber did not receive first append")
	}
	slow.Close()

	for seq := 3; seq <= 4; seq++ {
		appendEvent(seq)
		select {
		case event := <-fastStream:
			if event.Seq != seq {
				t.Fatalf("healthy subscriber received seq=%d after slow close, want %d", event.Seq, seq)
			}
		case <-ctx.Done():
			t.Fatalf("closed slow subscriber blocked healthy delivery at seq=%d", seq)
		}
	}
}

func TestAppendWatcherContinuesAfterAppendedLineIsTruncated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	first := `{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}`
	original := []byte(first + "\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	subscription := snapshot.WatchAppends(ctx).Subscribe()
	defer subscription.Close()
	subscriber := subscription.Events()
	time.Sleep(300 * time.Millisecond)
	appendLine := func(seq int) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		row := `{"seq":` + fmt.Sprint(seq) + `,"ts":` +
			fmt.Sprint(1700000000000+seq) +
			`,"agent":"Verifier","action":"追加传输测试","handoff_to":"","reason":"外部追加"}`
		if _, err := file.WriteString(row + "\n"); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	appendLine(2)
	select {
	case event := <-subscriber:
		if event.Seq != 2 {
			t.Fatalf("收到 seq=%d", event.Seq)
		}
	case <-ctx.Done():
		t.Fatal("首次追加没收到")
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	appendLine(3)
	select {
	case event := <-subscriber:
		if event.Seq != 3 {
			t.Fatalf("恢复尾部后收到 seq=%d", event.Seq)
		}
	case <-ctx.Done():
		t.Fatal("恢复尾部后再追加没广播")
	}
}

func TestReadEventsChoosesNewestRecordedScenario(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents.json")
	payload := `{"results":[
	  {"scenario":"older","steps":[{"seq":1,"ts":1,"agent":"A","action":"a","handoff_to":"B","reason":"r"}]},
	  {"scenario":"newer","steps":[{"seq":1,"ts":2,"agent":"B","action":"b","handoff_to":"C","reason":"r"}]}
	]}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Events) != 1 || snap.Events[0].Agent != "B" {
		t.Fatalf("选中了错误场景: %#v", snap.Events)
	}
}

func TestNewestScenarioUsesRecordedOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents.json")
	payload := `{"results":[
	  {"scenario":"chronologically newer but executed first",
	   "steps":[{"seq":1,"ts":2,"agent":"A","action":"a","handoff_to":"B","reason":"r"}]},
	  {"scenario":"chronologically earlier but executed last",
	   "steps":[{"seq":1,"ts":1,"agent":"B","action":"b","handoff_to":"C","reason":"r"}]}
	]}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Events) != 1 || snap.Events[0].Agent != "B" {
		t.Fatalf("没有选择最后一个已执行场景: %#v", snap.Events)
	}
}

func TestStepEventsPreserveExecutionTimeAndSequence(t *testing.T) {
	steps := []any{
		map[string]any{"seq": 7, "ts": 1700000000000, "agent": "Diagnoser", "action": "定位",
			"handoff_to": "Verifier", "reason": "已给修复动作"},
	}
	events, err := panel.EventsFromSteps(steps)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Seq != 7 || events[0].TS != 1700000000000 {
		t.Fatalf("events = %#v", events)
	}
}

func TestEmptySourceIsReadyAndServedWithoutInventedEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Status.State != "ready" || snap.Status.Loaded != 0 || len(snap.Events) != 0 {
		t.Fatalf("empty source status = %#v events = %#v", snap.Status, snap.Events)
	}
}
