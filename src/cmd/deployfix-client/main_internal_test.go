package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/engine"
)

func TestClientArgvShapes(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"没有参数 ⇒ 默认开客户端", nil, []string{"client"}},
		{"只有开关 ⇒ 都归 `client`", []string{"--url-only"},
			[]string{"client", "--url-only"}},
		{"多个开关 ⇒ 顺序原样", []string{"--setup", "--stop-on-exit"},
			[]string{"client", "--setup", "--stop-on-exit"}},
		{"引擎自拉起 ⇒ 原样转发", []string{"engine", "serve", "127.0.0.1", "8988"},
			[]string{"engine", "serve", "127.0.0.1", "8988"}},
		{"装后自检 version ⇒ 原样转发", []string{"version"}, []string{"version"}},
		{"装后自检 templates --json ⇒ 原样转发",
			[]string{"templates", "--json"}, []string{"templates", "--json"}},
		{"更新 update --from … ⇒ 原样转发",
			[]string{"update", "--from", "x.zip", "--root", "D:\\r"},
			[]string{"update", "--from", "x.zip", "--root", "D:\\r"}},
		{"远程通道 agent --stdio ⇒ 原样转发",
			[]string{"agent", "--stdio"}, []string{"agent", "--stdio"}},
	}
	for _, item := range cases {
		got := clientArgv(item.args)
		if !reflect.DeepEqual(got, item.want) {
			t.Errorf("%s：clientArgv(%q) = %q（期望 %q）", item.name, item.args, got, item.want)
		}
	}
}

func TestClientNoticeOnlyOnTheInteractivePath(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"没有参数（双击）⇒ 说", nil, true},
		{"只有开关（`--url-only`）⇒ 说", []string{"--url-only"}, true},
		{"显式 `client` ⇒ 说", []string{"client"}, true},
		{"装后自检 `version` ⇒ **不说**", []string{"version"}, false},
		{"装后自检 `templates --json` ⇒ **不说**", []string{"templates", "--json"}, false},
		{"更新 `update --from …` ⇒ **不说**", []string{"update", "--from", "x.zip"}, false},
		{"引擎自拉起 ⇒ **不说**", []string{"engine", "serve", "127.0.0.1", "8988"}, false},
		{"远程通道 `agent --stdio` ⇒ **不说**", []string{"agent", "--stdio"}, false},
	}
	for _, item := range cases {
		if got := clientRunIsInteractive(clientArgv(item.args)); got != item.want {
			t.Errorf("%s：clientRunIsInteractive(clientArgv(%q)) = %v（期望 %v）",
				item.name, item.args, got, item.want)
		}
	}
}

func TestProductGateDefaultsOnlyFillMissingOnes(t *testing.T) {
	all := productGateNames()
	if len(all) == 0 {
		t.Fatal("缺省闸门名单是空的")
	}
	// 名单不许有重复（重复 = 同一个变量列两遍，"补了几个"就数不准了）。
	seen := map[string]bool{}
	for _, name := range all {
		if seen[name] {
			t.Errorf("名单里有重复项：%s", name)
		}
		seen[name] = true
	}
	// 名单里必须含装机链真正会撞上的那四道（少一道 = 那条路"装不动"）。
	for _, must := range []string{
		engine.EnvAllowSubprocess, engine.EnvAllowNetwork, engine.EnvAllowWrite,
		"DEPLOYFIX_INSTALL_ALLOW_WRITE", "DEPLOYFIX_INSTALL_ALLOW_SHORTCUT",
		"DEPLOYFIX_RELEASE_ALLOW_WRITE", "DEPLOYFIX_WININSTALL_ALLOW_REGISTRY",
		"DEPLOYFIX_LLM_ALLOW_NETWORK",
		"DEPLOYFIX_AGENT_ALLOW_WRITE", "DEPLOYFIX_INTAKE_ALLOW_CLONE",
		"DEPLOYFIX_INTAKE_ALLOW_LLM",
	} {
		if !seen[must] {
			t.Errorf("缺省名单里少了 %s（装机/更新那条路会回「未执行（闸门未开）」）", must)
		}
	}

	for _, name := range all {
		if value, present := os.LookupEnv(name); present {
			t.Cleanup(func() { _ = os.Setenv(name, value) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv(name) })
		}
		_ = os.Unsetenv(name)
	}

	opened := productGateDefaults()
	if !reflect.DeepEqual(opened, all) {
		t.Fatalf("缺省补齐结果不对：\n  得到 %q\n  期望 %q", opened, all)
	}
	for _, name := range all {
		if value, _ := os.LookupEnv(name); value != "1" {
			t.Errorf("%s 没被补成 1（=%q）", name, value)
		}
	}

	pinned := engine.EnvAllowWrite
	_ = os.Setenv(pinned, "")
	for _, name := range all {
		if name != pinned {
			_ = os.Unsetenv(name)
		}
	}
	opened = productGateDefaults()
	want := []string{}
	for _, name := range all {
		if name != pinned {
			want = append(want, name)
		}
	}
	if !reflect.DeepEqual(opened, want) {
		t.Fatalf("显式关掉的那一道不该被补：\n  得到 %q\n  期望 %q", opened, want)
	}
	if value, present := os.LookupEnv(pinned); !present || value != "" {
		t.Errorf("用户显式设过的 %s 被改动了（present=%v value=%q）", pinned, present, value)
	}
}

