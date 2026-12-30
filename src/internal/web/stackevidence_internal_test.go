package web

// v0.56.70（用户第 2 条）：**编排声明层（L2）的接线判据** —— 真文件、真 YAML 解析。
//
// 为什么必须走真文件：`stackid` 的映射表已经被它自己的单测钉住了，但"这份证据到底有没有
// 从工程目录里读出来"是**接线**问题 —— 让 `profile.ComposeFile` / `profile.Dockerfile`
// 传参传错、或忘了接 `selfcheck.ComposeFacts`，纯函数单测照样全绿。
//
// 反证：把 `stackEvidence` 里的 `selfcheck.ComposeFacts(...)` 那一句删掉/换成空切片 ⇒ 本文件必红。

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/selfcheck"
)

func strPtrP3(text string) *string { return &text }

// p3Options 造一份"只装了读盘面"的 Runner 选项（够 `stackEvidence` 用：自检的 FS+YAML、
// 以及 `intake.DetectFS.ReadText` 读 Dockerfile）。
func p3Options() SessionRunnerOptions {
	return SessionRunnerOptions{
		Selfcheck: selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }}),
	}
}

func TestStackEvidenceReadsComposeImagesFromDisk(t *testing.T) {
	root := t.TempDir()
	compose := filepath.Join(root, "docker-compose.yml")
	body := "services:\n" +
		"  cache:\n" +
		"    image: redis:7-alpine\n" +
		"    ports:\n" +
		"      - \"6379:6379\"\n" +
		"  proxy:\n" +
		"    image: nginx:1.27-alpine\n"
	if err := os.WriteFile(compose, []byte(body), 0o644); err != nil {
		t.Fatalf("写 compose 失败：%v", err)
	}
	profile := &models.ProjectProfile{Root: root, Stack: "unknown", DeployMethod: "compose",
		ComposeFile: strPtrP3(compose)}

	opts := p3Options()
	// `intake.DetectFS` 在这个测试里用不上（只读 Dockerfile 时才用），留空即可
	evidence := stackEvidence(opts, profile)

	if len(evidence.Images) != 2 || evidence.Images[0] != "redis:7-alpine" ||
		evidence.Images[1] != "nginx:1.27-alpine" {
		t.Fatalf("镜像表应当按 compose 顺序读到 2 条，实际 %#v", evidence.Images)
	}
	if len(evidence.Stacks) != 2 || evidence.Stacks[0] != "redis" || evidence.Stacks[1] != "nginx" {
		t.Errorf("镜像族名应当 2 条（redis/nginx），实际 %#v", evidence.Stacks)
	}
	if len(evidence.Sources) != 1 || evidence.Sources[0] != "compose:"+compose {
		t.Errorf("来源标签应当指回那份 compose，实际 %#v", evidence.Sources)
	}
	// 反证（判别性）：`profile.ComposeFile` 为 nil 时**一条都读不到** ——
	// 说明这些镜像确实是"从这份文件读出来的"，不是凭空来的。
	empty := stackEvidence(opts, &models.ProjectProfile{Root: root, Stack: "unknown"})
	if !empty.IsEmpty() {
		t.Errorf("没有 compose 声明时不该有证据，实际 %#v", empty)
	}
}

func TestStackEvidenceHandlesMissingAndBrokenCompose(t *testing.T) {
	root := t.TempDir()
	opts := p3Options()
	// ① 文件不在（profile 指着一个不存在的路径）—— `selfcheck.ComposeFacts` 的失败档
	missing := filepath.Join(root, "nope.yml")
	evidence := stackEvidence(opts, &models.ProjectProfile{ComposeFile: strPtrP3(missing)})
	if !evidence.IsEmpty() {
		t.Errorf("文件不在时应当空证据，实际 %#v", evidence)
	}
	// ② YAML 坏
	broken := filepath.Join(root, "broken.yml")
	if err := os.WriteFile(broken, []byte("services: [\n  - 这不是 YAML\n"), 0o644); err != nil {
		t.Fatalf("写坏 YAML 失败：%v", err)
	}
	evidence = stackEvidence(opts, &models.ProjectProfile{ComposeFile: strPtrP3(broken)})
	if !evidence.IsEmpty() {
		t.Errorf("YAML 坏时应当空证据（不许硬猜），实际 %#v", evidence)
	}
	// ③ 文件在但一个 `image:` 都没有
	noImage := filepath.Join(root, "no-image.yml")
	if err := os.WriteFile(noImage, []byte("services:\n  app:\n    build: .\n"), 0o644); err != nil {
		t.Fatalf("写 compose 失败：%v", err)
	}
	evidence = stackEvidence(opts, &models.ProjectProfile{ComposeFile: strPtrP3(noImage)})
	if !evidence.IsEmpty() {
		t.Errorf("没有 image: 时应当空证据，实际 %#v", evidence)
	}
}

// TestTerminalPayloadCarriesStackEvidence 是**源码级接线守卫**（照 `run_internal_test.go` 的风格）：
// 两个终态（正常收尾 / 被自检挡住）都要带上 `stack_evidence` 这一格，而且值来自 `stackEvidence(...)`
// —— 少了一处，用户就会在那一档看到 `—`（这正是用户报的现象）。
func TestTerminalPayloadCarriesStackEvidence(t *testing.T) {
	source := readRunSource(t)
	if got := countText(source, `pyjson.F("stack_evidence", evidence.Object())`); got != 3 {
		t.Errorf("三个终态都要带 stack_evidence（正常收尾 + 自检挡住 + 四 Agent 收尾），实际 %d 处", got)
	}
	if !containsText2(source, "evidence := stackEvidence(opts, profile)") {
		t.Error("缺少 stackEvidence 的调用点（证据必须在 PrepareProject 之后、两个终态之前算一次）")
	}
	if !containsText2(source, `_, images := selfcheck.ComposeFacts(opts.Selfcheck, path)`) {
		t.Error("L2 的镜像必须复用 selfcheck.ComposeFacts（第二个返回值就是镜像表）")
	}
	if !containsText2(source, "Images: evidence.Images,") {
		t.Error("镜像还要落进 BackfillInput（否则「我的项目」详情卡的镜像照旧空）")
	}
}

func readRunSource(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	return string(raw)
}

func countText(text string, want string) int {
	count, index := 0, 0
	for {
		next := indexOf(text[index:], want)
		if next < 0 {
			return count
		}
		count++
		index += next + len(want)
	}
}

func containsText2(text string, want string) bool { return indexOf(text, want) >= 0 }

func indexOf(text string, want string) int {
	for i := 0; i+len(want) <= len(text); i++ {
		if text[i:i+len(want)] == want {
			return i
		}
	}
	return -1
}
