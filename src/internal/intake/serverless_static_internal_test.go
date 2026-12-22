package intake_test

// M5 · A1（serverless 只改提示）与 A4（纯静态站）的判据。
//
// 这两张卡都落在「接入期画像」上，所以用**真临时目录 + 生产装配**（intake.System，
// 闸门默认关着 ⇒ 不起任何子进程、不出网）来钉，与 nested_root_test.go 同一手法。
//
// 反证要求（挖空后必须变红）：
//   - A1：把 serverlessNote 换回老文案 ⇒ 文案断言红；
//   - A4：删掉 looksLikeStaticSite 那支（或把 staticHint 恒置 false）⇒ 静态目录断言红；
//     把判据放宽成「见到 index.html 就算」⇒ 有 package.json 那条反证红。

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

// TestServerlessSaysMiaoshouDoesNotDeployServerless A1：文案要**说死结论**并给三条出路。
func TestServerlessSaysMiaoshouDoesNotDeployServerless(t *testing.T) {
	root := t.TempDir()
	touch(t, filepath.Join(root, "serverless.yml"))

	deps := intake.System(intake.SystemOptions{})
	profile, err := deps.BuildProfile(root, nil, nil)
	if err != nil {
		t.Fatalf("BuildProfile 不该报错：%v", err)
	}
	joined := strings.Join(profile.Warnings, "\n")
	// ① 结论说死：妙手**不做** serverless 部署（而不是含糊的「不支持」）
	if !strings.Contains(joined, "妙手不做 serverless 部署") {
		t.Fatalf("缺少「妙手不做 serverless 部署」这句结论：%v", profile.Warnings)
	}
	// ② 点出是哪个标记文件命中的（用户要能对上自己的项目）
	if !strings.Contains(joined, "serverless.yml") {
		t.Errorf("文案要点出命中的标记文件：%v", profile.Warnings)
	}
	// ③ 三条出路：平台 CLI 的三个真实命令 + 静态站本地起法 + 容器形态
	for _, want := range []string{"vercel deploy", "netlify deploy", "serverless deploy",
		"python -m http.server", "docker-compose.yml"} {
		if !strings.Contains(joined, want) {
			t.Errorf("三条出路里缺少「%s」：%v", want, profile.Warnings)
		}
	}
	// ④ 老文案（只说「不支持」）不许再出现
	if strings.Contains(joined, "无服务器部署形态不支持") {
		t.Errorf("旧文案还在（A1 就是要改掉它）：%v", profile.Warnings)
	}
}

// TestServerlessNamesTheMarkerThatHit A1：四个标记文件都各自能命中，且**声明序**优先。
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
	// 声明序：两个标记都在时只提**第一个**（serverless.yml 在 vercel.json 之前）。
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

// TestStaticSiteIsLocalWithStaticSteps A4：只有 index.html / 静态资源、没有任何构建标记 ⇒
// 建议 python -m http.server（或 npx serve），形态仍记 local（**不新增枚举值**），
// 端口**不猜**（不返回推断端口）。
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
	// 不猜端口：占位符是 <port>，画像里**不许**冒出任何推断端口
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

// TestStaticSiteNeedsIndexHTML A4 反证①：只有静态资源、**没有 index.html** ⇒ 不是静态站
// （认不出就老实说认不出，别给一条起不来的服务器命令）。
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

// TestNodeProjectDoesNotTakeTheStaticBranch A4 反证②：有 package.json ⇒ **不走**静态那支
// （它有自己的 node 步骤：安装依赖 → 构建 → dev/serve）。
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

// TestComposeProjectWithIndexHTMLStaysCompose A4 反证③：**有构建标记**（docker-compose.yml）
// 的项目即使根目录有 index.html，也**不许**被认成静态站 —— 判据的前提是「没有任何构建标记」。
//
// 这一条是「把 unknown 前提去掉」那个挖空的反证：光有「静态目录能认出来」还不够，
// 必须证明"认出来"这件事**没有越过形态识别的优先级**。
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

// TestEmptyDirIsNotAStaticSite A4 反证④：空目录不是静态站（它会得到「目录还是空的」那句）。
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
