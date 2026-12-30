package cli_test

import (
	"bytes"
	"crypto/rand"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/config"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// `cli` 金标重放（P3 第二块）。
//
// 冻的是**用户敲下去的第一份契约**：命令名 / flag / help 的逐字节形状 / 退出码 / 两条输出流。
// 金标由参考实现（typer 0.27.1 + rich 15.0.0）生成，见 `testdata/golden/cli/regen.py`。
//
// **注入面**（与 regen.py 一侧同解）：
//   - `Home` / `ConfigFile` → `t.TempDir()`（regen.py 用的也是临时 home；掩码成 `<TMP>`）；
//   - `Environ` → **全空**（= 所有闸门都关着 → `tools list` 一个探版本子进程都不起）；
//   - `ToolList` → 金标 `regen.py::frozen_toolchains()` 冻的那两行（**同一份输入**）；
//   - 其余钩子走**生产装配**（`internal/config` / `internal/settings` / `internal/intake` /
//     `internal/toolchain` / `internal/connections` / `internal/store`）：金标重放顺便把**装配**
//     也验了，而"判据"仍由金标说了算。
//
// 一次真出网、一次真起子进程、一次真起容器都没有。唯一落盘是 `t.TempDir()` 里的默认配置
// 与会话库（与参考实现的临时 home 同性质，**不碰用户目录**）。
func TestGoldenCli(t *testing.T) {
	cases, expected, err := golden.Load("cli")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "invocations"))
	if bucket == nil {
		t.Fatal("金标里没有 invocations")
	}
	if allowed, err := golden.LoadAllowed("cli"); err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	} else if len(allowed) != 0 {
		// "允许不一样"清单只能表达"Go 报错是允许的"，表达不了"某一格不同"；
		// 所以本域**一条都不登记**：对不上的用例进 `cliNotYet` 并写明理由。
		t.Errorf("cli 域不该有 allowed_differences 条目：%v", allowed)
	}

	home := goldenHome(t)
	configFile := filepath.Join(home, "config.toml")
	if _, err := config.WriteDefaultConfig(configFile, true); err != nil {
		t.Fatalf("写默认配置失败（金标重放的起点与 regen.py 一致）：%v", err)
	}
	base := goldenDeps(t, home, configFile)

	seen := 0
	for _, raw := range golden.Arr(cases, "invocations") {
		invocation := golden.Obj(raw)
		id := golden.Str(invocation, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++

		if entry, registered := cliNotYet[id]; registered {
			if strings.TrimSpace(entry.reason) == "" {
				t.Errorf("%s 登记在 notYet 里却没写理由（清单必须逐条写理由）", id)
			}
			checkNotYetCase(t, base, invocation, want, entry, id, home)
			continue
		}
		if !cliCases[id] {
			t.Fatalf("用例 %s 既不在 cliCases、也不在 cliNotYet（覆盖账本有洞）", id)
		}
		code, stdout, stderr := runInvocation(base, invocation)
		wantCode := int(golden.Int(want, "exit_code"))
		if code != wantCode {
			t.Errorf("%s 退出码：参考 %d、Go %d\n  stdout=%q\n  stderr=%q",
				id, wantCode, code, stdout, stderr)
		}
		compareStream(t, id, "stdout", stdout, golden.Str(want, "stdout"), home)
		compareStream(t, id, "stderr", stderr, golden.Str(want, "stderr"), home)
	}
	if total := len(golden.Arr(cases, "invocations")); seen != total {
		t.Fatalf("金标里共有 %d 条用例，实际遍历到 %d 条", total, seen)
	}
}

// goldenHome 造一个**与 regen.py 同长度**的临时 home。
//
// 为什么长度重要：`config set` 打印的
//
//	配置：<home>/config.toml｜备份：<home>/config.toml.bak
//
// 在**未掩码**时正好 82 格 → rich 在 80 格处折行（金标 `config_set_ok` 里那一行真的断在
// `config.toml.b` / `ak`）。regen.py 用的是 `tempfile.TemporaryDirectory(prefix="df-cli-")`
// → `/tmp/df-cli-XXXXXXXX`（**恒 20 字符**）。Go 的 `t.TempDir()` 会长得多，
// 折行位置随之改变 —— 那是"输入不同"，不是"实现不同"。所以这里按规定长度造。
func goldenHome(t *testing.T) string {
	t.Helper()
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	for attempt := 0; attempt < 64; attempt++ {
		suffix := make([]byte, 8)
		for index := range suffix {
			value, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				t.Fatalf("取随机后缀失败：%v", err)
			}
			suffix[index] = alphabet[value.Int64()]
		}
		path := filepath.Join(os.TempDir(), "df-cli-"+string(suffix))
		if err := os.Mkdir(path, 0o700); err != nil {
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(path) })
		if len(path) != len(filepath.Join(os.TempDir(), "df-cli-XXXXXXXX")) {
			t.Fatalf("临时 home 长度不对：%q（要与 regen.py 的 /tmp/df-cli-XXXXXXXX 同长）", path)
		}
		return path
	}
	t.Fatal("造临时 home 失败（64 次都没成功）")
	return ""
}

