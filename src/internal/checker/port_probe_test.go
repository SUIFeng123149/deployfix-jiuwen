package checker_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/verify"
)

// realYAMLDeps 让 `--init` 真的序列化、`check` 真的反序列化（打桩的 Dump 只能证明「写了个空串」）。
func realYAMLDeps(fs checker.FS, root string) checker.Deps {
	d := commandDeps(fs, root)
	d.SafeDump = deps.DumpYAML
	d.SafeLoad = pyyaml.SafeLoad
	d.PrepareProject = func(location string, _ *string) (*models.ProjectProfile, error) {
		return &models.ProjectProfile{Root: location, DeployMethod: "local"}, nil
	}
	return d
}

func TestInitWritesAProbeForTheUserDeclaredPort(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	d := realYAMLDeps(fs, root)
	if _, err := checker.RunCommand(d, checker.CommandOptions{Location: root, Init: true, Port: 18095}); err != nil {
		t.Fatalf("--init 失败：%v", err)
	}
	text, ok := fs.files[hostpath.Concat(root, checker.CheckFile)]
	if !ok {
		t.Fatal("--init 没有落盘清单")
	}
	if !strings.Contains(text, "port: 18095") {
		t.Fatalf("清单里没有用户声明的端口 18095（`--port` 又白给了）：\n%s", text)
	}
	if strings.Contains(text, "无自动探针") {
		t.Fatalf("有用户端口时不该再写「无自动探针」占位（那会让 check 判失败）：\n%s", text)
	}
}

func TestCheckJudgesTheUserDeclaredPort(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	d := realYAMLDeps(fs, root)
	if _, err := checker.RunCommand(d, checker.CommandOptions{Location: root, Init: true, Port: 18095}); err != nil {
		t.Fatalf("--init 失败：%v", err)
	}

	probed := []int{}
	d.PortReachable = func(port int) (bool, error) { probed = append(probed, port); return true, nil }
	result, err := checker.RunCommand(d, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("check 失败：%v", err)
	}
	if !result.CheckOK || result.ExitCode != 0 {
		t.Fatalf("端口在监听却没判通过：%+v", result)
	}
	if len(probed) != 1 || probed[0] != 18095 {
		t.Fatalf("该正好探一次用户端口 18095，实际探了 %v", probed)
	}

	d.PortReachable = func(int) (bool, error) { return false, nil }
	result, err = checker.RunCommand(d, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("check 失败：%v", err)
	}
	if result.CheckOK || result.ExitCode != 1 {
		t.Fatalf("端口没在监听却判通过了（假绿）：%+v", result)
	}
}

// TestInitDoesNotDuplicatePortsAlreadyInTargets 钉「同端口只写一条探针」。
func TestInitDoesNotDuplicatePortsAlreadyInTargets(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	d := realYAMLDeps(fs, root)
	fs.WriteText(hostpath.Concat(root, "docker-compose.yml"), "services: {}\n")
	d.PrepareProject = func(location string, _ *string) (*models.ProjectProfile, error) {
		port := 18095
		return &models.ProjectProfile{Root: location, DeployMethod: "compose",
			HealthTargets: []models.HealthTarget{{Port: &port, Origin: "ports"}}}, nil
	}
	if _, err := checker.RunCommand(d, checker.CommandOptions{Location: root, Init: true, Port: 18095}); err != nil {
		t.Fatalf("--init 失败：%v", err)
	}
	text := fs.files[hostpath.Concat(root, checker.CheckFile)]
	if got := strings.Count(text, "port: 18095"); got != 1 {
		t.Fatalf("同端口该只有一条探针，实际 %d 条：\n%s", got, text)
	}
}

func TestComposePassWithOnlyPortEvidenceSaysWhatItDidNotVerify(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	d := commandDeps(fs, root)
	if err := fs.WriteText(hostpath.Concat(root, checker.CheckFile), "probes: []\n"); err != nil {
		t.Fatal(err)
	}
	d.SafeLoad = func(string) (any, error) {
		return pyjson.NewObjectFrom(pyjson.F("probes", []any{
			pyjson.NewObjectFrom(pyjson.F("type", "compose_ps")),
			pyjson.NewObjectFrom(pyjson.F("type", "port"), pyjson.F("port", 18097)),
		})), nil
	}
	d.Run = func([]string, string, int) (*verify.RunResult, error) {
		return &verify.RunResult{Code: 0, Stdout: "web running\n"}, nil
	}
	d.ComposeHealthy = func(string) (bool, []string) { return true, nil }
	d.PortReachable = func(int) (bool, error) { return true, nil }

	result, err := checker.RunCommand(d, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("check 失败：%v", err)
	}
	if !result.CheckOK {
		t.Fatalf("端口可达时该判通过（这一档本来就只有端口证据）：%+v", result)
	}
	joined := strings.Join(result.Messages, "\n")
	if !strings.Contains(joined, "未验证应用") {
		t.Fatalf("只验证到端口被发布时，结论必须点明「没验证应用应答」——"+
			"否则 Docker Desktop 的端口代理会把「容器里什么都没跑」报成健康：\n%s", joined)
	}
}

func TestComposeWithHTTPProbeNeedsNoCaveat(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	d := commandDeps(fs, root)
	if err := fs.WriteText(hostpath.Concat(root, checker.CheckFile), "probes: []\n"); err != nil {
		t.Fatal(err)
	}
	d.SafeLoad = func(string) (any, error) {
		return pyjson.NewObjectFrom(pyjson.F("probes", []any{
			pyjson.NewObjectFrom(pyjson.F("type", "compose_ps")),
			pyjson.NewObjectFrom(pyjson.F("type", "http"), pyjson.F("port", 18097),
				pyjson.F("path", "/"), pyjson.F("expect", 200)),
		})), nil
	}
	d.Run = func([]string, string, int) (*verify.RunResult, error) {
		return &verify.RunResult{Code: 0, Stdout: "web running\n"}, nil
	}
	d.ComposeHealthy = func(string) (bool, []string) { return true, nil }
	d.HTTPOk = func(int, string, *int) (int, error) { return 200, nil }

	result, err := checker.RunCommand(d, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("check 失败：%v", err)
	}
	joined := strings.Join(result.Messages, "\n")
	if strings.Contains(joined, "未验证应用") {
		t.Fatalf("打了 HTTP 探针就不该说「没验证应用应答」（那是假话）：\n%s", joined)
	}
}

func TestLocalPortOnlyPassNeedsNoContainerCaveat(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	d := commandDeps(fs, root)
	if err := fs.WriteText(hostpath.Concat(root, checker.CheckFile), "probes: []\n"); err != nil {
		t.Fatal(err)
	}
	d.SafeLoad = func(string) (any, error) {
		return pyjson.NewObjectFrom(pyjson.F("probes", []any{
			pyjson.NewObjectFrom(pyjson.F("type", "port"), pyjson.F("port", 18097)),
		})), nil
	}
	d.PrepareProject = func(location string, _ *string) (*models.ProjectProfile, error) {
		return &models.ProjectProfile{Root: location, DeployMethod: "local"}, nil
	}
	d.PortReachable = func(int) (bool, error) { return true, nil }

	result, err := checker.RunCommand(d, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("check 失败：%v", err)
	}
	joined := strings.Join(result.Messages, "\n")
	if strings.Contains(joined, "未验证应用") {
		t.Fatalf("local 形态的端口监听就是进程在监听，不该说「没验证应用应答」：\n%s", joined)
	}
}
