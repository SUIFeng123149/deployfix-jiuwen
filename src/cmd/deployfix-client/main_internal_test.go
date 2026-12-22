package main

// 第十六条轨道（产品入口）：`cmd/deployfix-client` 入口的**参数形状 / 闸门缺省形状**。
//
// 全部走注入面（`cli.SystemOptions.Environ` 给"全空环境"）—— **一次真窗口都不开**：
// 闸门关着时 `client` 命令在"起引擎"这一步就响了，`ChooseHost`（开窗那一步）根本走不到。
// 判据分三半：
//
//	① `clientArgv` 是纯函数 —— 四条形状逐条钉（尤其"具名命令原样转发"这一条：
//	   装机链整条都靠 `version` / `templates --json` / `update` / `engine serve` 调它）；
//	② 缺省闸门：只补缺的、设过的（哪怕空串）一个字不动、返回值就是真补的那几个；
//	③ 默认 argv 跑到底：闸门**全关**时必须是**非 0 + 闸门原文**（"双击没反应"与
//	   "响亮报错"是两件事，这一条钉的是后者 —— 它走的是命令树，不是入口补缺省那一层）。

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
		// ★ 引擎是**用自己**拉起来的（`engine.selfCommand`，`Frozen()==true`）：
		// 这条 argv 不认 ⇒ 引擎永远起不来（界面上表现为"窗口开了、一直转圈"）。
		{"引擎自拉起 ⇒ 原样转发", []string{"engine", "serve", "127.0.0.1", "8988"},
			[]string{"engine", "serve", "127.0.0.1", "8988"}},
		// ★ 装机链的命令字（第十六条轨道块 D 的接线）：装后自检 / 更新 / 远程通道。
		// "折成 `client <token>`"那条老口径会让它们**静默走错命令**（version → client version
		// ⇒ 自检不过 ⇒ 安装回滚）。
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

// TestClientNoticeOnlyOnTheInteractivePath 钉住"补闸门那句通知只打在**人直接用的那条路**上"。
//
// 为什么这是一条**必须有的判据**（不是形式）：`version` / `templates --json` / `update` /
// `engine` / `agent --stdio` 都是**机器读的输出通道**，而调用方会**把 stdout 与 stderr 拼起来**
// 再解析（装后自检就是这么干的）——多一行人话就是"解析失败"。
//
// 一手证据（第十六条轨道块 D，真机向导安装）：`templates --json` 的 JSON 正文后面跟着那句
// 通知 ⇒ `looksLikeTemplates` 解析失败 ⇒ 自检失败 ⇒ **整个安装被回滚**。
// 闸门照旧全都补（这条判据只管"说还是不说"）。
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

// TestProductGateDefaultsOnlyFillMissingOnes "补缺省"的三条口径：
// 没设的补上、**设过的（哪怕是空串）一个字都不动**、返回值如实列出补了哪几个。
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
		// ★ 第十九条轨道（用户报的"进入部署会话就降级成关键词规则"）：大模型那道闸门
		// 漏了 ⇒ 配了 api_key 也一次都没真调过大模型。
		"DEPLOYFIX_LLM_ALLOW_NETWORK",
		// 同族：建会话目录（`diagnose` / `up` 第一步）、克隆仓库、模板兜底的 LLM 生成。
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

	// ① 一个都没设 ⇒ 全补，而且如实列出来。
	opened := productGateDefaults()
	if !reflect.DeepEqual(opened, all) {
		t.Fatalf("缺省补齐结果不对：\n  得到 %q\n  期望 %q", opened, all)
	}
	for _, name := range all {
		if value, _ := os.LookupEnv(name); value != "1" {
			t.Errorf("%s 没被补成 1（=%q）", name, value)
		}
	}

	// ② **设过的**（这里故意设成空串 = 显式关着）⇒ 一个字都不动，其余照补。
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

// TestProductGateNamesCoverEveryAllowGate 是**清单不变式**（`docs/dev/go-lessons.md` 第 224 条的那
// 个正确形状）：全树每一道 `EnvAllow*` 常量**要么**在 `productGateNames()` 里（产品入口会替用户
// 补上）、**要么**在 `productGateExclusions()` 里（刻意不补 + 写明理由）—— 两边都不在 = 红。
//
// 为什么必须做成守卫而不是靠人记：第十九条轨道那次缺陷就是这个形状 —— 第十七条轨道的名单里
// 少了 `DEPLOYFIX_LLM_ALLOW_NETWORK`，代码全绿、测试全绿，**只有在真机上**用户才会看到
// 「意图判定已降级为关键词规则（模型调用失败（<EXC>））」。将来谁往任何一层新增一道闸门，
// 这条守卫都会当场问他"属于哪一边"。
//
// 第三边（不算漏）：`DEPLOYFIX_ACCEPT_ALLOW_*` —— 验收程序专用，**产品入口碰都不碰**；
// 它们不叫 `EnvAllow*`、也不在扫描范围（`internal/**` + `cmd/**`）里。
func TestProductGateNamesCoverEveryAllowGate(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))
	pattern := regexp.MustCompile(`(?m)^[ \t]*(?:const[ \t]+)?(EnvAllow[A-Za-z0-9]*)[ \t]*=[ \t]*"(DEPLOYFIX_[A-Z0-9_]+)"`)
	found := map[string]string{} // 环境变量名 → 首次出现的 file:line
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
	// 反向：排除表里不许有过期条目（那个常量已经不存在了 ⇒ 表在说谎）。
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

// TestClientDefaultArgvFailsLoudWhenGatesClosed 默认 argv（`client`）跑到头：
// 闸门**全关**时必须是**非 0 + 闸门原文**，而不是"看着跑完了、界面没开"。
//
// 这也是"默认就是开客户端"那一格的形状证据：它真的走到了壳那一步（`ClientShellRun`），
// 而不是跑到别的命令上去（别的命令不会报这三道闸门）。
//
// ⚠ 它考的是**命令树**那一层（`cli.Run` + 全空 `Environ`），**不是**入口补缺省那一层 ——
// 入口那一层由 `TestProductGateDefaultsOnlyFillMissingOnes` 钉（两条判据互不替代）。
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
	// **响亮**：闸门名字必须在用户看得见的那一行里（"双击没反应"与"响亮报错"是两件事）。
	if !strings.Contains(out.String(), engine.EnvAllowSubprocess) {
		t.Errorf("闸门关着时没报出门的名字（%s）：%q", engine.EnvAllowSubprocess, out.String())
	}
}
