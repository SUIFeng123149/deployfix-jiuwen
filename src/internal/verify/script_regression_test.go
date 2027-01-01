package verify_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/verify"
)

func TestVerifyScriptNoTargetsIsNotSuccess(t *testing.T) {
	fake := newVerifyFake(t, pyjson.NewObjectFrom())
	deps := fake.deps()

	for _, targets := range [][]models.HealthTarget{nil, {}} {
		ok, lines, err := verify.VerifyScript(deps, targets)
		if err != nil {
			t.Fatalf("VerifyScript 意外报错：%v", err)
		}
		if ok {
			t.Errorf("无观测目标时 VerifyScript 回了 true（空转成功漏洞回归）；"+
				"lines=%v", lines)
		}
		joined := strings.Join(lines, "\n")
		if !strings.Contains(joined, "⚠ 无端口观测目标：本验证仅确认脚本执行路径") {
			t.Errorf("如实声明那句不见了：%v", lines)
		}
	}
}

func TestVerifyExecutedScriptOnlyAcceptsReviewedDeployScript(t *testing.T) {
	deps := verify.Deps{Connect: func(string, int, float64) error {
		return errors.New("port closed")
	}}
	targets := []models.HealthTarget{}

	deployScript := filepath.Join(t.TempDir(), "deploy.sh")
	ok, lines, err := verify.VerifyExecutedScript(deps, targets,
		deployScript, "deployed from script")
	if err != nil || !ok {
		t.Fatalf("successful reviewed deploy.sh should verify: ok=%v err=%v lines=%v",
			ok, err, lines)
	}
	if joined := strings.Join(lines, "\n"); !strings.Contains(joined, "exit=0") ||
		!strings.Contains(joined, "deployed from script") ||
		!strings.Contains(joined, "未声称服务可访问") {
		t.Fatalf("proof text is not explicit: %q", joined)
	}

	for _, path := range []string{filepath.Join(t.TempDir(), "other.sh"), ""} {
		ok, _, err = verify.VerifyExecutedScript(deps, targets, path, "deployed")
		if err != nil || ok {
			t.Fatalf("untrusted script path %q must not pass: ok=%v err=%v", path, ok, err)
		}
	}

	port := 8080
	ok, _, err = verify.VerifyExecutedScript(deps, []models.HealthTarget{{Port: &port}},
		deployScript, "deployed from script")
	if err != nil || ok {
		t.Fatalf("a failing port target must remain authoritative: ok=%v err=%v", ok, err)
	}
}

func TestVerifyScriptWithTargetsKeepsOldVerdict(t *testing.T) {
	port := 8080
	targets := []models.HealthTarget{{Port: &port}}

	open := newVerifyFake(t, pyjson.NewObjectFrom(
		pyjson.F("open_ports", []any{"127.0.0.1:8080"})))
	ok, lines, err := verify.VerifyScript(open.deps(), targets)
	if err != nil {
		t.Fatalf("端口 OPEN 时不该报错：%v", err)
	}
	if !ok {
		t.Errorf("端口 OPEN 时 VerifyScript 该回 true，lines=%v", lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "端口 8080: OPEN") {
		t.Errorf("OPEN 那行不见了：%v", lines)
	}

	closed := newVerifyFake(t, pyjson.NewObjectFrom())
	ok, lines, err = verify.VerifyScript(closed.deps(), targets)
	if err != nil {
		t.Fatalf("端口 CLOSED 时不该报错：%v", err)
	}
	if ok {
		t.Errorf("端口 CLOSED 时 VerifyScript 该回 false，lines=%v", lines)
	}
}

func TestVerifyScriptHTTPPathMustActuallyReturnHTTP(t *testing.T) {
	port := 8080
	path := "/health"
	targets := []models.HealthTarget{{Port: &port, HTTPPath: &path}}
	fake := newVerifyFake(t, pyjson.NewObjectFrom(
		pyjson.F("open_ports", []any{"127.0.0.1:8080"}),
		pyjson.F("http", pyjson.NewObjectFrom(
			pyjson.F("http://127.0.0.1:8080/health",
				pyjson.NewObjectFrom(pyjson.F("status", 200))),
		)),
	))
	deps := fake.deps()
	ok, lines, err := verify.VerifyScript(deps, targets)
	if err != nil || !ok {
		t.Fatalf("expected HTTP 200 to pass: ok=%v err=%v lines=%v",
			ok, err, lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "HTTP 200") {
		t.Fatalf("successful HTTP evidence is missing: %v", lines)
	}

	fake.httpSpec["http://127.0.0.1:8080/health"] = 503
	ok, lines, err = verify.VerifyScript(deps, targets)
	if err != nil || ok {
		t.Fatalf("HTTP 503 must not pass: ok=%v err=%v lines=%v",
			ok, err, lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "失败: http:HTTPError") {
		t.Fatalf("503 evidence is missing: %v", lines)
	}
}

func TestVerifyScriptGoldenContractStaysFrozen(t *testing.T) {
	_, expected, err := golden.Load("verify")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	for _, id := range []string{"vs_no_targets", "vs_no_targets_field"} {
		row := golden.Obj(golden.Value(bucket, id))
		if row == nil {
			t.Fatalf("%s 不在金标里", id)
		}
		result := golden.Obj(golden.Value(row, "result"))
		if result == nil {
			t.Fatalf("%s 没有 result", id)
		}
		if got := golden.Bool(result, "ok"); got {
			t.Errorf("%s 的冻结期望还是 ok=true —— 空转成功漏洞没有被钉住", id)
		}
		lines := golden.Arr(result, "lines")
		if len(lines) != 2 {
			t.Fatalf("%s 的 lines 条数变了：%d", id, len(lines))
		}
		first, _ := lines[0].(string)
		if first != "script 部署方式：无 compose 服务模型；M4 提供端口/进程探测" {
			t.Errorf("%s 首行文案变了：%q", id, first)
		}
		second, _ := lines[1].(string)
		if !strings.HasPrefix(second, "⚠ 无端口观测目标：") {
			t.Errorf("%s 第二行文案变了：%q", id, second)
		}
	}
}