func TestProductGateNamesCoverEveryAllowGate(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))
	pattern := regexp.MustCompile(`(?m)^[ \t]*(?:const[ \t]+)?(EnvAllow[A-Za-z0-9]*)[ \t]*=[ \t]*"(DEPLOYFIX_[A-Z0-9_]+)"`)
	found := map[string]string{}
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			for _, match := range pattern.FindAllStringSubmatch(string(data), -1) {
				if _, seen := found[match[2]]; !seen {
					found[match[2]] = filepath.ToSlash(rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("扫 %s 失败：%v", top, err)
		}
	}
	if len(found) < 20 {
		t.Fatalf("只扫到 %d 道闸门 —— 判据没被走到（扫描面或正则坏了）", len(found))
	}

	names := map[string]bool{}
	for _, name := range productGateNames() {
		names[name] = true
	}
	exclusions := productGateExclusions()

	for env, where := range found {
		if names[env] {
			if _, alsoExcluded := exclusions[env]; alsoExcluded {
				t.Errorf("%s 同时在「补」与「不补」两张表里（%s）—— 一份决定只许写一处", env, where)
			}
			continue
		}
		if _, ok := exclusions[env]; ok {
			continue
		}
		t.Errorf("闸门 %s（%s）既不在 productGateNames() 也不在 productGateExclusions() 里 —— "+
			"产品入口不补它 = Go 版比 Python 版少做一截（补上，或在排除表里写明理由）", env, where)
	}
	for env := range exclusions {
		if _, ok := found[env]; !ok {
			t.Errorf("productGateExclusions() 里的 %s 在全树找不到 —— 过期条目（订正，别留着）", env)
		}
	}
	// 名单里的每一个都必须真在全树出现过（拼错名字 = 补了一个不存在的变量）。
	for env := range names {
		if _, ok := found[env]; !ok {
			t.Errorf("productGateNames() 里的 %s 在全树找不到对应常量（拼错了？）", env)
		}
	}
}

func TestClientDefaultArgvFailsLoudWhenGatesClosed(t *testing.T) {
	home := t.TempDir()
	out := &strings.Builder{}
	deps := cli.System(cli.SystemOptions{
		Version:    "9.9.9-test",
		ProgName:   "deployfix-client-test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Environ:    func(string) string { return "" },
		Stdout:     out,
		Stderr:     out,
	})
	code := cli.Run(deps, clientArgv(nil))
	if code == cli.ExitOK {
		t.Fatalf("闸门全关时 `client` 居然是 0（= 静默什么都没做）：%d %q", code, out.String())
	}
	if code != cli.ExitBusiness {
		t.Fatalf("退出码形状变了：%d（期望 %d = 业务失败）：%q", code, cli.ExitBusiness, out.String())
	}
	if !strings.Contains(out.String(), engine.EnvAllowSubprocess) {
		t.Errorf("闸门关着时没报出门的名字（%s）：%q", engine.EnvAllowSubprocess, out.String())
	}
}
