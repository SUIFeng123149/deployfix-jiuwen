package tools

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// TestIsProcTimeoutRecognisesTheSentinel 钉的是 2026-10-24 六仓库实测里那条谎报：
// `docker compose build` 跑满 600s 被超时收掉，工具却对用户说「**命令无法启动**」——
// 命令明明跑了十分钟。
//
// 根因：`proc` 的超时错误是 `fmt.Errorf("%w（%s）", ErrTimeout, timeout)`，消息是
// 「子进程超时（10m0s）」；旧判据只认 "deadline exceeded" / "timed out" 字样 ⇒ 漏。
// 判据要立在**哨兵**上，别立在别人顺手写的那句话上。
func TestIsProcTimeoutRecognisesTheSentinel(t *testing.T) {
	timedOut := fmt.Errorf("%w（%s）", proc.ErrTimeout, 10*time.Minute)
	if !errors.Is(timedOut, proc.ErrTimeout) {
		t.Fatalf("前提不成立：proc 的超时错误不是 ErrTimeout 系：%v", timedOut)
	}
	if !isProcTimeout(timedOut) {
		t.Fatalf("没认出 proc 的超时错误（%q）—— 会落到「命令无法启动」那条谎报分支", timedOut.Error())
	}
	if isProcTimeout(errors.New("普通的失败")) {
		t.Errorf("把普通错误认成超时了 —— 超时是独立结论，不许猜")
	}
	if isProcTimeout(nil) {
		t.Errorf("nil 不是超时")
	}
}
