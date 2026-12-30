package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/jiuwenbridge"
	"deployfix/src/internal/proc"
)

// This exercises the actual MCP -> Python approval helper -> Go callback
// chain. It does not run a model or write project files.
func TestLiveMCPWebApprovalBridge(t *testing.T) {
	python := os.Getenv("DEPLOYFIX_TEST_JIUWEN_PYTHON")
	binary := os.Getenv("DEPLOYFIX_TEST_MCP_BIN")
	if python == "" || binary == "" {
		t.Skip("packaged approval bridge paths are not supplied")
	}
	runtime := filepath.Dir(filepath.Dir(python))
	project := t.TempDir()
	callback := func(request jiuwenbridge.RequestApproval) bool {
		return request.Kind == "patch" && request.Command == "echo allowed"
	}
	authorizer, err := jiuwenbridge.StartSessionAuthorizer(callback)
	if err != nil {
		t.Fatal(err)
	}
	defer authorizer.Close()
	output, err := proc.RunText([]string{python, "-m", "ojw.approval_bridge", "--request",
		`{"id":"live-1","kind":"patch","tier":2,"danger":false,"description":"probe","command":"echo allowed","diff":""}`},
		proc.Options{Env: append(os.Environ(),
			"DEPLOYFIX_JIUWEN_APPROVAL_URL="+authorizer.URL(),
			"DEPLOYFIX_JIUWEN_APPROVAL_TOKEN="+authorizer.Token(),
			"PYTHONPATH="+runtime,
			"PYTHONNOUSERSITE=1",
		)})
	if err != nil {
		t.Fatalf("python approval helper exited: %v: %s", err, output.Stderr)
	}
	if strings.TrimSpace(output.Stdout) != "{\"approved\":true}" {
		t.Fatalf("unexpected helper result %q", output.Stdout)
	}

	// The actual MCP must load the same helper from the runtime. It may refuse
	// this synthetic action by its project policy; reading its response also
	// verifies that the configured child does not deadlock the stdio server.
	script := `import json,os,subprocess,sys
p=subprocess.Popen([sys.argv[1],"--project-root",sys.argv[2]],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,encoding="utf-8",errors="strict")
def ask(i,m,pms):
 p.stdin.write(json.dumps({"jsonrpc":"2.0","id":i,"method":m,"params":pms})+"\n");p.stdin.flush()
 return json.loads(p.stdout.readline())
ask(1,"initialize",{});ask(2,"tools/list",{})
r=ask(3,"tools/call",{"name":"exec_command","arguments":{"argv":["echo","allowed"],"justification":"approval bridge test"}})
print(json.dumps(r))
p.stdin.close()
try: p.wait(10)
except subprocess.TimeoutExpired: p.kill()
`
	env := []string{}
	for _, entry := range os.Environ() {
		if len(entry) < 13 || entry[:13] != "DEPLOYFIX_" {
			env = append(env, entry)
		}
	}
	env = append(env,
		"DEPLOYFIX_JIUWEN_MCP_WRITE=1",
		"DEPLOYFIX_JIUWEN_MCP_UNATTENDED=0",
		"DEPLOYFIX_JIUWEN_APPROVAL_URL="+authorizer.URL(),
		"DEPLOYFIX_JIUWEN_APPROVAL_TOKEN="+authorizer.Token(),
		"DEPLOYFIX_JIUWEN_PYTHON="+python,
		"PYTHONPATH="+runtime,
		"PYTHONNOUSERSITE=1",
	)
	mcp, err := proc.RunText([]string{python, "-c", script, binary, project},
		proc.Options{Env: env})
	if err != nil {
		t.Fatalf("live MCP stdio call: %v: %s", err, mcp.Stderr)
	}
	response := []byte(mcp.Stdout)
	lines := strings.Split(strings.TrimSpace(string(response)), "\n")
	var payload map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &payload); err != nil {
		t.Fatalf("MCP response is not JSON: %v: %s", err, response)
	}
	if _, ok := payload["result"]; !ok {
		t.Fatalf("MCP did not complete the call: %s", response)
	}
}
