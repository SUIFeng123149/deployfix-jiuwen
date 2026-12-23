package web_test

// 远端会话桥的单测（P3 第十五块）：桥表的三件"重复调用才会暴露"的事 ——
// **目标不在注册表**（→ 404 路由错误）、**桥 id 不认识**（→ 三条路各自回错）、
// **回收**（TTL 过期 / 数量兜底只回收**已完成**的）。
//
// 全链（起桥 → SSE → 审批回传 → 收尾帧）由真机验收 `acceptance/51` 用**协议级假通道**跑；
// 这里只钉那些不需要真跑的判据 —— 一条真会话、一次真 ssh 都不会发生。

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/web"
)

// fakeClock 是**并发安全**的假时钟。
//
// ⚠ 为什么不能用裸的 `current := 1000.0` 再 `current += 1`（本文件第一版就是这么写的，
// 全量 `go test -race ./...` 实测抓到一处 `WARNING: DATA RACE`）：
// `table.Now` 会被**桥自己的 goroutine** 读（`remotebridge.go::now()` ← 编排线的落痕 /
// 心跳），而测试**主 goroutine** 在推进假时间 —— 一个写、一个读，同一个变量没有同步。
// 判据本身没问题（"prune 不杀还在跑的桥"照样钉得住），有问题的是**假件**：
// 假件也必须守真件那条并发纪律（`DECISIONS` D30 那一族：假绿/假红都来自假件比真件弱）。
type fakeClock struct {
	// bits 存 `math.Float64bits(秒)`：写一次、读一次都是**原子**的
	// （唯一会"读-改-写"的 `advance` 只有测试主 goroutine 调，没有第二个写者）。
	bits atomic.Uint64
}

func newFakeClock(start float64) *fakeClock {
	clock := &fakeClock{}
	clock.bits.Store(math.Float64bits(start))
	return clock
}

// now 读当前假时刻（桥的 goroutine 会调它 —— 必须是原子读）。
func (c *fakeClock) now() float64 { return math.Float64frombits(c.bits.Load()) }

// advance 把假时间往前推 delta 秒（只有测试主 goroutine 调）。
func (c *fakeClock) advance(delta float64) {
	c.bits.Store(math.Float64bits(c.now() + delta))
}

// newBridgeTable 造一张桥表：注册表是假件，编排线也是假件（**不跑任何东西**）。
//
// `NewID` 给**逐个不同**的 id（计数器）—— `id` 是 `items` 的键，全给同一个值会让"后一条桥
// 覆盖前一条"，于是一堆判据**看着绿、其实在量空气**（本文件第一版就是这么写的，实测抓到）。
// 生产侧是 `r` + 10 位十六进制随机（与参考实现的 `r{uuid4().hex[:10]}` 同形），
// 冲突概率与参考实现同级 —— 这里**不额外加**冲突处置（那会改契约）。
func newBridgeTable(t *testing.T, now func() float64) *web.RemoteBridges {
	t.Helper()
	table := web.NewRemoteBridges()
	table.Now = now
	serial := 0
	table.NewID = func(int) string {
		serial++
		return fmt.Sprintf("%010x", serial)
	}
	table.LoadConfig = func() map[string]any { return map[string]any{} }
	table.Registry = func(name string, config map[string]any) (connections.Entry, error) {
		if name != "box" {
			return connections.Entry{}, errors.New("没有这个目标：" + name + "。已登记：box")
		}
		entry := connections.NewEntry()
		entry.Name, entry.Host, entry.User = "box", "box.example.invalid", "tester"
		return entry, nil
	}
	table.Deploy = func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult {
		// 假编排线：**什么都不做**，立刻给一个"跑完了"的结果。
		return connections.RemoteDeployResult{Name: entry.Name, SessionID: "s1",
			State: "DONE", EndReason: "channel_eof", Replayable: true}
	}
	return table
}

func TestRemoteBridgeUnknownTargetIsRouteNotFound(t *testing.T) {
	table := newBridgeTable(t, nil)
	_, err := table.Start("nope", "/srv/app", pyjson.NewObject())
	var route *httpapi.RemoteRouteError
	if !errors.As(err, &route) {
		t.Fatalf("注册表里没有的目标必须回 *httpapi.RemoteRouteError，拿到 %v", err)
	}
	if route.Status != 404 || route.Code != httpapi.InvalidParamsCode {
		t.Errorf("状态码/错误码不对：%d / %d（参考实现是 404 / -32602）", route.Status, route.Code)
	}
	if route.Message != "没有这个目标：nope。已登记：box" {
		t.Errorf("文案必须原样上抛：%q", route.Message)
	}
}

func TestRemoteBridgeUnknownIDReturnsNotFound(t *testing.T) {
	table := newBridgeTable(t, nil)
	if _, ok := table.Events("rx"); ok {
		t.Error("不存在的桥不该有事件流")
	}
	if _, err := table.Approve("rx", "r1", true); err == nil {
		t.Error("不存在的桥的审批必须回错")
	}
	if _, err := table.Stop("rx"); err == nil {
		t.Error("不存在的桥的停止必须回错")
	}
}

