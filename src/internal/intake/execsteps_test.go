package intake_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

// M6 · N5：`DeriveExecSteps` —— "可执行步骤"的唯一推导点（docs/dev/deploy-coverage-plan.md §4.7）。
//
// 这一层是**防分叉的落点**：`directexec` 一条命令都不许自己拼，所以"跑什么"必须在这里定。
// 判据三条：
//
//	① compose：argv/env 来自 `compose.Invocation`（与 verify / deployed 同一份）；
//	② local：装依赖 → 构建（有才跑）→ 起服务，**顺序即契约**；
//	③ 推导不出唯一命令的地方**如实回错**（不猜）。
func execDeps() intake.Deps { return intake.System(intake.SystemOptions{Config: map[string]any{}}) }

func profileFor(method string, root string, stack string) *models.ProjectProfile {
	return &models.ProjectProfile{
		Root: root, Stack: stack, Stacks: []string{stack}, DeployMethod: method,
		LocalSteps: []string{}, HealthTargets: []models.HealthTarget{}, Warnings: []string{},
	}
}

func writeFileForTest(t *testing.T, path string, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ① compose：一步，argv 出自 compose.Invocation。
func TestDeriveExecStepsComposeUsesInvocation(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "compose.yaml")
	writeFileForTest(t, file, "services:\n  web:\n    image: nginx\n")
	profile := profileFor("compose", root, "node")
	profile.ComposeFile = &file

	steps, err := execDeps().DeriveExecSteps(profile, 0)
	if err != nil {
		t.Fatalf("compose 该能推导：%v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("compose 只有一步，实际 %d", len(steps))
	}
	joined := strings.Join(steps[0].Argv, " ")
	if !strings.HasSuffix(joined, " up -d") {
		t.Fatalf("该以 up -d 结尾：%q", joined)
	}
	if !strings.Contains(joined, "-f "+file) {
		t.Fatalf("该带 -f 主文件：%q", joined)
	}
	if steps[0].Background {
		t.Fatal("compose up -d 是短命命令")
	}
}

// ① 的反证：没有主文件 ⇒ 回错，不编。
func TestDeriveExecStepsComposeWithoutFileIsLoud(t *testing.T) {
	profile := profileFor("compose", t.TempDir(), "node")
	if _, err := execDeps().DeriveExecSteps(profile, 0); err == nil {
		t.Fatal("没有主 compose 文件时不许编一条命令出来")
	}
}

// ② local/node：装依赖 → 构建（有 build 才跑）→ 起服务。
func TestDeriveExecStepsNodeOrder(t *testing.T) {
	root := t.TempDir()
	writeFileForTest(t, filepath.Join(root, "package.json"),
		"{\"scripts\": {\"build\": \"vite build\", \"dev\": \"vite\"}}")
	profile := profileFor("local", root, "node")
	profile.LocalHint = "node"

	steps, err := execDeps().DeriveExecSteps(profile, 0)
	if err != nil {
		t.Fatalf("node 该能推导：%v", err)
	}
	want := []string{"npm install", "npm run build", "npm run dev"}
	if len(steps) != len(want) {
		t.Fatalf("该有 %d 步，实际 %d：%+v", len(want), len(steps), steps)
	}
	for index, step := range steps {
		if got := strings.Join(step.Argv, " "); got != want[index] {
			t.Fatalf("第 %d 步该是 %q，实际 %q", index, want[index], got)
		}
	}
	if !steps[len(steps)-1].Background {
		t.Fatal("最后一步（起服务）必须常驻")
	}
}

// ② 的反证：没有 build 脚本 ⇒ 不凭空多一步构建。
func TestDeriveExecStepsNodeSkipsBuildWithoutScript(t *testing.T) {
	root := t.TempDir()
	writeFileForTest(t, filepath.Join(root, "package.json"),
		"{\"scripts\": {\"dev\": \"vite\"}}")
	profile := profileFor("local", root, "node")
	profile.LocalHint = "node"

	steps, err := execDeps().DeriveExecSteps(profile, 0)
	if err != nil {
		t.Fatalf("该能推导：%v", err)
	}
	for _, step := range steps {
		if strings.Contains(strings.Join(step.Argv, " "), "build") {
			t.Fatalf("package.json 没有 build 脚本，不该跑构建：%+v", step.Argv)
		}
	}
}

// ② 的反证：没有启动脚本 ⇒ 回错（纯库项目不能假装能部署）。
func TestDeriveExecStepsNodeWithoutRunScriptIsLoud(t *testing.T) {
	root := t.TempDir()
	writeFileForTest(t, filepath.Join(root, "package.json"), "{\"scripts\": {}}")
	profile := profileFor("local", root, "node")
	profile.LocalHint = "node"
	if _, err := execDeps().DeriveExecSteps(profile, 0); err == nil {
		t.Fatal("没有 dev/start/serve 脚本时必须回错")
	}
}

// ③ 不猜：maven/gradle 的 `target/*.jar` 要构建后才知道 ⇒ 如实拒绝。
func TestDeriveExecStepsRefusesMavenByDesign(t *testing.T) {
	root := t.TempDir()
	writeFileForTest(t, filepath.Join(root, "pom.xml"), "<project/>")
	profile := profileFor("local", root, "java")
	profile.LocalHint = "maven"
	_, err := execDeps().DeriveExecSteps(profile, 0)
	if err == nil {
		t.Fatal("maven 的启动命令要构建后才知道 jar 名，本档不许猜")
	}
	if !strings.Contains(err.Error(), "不猜") {
		t.Fatalf("错误该说清是「不猜」原则，实际 %q", err.Error())
	}
}

// ③ 纯静态站：端口不猜（没给 --port ⇒ 回错）。
func TestDeriveExecStepsStaticNeedsPort(t *testing.T) {
	root := t.TempDir()
	writeFileForTest(t, filepath.Join(root, "index.html"), "<html></html>")
	profile := profileFor("local", root, "unknown")
	profile.LocalHint = intake.LocalHintStatic

	if _, err := execDeps().DeriveExecSteps(profile, 0); err == nil {
		t.Fatal("静态站没有端口时必须回错（不替你猜端口）")
	}
	steps, err := execDeps().DeriveExecSteps(profile, 8080)
	if err != nil {
		t.Fatalf("给了端口该能推导：%v", err)
	}
	if got := strings.Join(steps[0].Argv, " "); !strings.Contains(got, "8080") {
		t.Fatalf("端口该进命令：%q", got)
	}
}

// ③ 三形态之外：如实拒绝。
func TestDeriveExecStepsRefusesOtherForms(t *testing.T) {
	for _, method := range []string{"k8s", "helm", "systemd", "dockerfile", "unknown"} {
		profile := profileFor(method, t.TempDir(), "node")
		if _, err := execDeps().DeriveExecSteps(profile, 0); err == nil {
			t.Fatalf("%s 不在三形态里，必须拒绝", method)
		}
	}
}

// script 形态：走 shellenv.ScriptArgv（与脚本形态那人读的那条同一实现）。
func TestDeriveExecStepsScriptUsesShellPlan(t *testing.T) {
	root := t.TempDir()
	writeFileForTest(t, filepath.Join(root, "deploy.sh"), "#!/bin/sh\necho hi\n")
	profile := profileFor("script", root, "unknown")

	steps, err := execDeps().DeriveExecSteps(profile, 0)
	if err != nil {
		// 这台机器上可能一个 sh 都没有（洁净 Windows 无 Git Bash）：那是环境事实，如实跳过。
		t.Skipf("本机没有可用的 shell（如实跳过）：%v", err)
	}
	if len(steps) != 1 || !steps[0].Background {
		t.Fatalf("script 该是一步常驻：%+v", steps)
	}
	if !strings.Contains(strings.Join(steps[0].Argv, " "), "deploy.sh") {
		t.Fatalf("argv 该指向那个脚本：%v", steps[0].Argv)
	}
}
