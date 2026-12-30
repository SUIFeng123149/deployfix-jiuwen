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

// TestVerifyScriptNoTargetsIsNotSuccess 钉 v0.56.99 的**判定收紧**（在册缺陷①，
// 真机事故 `se10b382021`）：`verify_script` 在"一个观测目标都没有"时**必须回 false**。
//
// 事故形状（逐条对照现场取证）：
//   - 会话 `se10b382021` 部署 RuoYi-Vue3 前端，`mark_done` 那一刻项目事实里
//     `deploy_method` 仍是 `unknown` ⇒ `tools.VerifyProbe` 走 `default:` ⇒
//     `Verify.Script`（`src/internal/tools/verifytools.go:106-108`）；
//   - `health_targets` 为空 ⇒ 循环一次都没进 ⇒ `probed == false`；
//   - 旧实现只往 `lines` 里补一句「⚠ 无端口观测目标」，**返回值仍是 true** ⇒
//     `verify_probe` 回 `OK:true` ⇒ `agent.onMarkDone` 只认 `probe.OK` 就放行
//     `StateSuccess` → `StateHarvest`（`src/internal/agent/actions.go:78`）。
//
// 结果：**一行端口都没探过**却拿到"成功"，后端 8080 全程不可用（vite 三轮
// `http proxy error: /captchaImage` + `AggregateError [ECONNREFUSED]`），而报告
// 与登记都写"已成功部署并运行"。
//
// 这三条断言是**互相咬合的**：② 保证"收紧"没顺手把正常成功路径也打死；
// ③ 保证文案仍然照旧（金标 `vs_no_targets` / `vs_no_targets_field` 冻着那句，
// 只翻了 `ok`，用户看到的字一个没变）。
func TestVerifyScriptNoTargetsIsNotSuccess(t *testing.T) {
	fake := newVerifyFake(t, pyjson.NewObjectFrom())
	deps := fake.deps()

	// ① 没有目标（nil 与空表两种形状都试）⇒ 不许报成功。
	for _, targets := range [][]models.HealthTarget{nil, {}} {
		ok, lines, err := verify.VerifyScript(deps, targets)
		if err != nil {
			t.Fatalf("VerifyScript 意外报错：%v", err)
		}
		if ok {
			t.Errorf("无观测目标时 VerifyScript 回了 true（空转成功漏洞回归）；"+
				"lines=%v", lines)
		}
		// ③ 文案不许变（金标冻着这一句）。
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

// TestVerifyScriptWithTargetsKeepsOldVerdict 保证收紧只发生在"零目标"那一档：
// 有目标时仍是**端口说了算**（OPEN→true / CLOSED→false），一个字节都没动。
func TestVerifyScriptWithTargetsKeepsOldVerdict(t *testing.T) {
	port := 8080
	targets := []models.HealthTarget{{Port: &port}}

	// 端口 OPEN → 成功（这是"真的验过了"）。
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

	// 端口 CLOSED → 失败（本来就不许成功）。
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

// TestVerifyScriptGoldenContractStaysFrozen 钉住"这次契约变更是**有意**的、且只在 ok 上"：
// 与冻结金标对比，`vs_no_targets` / `vs_no_targets_field` 的 `lines` 必须**逐字相同**，
// 只有 `ok` 从 true 翻成 false。
//
// 这是 `docs/dev/golden-snapshots.md` §5.1 那条纪律的机器化版本：改行为要能说清
// "哪一域、为什么、前后关键差异"，而不是靠事后重算指纹把红变绿。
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
