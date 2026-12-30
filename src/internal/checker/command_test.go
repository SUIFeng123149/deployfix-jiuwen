package checker_test

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/verify"
)

// `deployfix check` 的**命令体**单测（参考实现 `cli/main.py::check`，第 1264–1291 行）。
//
// 金标冻的是**判据层**（`init_check` / `run_check` / `write_ci_workflow`）；
// 命令体没有可对位的参考函数（它是 CLI 外壳），所以它的**逐字文案与退出码**在这里钉死，
// 文案是从 `cli/main.py` 那一支**逐字抄**下来的（改一个字这条就红）。
func TestRunCommandInitWordingIsByteIdentical(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	deps := commandDeps(fs, root)
	result, err := checker.RunCommand(deps, checker.CommandOptions{Location: root, Init: true})
	if err != nil {
		t.Fatalf("--init 失败：%v", err)
	}
	wantPath := hostpath.Concat(root, checker.CheckFile)
	want := []string{
		checker.MarkOK + " 已生成 " + wantPath,
		"生成 CI 模板：`deployfix check <项目> --init --ci`",
		"在 CI 中：部署后运行 `deployfix check <项目>` 即可做健康回归。",
	}
	if strings.Join(result.Messages, "\n") != strings.Join(want, "\n") {
		t.Errorf("--init 文案不一致\n  参考: %q\n  Go  : %q", want, result.Messages)
	}
	if result.Mode != "init" || result.ExitCode != 0 || result.InitPath != wantPath || result.CIPath != "" {
		t.Errorf("--init 结果字段不对：%+v", result)
	}
	if _, ok := fs.files[wantPath]; !ok {
		t.Error("--init 没有真的落盘清单")
	}
}

func TestRunCommandInitWithCIWording(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	deps := commandDeps(fs, root)
	result, err := checker.RunCommand(deps, checker.CommandOptions{Location: root, Init: true, CI: true})
	if err != nil {
		t.Fatalf("--init --ci 失败：%v", err)
	}
	wantCI := checker.MarkOK + " 已生成 CI 模板 " + hostpath.Concat(root, checker.CIFile) +
		"（按部署方式改写启动步骤）"
	if len(result.Messages) != 3 || result.Messages[1] != wantCI {
		t.Errorf("--init --ci 文案不一致：%q", result.Messages)
	}
	if result.CIPath != hostpath.Concat(root, checker.CIFile) {
		t.Errorf("CI 落点不对：%q", result.CIPath)
	}
}

func TestRunCommandCheckWordingAndExitCode(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	if err := fs.WriteText(hostpath.Concat(root, checker.CheckFile), "probes: []\n"); err != nil {
		t.Fatal(err)
	}
	deps := commandDeps(fs, root)

	// 通过：最后一行是 `\n✓ 检查通过`，退出码 0。
	deps.SafeLoad = func(string) (any, error) {
		return pyjson.NewObjectFrom(pyjson.F("probes", []any{pyjson.NewObjectFrom(
			pyjson.F("type", "port"), pyjson.F("port", 8080))})), nil
	}
	deps.PortReachable = func(int) (bool, error) { return true, nil }
	result, err := checker.RunCommand(deps, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("检查失败：%v", err)
	}
	// v0.56.192（缺陷 3）：compose 形态下**只有端口证据**时，结论要补一句「没验证应用应答」
	// —— Docker Desktop 的端口代理在容器里没有任何服务时也会让宿主端口处于监听。
	// 这一条是 Go 侧**有意新增**的（Python 参考实现那句话会说成「通过」），口径见
	// `docs/dev/coverage-verification-20261218.md` §6.4 与 `internal/checker` 的 `runCheck`。
	wantLines := []string{
		"[" + checker.MarkOK + "] 端口 8080 监听中",
		checker.MarkHint + " 以上只验证到端口被发布/监听，未验证应用应答" +
			"（Docker Desktop 的端口代理在容器里没有服务时也会让宿主端口处于监听）",
	}
	wantMessages := append(append([]string{}, wantLines...), "\n"+checker.MarkOK+" 检查通过")
	if strings.Join(result.Messages, "\n") != strings.Join(wantMessages, "\n") {
		t.Errorf("通过档文案不一致\n  参考: %q\n  Go  : %q", wantMessages, result.Messages)
	}
	if !result.CheckOK || result.ExitCode != 0 || result.Mode != "run" {
		t.Errorf("通过档结果字段不对：%+v", result)
	}

	// 不通过：最后一行是 `\n✗ 检查未通过`，退出码 1。
	deps.PortReachable = func(int) (bool, error) { return false, nil }
	result, err = checker.RunCommand(deps, checker.CommandOptions{Location: root})
	if err != nil {
		t.Fatalf("检查失败：%v", err)
	}
	last := result.Messages[len(result.Messages)-1]
	if last != "\n"+checker.MarkBad+" 检查未通过" {
		t.Errorf("不通过档最后一行不对：%q", last)
	}
	if result.CheckOK || result.ExitCode != 1 {
		t.Errorf("不通过档结果字段不对：%+v", result)
	}
}

