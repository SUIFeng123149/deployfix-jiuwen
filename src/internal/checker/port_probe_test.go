package checker_test

// 缺陷 1 的回归（2026-12-18 · coverage-verification-20261218.md §6.2）：
// **用户 `--port` 声明的端口必须落进检查清单，并被 `check` 真的判一次。**
//
// 现场：`up --port 18095` 在一个推不出端口的 local 项目上 —— 计划期被拒（见
// `directexec` 的判据），而即使放行，`check --init` 也只会写一条「无自动探针」占位，
// 于是验证必然落到「检查清单未配置任何有效探针」⇒ 部署成功却报失败。
//
// 两条一起钉：① 清单里真有这个端口的探针；② 探针真的参与判定（探不通就红）。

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
	// local 形态：清单里只有端口探针，**没有** `compose_ps` —— 后者要起 `docker compose ps`，
	// 而这一组钉的是「用户端口那条探针」，不该被另一个原语绊倒。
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

	// 服务确实在监听 ⇒ 通过。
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

	// 没在监听 ⇒ 必须红（证明这条探针真的参与判定，不是只写不读）。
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

// ── 缺陷 3 的回归（2026-12-18 · coverage-verification-20261218.md §6.4）───────────

// TestComposePassWithOnlyPortEvidenceSaysWhatItDidNotVerify 钉「通过的含义要说清楚」。
//
// 现场：compose 项目把 18097 映射出去，但容器里只有 `sleep 3600`（**没有任何服务**）。
// Docker Desktop 的端口代理只要端口被 publish 就在宿主侧 listen —— 于是
// `[✓] 端口 18097 监听中` + `✓ 检查通过`，而 `curl` 回 000（连接被重置）。
//
// 「端口被发布」不能证明「应用在应答」。这一档没有 HTTP 目标可打，产品**必须**把话说全：
// 结论只到「端口已发布」为止。与 `docs/dev/delivery-audit.md` R5「200 是什么东西回的」
// 是同一条纪律 —— 只是这里连 200 都拿不到。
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

// TestComposeWithHTTPProbeNeedsNoCaveat 是上一条的**反证**：有 HTTP 探针时不要再加那句话。
//
// 那一档真的打了应用（`HTTP <码>`），「没验证应用应答」在那里是**假话**。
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

// TestLocalPortOnlyPassNeedsNoContainerCaveat 钉「那句话只对容器形态成立」。
//
// local / script 是**直接跑在宿主上**的进程 —— 那里的「端口监听」就是进程在监听，
// 加一句「未验证应用应答」反而是假话。这条与 `TestComposePassWithOnlyPortEvidence…`
// 构成一对：一起钉住 `isContainerForm` 的两边。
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
	// 形态是 local：`commandDeps` 缺省给 compose，这里必须换成**直接跑在宿主上**的那一档。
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
