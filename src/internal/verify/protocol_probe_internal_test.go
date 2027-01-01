package verify_test

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/verify"
)

func composeFakeForRedis(t *testing.T) *verifyFake {
	t.Helper()
	return newVerifyFake(t, pyjson.NewObjectFrom(
		pyjson.F("open_ports", []any{"127.0.0.1:6379"}),
		pyjson.F("run", pyjson.NewObjectFrom(
			pyjson.F("docker compose up -d --pull missing",
				pyjson.NewObjectFrom(pyjson.F("rc", 0))),
			pyjson.F("docker compose ps -q",
				pyjson.NewObjectFrom(pyjson.F("rc", 0), pyjson.F("stdout", ""))),
			pyjson.F("docker compose ps --format {{.Service}} {{.Status}}",
				pyjson.NewObjectFrom(pyjson.F("rc", 0),
					pyjson.F("stdout", "redis Up 2 minutes (healthy)\n"))),
		)),
		pyjson.F("http_raise", pyjson.NewObjectFrom(
			pyjson.F("http://127.0.0.1:6379/", "refused"))),
	))
}

func TestVerifyComposeAcceptsNonHTTPServiceWithProtocolAnswer(t *testing.T) {
	port := 6379
	path := "/"
	targets := []models.HealthTarget{{Port: &port, HTTPPath: &path, Origin: "ports"}}

	deps := composeFakeForRedis(t).deps()
	deps.DialRaw = func(p int, timeout float64) (verify.ProtocolBanner, error) {
		if p != 6379 {
			t.Fatalf("dialed unexpected port %d", p)
		}
		return verify.ProtocolBanner{Responded: true,
			Banner: "-ERR wrong number of arguments for 'get' command"}, nil
	}

	ok, lines, err := verify.VerifyCompose(deps, "/proj", targets, map[string]any{}, nil, true)
	if err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	if !ok {
		t.Fatalf("非 HTTP 服务有协议应答时应判通过，lines=%v", lines)
	}
	if !strings.Contains(joined, "非 HTTP 协议") || !strings.Contains(joined, "-ERR wrong number") {
		t.Fatalf("证据里没有写明非 HTTP 应答：%v", lines)
	}
}

func TestVerifyComposeRejectsSilentNonHTTPService(t *testing.T) {
	port := 6379
	path := "/"
	targets := []models.HealthTarget{{Port: &port, HTTPPath: &path, Origin: "ports"}}

	deps := composeFakeForRedis(t).deps()
	deps.DialRaw = func(p int, timeout float64) (verify.ProtocolBanner, error) {
		return verify.ProtocolBanner{}, errors.New("对端沉默")
	}

	ok, lines, err := verify.VerifyCompose(deps, "/proj", targets, map[string]any{}, nil, true)
	if err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	if ok {
		t.Fatalf("端口 OPEN 但无应答不许判通过：%v", lines)
	}
}

func TestVerifyComposeHTTPFailureWithoutDialRawStaysFailed(t *testing.T) {
	port := 6379
	path := "/"
	targets := []models.HealthTarget{{Port: &port, HTTPPath: &path, Origin: "ports"}}

	ok, lines, err := verify.VerifyCompose(composeFakeForRedis(t).deps(), "/proj", targets,
		map[string]any{}, nil, true)
	if err != nil {
		t.Fatalf("VerifyCompose 报错：%v", err)
	}
	if ok {
		t.Fatalf("无 DialRaw 的旧装配应保持原判：%v", lines)
	}
	if joined := strings.Join(lines, "\n"); strings.Contains(joined, "非 HTTP 协议") {
		t.Fatalf("旧装配不应出现新措辞：%v", lines)
	}
}
