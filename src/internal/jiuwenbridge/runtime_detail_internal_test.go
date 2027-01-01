package jiuwenbridge

import (
	"errors"
	"strings"
	"testing"
)

func TestRuntimeErrorDetailKeepsRealErrorInsteadOfSchemaTail(t *testing.T) {
	schema := `{"name":"deployfix_exec_command","description":"execute a command",` +
		`"inputSchema":{"type":"object","properties":{"cmd":{"type":"string","description":"command"},` +
		`"cwd":{"type":"string","description":"working directory"},"timeout":{"type":"integer"}},` +
		`"required":["cmd"],"additionalProperties":false}}`
	schema = strings.Repeat(schema, 30)
	stderr := strings.Join([]string{
		"INFO: openjiuwen runtime starting",
		`{"event":"tool_failed","error":"MCP tool deployfix_exec_command rejected: required argument cmd is missing"}`,
		`{"error":"Traceback (most recent call last):"}`,
		schema,
	}, "\n")

	detail := runtimeErrorDetail(stderr, errors.New("exit status 1"))
	if !strings.Contains(detail, "MCP tool deployfix_exec_command rejected") {
		t.Fatalf("真实错误被 schema 尾部挤掉：%q", detail)
	}
	if strings.Contains(detail, `"inputSchema"`) {
		t.Fatalf("MCP schema 噪声混进了错误详情：%q", detail)
	}
	if len([]rune(detail)) > runtimeErrorLimit+1 {
		t.Fatalf("错误详情长度未受限：%d", len([]rune(detail)))
	}
}

func TestRuntimeErrorDetailKeepsApprovalRejection(t *testing.T) {
	for _, msg := range []string{"用户拒绝执行", "user rejected the command"} {
		detail := runtimeErrorDetail("INFO: waiting approval\n"+`{"error":"`+msg+`"}`+"\n", nil)
		if !strings.Contains(detail, msg) {
			t.Fatalf("审批拒绝文案丢失：%q", detail)
		}
	}
}

func TestRuntimeErrorDetailStillCapsFloodedErrors(t *testing.T) {
	stderr := strings.Repeat("RuntimeError: real failure\n", 500)
	detail := runtimeErrorDetail(stderr, nil)
	if !strings.Contains(detail, "real failure") {
		t.Fatalf("真实错误被截掉：%q", detail)
	}
	if len([]rune(detail)) > runtimeErrorLimit+1 {
		t.Fatalf("错误详情没有长度上限：%d", len([]rune(detail)))
	}
}
