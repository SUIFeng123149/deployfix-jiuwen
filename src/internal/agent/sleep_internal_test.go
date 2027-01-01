package agent

import (
	"testing"
)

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
