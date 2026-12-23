package deployed

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// 不经过金标的那几条（金标注入掉了、或者属于"常数/小工具"）在这里钉住：
// 退出码语义、删目录、文件名归一化、Python 字符串语义、以及 compose 候选顺序。

func TestSpawnProbeSecondsIsPinned(t *testing.T) {
	// 这个数字会出现在界面文案里（"命令执行了，但 1.2s 内就退出了"），也决定"点启动"要等多久。
	// 太短会把正常服务误判成秒死，太长则每次都多等 —— 改动必须是有意的。
	if SpawnProbeSeconds != 1.2 {
		t.Fatalf("SpawnProbeSeconds 变了：%v（Python `_SPAWN_PROBE_S` 是 1.2）", SpawnProbeSeconds)
	}
}

func TestDefaultRunnerExitCodeSemantics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 sh 造退出码/超时，Windows 上不跑")
	}
	// 成功：输出去掉首尾空白（Python `(...).strip()`）
	code, out := defaultRunner([]string{"sh", "-c", "echo hi"}, "", 10*time.Second)
	if code != 0 || out != "hi" {
		t.Fatalf("成功路径不对：(%d, %q)", code, out)
	}
	// 非零退出码**不算错**（与 Python 一致：调用方自己看 returncode）
	code, _ = defaultRunner([]string{"sh", "-c", "exit 3"}, "", 10*time.Second)
	if code != 3 {
		t.Fatalf("退出码应为 3，实得 %d", code)
	}
	// 找不到命令 → -1 + 人话
	code, out = defaultRunner([]string{"definitely-not-a-real-binary-42"}, "", 10*time.Second)
	if code != -1 || !strings.HasPrefix(out, "找不到命令：definitely-not-a-real-binary-42") {
		t.Fatalf("找不到命令的分支不对：(%d, %q)", code, out)
	}
	// 超时 → -2
	code, out = defaultRunner([]string{"sh", "-c", "sleep 5"}, "", time.Second)
	if code != -2 || out != "命令超时（1s）" {
		t.Fatalf("超时分支不对：(%d, %q)", code, out)
	}
}

func TestRemoveTreeIsIdempotent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, why := RemoveTree(root)
	if !ok || why != "" {
		t.Fatalf("删目录失败：ok=%v why=%q", ok, why)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("目录还在：%v", err)
	}
	// 路径不存在 = 已经删掉了（幂等）
	if ok, _ := RemoveTree(root); !ok {
		t.Fatal("删一个不存在的目录应当是成功（幂等）")
	}
}

func TestSlugMatchesReferenceImplementation(t *testing.T) {
	cases := map[string]string{
		"":                 "app",
		"   ":              "app",
		"test":             "test",
		"my project":       "my-project",
		"D:\\test 2":       "D-test-2",
		"a/b\\c":           "a-b-c",
		"--weird--":        "weird",
		".hidden.":         "hidden",
		"中文名字":             "app",
		"keep_under.score": "keep_under.score",
	}
	for input, want := range cases {
		if got := slug(input); got != want {
			t.Errorf("slug(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestHeadTailCharsAreRuneBased(t *testing.T) {
	text := "中文abc"
	if headChars(text, 2) != "中文" {
		t.Fatalf("headChars 应按字符：%q", headChars(text, 2))
	}
	if tailChars(text, 2) != "bc" {
		t.Fatalf("tailChars 应按字符：%q", tailChars(text, 2))
	}
	if headChars(text, 99) != text || tailChars(text, 99) != text {
		t.Fatal("超出长度应原样返回")
	}
	if tailChars(text, 0) != "" {
		t.Fatal("tailChars(0) 应为空串")
	}
}

func TestDecodeUTF8ReplaceNeverPanics(t *testing.T) {
	if got := decodeUTF8Replace([]byte("ok")); got != "ok" {
		t.Fatalf("合法 UTF-8 应原样：%q", got)
	}
	raw := []byte{'a', 0xff, 'b'}
	if got := decodeUTF8Replace(raw); !strings.Contains(got, "a") || !strings.Contains(got, "b") {
		t.Fatalf("非法字节要被替换而不是丢弃：%q", got)
	}
}

func TestLooksLikeURLAndScriptArgv(t *testing.T) {
	for _, text := range []string{"https://x/y.git", "  HTTPS://x", "git@github.com:a/b.git",
		"ssh://h/p", "git://h/p", "file:///tmp/x"} {
		if !LooksLikeURL(text) {
			t.Errorf("%q 应被认成仓库/网址", text)
		}
	}
	for _, text := range []string{"", "/tmp/x", "D:\\test", "C:/a/b"} {
		if LooksLikeURL(text) {
			t.Errorf("%q 不该被认成网址", text)
		}
	}
	checks := map[string][]string{
		"run.ps1": {"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "run.ps1"},
		"run.bat": {"cmd.exe", "/c", "run.bat"},
		"run.cmd": {"cmd.exe", "/c", "run.cmd"},
		"run.sh":  {"run.sh"},
	}
	for input, want := range checks {
		got := ScriptArgv(input)
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("ScriptArgv(%q) = %v，期望 %v", input, got, want)
		}
	}
}

func TestComposeCandidateOrderIsContract(t *testing.T) {
	// 顺序即优先级（`services/compose.py` 的 `_candidates()`）：探到第一个能用的就用它。
	want := []string{"docker compose", "docker-compose", "podman compose", "nerdctl compose"}
	got := []string{}
	for _, base := range ComposeCandidates {
		got = append(got, strings.Join(base, " "))
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("compose 候选顺序变了：%v", got)
	}
}

func TestProbeComposeTriesShortThenPlain(t *testing.T) {
	seen := []string{}
	probe := func(argv []string, timeout time.Duration) (int, string, error) {
		seen = append(seen, strings.Join(argv, " "))
		if strings.Join(argv, " ") == "docker compose version" {
			return 0, "Docker Compose version v2.20.0", nil
		}
		return 1, "unknown flag: --short", nil
	}
	got, err := ProbeCompose(probe)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "docker compose" {
		t.Fatalf("应回落到 docker compose，实得 %v", got)
	}
	want := []string{"docker compose version --short", "docker compose version"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("探测顺序应为 %v，实得 %v", want, seen)
	}
}

func TestProbeComposeNerdctlUsesHelpOnly(t *testing.T) {
	seen := []string{}
	probe := func(argv []string, timeout time.Duration) (int, string, error) {
		seen = append(seen, strings.Join(argv, " "))
		if strings.HasPrefix(strings.Join(argv, " "), "nerdctl compose") {
			return 0, "Usage", nil
		}
		return -1, "", nil
	}
	got, _ := ProbeCompose(probe)
	if strings.Join(got, " ") != "nerdctl compose" {
		t.Fatalf("应探到 nerdctl compose，实得 %v", got)
	}
	last := seen[len(seen)-1]
	if last != "nerdctl compose --help" {
		t.Fatalf("nerdctl 的探法应是 --help（它没有 compose version 子命令），实得 %q", last)
	}
}

func TestComposeCommandFallsBackWhenProbeErrors(t *testing.T) {
	env := Env{Probe: func(argv []string, timeout time.Duration) (int, string, error) {
		return 0, "", os.ErrPermission
	}}
	got := env.ComposeCommand("")
	if strings.Join(got, " ") != strings.Join(LegacyCompose, " ") {
		t.Fatalf("探测本身出错应退回 %v，实得 %v", LegacyCompose, got)
	}
}

// 编译期证明：`internal/proc.Child` 就是本层要的那个句柄（不需要适配层）。
var _ Child = (*proc.Child)(nil)
