package intake_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
)

// touch 写一个空文件（自动建父目录）。
func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(""), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

func TestServerlessSaysMiaoshouDoesNotDeployServerless(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "serverless.yml"))

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	joined := strings.Join(profile.Warnings, "\n")
	if !strings.Contains(joined, "妙手不做 serverless 部署") {
		t.Fatalf("缺少「妙手不做 serverless 部署」这句结论：%v", profile.Warnings)
	}
	if !strings.Contains(joined, "serverless.yml") {
		t.Errorf("文案要点出命中的标记文件：%v", profile.Warnings)
	}
	for _, want := range []string{"vercel deploy", "netlify deploy", "serverless deploy",
		"python -m http.server", "docker-compose.yml"} {
		if !strings.Contains(joined, want) {
			t.Errorf("三条出路里缺少「%s」：%v", want, profile.Warnings)
		}
	}
	if strings.Contains(joined, "无服务器部署形态不支持") {
		t.Errorf("旧文案还在（A1 就是要改掉它）：%v", profile.Warnings)
	}
}

func TestServerlessNamesTheMarkerThatHit(t *testing.T) {
	deps := intake.System(intake.SystemOptions{})
	for _, marker := range intake.ServerlessMarkers {
		root := t.TempDir()
		touch(t, filepath.Join(root, marker))
		profile, err := deps.BuildProfile(root, nil, nil)
		if err != nil {
			t.Fatalf("BuildProfile(%s) 不该报错：%v", marker, err)
		}
		joined := strings.Join(profile.Warnings, "\n")
		if !strings.Contains(joined, "检测到 serverless 配置（"+marker+"）") {
			t.Errorf("%s 命中后文案没有点名它：%v", marker, profile.Warnings)
		}
	}
	root := t.TempDir()
	touch(t, filepath.Join(root, "vercel.json"))
	touch(t, filepath.Join(root, "serverless.yml"))
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	joined := strings.Join(profile.Warnings, "\n")
	if !strings.Contains(joined, "（serverless.yml）") {
		t.Errorf("应当按声明序命中 serverless.yml：%v", profile.Warnings)
	}
	if strings.Contains(joined, "（vercel.json）") {
		t.Errorf("命中第一个就该 break，不该再提 vercel.json：%v", profile.Warnings)
	}
}

func TestStaticSiteIsLocalWithStaticSteps(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "index.html"))
	touch(t, filepath.Join(root, "assets", "app.js"))
	touch(t, filepath.Join(root, "style.css"))

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.DeployMethod != "local" {
		t.Fatalf("纯静态站应当记作 local（不新增枚举值），实际 %q", profile.DeployMethod)
	}
	if profile.LocalHint != intake.LocalHintStatic {
		t.Errorf("local 子类应当是 %q，实际 %q", intake.LocalHintStatic, profile.LocalHint)
	}
	steps := strings.Join(profile.LocalSteps, "\n")
	if !strings.Contains(steps, "python -m http.server") {
		t.Errorf("静态站应当建议 python -m http.server，实际步骤：%v", profile.LocalSteps)
	}
	if !strings.Contains(steps, "npx serve") {
		t.Errorf("应当给出 npx serve 这条备选，实际步骤：%v", profile.LocalSteps)
	}
	for _, target := range profile.HealthTargets {
		if target.Port != nil {
			t.Errorf("静态站不许猜端口，实际给了 %d", *target.Port)
		}
	}
	// 「本地构建命令需人工确认」对静态站是假话（它没有构建步骤）
	if strings.Contains(strings.Join(profile.Warnings, "\n"), intake.WarnNoStack) {
		t.Errorf("静态站不该说「未识别到技术栈标记文件，本地构建命令需人工确认」：%v", profile.Warnings)
	}
}

func TestStaticSiteNeedsIndexHTML(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "style.css"))
	touch(t, filepath.Join(root, "logo.png"))

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.DeployMethod != "unknown" {
		t.Errorf("没有 index.html 就不是静态站，形态应当仍是 unknown，实际 %q", profile.DeployMethod)
	}
	if profile.LocalHint == intake.LocalHintStatic {
		t.Errorf("没有 index.html 不许判成静态站：local_hint=%q", profile.LocalHint)
	}
}

func TestNodeProjectDoesNotTakeTheStaticBranch(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "index.html"))
	if err := os.WriteFile(filepath.Join(root, "package.json"),
		[]byte("{\"name\":\"web\",\"scripts\":{\"dev\":\"vite\",\"build\":\"vite build\"}}"), 0o644); err != nil {
		t.Fatalf("写 package.json 失败：%v", err)
	}

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.DeployMethod != "local" {
		t.Fatalf("node 服务型项目应当记 local，实际 %q", profile.DeployMethod)
	}
	if profile.LocalHint != "node" {
		t.Errorf("有 package.json 时子类应当是 node，实际 %q", profile.LocalHint)
	}
	steps := strings.Join(profile.LocalSteps, "\n")
	if strings.Contains(steps, "python -m http.server") {
		t.Errorf("有 package.json 不许走静态那支：%v", profile.LocalSteps)
	}
	if !strings.Contains(steps, "run dev") {
		t.Errorf("node 项目应当给 node 自己的步骤：%v", profile.LocalSteps)
	}
}

func TestComposeProjectWithIndexHTMLStaysCompose(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "index.html"))
	touch(t, filepath.Join(root, "docker-compose.yml"))

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.DeployMethod != "compose" {
		t.Fatalf("有 docker-compose.yml 就应当仍是 compose（形态优先级压过静态判据），实际 %q",
			profile.DeployMethod)
	}
	if profile.LocalHint == intake.LocalHintStatic {
		t.Errorf("compose 项目不许被标成静态站：local_hint=%q", profile.LocalHint)
	}
	for _, step := range profile.LocalSteps {
		if strings.Contains(step, "http.server") {
			t.Errorf("compose 项目不许给静态服务器步骤：%v", profile.LocalSteps)
		}
	}
}

func TestEmptyDirIsNotAStaticSite(t *testing.T) {
	root := t.TempDir()
	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	if profile.DeployMethod != "unknown" {
		t.Errorf("空目录不是静态站，形态应当 unknown，实际 %q", profile.DeployMethod)
	}
	if profile.LocalHint == intake.LocalHintStatic {
		t.Errorf("空目录不许判成静态站：local_hint=%q", profile.LocalHint)
	}
}
