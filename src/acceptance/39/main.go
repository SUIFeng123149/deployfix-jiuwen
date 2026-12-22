// 命令：39 —— P3 第九块（`float → 用户可见文本` 收敛到 `internal/pyjson` +
// 7 条跨包一致性守卫）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**，也冻不住"这一份代码在**另一个平台上**给出的是不是同一批字节"
// —— 那部分只能在真机上验。**必须在仓库根跑**（下面的路径都是相对的：testdata/golden/cli/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p3_9/build_39.sh         # 交叉编译（linux + windows）
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_9\accept_39.ps1   # Windows 原生
//	bash /mnt/d/.new_project/_scratch/round_p3_9/accept_39_linux.sh  # Linux 侧同源
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。`WARN` 不计入失败，但每条都带证据与理由。
//
// **纪律**：全程零出网、零子进程、零起容器、零碰 docker —— 唯一落盘是 `os.MkdirTemp` 造的临时
// 家目录（与参考实现 regen.py 的临时 home 同性质，验收完自删）。
//
// 这个程序做七件事（**"7 条一致性守卫在两平台的结论"就落在这里**）：
//
//	① 共享原语全表：`pyjson.FormatRepr`（repr/str 层）与 `pyjson.FormatFloat`（json.dumps 层）
//	   在**真机**上给出的是不是 CPython 3.10.12 实测的那批字节（期望表**不是**读金标，
//	   是程序内自带的第二来源 —— 用金标验金标是假证据）；
//	② `internal/deps` 的 `DumpYAML`：float 标量按 PyYAML `represent_float` 出去
//	   （`.0e` 插入 + `.nan`/`.inf`/`-.inf`），且**端到端**（引号/flow 由 emitter 决定）；
//	③ `internal/web`：`Normalize` / `ParsePort` 的报错文案里那个浮点文本；
//	④ `internal/settings`：**同一个报错文案里的两个判据**（`f"{x:g}"` 与 `str(float)`）各自对平；
//	⑤ `internal/llm`：`BuildContextMessage` 的环境指纹里那个浮点文本；
//	⑥ `internal/cli`：`config list` 的**真实输出**与已提交金标逐字节对账 ——
//	   差异必须**恰好**是那 2 行 dict repr（本轮实测的结论；浮点收敛**没有**改变它）；
//	⑦ 结构守卫：6 处"服务 repr 判据"的调用点在**真机的同一份源码**上仍然是
//	   **单次委托**给 `pyjson.FormatRepr`（`go/parser` 判 AST，不是字符串匹配 ——
//	   字符串匹配会被注释/字面量误伤），另 2 处**判据本来就不同**的（`formatG` 的 `'g',6,64`
//	   与 PyYAML 的 `.0e`）也逐条钉住，防止有人把它们"统一"掉（那是判据降级）。
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/config"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/web"
)