func TestRunCommandCIWithoutInitIsAHint(t *testing.T) {
	root := t.TempDir()
	fs := newMemFS()
	if err := fs.WriteText(hostpath.Concat(root, checker.CheckFile), "probes: []\n"); err != nil {
		t.Fatal(err)
	}
	deps := commandDeps(fs, root)
	deps.SafeLoad = func(string) (any, error) {
		// 空清单 → 没有任何探针 → `ok_all` 保持真（参考实现的口径）。
		return pyjson.NewObjectFrom(), nil
	}
	result, err := checker.RunCommand(deps, checker.CommandOptions{Location: root, CI: true})
	if err != nil {
		t.Fatalf("检查失败：%v", err)
	}
	const hint = "--ci 需与 --init 配合（先生成模板再在 CI 中执行 check）"
	if len(result.Messages) < 2 || result.Messages[0] != hint {
		t.Errorf("--ci 单独用时没有那行提示：%q", result.Messages)
	}
}

func TestRunCommandPrepareProjectErrorIsLoud(t *testing.T) {
	deps := commandDeps(newMemFS(), t.TempDir())
	deps.PrepareProject = func(string, *string) (*models.ProjectProfile, error) {
		return nil, errors.New("目录不存在")
	}
	if _, err := checker.RunCommand(deps, checker.CommandOptions{Location: "/nope"}); err == nil {
		t.Error("prepare_project 失败时 RunCommand 没有如实回错")
	}
}

// TestCommandResultKeyOrder 保序对象的键序是契约（HTTP 响应体 / 客户端壳都按它读）。
func TestCommandResultKeyOrder(t *testing.T) {
	result := checker.CommandResult{Mode: "run", Lines: []string{"a"}, Messages: []string{"b"}}
	obj := result.ToObject()
	want := []string{"mode", "exit_code", "check_ok", "init_path", "ci_path", "lines", "messages"}
	got := []string{}
	for _, field := range obj.Fields() {
		got = append(got, field.Key)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("键序变了：%v（期望 %v）", got, want)
	}
	if _, ok := obj.Get("lines"); !ok {
		t.Error("lines 字段丢了")
	}
	if fields := obj.Fields(); fields[5].Value.([]any)[0] != "a" {
		t.Error("lines 的值不对")
	}
}

// ── 假件 ────────────────────────────────────────────────────────────────────
type memFS struct {
	files map[string]string
	dirs  map[string]bool
}

func newMemFS() *memFS {
	return &memFS{files: map[string]string{}, dirs: map[string]bool{}}
}

func (m *memFS) Exists(path string) bool {
	if _, ok := m.files[path]; ok {
		return true
	}
	return m.dirs[path]
}

func (m *memFS) ReadText(path string) (string, error) {
	text, ok := m.files[path]
	if !ok {
		return "", errors.New("No such file or directory")
	}
	return text, nil
}

func (m *memFS) WriteText(path string, text string) error {
	m.files[path] = text
	return nil
}

func (m *memFS) Mkdir(path string, parents bool, existOK bool) error {
	m.dirs[path] = true
	return nil
}

// commandDeps 造一份"只跑命令体"的注入面（判据层那一半用不到，给最小实现）。
func commandDeps(fs checker.FS, root string) checker.Deps {
	return checker.Deps{
		Run: func([]string, string, int) (*verify.RunResult, error) {
			return nil, errors.New("命令体不该起进程")
		},
		HTTPOk: func(int, string, *int) (int, error) { return -1, nil },
		FS:     fs,
		SafeLoad: func(string) (any, error) {
			return pyjson.NewObject(), nil
		},
		SafeDump:       func(any) string { return "" },
		FindCompose:    func(string) *string { return nil },
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
		WithFile:       func(base []string, _ *string) []string { return base },
		ComposeHealthy: func(string) (bool, []string) { return true, nil },
		PortReachable:  func(int) (bool, error) { return false, nil },
		SystemdRunning: func() (bool, error) { return false, nil },
		ParsePodStates: func(string) []verify.PodState { return nil },
		MatchPods:      func(pods []verify.PodState, _ string) []verify.PodState { return pods },
		VerifyHelm:     func([]models.HealthTarget) (bool, []string, error) { return true, nil, nil },
		PrepareProject: func(location string, _ *string) (*models.ProjectProfile, error) {
			return &models.ProjectProfile{Root: location, DeployMethod: "compose"}, nil
		},
		GateEnv: func(string) string { return "1" },
	}
}
