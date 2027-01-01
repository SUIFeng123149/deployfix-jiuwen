package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSecretsDirFallsBackToDefaultHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("拿不到 home")
	}
	got := SecretsDir(nil, "")
	want := filepath.Join(home, ".deployfix", Dirname)
	if got != want {
		t.Fatalf("SecretsDir(nil, \"\") = %q，期望 %q", got, want)
	}
	if other := SecretsDir(map[string]any{"secrets": "不是字典"}, "X"); other != filepath.Join("X", Dirname) {
		t.Fatalf("配置里 secrets 不是字典时应回落 appDir，实得 %q", other)
	}
	if section := SecretsDir(map[string]any{"secrets": map[string]any{"dir": 42}}, "X"); section != filepath.Join("X", Dirname) {
		t.Fatalf("dir 不是字符串时应回落 appDir，实得 %q", section)
	}
}

func TestSlugForEdgeCases(t *testing.T) {
	cases := map[[2]string]string{
		{"", ""}:           "project.env",
		{"/", ""}:          "project.env",
		{"   ", ""}:        "project.env",
		{"/a/.", ""}:       "a.env",
		{"/a/b/", ""}:      "b.env",
		{"/a/proj", "!!!"}: "proj.env",
		{"/a/proj", "--"}:  "proj.env",
		{"/a/x", "k-1"}:    "x-k-1.env",
	}
	for input, want := range cases {
		if got := SlugFor(input[0], input[1]); got != want {
			t.Errorf("SlugFor(%q,%q) = %q，期望 %q", input[0], input[1], got, want)
		}
	}
}

func TestMaskTextMapConvenience(t *testing.T) {
	got := MaskTextMap("口令 abcdefgh12 已保存", map[string]string{"P": "abcdefgh12"})
	if got != "口令 ••••gh12 已保存" {
		t.Fatalf("MaskTextMap 结果不对：%q", got)
	}
}

func TestMaskPatternsIsIdempotent(t *testing.T) {
	text := "MINIO_SECRET_KEY=qwerty123456"
	once := MaskPatterns(text)
	if twice := MaskPatterns(once); twice != once {
		t.Fatalf("脱敏应当是幂等的：%q → %q", once, twice)
	}
	if strings.Contains(once, "qwerty123456") {
		t.Fatalf("明文还在：%q", once)
	}
}

func TestPrivateKeyIsLooseOnRealFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 分支（Windows 上走 ACL）")
	}
	dir := t.TempDir()
	loose := filepath.Join(dir, "loose")
	if err := os.WriteFile(loose, []byte("KEY"), 0o644); err != nil {
		t.Fatal(err)
	}
	tight := filepath.Join(dir, "tight")
	if err := os.WriteFile(tight, []byte("KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := System()
	if value, known := PrivateKeyIsLoose(loose, env); !known || !value {
		t.Fatalf("0644 应判成「松」：(%v,%v)", value, known)
	}
	if value, known := PrivateKeyIsLoose(tight, env); !known || value {
		t.Fatalf("0600 应判成「紧」：(%v,%v)", value, known)
	}
	if _, known := PrivateKeyIsLoose(filepath.Join(dir, "nope"), env); known {
		t.Fatal("文件不存在应是「不知道」")
	}
	// 目录不算私钥文件（Python 的 `is_file()`）
	if _, known := PrivateKeyIsLoose(dir, env); known {
		t.Fatal("目录不该被当成私钥文件")
	}
}

func TestEnsurePrivateKeyOnRealPOSIXFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 分支")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path, []byte("KEY"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := EnsurePrivateKey(path, System())
	if result["ok"] != true || result["changed"] != true || result["mode"] != "chmod:0600" {
		t.Fatalf("收紧失败：%v", result)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，实得 %v", info.Mode().Perm())
	}
	again := EnsurePrivateKey(path, System())
	if again["ok"] != true || again["changed"] != false {
		t.Fatalf("已合规时应当「查过就算」：%v", again)
	}
}

func TestWindowsACLLooseOnRealDeviceText(t *testing.T) {
	whoamiOut := "\"hanxue\\22768\",\"S-1-5-21-2931782541-2890308036-2246484722-1001\"\r\n"
	for label, extra := range map[string]string{
		"收紧成功":        "",
		"仍有 Everyone": "                                                                   Everyone:(R)\r\n",
	} {
		root := t.TempDir()
		path := filepath.Join(root, `C:\Users\22768\id_ed25519`) // 路径里带冒号（模拟盘符）
		if err := os.WriteFile(path, []byte("KEY"), 0o600); err != nil {
			t.Fatal(err)
		}
		acl := path + " BUILTIN\\Administrators:(F)\r\n" +
			"                                                                   NT AUTHORITY\\SYSTEM:(F)\r\n" +
			"                                                                   HANXUE\\22768:(F)\r\n" +
			extra +
			"\r\n已成功处理 1 个文件; 处理 0 个文件时失败\r\n"
		env := Env{Windows: true, Goos: "windows"}
		env.Run = func(argv []string, timeout time.Duration) (int, string, error) {
			if strings.HasPrefix(strings.ToLower(filepath.Base(argv[0])), "whoami") {
				return 0, whoamiOut, nil
			}
			return 0, acl, nil
		}
		loose, known := PrivateKeyIsLoose(path, env)
		if !known {
			t.Fatalf("%s：判定应当是「知道」", label)
		}
		want := label == "仍有 Everyone"
		if loose != want {
			t.Errorf("%s：loose=%v，期望 %v（真机原文解析错了？）", label, loose, want)
		}
	}
}

func TestStoreIsPathUsesPathComponents(t *testing.T) {
	root := t.TempDir()
	store := Store{Env: Env{Goos: "linux"},
		Config: map[string]any{"secrets": map[string]any{"dir": filepath.Join(root, "sec")}},
		AppDir: root}
	for path, want := range map[string]bool{
		filepath.Join(root, "sec", "a.env"):     true,
		filepath.Join(root, "sec"):              true,
		filepath.Join(root, "sec", "deep", "x"): true,
		filepath.Join(root, "sec2", "a.env"):    false,
		filepath.Join(root, "other"):            false,
	} {
		if got := store.IsPath(path); got != want {
			t.Errorf("IsPath(%q) = %v，期望 %v", path, got, want)
		}
	}
}