var failures []string
var warnings []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name, detail string) {
	warnings = append(warnings, name)
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

// ── 期望表（**第二来源**：真 CPython 3.10.12 + PyYAML 6.0.3 实测）──────────────
//
// 生成脚本 `_scratch/round_p3_9/gen_float_tables.py` → `float_tables.log` 的 A/C/D 表。
// 这些**不是**从 `testdata/golden/**` 读的：验收里用金标验金标 = 假证据。

type floatCase struct {
	in   string
	want string
}

// reprCases = Python `repr(float)` == `str(float)`（有限值）。
var reprCases = []floatCase{
	{"1e15", "1000000000000000.0"},
	{"1e16", "1e+16"},
	{"1e17", "1e+17"},
	{"1e308", "1e+308"},
	{"-1e308", "-1e+308"},
	{"9999999999999998.0", "9999999999999998.0"},
	{"0.0001", "0.0001"},
	{"1e-5", "1e-05"},
	{"1.5e-7", "1.5e-07"},
	{"5e-324", "5e-324"},
	{"1700000000.5", "1700000000.5"},
	{"1234.5678", "1234.5678"},
	{"1234567.89", "1234567.89"},
	{"0.30000000000000004", "0.30000000000000004"},
	{"2.0", "2.0"},
	{"42.0", "42.0"},
	{"0.5", "0.5"},
	{"0.0", "0.0"},
	{"-0.0", "-0.0"},
}

// nonFiniteCases 两层在这一档**必须不同**（repr/str 小写、json.dumps 大写）。
var nonFiniteCases = []struct {
	in       float64
	reprText string
	jsonText string
}{
	{math.NaN(), "nan", "NaN"},
	{math.Inf(1), "inf", "Infinity"},
	{math.Inf(-1), "-inf", "-Infinity"},
}

// yamlCases = PyYAML `represent_float`（标量）+ `safe_dump({"v": x}, allow_unicode=True,
// sort_keys=False)`（端到端）—— 来自真 PyYAML。
var yamlCases = []struct {
	in  string
	doc string
}{
	{"1e15", "v: 1000000000000000.0\n"},
	{"1e16", "v: 1.0e+16\n"},
	{"1e17", "v: 1.0e+17\n"},
	{"1e308", "v: 1.0e+308\n"},
	{"0.0001", "v: 0.0001\n"},
	{"1e-5", "v: 1.0e-05\n"},
	{"1.5e-7", "v: 1.5e-07\n"},
	{"5e-324", "v: 5.0e-324\n"},
	{"1700000000.5", "v: 1700000000.5\n"},
	{"1234.5678", "v: 1234.5678\n"},
	{"0.30000000000000004", "v: 0.30000000000000004\n"},
	{"2.0", "v: 2.0\n"},
	{"0.0", "v: 0.0\n"},
	{"-0.0", "v: -0.0\n"},
}

var yamlNonFinite = []struct {
	in  float64
	doc string
}{
	{math.NaN(), "v: .nan\n"},
	{math.Inf(1), "v: .inf\n"},
	{math.Inf(-1), "v: -.inf\n"},
}

func parseCase(in string) float64 {
	value, err := strconv.ParseFloat(in, 64)
	if err != nil {
		fmt.Printf("FAIL  用例字面量 %q 解析失败：%v\n", in, err)
		os.Exit(1)
	}
	return value
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	fmt.Printf("平台：%s/%s  仓库根：%s\n", runtime.GOOS, runtime.GOARCH, root)

	checkSharedPrimitive()
	checkDepsYAML()
	checkWebPaths()
	checkSettingsJudgments()
	checkLLMPath()
	checkConfigList(root)
	checkStructuralDelegations(root)

	fmt.Println()
	if len(warnings) > 0 {
		fmt.Printf("WARN 项数：%d（不计入失败，逐条带理由，见上）\n", len(warnings))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）：%s\n", len(failures), strings.Join(failures, "、"))
	os.Exit(1)
}

// ── ① 共享原语：两层判据在真机上给出的是不是那批字节 ──────────────────────────

func checkSharedPrimitive() {
	badRepr, badFloat := []string{}, []string{}
	for _, c := range reprCases {
		value := parseCase(c.in)
		if got := pyjson.FormatRepr(value); got != c.want {
			badRepr = append(badRepr, fmt.Sprintf("%s→%q(期望 %q)", c.in, got, c.want))
		}
		// 有限值两层必须逐字节相同（判据只有一份实现）。
		if pyjson.FormatRepr(value) != pyjson.FormatFloat(value) {
			badFloat = append(badFloat, c.in+"(repr 与 json 层分叉)")
		}
	}
	check("①.1 pyjson.FormatRepr == CPython repr(float)（19 个取值：跨阈值/最短往返/-0.0/极值）",
		len(badRepr) == 0, strings.Join(badRepr, "、"))
	check("①.2 有限值两层（FormatRepr / FormatFloat）逐字节相同", len(badFloat) == 0,
		strings.Join(badFloat, "、"))

	badNF := []string{}
	for _, c := range nonFiniteCases {
		if got := pyjson.FormatRepr(c.in); got != c.reprText {
			badNF = append(badNF, fmt.Sprintf("repr(%v)=%q(期望 %q)", c.in, got, c.reprText))
		}
		if got := pyjson.FormatFloat(c.in); got != c.jsonText {
			badNF = append(badNF, fmt.Sprintf("json(%v)=%q(期望 %q)", c.in, got, c.jsonText))
		}
	}
	check("①.3 非有限值两层**不同**（repr 小写 / json.dumps 大写）", len(badNF) == 0,
		strings.Join(badNF, "、"))
}

// ── ② deps：PyYAML represent_float（标量 + 端到端）─────────────────────────────

func checkDepsYAML() {
	bad := []string{}
	for _, c := range yamlCases {
		value := parseCase(c.in)
		got := deps.DumpYAML(pyjson.NewObjectFrom(pyjson.F("v", value)))
		if got != c.doc {
			bad = append(bad, fmt.Sprintf("%s→%q(期望 %q)", c.in, got, c.doc))
		}
	}
	for _, c := range yamlNonFinite {
		got := deps.DumpYAML(pyjson.NewObjectFrom(pyjson.F("v", c.in)))
		if got != c.doc {
			bad = append(bad, fmt.Sprintf("%v→%q(期望 %q)", c.in, got, c.doc))
		}
	}
	check("②.1 deps.DumpYAML 的浮点标量 == PyYAML safe_dump（14 个有限值 + 3 个特值，端到端）",
		len(bad) == 0, strings.Join(bad, "、"))
	// 判据不同这句话本身也要有断言：PyYAML 的 `1e16` 是 `1.0e+16`，而 repr 是 `1e+16`。
	doc := deps.DumpYAML(pyjson.NewObjectFrom(pyjson.F("v", 1e16)))
	check("②.2 PyYAML 那一层与 repr 判据**真的不同**（1.0e+16 ≠ 1e+16）",
		doc == "v: 1.0e+16\n" && pyjson.FormatRepr(1e16) == "1e+16",
		fmt.Sprintf("dump=%q repr=%q", doc, pyjson.FormatRepr(1e16)))
}

// ── ③ web：报错文案里的浮点文本 ──────────────────────────────────────────────

func checkWebPaths() {
	bad := []string{}
	for _, c := range reprCases {
		value := parseCase(c.in)
		// `deploy_mode.normalize` 的报错文案：`…（收到「str(value)」）`
		_, err := web.Normalize(value)
		if err == nil {
			bad = append(bad, c.in+"(Normalize 竟然接受了这个值)")
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			bad = append(bad, fmt.Sprintf("Normalize(%s) 文案=%q 不含 %q", c.in, err.Error(), c.want))
		}
		// `deploy_options.parse_port` 的报错文案：`…收到「str(value)」`
		_, perr := web.ParsePort(value)
		if perr == nil && c.in != "1e15" && c.in != "1e16" {
			bad = append(bad, c.in+"(ParsePort 竟然接受了这个值)")
			continue
		}
		if perr != nil && !strings.Contains(perr.Error(), c.want) {
			bad = append(bad, fmt.Sprintf("ParsePort(%s) 文案=%q 不含 %q", c.in, perr.Error(), c.want))
		}
	}
	for _, c := range nonFiniteCases {
		_, err := web.Normalize(c.in)
		if err == nil || !strings.Contains(err.Error(), c.reprText) {
			bad = append(bad, fmt.Sprintf("Normalize(%v) 文案没有小写特值 %q", c.in, c.reprText))
		}
	}
	check("③.1 web.Normalize / web.ParsePort 的报错文案里浮点文本 == CPython str(float)",
		len(bad) == 0, strings.Join(bad, "、"))
}

// ── ④ settings：同一个文案里的**两个**判据 ────────────────────────────────────

func floatPtr(value float64) *float64 { return &value }

func checkSettingsJudgments() {
	// 这一条是整轮的"分叉标本"：同一个 f-string 里 `{min:g}` 与 `{number}` 两层判据。
	item := settings.Item{
		Path: "probe.float", Label: "探针项", Kind: "float",
		Minimum: floatPtr(1700000000.5),
	}
	_, err := settings.Coerce(item, 1700000000.25)
	want := "探针项：不能小于 1.7e+09（收到 1700000000.25）"
	got := "<nil>"
	if err != nil {
		got = err.Error()
	}
	check("④.1 settings.Coerce 的文案里 `{:g}`(最小 1.7e+09) 与 `str(float)`(收到 1700000000.25) 各自对平",
		got == want, fmt.Sprintf("Go=%q 期望=%q", got, want))

	// 大浮点：`{:g}` 走指数（1e+16），而 `str(float)` 会给 `1.0`（整数值补 `.0`）。
	item2 := settings.Item{Path: "probe.float2", Label: "探针项2", Kind: "float",
		Minimum: floatPtr(1e16)}
	_, err2 := settings.Coerce(item2, 1.0)
	want2 := "探针项2：不能小于 1e+16（收到 1.0）"
	got2 := "<nil>"
	if err2 != nil {
		got2 = err2.Error()
	}
	check("④.2 settings.Coerce 的 int 形最小值走 `{:g}`（1e+16）、收到值走 `str(float)`（1.0）",
		got2 == want2, fmt.Sprintf("Go=%q 期望=%q", got2, want2))
}

// ── ⑤ llm：环境指纹里的浮点文本 ─────────────────────────────────────────────

func checkLLMPath() {
	runtimes := pyjson.NewObjectFrom(pyjson.F("jdk", 1e16), pyjson.F("python", 1700000000.5))
	env := pyjson.NewObjectFrom(pyjson.F("platform", "linux"), pyjson.F("runtimes", runtimes))
	context := pyjson.NewObjectFrom(
		pyjson.F("project_root", "/probe"), pyjson.F("deploy_method", "compose"),
		pyjson.F("env", env))
	message, err := llm.BuildContextMessage(context)
	if err != nil {
		check("⑤.1 llm.BuildContextMessage 环境指纹里的浮点文本", false, err.Error())
		return
	}
	text, err := pyjson.Serialize(message)
	if err != nil {
		check("⑤.1 llm.BuildContextMessage 环境指纹里的浮点文本", false, err.Error())
		return
	}
	ok := strings.Contains(text, "jdk=1e+16") && strings.Contains(text, "python=1700000000.5")
	check("⑤.1 llm.BuildContextMessage 环境指纹里的浮点文本 == CPython str(float)",
		ok, "想找 `jdk=1e+16` 与 `python=1700000000.5`，实际："+shorten(text, 400))
}

// ── ⑥ cli：`config list` 的**真实输出**与金标逐字节对账 ────────────────────────

func makeTempHome() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	for attempt := 0; attempt < 64; attempt++ {
		suffix := make([]byte, 8)
		for index := range suffix {
			value, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				continue
			}
			suffix[index] = alphabet[value.Int64()]
		}
		path := filepath.Join(os.TempDir(), "df-cli-"+string(suffix))
		if err := os.Mkdir(path, 0o700); err != nil {
			continue
		}
		return path
	}
	fmt.Println("FAIL  造临时家目录失败")
	os.Exit(1)
	return ""
}

var isoPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?`)

func mask(text, home string) string {
	out := strings.ReplaceAll(text, "\\", "/")
	for _, candidate := range []string{home, filepath.ToSlash(home)} {
		if candidate != "" {
			out = strings.ReplaceAll(out, candidate, "<TMP>")
		}
	}
	seen := map[string]bool{}
	add := func(value string) {
		if value == "" || value == "/" || seen[value] {
			return
		}
		seen[value] = true
		out = strings.ReplaceAll(out, value, "<HOME>")
	}
	if real, err := os.UserHomeDir(); err == nil {
		add(real)
		add(filepath.ToSlash(real))
	}
	add(os.Getenv("HOME"))
	add(os.Getenv("USERPROFILE"))
	return isoPattern.ReplaceAllString(out, "<TS>")
}

func checkConfigList(root string) {
	raw, err := os.ReadFile(filepath.Join(root, "src", "testdata", "golden", "cli", "expected.json"))
	if err != nil {
		check("⑥.1 读 cli 金标", false, err.Error())
		return
	}
	var expected map[string]any
	if err := json.Unmarshal(raw, &expected); err != nil {
		check("⑥.1 解析 cli 金标", false, err.Error())
		return
	}
	bucket, _ := expected["invocations"].(map[string]any)
	entry, _ := bucket["config_list"].(map[string]any)
	if entry == nil {
		check("⑥.1 cli 金标里有 config_list", false, "没有这一条")
		return
	}
	wantOut, _ := entry["stdout"].(string)
	wantCode := 0
	if value, ok := entry["exit_code"].(float64); ok {
		wantCode = int(value)
	}

	home := makeTempHome()
	defer func() { _ = os.RemoveAll(home) }()
	configFile := filepath.Join(home, "config.toml")
	if _, err := config.WriteDefaultConfig(configFile, true); err != nil {
		check("⑥.2 写默认配置", false, err.Error())
		return
	}
	deps := cli.System(cli.SystemOptions{
		Version: "0.56.55", ProgName: "root", Home: home, ConfigFile: configFile,
		// 闸门全关：验收只跑"闸门关着"的那条路（不出网、不起子进程、不跑 docker）。
		Environ:        func(string) string { return "" },
		Stdout:         &bytes.Buffer{},
		Stderr:         &bytes.Buffer{},
		Width:          80,
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code := cli.Run(deps, []string{"config", "list"})
	check("⑥.2 config list 的退出码 == 金标", code == wantCode,
		fmt.Sprintf("参考 %d / Go %d；stderr=%q", wantCode, code, stderr.String()))

	gotText := mask(stdout.String(), home)
	wantLines := strings.Split(strings.TrimRight(wantOut, "\n"), "\n")
	gotLines := strings.Split(strings.TrimRight(gotText, "\n"), "\n")
	// 行数：**参考 + 16**（不是相等）。
	//
	// 为什么是 +16：Go 侧 overlay 比参考多**两个**设置组 ——
	// ① `client` 组 + `client.close_action`（**v0.56.66 引入**）⇒ +7 行；
	// ② `history` 组 + `history.detail_days`（**v0.56.184 引入**，「完整对话保留期」）⇒ +9 行
	//    （提示文案比 client 那条长，折成两行）。
	// 见 `internal/settings/overlay.go` 与 `testdata/golden/settings/allowed_differences.json`。
	//
	// ⚠ 这个 +7 **不是本条自己定的口径**：Go 侧 `internal/cli/golden_test.go` 的 `cliNotYet`
	// 早就把上限从 3 放到 **8** 并写明了同一件事（那条断言的是"逐行对平的那 77 行里只有 2 行不同"，
	// 与行数差无关）。本条原先写"行数必须相等"⇒ 从 v0.56.66 起就**必然红**，
	// 是**期望过期**、不是回归（2026-10-08 逐行 dump 复核：差异块恰好 2 个 ——
	// `llm.providers` 那 2 行的 dict repr，以及末尾新增的这一段，别处逐字节一致）。
	const wantExtraLines = 16
	check("⑥.3 config list 的行数 == 金标 + 16（多出的是 v0.56.66 的 `client` 组与 v0.56.184 的 `history` 组）",
		len(gotLines) == len(wantLines)+wantExtraLines,
		fmt.Sprintf("参考 %d 行 / Go %d 行（期望 %d）",
			len(wantLines), len(gotLines), len(wantLines)+wantExtraLines))

	// 差异账：本轮实测结论 —— **恰好 2 行**，且就是 `llm.providers` 那一行与它的折行续行
	// （dict repr：参考 `[{'name': 'api', …` vs Go `[map[api_key:sk-…`）。
	diffIndexes := []int{}
	limit := len(wantLines)
	if len(gotLines) < limit {
		limit = len(gotLines)
	}
	for index := 0; index < limit; index++ {
		if wantLines[index] != gotLines[index] {
			diffIndexes = append(diffIndexes, index)
		}
	}
	describe := func() string {
		parts := []string{}
		for _, index := range diffIndexes {
			parts = append(parts, fmt.Sprintf("第%d行 参考=%q Go=%q", index+1,
				wantLines[index], gotLines[index]))
		}
		return strings.Join(parts, "；")
	}
	providerRow := -1
	for index, line := range wantLines {
		if strings.Contains(line, "llm.providers") {
			providerRow = index
			break
		}
	}
	isProvidersRowAndWrap := providerRow >= 0 && len(diffIndexes) == 2 &&
		diffIndexes[0] == providerRow && diffIndexes[1] == providerRow+1
	check("⑥.4 config list 的差异**恰好 2 行**、且就是 llm.providers 那一行与它的折行续行（实测结论）",
		isProvidersRowAndWrap,
		fmt.Sprintf("llm.providers 在第 %d 行；差异：%s", providerRow+1, describe()))
	// 反向：浮点收敛**没有**把这两行修好（别人若声称"浮点修好了 config_list"，这条会红）。
	check("⑥.5 浮点收敛**没有**改变 config_list 的差异形状（D36 的归因已证伪）",
		len(diffIndexes) == 2, describe())
	check("⑥.6 config list 其余 75 行逐字节一致", len(diffIndexes) == 2, describe())
}

// ── ⑦ 结构守卫：真机上这份源码里，浮点档到底是不是"单次委托" ──────────────────

type structCheck struct {
	name        string
	file        string
	fn          string
	caseType    string   // "" = 整个函数体
	mustHave    []string // 必须出现的**调用**（`包.函数`）
	mustNotHave []string // 不许出现的调用
	textNeedles []string // 该函数源码文本里必须出现的字面量
}

var structChecks = []structCheck{
	{
		name: "web.pyTextValue 的 float64 档 → pyjson.FormatRepr",
		file: "src/internal/web/helpers.go", fn: "pyTextValue", caseType: "float64",
		mustHave: []string{"pyjson.FormatRepr"}, mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "httpapi.pythonFloatText → pyjson.FormatRepr",
		file: "src/internal/httpapi/helpers.go", fn: "pythonFloatText",
		mustHave: []string{"pyjson.FormatRepr"}, mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "httpapi.pyStr 的 float64 档 → pythonFloatText（本包那一层）",
		file: "src/internal/httpapi/helpers.go", fn: "pyStr", caseType: "float64",
		mustHave: []string{"pythonFloatText"}, mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "store.pyFloatStr → pyjson.FormatRepr",
		file: "src/internal/store/pystr.go", fn: "pyFloatStr",
		mustHave: []string{"pyjson.FormatRepr"}, mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "llm.pyStr 的 float64 档 → pyjson.FormatRepr",
		file: "src/internal/llm/providers.go", fn: "pyStr", caseType: "float64",
		mustHave: []string{"pyjson.FormatRepr"}, mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "cli.formatPyFloat → pyjson.FormatRepr",
		file: "src/internal/cli/pyvalue.go", fn: "formatPyFloat",
		mustHave: []string{"pyjson.FormatRepr"}, mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "settings.formatNumber 的 float 档 → pyjson.FormatRepr（`{number}` = str(float)）",
		file: "src/internal/settings/settings.go", fn: "formatNumber",
		mustHave:    []string{"pyjson.FormatRepr", "strconv.Itoa"},
		mustNotHave: []string{"strconv.FormatFloat"},
	},
	{
		name: "settings.formatG 仍是**另一条判据**（precision 6 的 'g'，不是 repr）",
		file: "src/internal/settings/settings.go", fn: "formatG",
		mustHave:    []string{"strconv.FormatFloat", "pyjson.FormatRepr"},
		textNeedles: []string{"'g', 6, 64"},
	},
	{
		name: "deps.pyYAMLFloat 仍是**另一条判据**（repr + PyYAML 的 .0e 插入）",
		file: "src/internal/deps/pyyaml_dump.go", fn: "pyYAMLFloat",
		mustHave:    []string{"pyjson.FormatRepr", "strings.Replace"},
		textNeedles: []string{`".0e"`},
	},
}

func checkStructuralDelegations(root string) {
	for index, item := range structChecks {
		body, text, err := functionRegion(filepath.Join(root, item.file), item.fn, item.caseType)
		if err != nil {
			check(fmt.Sprintf("⑦.%d %s", index+1, item.name), false, err.Error())
			continue
		}
		calls := callSelectors(body)
		problems := []string{}
		for _, want := range item.mustHave {
			if !contains(calls, want) {
				problems = append(problems, "缺 "+want)
			}
		}
		for _, banned := range item.mustNotHave {
			if contains(calls, banned) {
				problems = append(problems, "不该有 "+banned)
			}
		}
		for _, needle := range item.textNeedles {
			if !strings.Contains(text, needle) {
				problems = append(problems, "源码里没有 "+needle)
			}
		}
		// "单次委托"这一档要额外钉死：整个分支体只有一条 return。
		if len(item.mustHave) == 1 && len(calls) != 1 {
			problems = append(problems, fmt.Sprintf("分支体里有 %d 个调用（%s）—— 不是单次委托",
				len(calls), strings.Join(calls, ",")))
		}
		check(fmt.Sprintf("⑦.%d %s", index+1, item.name), len(problems) == 0,
			strings.Join(problems, "、")+"；实际调用="+strings.Join(calls, ","))
	}
}

// functionRegion 返回函数（或它某个 `case <caseType>:` 分支）的 AST 体与源码文本。
func functionRegion(path, fn, caseType string) (*ast.BlockStmt, string, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, "", fmt.Errorf("解析 %s 失败：%w", path, err)
	}
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("读 %s 失败：%w", path, err)
	}
	for _, decl := range parsed.Decls {
		funcDecl, ok := decl.(*ast.FuncDecl)
		if !ok || funcDecl.Name.Name != fn || funcDecl.Body == nil {
			continue
		}
		body := funcDecl.Body
		if caseType != "" {
			clause := findCaseClause(body, caseType)
			if clause == nil {
				return nil, "", fmt.Errorf("%s 里找不到 `case %s:`", fn, caseType)
			}
			body = &ast.BlockStmt{List: clause.Body}
		}
		start := fset.Position(body.Pos()).Offset
		end := fset.Position(body.End()).Offset
		return body, string(source[start:end]), nil
	}
	return nil, "", fmt.Errorf("%s 里找不到函数 %s", path, fn)
}

func findCaseClause(body *ast.BlockStmt, caseType string) *ast.CaseClause {
	var found *ast.CaseClause
	ast.Inspect(body, func(node ast.Node) bool {
		if found != nil {
			return false
		}
		clause, ok := node.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, expr := range clause.List {
			if ident, ok := expr.(*ast.Ident); ok && ident.Name == caseType {
				found = clause
				return false
			}
		}
		return true
	})
	return found
}

func callSelectors(body *ast.BlockStmt) []string {
	calls := []string{}
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			if ident, ok := fun.X.(*ast.Ident); ok {
				calls = append(calls, ident.Name+"."+fun.Sel.Name)
			}
		case *ast.Ident:
			// 包内裸调用（例如 `httpapi.pyStr` 的 float64 档委托给本包的 `pythonFloatText`）
			calls = append(calls, fun.Name)
		}
		return true
	})
	return calls
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
