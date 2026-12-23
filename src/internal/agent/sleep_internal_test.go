package agent

import (
	"testing"
)

// 取消响应性（v0.56.109，架构审查 P0-①）的 agent 侧判据。
//
// 这里只钉 `sleepUnlessCancelled` 这一格的三条分支 —— 主循环里"取消之后走哪条出口"
// 由 `run` 域的金标与 web 侧验收盯着（它们跑的是整条路）。这一格之所以要单独钉：
// 它是**唯一**能在"退避等待"期间把控制权交回给用户的地方，写错一个分支就会
// 要么退化成裸 Sleep（回到 80 秒不响应），要么把没取消的会话误判成已取消。

// sleepProbe 记下一次等待被怎么消费了。
type sleepProbe struct {
	slept     []float64
	unlessOK  bool
	hasUnless bool
}

func (p *sleepProbe) clock() *Clock {
	clock := &Clock{
		Monotonic: func() float64 { return 0 },
		Sleep:     func(seconds float64) { p.slept = append(p.slept, seconds) },
		NowUTCISO: func() string { return "2026-01-01T00:00:00Z" },
	}
	if p.hasUnless {
		clock.SleepUnless = func(seconds float64, cancelled func() bool) bool {
			p.slept = append(p.slept, seconds)
			return p.unlessOK
		}
	}
	return clock
}

func sleepTestAgent(clock *Clock, cancelled func() bool) *Agent {
	return &Agent{
		deps: Deps{Clock: clock},
		ctx:  &Context{Cancelled: cancelled},
	}
}

// TestSleepUnlessFallsBackToPlainSleep 假时钟（金标/验收）不设 `SleepUnless` ⇒
// 退化成一次 `Sleep(seconds)`，且**永不**声称被取消。
//
// 这一条是"金标零漂移"的守卫：改 `Sleep` 的语义会让四条 LLM 重试用例全红，
// 所以能力必须挂在新字段上、且缺省行为与改动前逐字节相同。
func TestSleepUnlessFallsBackToPlainSleep(t *testing.T) {
	probe := &sleepProbe{}
	a := sleepTestAgent(probe.clock(), func() bool { return true })
	if !a.sleepUnlessCancelled(10) {
		t.Fatalf("没有 SleepUnless 时不该声称被取消")
	}
	if len(probe.slept) != 1 || probe.slept[0] != 10 {
		t.Errorf("应当恰好记一次 sleep(10)，实际 %v", probe.slept)
	}
}

// TestSleepUnlessReportsCancellation 生产时钟说"等的时候被取消了" ⇒ 返回 false，
// 调用方据此走取消出口。
func TestSleepUnlessReportsCancellation(t *testing.T) {
	probe := &sleepProbe{hasUnless: true, unlessOK: false}
	a := sleepTestAgent(probe.clock(), func() bool { return true })
	if a.sleepUnlessCancelled(20) {
		t.Fatalf("SleepUnless 回了 false，这里必须跟着回 false")
	}
	if len(probe.slept) != 1 || probe.slept[0] != 20 {
		t.Errorf("应当把整段等待交给 SleepUnless 一次，实际 %v", probe.slept)
	}
}

// TestSleepUnlessSurvivesNilClock 时钟缺失时不许 panic（装配不全的调用方很多）。
func TestSleepUnlessSurvivesNilClock(t *testing.T) {
	a := &Agent{deps: Deps{}, ctx: &Context{}}
	if !a.sleepUnlessCancelled(1) {
		t.Fatalf("没有时钟时应当直接放行，不该声称被取消")
	}
}