func TestRemoteBridgeStartShapeAndPrune(t *testing.T) {
	// 假时钟：`advance` 可以让 TTL 判据确定性地跨过去（**并发安全**，见 `fakeClock`）。
	clock := newFakeClock(1000)
	table := newBridgeTable(t, clock.now)
	payload, err := table.Start("box", "/srv/app", pyjson.NewObjectFrom(
		pyjson.F("mission", "bringup")))
	if err != nil {
		t.Fatalf("起桥失败：%v", err)
	}
	keys := []string{}
	for _, field := range payload.Fields() {
		keys = append(keys, field.Key)
	}
	want := []string{"bridge_id", "connection", "location", "mission"}
	if len(keys) != len(want) {
		t.Fatalf("起桥载荷的键数变了：%v", keys)
	}
	for index, key := range want {
		if keys[index] != key {
			t.Errorf("第 %d 个键是 %q，期望 %q（参考实现那个 dict 字面量的键序是契约）",
				index, keys[index], key)
		}
	}
	bridgeID := ""
	if value, present := payload.Get("bridge_id"); present {
		bridgeID, _ = value.(string)
	}
	if bridgeID != "r0000000001" {
		t.Errorf("桥 id 形状必须是 `r` + 10 位十六进制：%q", bridgeID)
	}
	if _, ok := table.Events(bridgeID); !ok {
		t.Error("刚起的桥必须有事件流（三条写路由的存在性判据就是它）")
	}
	// ⚠ **必须先等它收尾再动时钟**：`Start` 只负责起 goroutine、`done` 是异步落的
	// （本文件第一版就是漏了这一步 ⇒ 判据变成"看调度快慢"的，实测在沙箱里红过一次）。
	if !waitBridgeFinished(t, table, bridgeID) {
		t.Fatal("第一条桥没有在 5 秒内收尾（假编排线是立刻返回的）")
	}

	// TTL **没到**：不能回收（桥还是可查的）。
	clock.advance(web.RemoteBridgeTTL - 1)
	if _, err := table.Start("box", "/srv/app2", pyjson.NewObject()); err != nil {
		t.Fatalf("起第二条桥失败：%v", err)
	}
	if _, present := table.Get(bridgeID); !present {
		t.Error("TTL 未到就把桥回收了（`_prune_remote_bridges` 的判据是 > TTL）")
	}
	// TTL 过了：下一次 Start 时回收完成的那一条。
	clock.advance(2)
	if _, err := table.Start("box", "/srv/app3", pyjson.NewObject()); err != nil {
		t.Fatalf("起第三条桥失败：%v", err)
	}
	if _, present := table.Get(bridgeID); present {
		t.Error("TTL 过了、桥也已结束 ⇒ 必须被回收（否则长跑引擎里无限堆积）")
	}
}

func TestRemoteBridgeNormalizesRedeployMission(t *testing.T) {
	var got connections.DeployOptions
	table := newBridgeTable(t, nil)
	table.Deploy = func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult {
		got = options
		return connections.RemoteDeployResult{Name: entry.Name, SessionID: "s1",
			State: "DONE", EndReason: "channel_eof", Replayable: true}
	}
	payload, err := table.Start("box", "/srv/app", pyjson.NewObjectFrom(
		pyjson.F("mission", "deploy")))
	if err != nil {
		t.Fatalf("重新部署的桥应当能启动：%v", err)
	}
	mission, _ := payload.Get("mission")
	if mission != "bringup" {
		t.Fatalf("远端 protocol 只接受 bringup，deploy 必须在桥接层归一，拿到 %#v", mission)
	}
	bridgeID, _ := payload.Get("bridge_id")
	id, _ := bridgeID.(string)
	if !waitBridgeFinished(t, table, id) {
		t.Fatal("重新部署的假桥没有在 5 秒内收尾")
	}
	if got.Mission != "bringup" {
		t.Fatalf("部署编排收到的 mission 必须是 bringup，实际 %q", got.Mission)
	}
}

func TestRemoteBridgePruneKeepsRunningBridges(t *testing.T) {
	// 数量兜底（> 20）：**只回收已完成的** —— 还在跑的桥不许被回收。
	//
	// ⚠ 假时钟必须**并发安全**：这一条测试里那条"永远在跑"的桥（`<-release`）的 goroutine
	// 随时可能读 `Now`，而主 goroutine 在推时间 —— 裸变量就是一处 `DATA RACE`
	// （全量 `go test -race ./...` 实测抓到）。判据一个字没动，只是把假件修成守纪律的。
	clock := newFakeClock(5000)
	table := newBridgeTable(t, clock.now)
	// 让编排线**挂住**：起一条"永远在跑"的桥。
	release := make(chan struct{})
	table.Deploy = func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult {
		<-release
		return connections.RemoteDeployResult{Name: entry.Name, State: "DONE"}
	}
	payload, err := table.Start("box", "/srv/app", pyjson.NewObject())
	if err != nil {
		t.Fatalf("起桥失败：%v", err)
	}
	runningID := ""
	if value, present := payload.Get("bridge_id"); present {
		runningID, _ = value.(string)
	}
	defer close(release)

	// 再起 25 条**立刻结束**的桥（`Deploy` 换成"立刻回结果"），逐条触发回收。
	table.Deploy = func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult {
		return connections.RemoteDeployResult{Name: entry.Name, State: "DONE", EndReason: "channel_eof"}
	}
	for index := 0; index < 25; index++ {
		if _, err := table.Start("box", "/srv/app", pyjson.NewObject()); err != nil {
			t.Fatalf("第 %d 条桥起不来：%v", index, err)
		}
		clock.advance(1)
	}
	if _, present := table.Get(runningID); !present {
		t.Error("**还在跑**的桥被数量兜底回收了（判据是「只回收已完成的」）")
	}
}

// waitBridgeFinished 等一条桥把 `done` 落下来（`Start` 只起 goroutine，收尾是异步的）。
func waitBridgeFinished(t *testing.T, table *web.RemoteBridges, bridgeID string) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if bridge, present := table.Get(bridgeID); present && bridge != nil && bridge.Done() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}
