package tools

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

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