// goldenDeps 是重放用的装配：生产 `System` + 逐项与 regen.py 对齐的冻结输入。
func goldenDeps(t *testing.T, home, configFile string) cli.Deps {
	t.Helper()
	deps := cli.System(cli.SystemOptions{
		Version:    "0.56.55",
		ProgName:   "root",
		Home:       home,
		ConfigFile: configFile,
		// **全空环境**：所有闸门都关着 —— 这一轮的重放里不该有任何原语活起来。
		Environ:        func(string) string { return "" },
		Stdout:         &bytes.Buffer{},
		Stderr:         &bytes.Buffer{},
		Width:          80,
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
	// `tools list` 的"本机/用户级安装/shim"读的是**这台机器的状态**，regen.py 用
	// `frozen_toolchains()` 冻成了固定两行 —— 重放必须喂**同一份输入**（否则测的是本机装了什么）。
	deps.ToolList = func(map[string]any) ([]any, error) {
		return []any{
			map[string]any{"key": "maven", "title": "Apache Maven", "version": "3.9.9",
				"installed": "", "host": "3.6.3", "shim": ""},
			map[string]any{"key": "gradle", "title": "Gradle", "version": "8.10.2",
				"installed": "", "host": "", "shim": ""},
		}, nil
	}
	return deps
}

func runInvocation(base cli.Deps, invocation *pyjson.Object) (int, string, string) {
	deps := base
	deps.ProgName = progNameFor(invocation)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code := cli.Run(deps, cliArgv(invocation))
	return code, stdout.String(), stderr.String()
}

// cliArgv 把金标记的 argv 变成 `cli.Run` 的入参。
//
// `mode == "process"` 那两条记的是**解释器**的调用（`python -m deployfix version`）：
// CLI 自己的参数是 `-m deployfix` 之后的那一段 —— 参考实现由 click 从 `sys.argv` 里推
// prog 名，Go 侧把这段"怎么被起起来的"当**输入**喂进来（与 `Version` 同理）。
func cliArgv(invocation *pyjson.Object) []string {
	argv := golden.StrList(invocation, "argv")
	if golden.Str(invocation, "mode") == "process" && len(argv) >= 3 && argv[0] == "-m" {
		return argv[2:]
	}
	return argv
}

// progNameFor 复刻 click 的 prog 名推导：进程内（CliRunner）→ `root`；
// `python -m deployfix` → `python -m deployfix`（金标 `process_*` 那两条真是这么起的）。
//
// Go 二进制自己那份由 `cmd/deployfix` 给（`deployfix`）；重放时按用例把它当**输入**喂进来
// （与 `Version` 同理）—— 见 `docs_section.md` 的"有意差异"。
func progNameFor(invocation *pyjson.Object) string {
	if golden.Str(invocation, "mode") == "process" {
		return "python -m deployfix"
	}
	return "root"
}

// ── 逐条对账 ────────────────────────────────────────────────────────────────

func compareStream(t *testing.T, id, name, got, want, home string) {
	t.Helper()
	masked := maskGolden(got, home)
	if masked == want {
		return
	}
	t.Errorf("%s 的 %s 与金标不一致\n%s", id, name, lineDiff(want, masked))
}

// lineDiff 逐行找出前几处不同（比"第 N 个字符"好定位得多 —— 表格/面板的差异都在行上）。
func lineDiff(want, got string) string {
	wantLines := strings.Split(strings.TrimSuffix(want, "\n"), "\n")
	gotLines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	out := []string{"  参考 " + strconv.Itoa(len(wantLines)) + " 行 / Go " + strconv.Itoa(len(gotLines)) + " 行"}
	shown := 0
	for index := 0; index < len(wantLines) || index < len(gotLines); index++ {
		wantLine, gotLine := "", ""
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if wantLine == gotLine {
			continue
		}
		out = append(out, "  第 "+strconv.Itoa(index+1)+" 行不同\n    参考: "+strconv.Quote(wantLine)+
			"\n    Go  : "+strconv.Quote(gotLine))
		shown++
		if shown >= 3 {
			break
		}
	}
	return strings.Join(out, "\n")
}

// maskGolden 把 Go 侧输出按 regen.py 的同一套掩码处理，好与已提交金标逐字比。
//
//	临时 home → `<TMP>`；真 home → `<HOME>`；ISO 时间戳 → `<TS>`；
//	**反斜杠归一成 `/`** —— 金标里的路径是 POSIX 形状，Windows 上跑这条测试时
//	路径分隔符不同是"断言错"而不是"被测代码错"（docs §10.4 第 60 / 81 条）。
func maskGolden(text, home string) string {
	out := strings.ReplaceAll(text, "\\", "/")
	for _, candidate := range []string{home, filepath.ToSlash(home)} {
		if candidate == "" {
			continue
		}
		out = strings.ReplaceAll(out, candidate, "<TMP>")
	}
	// 真 home 的掩码要在临时 home **之后**做（regen.py 的掩码顺序也是这个）。
	for _, candidate := range realHomes() {
		out = strings.ReplaceAll(out, candidate, "<HOME>")
	}
	return isoPattern.ReplaceAllString(out, "<TS>")
}

var isoPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?`)

// realHomes 是"这台机器的家目录"（`os.UserHomeDir` 与 `$HOME` 两种写法都还原）。
func realHomes() []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(value string) {
		if value == "" || value == "/" || seen[value] {
			return
		}
		seen[value] = true
		out = append(out, value)
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home)
		add(filepath.ToSlash(home))
	}
	add(os.Getenv("HOME"))
	add(os.Getenv("USERPROFILE"))
	return out
}

// ── notYet 桶 ───────────────────────────────────────────────────────────────

// cliCases 是**已实现且逐字节对平**的用例（少一条就是"悄悄丢了覆盖率"）。
var cliCases = map[string]bool{
	"version": true, "process_version": true,
	"help_top": true, "process_help": true,
	"config_help":    true,
	"config_get_int": true, "config_get_unknown": true,
	"config_get_nested_provider": true, "config_get_after_set": true,
	"config_set_wrong_form": true, "config_set_ok": true, "config_set_unknown": true,
	"templates": true, "tools_list": true, "remote_list": true, "status": true,
	"help_kb": true, "help_service": true, "help_engine": true, "help_remote": true,
	"help_deps": true, "help_eval": true, "help_tools": true, "help_doctor": true,
	"help_selfcheck": true, "help_diag": true, "help_client": true, "help_setup": true,
	"service_plan_missing_name": true, "unknown_command": true,
	"misspelled_command": true, "unknown_subcommand": true,
	// P3 第三块：`internal/engine` 落地之后 `engine status` 从 `cliNotYet` 挪进来
	// （**逐字节**：`引擎未运行（deployfix engine start 启动）` + 退出码 1）。
	"engine_status": true,
}

// notYetEntry 是"还没对平"的一条：理由必须**点名模块**；`loud` 表示这条命令在 Go 侧
// 应该**响亮报"未迁移"**（而不是"实现了但判据不同"）。
type notYetEntry struct {
	reason string
	loud   bool
	// maxDifferentLines 是"实现了但判据不同"这一档允许的最大差异行数（默认 3）。
	// 只有在**结构性原因写在理由里**、且本层修不了时才放大；它是"这条命令没被整段烂掉"的
	// 下限守卫，不是"放宽断言"的开关。
	maxDifferentLines int
}

var cliNotYet = map[string]notYetEntry{
	"config_list": {
		loud: false,
		// **P3 第九块实测订正（实测证据在 `_scratch/round_p3_9/logs/`）**：
		// `DECISIONS.md` D36 与 `§13.11` ⑤.6 把这两行差异归因成
		// "`internal/cli/pyvalue.go:97/99`（`pyStr` 的浮点文本）"—— **实测证伪**。
		//
		// 浮点判据收敛到 `pyjson.FormatRepr` 之后，把本条挪进 `cliCases` 仍然**当场红**
		// （`TestGoldenCli`：参考 77 行 / Go 77 行、第 6 与第 7 行不同）：
		//
		//   参考: │ llm.providers │ api:deepseek-chat │ [{'name': 'api',    │ 已改 │ 新会话生效 │
		//   Go  : │ llm.providers │ api:deepseek-chat │ [map[api_key:sk-... │ 已改 │ 新会话生效 │
		//
		// ⇒ 根因是「默认值」列的 **dict repr**（`str(list[dict])`），与浮点**一个字都不相干**：
		// 参考侧打 `[{'name': 'api', 'base_url': …}]`（Python dict 保插入序 + repr 单引号），
		// Go 侧打 `[map[api_key:sk-… …]` —— `internal/settings` 交回的是 `map[string]any`
		// （`BurntSushi/toml` 解出来就是 map），**没有插入序**，`pyvalue.pyRepr` 只能键排序。
		// `config_list` 的 77 行里没有一处浮点默认值（实测：全是 int / bool / str / 列表套字典）。
		//
		// 所以这条**如实留在 notYet**（"实现了但判据不同"这一档，实测只差 2 行）；
		// 真正的收敛要动的是「**有序 TOML 解码**（`MetaData.Keys()` 的文件顺序）+
		// `pyvalue.pyRepr` 的 dict 形状」——那是**另一条判据**（dict repr 的键序与引号），
		// 必须自己占一轮（D29 判据分叉纪律），不许混进浮点轮里硬凑。
		reason: "命令体已实现，**实测只剩 2 行不一致**（浮点收敛后仍是 2 行）：差异全在「默认值」列， " +
			"根在 `internal/settings` 交回的 `map[string]any` **没有插入序**（`BurntSushi/toml` 的 " +
			"解码结果就是 map）—— 参考侧是 Python `str(list[dict])` 的 repr（`[{'name': 'api', …`， " +
			"dict 保插入序、字符串带单引号），Go 侧只能 `internal/cli/pyvalue.pyRepr` 按键排序 " +
			"（`[map[api_key:sk-… …`）。**与浮点文本无关**（`config_list` 一处浮点默认值都没有）： " +
			"D36 / §13.11⑤.6 那句「根在 pyvalue 的浮点」归因已被 `_scratch/round_p3_9` 的实测证伪。 " +
			"收敛它需要**有序 TOML 解码**（`MetaData.Keys()` 的文件顺序）+ dict repr 形状， " +
			"那是另一条判据、另一轮（D29）；本层按实测如实登记，**不为对平去硬凑**。" +
			"（原先登记的那处真缺陷 `internal/settings.providersOf` 只认 `[]any` 已由 `1cbe568` 修掉。）" +
			"**v0.56.66 又加了一条结构性差异**：Go 侧 overlay 多出一个设置组（`client` 组 + " +
			"`client.close_action`，见 `internal/settings/overlay.go` 与 `testdata/golden/settings/` 的 " +
			"`allowed_differences.json`）⇒ `config list` 比参考**多 7 行**（组标题 / 表框 / 表头 / 一行 / " +
			"提示 / 空行 / 分隔）。" +
			"**v0.56.184 又加了一组**：`history`（`history.detail_days`，用户第 3 条「完整对话保留期」）" +
			"⇒ 再多 9 行（同样的组标题 / 表框 / 表头 / 一行 / **两行折行提示** / 空行 / 分隔），" +
			"合计比参考多 16 行（实测 77 → 93）。" +
			"**v0.56.197—v0.56.200 又移除了 `approval.timeout_s`、`agent.max_iterations`、" +
			"`agent.continuation_rounds`、`agent.max_continuations` 四行；去掉 `agent.max_iterations` " +
			"和 `agent.continuation_rounds` 后的折行各少一行，共少 15 行，再加上 13 行 KB 文案和设备默认值差异，" +
			"总差异为 32 行。**v0.56.200 的 openJiuwen 配置组**（`jiuwen.*`，Go-only）又追加 5 行净差异，" +
			"实测为 37 行；这不影响逐行对平部分仍只有 dict repr 不同。maxDifferentLines 是防止实现坏掉，" +
			"不是宣称 37 行都属于同一种格式差异。",
		maxDifferentLines: 40,
	},
	// ⚠ `engine_status` **已销账**（P3 第三块）：`internal/engine` 落地后它走真实现，
	// 没有实例时逐字节打出参考实现那句「引擎未运行（deployfix engine start 启动）」+ 退出码 1
	// —— 所以它现在在 `cliCases`（逐字节桶）里，**不在**这张表（同时占两个桶 = 当场红）。
	// `engine serve`（P3 第八块）**也销账了**：它不在这个金标域里（金标 34 条调用里没有它 ——
	// 前台阻塞的命令没法在进程内重放），但它在 `implementedCommands` 里，
	// 命令体由 `engine_serve_test.go` 用注入的 `EngineServe` 单独钉（默认值 / 转发 / 报错）。
	// 这一层的 `notMigrated` 里**已经没有 engine 那四条**。
}

// cliNotYetAfterEngine 只是"这张表现在长什么样"的可读快照（守卫不读它）：
// **仍有一条 `config_list`** —— P3 第九块的浮点收敛**没有**销掉它（实测：差异是 dict repr，
// 不是浮点；订正后的理由见上表）。`engine_status`（P3 第三块）已销账。
var cliNotYetAfterEngine = []string{"config_list"}

// checkNotYetCase 让 notYet 这个桶**自己也被验**（§10.4 第 78 条：一份清单如果分不清
// "真没做"与"做完了但判据不同"，那它只是说明文档）。
func checkNotYetCase(t *testing.T, base cli.Deps, invocation *pyjson.Object, want *pyjson.Object,
	entry notYetEntry, id, home string) {
	t.Helper()
	code, stdout, stderr := runInvocation(base, invocation)
	if entry.loud {
		if code == cli.ExitOK {
			t.Errorf("%s 登记为「未迁移」，但 Go 侧**静默成功**了（这就是「假装跑过」）", id)
		}
		if !strings.Contains(stderr, "internal/") || !strings.Contains(stderr, "没做") {
			t.Errorf("%s 的「未迁移」文案没有点名模块/没说清「这一步没做」：%q", id, stderr)
		}
		return
	}
	// "实现了但判据不同"这一档：退出码必须与参考一致，且**只允许已知的那一格行数不同**
	// （否则 notYet 会变成"整条命令烂掉也看不出来"的挡箭牌）。
	wantCode := int(golden.Int(want, "exit_code"))
	if code != wantCode {
		t.Errorf("%s（notYet·判据不同）退出码：参考 %d、Go %d", id, wantCode, code)
	}
	masked := maskGolden(stdout, home)
	differing := 0
	wantLines := strings.Split(strings.TrimRight(golden.Str(want, "stdout"), "\n"), "\n")
	gotLines := strings.Split(strings.TrimRight(masked, "\n"), "\n")
	for index := 0; index < len(wantLines) && index < len(gotLines); index++ {
		if wantLines[index] != gotLines[index] {
			differing++
		}
	}
	lineGap := len(gotLines) - len(wantLines)
	if lineGap < 0 {
		lineGap = -lineGap
	}
	limit := entry.maxDifferentLines
	if limit <= 0 {
		limit = 3
	}
	if lineGap > limit {
		t.Errorf("%s（notYet·判据不同）行数差 %d 行（上限 %d，理由里写明的结构性差异只该差几行）\n%s",
			id, lineGap, limit, lineDiff(golden.Str(want, "stdout"), masked))
	}
	if differing > limit {
		t.Errorf("%s（notYet·判据不同）有 %d 行不一致 —— 超过登记里写明的上限 %d 了，"+
			"说明这条命令不是「判据不同」而是「实现坏了」", id, differing, limit)
	}
}

// ── 覆盖账本（§10.4 第 78 条：清单机制自己也要有人验）────────────────────────

// TestCliCoverageLedger 金标的每一条用例要么"已实现"、要么"登记未迁移"；两个桶不重叠、
// 不留空项；`notYet` 的理由必须点名模块。
func TestCliCoverageLedger(t *testing.T) {
	cases, _, err := golden.Load("cli")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	ids := []string{}
	for _, raw := range golden.Arr(cases, "invocations") {
		ids = append(ids, golden.Str(golden.Obj(raw), "id"))
	}
	if len(ids) != 34 {
		t.Errorf("金标用例数变了：%d（P0 冻的是 34 条；改金标要同步改覆盖账本）", len(ids))
	}
	for _, id := range ids {
		inCases := cliCases[id]
		entry, inNotYet := cliNotYet[id]
		if !inCases && !inNotYet {
			t.Errorf("用例 %s 没有归属（既不在 cliCases 也不在 cliNotYet）", id)
		}
		if inCases && inNotYet {
			t.Errorf("用例 %s 同时在两个桶里（要么实现、要么登记，不能都占）", id)
		}
		if inNotYet && !strings.Contains(entry.reason, "internal/") {
			t.Errorf("notYet 用例 %s 的理由没有点名模块：%s", id, entry.reason)
		}
	}
	for id := range cliCases {
		if !slices.Contains(ids, id) {
			t.Errorf("cliCases 里的 %s 在金标里不存在（清单过期）", id)
		}
	}
	for id := range cliNotYet {
		if !slices.Contains(ids, id) {
			t.Errorf("cliNotYet 里的 %s 在金标里不存在（清单过期）", id)
		}
	}
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

func firstDiff(want, got string) string {
	wantRunes, gotRunes := []rune(want), []rune(got)
	for index := 0; index < len(wantRunes) && index < len(gotRunes); index++ {
		if wantRunes[index] != gotRunes[index] {
			return "第 " + strconv.Itoa(index) + " 个字符起不同"
		}
	}
	return "长度不同：参考 " + strconv.Itoa(len(wantRunes)) + " / Go " + strconv.Itoa(len(gotRunes))
}
