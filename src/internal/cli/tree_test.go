package cli

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// commandTreeJSON 是 tree.go 的**来源证据**：由 gen_tree_dump.py 从参考实现（Python/typer）
// 的真 click 对象抽出，逐字段与 commandTree 相同。本文件的 TestTreeMatchesDump 做往返相等。
//
//go:embed testdata/command_tree.json
var commandTreeJSON []byte

// 金标（渲染基准，**只读**，不许改）：internal/cli → 仓库根 testdata/golden/cli/expected.json
const treeGoldenCLIPath = "../../testdata/golden/cli/expected.json"

// JSON 键 ↔ Go 字段映射（snake_case → CamelCase）：
//
//	treeParam: name→Name, kind→Kind, long_opts→LongOpts, short_opts→ShortOpts,
//	           neg_long_opts→NegLongOpts, neg_short_opts→NegShortOpts, types_text→TypesText,
//	           help_items→HelpItems, required→Required, hidden→Hidden, panel→Panel,
//	           nargs→Nargs, multiple→Multiple, is_flag→IsFlag, count→Count, arg_name→ArgName
//	treeNode:  name→Name, help→Help, short_help→ShortHelp, epilog→Epilog,
//	           deprecated→Deprecated, hidden→Hidden, no_args_is_help→NoArgsIsHelp,
//	           invoke_without_command→InvokeWithoutCommand, usage_suffix→UsageSuffix,
//	           params→Params, subs→Subs
type treeParamJSON struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	LongOpts     string   `json:"long_opts"`
	ShortOpts    string   `json:"short_opts"`
	NegLongOpts  string   `json:"neg_long_opts"`
	NegShortOpts string   `json:"neg_short_opts"`
	TypesText    string   `json:"types_text"`
	HelpItems    []string `json:"help_items"`
	Required     bool     `json:"required"`
	Hidden       bool     `json:"hidden"`
	Panel        string   `json:"panel"`
	Nargs        int      `json:"nargs"`
	Multiple     bool     `json:"multiple"`
	IsFlag       bool     `json:"is_flag"`
	Count        bool     `json:"count"`
	ArgName      string   `json:"arg_name"`
}

type treeNodeJSON struct {
	Name                 string          `json:"name"`
	Help                 string          `json:"help"`
	ShortHelp            string          `json:"short_help"`
	Epilog               string          `json:"epilog"`
	Deprecated           bool            `json:"deprecated"`
	Hidden               bool            `json:"hidden"`
	NoArgsIsHelp         bool            `json:"no_args_is_help"`
	InvokeWithoutCommand bool            `json:"invoke_without_command"`
	UsageSuffix          string          `json:"usage_suffix"`
	Params               []treeParamJSON `json:"params"`
	Subs                 []*treeNodeJSON `json:"subs"`
}

type treeDumpJSON struct {
	Comment    string            `json:"_comment"`
	Regenerate string            `json:"_regenerate"`
	Source     map[string]string `json:"_source"`
	Root       *treeNodeJSON     `json:"root"`
}

type treeGoldenInvocation struct {
	Argv     []string `json:"argv"`
	ExitCode int      `json:"exit_code"`
	Mode     string   `json:"mode"`
	Stderr   string   `json:"stderr"`
	Stdout   string   `json:"stdout"`
}

type treeGoldenFile struct {
	Invocations map[string]treeGoldenInvocation `json:"invocations"`
	Masks       map[string][]string             `json:"masks"`
	Note        string                          `json:"note"`
}

func (n *treeNodeJSON) toTree() *treeNode {
	out := &treeNode{
		Name:                 n.Name,
		Help:                 n.Help,
		ShortHelp:            n.ShortHelp,
		Epilog:               n.Epilog,
		Deprecated:           n.Deprecated,
		Hidden:               n.Hidden,
		NoArgsIsHelp:         n.NoArgsIsHelp,
		InvokeWithoutCommand: n.InvokeWithoutCommand,
		UsageSuffix:          n.UsageSuffix,
	}
	for _, p := range n.Params {
		out.Params = append(out.Params, treeParam{
			Name:         p.Name,
			Kind:         p.Kind,
			LongOpts:     p.LongOpts,
			ShortOpts:    p.ShortOpts,
			NegLongOpts:  p.NegLongOpts,
			NegShortOpts: p.NegShortOpts,
			TypesText:    p.TypesText,
			HelpItems:    append([]string(nil), p.HelpItems...),
			Required:     p.Required,
			Hidden:       p.Hidden,
			Panel:        p.Panel,
			Nargs:        p.Nargs,
			Multiple:     p.Multiple,
			IsFlag:       p.IsFlag,
			Count:        p.Count,
			ArgName:      p.ArgName,
		})
	}
	for _, s := range n.Subs {
		out.Subs = append(out.Subs, s.toTree())
	}
	return out
}

func treeLoadDump(t *testing.T) *treeDumpJSON {
	t.Helper()
	var dump treeDumpJSON
	if err := json.Unmarshal(commandTreeJSON, &dump); err != nil {
		t.Fatalf("解析内嵌 testdata/command_tree.json 失败: %v", err)
	}
	if dump.Root == nil {
		t.Fatal("内嵌 dump 缺少 root")
	}
	return &dump
}

func treeLoadGolden(t *testing.T) *treeGoldenFile {
	t.Helper()
	raw, err := os.ReadFile(treeGoldenCLIPath)
	if err != nil {
		t.Fatalf("读金标 %s 失败: %v（go test 的工作目录必须是 internal/cli）", treeGoldenCLIPath, err)
	}
	var golden treeGoldenFile
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("解析金标 %s 失败: %v", treeGoldenCLIPath, err)
	}
	if len(golden.Invocations) == 0 {
		t.Fatalf("金标 %s 里 invocations 为空", treeGoldenCLIPath)
	}
	return &golden
}

// eq 系列：不一致就报出**完整路径**（如 kb/search.Params[1].HelpItems）。
func treeEqString(t *testing.T, path, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s 不一致:\n  commandTree = %q\n  dump        = %q", path, got, want)
	}
}

func treeEqBool(t *testing.T, path string, got, want bool) {
	t.Helper()
	if got != want {
		t.Errorf("%s 不一致: commandTree = %v, dump = %v", path, got, want)
	}
}

func treeEqHelpItems(t *testing.T, path string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s 长度不一致: commandTree = %d 项 %q, dump = %d 项 %q",
			path, len(got), got, len(want), want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s[%d] 不一致（顺序是契约）:\n  commandTree = %q\n  dump        = %q",
				path, i, got[i], want[i])
		}
	}
}

func treeDiffParam(t *testing.T, path string, got, want treeParam) {
	t.Helper()
	treeEqString(t, path+".Name", got.Name, want.Name)
	treeEqString(t, path+".Kind", got.Kind, want.Kind)
	treeEqString(t, path+".LongOpts", got.LongOpts, want.LongOpts)
	treeEqString(t, path+".ShortOpts", got.ShortOpts, want.ShortOpts)
	treeEqString(t, path+".NegLongOpts", got.NegLongOpts, want.NegLongOpts)
	treeEqString(t, path+".NegShortOpts", got.NegShortOpts, want.NegShortOpts)
	treeEqString(t, path+".TypesText", got.TypesText, want.TypesText)
	treeEqHelpItems(t, path+".HelpItems", got.HelpItems, want.HelpItems)
	treeEqBool(t, path+".Required", got.Required, want.Required)
	treeEqBool(t, path+".Hidden", got.Hidden, want.Hidden)
	treeEqString(t, path+".Panel", got.Panel, want.Panel)
	if got.Nargs != want.Nargs {
		t.Errorf("%s.Nargs 不一致: commandTree = %d, dump = %d", path, got.Nargs, want.Nargs)
	}
	treeEqBool(t, path+".Multiple", got.Multiple, want.Multiple)
	treeEqBool(t, path+".IsFlag", got.IsFlag, want.IsFlag)
	treeEqBool(t, path+".Count", got.Count, want.Count)
	treeEqString(t, path+".ArgName", got.ArgName, want.ArgName)
}

func treeDiffNode(t *testing.T, path string, got, want *treeNode) {
	t.Helper()
	if got == nil || want == nil {
		t.Errorf("%s 节点存在性不一致: commandTree=%v, dump=%v", path, got != nil, want != nil)
		return
	}
	treeEqString(t, path+".Name", got.Name, want.Name)
	treeEqString(t, path+".Help", got.Help, want.Help)
	treeEqString(t, path+".ShortHelp", got.ShortHelp, want.ShortHelp)
	treeEqString(t, path+".Epilog", got.Epilog, want.Epilog)
	treeEqBool(t, path+".Deprecated", got.Deprecated, want.Deprecated)
	treeEqBool(t, path+".Hidden", got.Hidden, want.Hidden)
	treeEqBool(t, path+".NoArgsIsHelp", got.NoArgsIsHelp, want.NoArgsIsHelp)
	treeEqBool(t, path+".InvokeWithoutCommand", got.InvokeWithoutCommand, want.InvokeWithoutCommand)
	treeEqString(t, path+".UsageSuffix", got.UsageSuffix, want.UsageSuffix)

	if len(got.Params) != len(want.Params) {
		t.Errorf("%s.Params 数量不一致: commandTree = %d, dump = %d", path, len(got.Params), len(want.Params))
	} else {
		for i := range got.Params {
			treeDiffParam(t, fmt.Sprintf("%s.Params[%d]", path, i), got.Params[i], want.Params[i])
		}
	}
	if len(got.Subs) != len(want.Subs) {
		t.Errorf("%s.Subs 数量不一致: commandTree = %d, dump = %d", path, len(got.Subs), len(want.Subs))
		return
	}
	for i := range got.Subs {
		sub := path
		if sub == "<root>" {
			sub = ""
		}
		if sub != "" {
			sub += "/"
		}
		treeDiffNode(t, sub+got.Subs[i].Name, got.Subs[i], want.Subs[i])
	}
}

// TestTreeMatchesDump 核心断言：内嵌 dump 与 commandTree **逐节点、逐参数、逐字段**相等。
func TestTreeMatchesDump(t *testing.T) {
	dump := treeLoadDump(t)
	treeDiffNode(t, "<root>", commandTree, dump.Root.toTree())
}

// TestTreeShape 结构断言：根 32 个子命令、全树 2 个 hidden、8 个子命令组（逐个点名）。
func TestTreeShape(t *testing.T) {
	if got := len(commandTree.Subs); got != 32 {
		t.Errorf("根的子命令数 = %d, want 32", got)
	}

	var hidden []string
	var walk func(n *treeNode, path string)
	walk = func(n *treeNode, path string) {
		if n.Hidden {
			hidden = append(hidden, path)
		}
		for _, sub := range n.Subs {
			walk(sub, path+"/"+sub.Name)
		}
	}
	for _, sub := range commandTree.Subs {
		walk(sub, sub.Name)
	}
	sort.Strings(hidden)
	wantHidden := []string{"engine/serve", "pick-folder"}
	if strings.Join(hidden, ",") != strings.Join(wantHidden, ",") {
		t.Errorf("hidden 节点 = %q, want %q", hidden, wantHidden)
	}

	var groups []string
	for _, sub := range commandTree.Subs {
		if len(sub.Subs) > 0 {
			groups = append(groups, sub.Name)
		}
	}
	wantGroups := []string{"kb", "tools", "remote", "engine", "deps", "eval", "config", "service"}
	if strings.Join(groups, ",") != strings.Join(wantGroups, ",") {
		t.Errorf("根下的子命令组 = %q, want %q", groups, wantGroups)
	}
	for _, name := range wantGroups {
		if n := lookupNode(name); n == nil || len(n.Subs) == 0 {
			t.Errorf("子命令组 %q 不存在或没有子命令", name)
		}
	}

	// hidden 命令仍在表里可查（渲染侧自己决定跳不跳）。
	if n := lookupNode("pick-folder"); n == nil || !n.Hidden {
		t.Errorf("lookupNode(pick-folder) = %+v, want hidden 节点", n)
	}
	if n := lookupNode("engine", "serve"); n == nil || !n.Hidden {
		t.Errorf("lookupNode(engine/serve) = %+v, want hidden 节点", n)
	}
}

// TestTreeUsageSuffixes 三条 usage 后缀逐字（金标里 help_top / help_selfcheck / service plan 错误行）。
func TestTreeUsageSuffixes(t *testing.T) {
	cases := []struct {
		path []string
		want string
	}{
		{nil, "[OPTIONS] COMMAND [ARGS]..."},
		{[]string{"selfcheck"}, "[OPTIONS] [location]"},
		{[]string{"service", "plan"}, "[OPTIONS] {name}"},
	}
	for _, tc := range cases {
		n := lookupNode(tc.path...)
		if n == nil {
			t.Errorf("lookupNode(%q) = nil", tc.path)
			continue
		}
		if n.UsageSuffix != tc.want {
			t.Errorf("%v.UsageSuffix = %q, want %q", tc.path, n.UsageSuffix, tc.want)
		}
	}
}

// treeGoldenHelpCases 14 份 help 金标 → 命令路径（显式列表，顺序按金标里的名字）。
var treeGoldenHelpCases = []struct {
	key  string
	path []string
}{
	{"help_top", nil},
	{"help_kb", []string{"kb"}},
	{"help_service", []string{"service"}},
	{"help_engine", []string{"engine"}},
	{"help_remote", []string{"remote"}},
	{"help_deps", []string{"deps"}},
	{"help_eval", []string{"eval"}},
	{"help_tools", []string{"tools"}},
	{"help_doctor", []string{"doctor"}},
	{"help_selfcheck", []string{"selfcheck"}},
	{"help_diag", []string{"diag"}},
	{"help_client", []string{"client"}},
	{"help_setup", []string{"setup"}},
	{"config_help", []string{"config"}},
}

// TestTreeGoldenHelpPaths 14 份 help 的路径都能查出节点，且金标里的 Usage 行 == "Usage: root <path> <UsageSuffix>"。
func TestTreeGoldenHelpPaths(t *testing.T) {
	golden := treeLoadGolden(t)
	if len(treeGoldenHelpCases) != 14 {
		t.Fatalf("显式 help 路径列表 = %d 条, want 14", len(treeGoldenHelpCases))
	}

	declared := map[string]bool{}
	for _, tc := range treeGoldenHelpCases {
		if declared[tc.key] {
			t.Errorf("help 路径列表里 %q 重复", tc.key)
		}
		declared[tc.key] = true

		inv, ok := golden.Invocations[tc.key]
		if !ok {
			t.Errorf("金标里没有 invocation %q", tc.key)
			continue
		}
		// 路径必须等于金标 argv 去掉结尾 --help 后的命令路径（从金标里抽，不手抄）。
		if len(inv.Argv) == 0 || inv.Argv[len(inv.Argv)-1] != "--help" {
			t.Errorf("%s: 金标 argv = %q, want 以 --help 结尾", tc.key, inv.Argv)
			continue
		}
		fromGolden := strings.Join(inv.Argv[:len(inv.Argv)-1], " ")
		gotPath := strings.Join(tc.path, " ")
		if fromGolden != gotPath {
			t.Errorf("%s: 金标 argv 推出路径 = %q, 列表写的是 %q", tc.key, fromGolden, gotPath)
		}

		n := lookupNode(tc.path...)
		if n == nil {
			t.Errorf("%s: lookupNode(%q) = nil（路径应可查）", tc.key, tc.path)
			continue
		}
		usage := "Usage: root"
		if gotPath != "" {
			usage += " " + gotPath
		}
		usage += " " + n.UsageSuffix
		if !strings.Contains(inv.Stdout, usage) {
			t.Errorf("%s: 金标 stdout 里找不到 %q（UsageSuffix 与金标不一致）", tc.key, usage)
		}
	}

	// 金标里所有 help_* / config_help 都必须在上面的显式列表里（防新增 help 漏挂）。
	for key := range golden.Invocations {
		if !strings.HasPrefix(key, "help_") && key != "config_help" {
			continue
		}
		if !declared[key] {
			t.Errorf("金标里有 %q，但 treeGoldenHelpCases 没列它", key)
		}
	}
}

// treeGoldenPanelNames 从金标 help_top 的 Commands 面板里抽命令名。
// 几何规则（只依赖金标文本，不依赖我们自己的树）：
//   - 面板行 = 以 '│' 开头、夹在 "╭─ ... Commands ..." 与 "╰" 之间的行；
//   - 去掉 '│' 后的**最小**首个非空格偏移 = 命令名列起点；
//   - 比它大的最小偏移 = 描述列起点（换行续行都从那儿开始）；
//   - 首个非空格偏移 == 命令名列起点的行 = 命令名行。
func treeGoldenPanelNames(t *testing.T, stdout, title string) []string {
	t.Helper()
	lines := strings.Split(stdout, "\n")
	start := -1
	for i, ln := range lines {
		if strings.HasPrefix(ln, "╭─") && strings.Contains(ln, title) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("金标里找不到 %q 面板的顶边", title)
	}
	var body []string
	for _, ln := range lines[start+1:] {
		if strings.HasPrefix(ln, "╰") {
			break
		}
		if strings.HasPrefix(ln, "│") {
			body = append(body, strings.TrimPrefix(ln, "│"))
		}
	}
	if len(body) == 0 {
		t.Fatalf("金标 %q 面板里没有数据行", title)
	}
	offsets := make([]int, len(body))
	nameOff := -1
	for i, ln := range body {
		offsets[i] = len(ln) - len(strings.TrimLeft(ln, " "))
		if nameOff < 0 || offsets[i] < nameOff {
			nameOff = offsets[i]
		}
	}
	descOff := -1
	for _, off := range offsets {
		if off > nameOff && (descOff < 0 || off < descOff) {
			descOff = off
		}
	}
	var names []string
	for i, ln := range body {
		if offsets[i] != nameOff {
			continue
		}
		end := descOff
		if end < 0 || end > len(ln) {
			end = len(ln)
		}
		name := strings.TrimSpace(ln[nameOff:end])
		if name == "" {
			t.Fatalf("金标 %q 面板里有一行的命令名是空的: %q", title, ln)
		}
		names = append(names, name)
	}
	return names
}

// TestTreeTopLevelNamesMatchGolden 顶层 32 个子命令（含 hidden）与金标 help_top 的 Commands 面板对齐：
// 面板里出现的名字集合 == 非 hidden 的根子命令（顺序也一致）；hidden 的不在面板里。
func TestTreeTopLevelNamesMatchGolden(t *testing.T) {
	golden := treeLoadGolden(t)
	inv, ok := golden.Invocations["help_top"]
	if !ok {
		t.Fatal("金标里没有 help_top")
	}
	goldenNames := treeGoldenPanelNames(t, inv.Stdout, "Commands")

	var visible []string
	var hiddenNames []string
	for _, sub := range commandTree.Subs {
		if sub.Hidden {
			hiddenNames = append(hiddenNames, sub.Name)
			continue
		}
		visible = append(visible, sub.Name)
	}
	if len(hiddenNames) != 1 || hiddenNames[0] != "pick-folder" {
		t.Errorf("根下 hidden 子命令 = %q, want [pick-folder]", hiddenNames)
	}
	if len(visible)+len(hiddenNames) != len(commandTree.Subs) {
		t.Errorf("可见 %d + hidden %d != 根子命令 %d",
			len(visible), len(hiddenNames), len(commandTree.Subs))
	}
	if strings.Join(goldenNames, ",") != strings.Join(visible, ",") {
		t.Errorf("金标 help_top 的 Commands 面板名字 = %q\ncommandTree 非 hidden 根子命令 = %q",
			goldenNames, visible)
	}
	for _, name := range hiddenNames {
		for _, gn := range goldenNames {
			if gn == name {
				t.Errorf("hidden 命令 %q 不该出现在 help_top 的 Commands 面板里", name)
			}
		}
	}
}

// TestTreeLookupNode 路径查找：命中/未命中/空路径。
func TestTreeLookupNode(t *testing.T) {
	if got := lookupNode(); got != commandTree {
		t.Errorf("lookupNode() = %p, want commandTree %p", got, commandTree)
	}
	for _, path := range [][]string{
		{"kb"}, {"kb", "search"}, {"engine", "serve"}, {"service", "plan"}, {"config", "get"},
	} {
		if lookupNode(path...) == nil {
			t.Errorf("lookupNode(%q) = nil, want 命中", path)
		}
	}
	for _, path := range [][]string{
		{"nope"}, {"kb", "nope"}, {"engine", "serve", "deeper"}, {"KB"}, {""},
	} {
		if got := lookupNode(path...); got != nil {
			t.Errorf("lookupNode(%q) = %+v, want nil", path, got)
		}
	}
}

// TestTreeDumpSelfCheck dump 元信息 + 不含本机家目录/用户名痕迹。
func TestTreeDumpSelfCheck(t *testing.T) {
	dump := treeLoadDump(t)
	if !strings.Contains(dump.Regenerate, "gen_tree_dump.py") {
		t.Errorf("_regenerate 没写清重新生成的命令: %q", dump.Regenerate)
	}
	if !strings.Contains(dump.Comment, "不许手写") {
		t.Errorf("_comment 没写明不许手改: %q", dump.Comment)
	}
	if got := dump.Source["entrypoint"]; got != "typer.main.get_command(deployfix.cli.main.app)" {
		t.Errorf("_source.entrypoint = %q", got)
	}
	if got := dump.Source["markup_mode"]; got != "rich" {
		t.Errorf("_source.markup_mode = %q, want rich", got)
	}
	for _, key := range []string{"typer", "click", "python", "note"} {
		if dump.Source[key] == "" {
			t.Errorf("_source[%q] 为空", key)
		}
	}

	text := string(commandTreeJSON)
	for _, bad := range []string{"/home/", "/Users/", ":\\Users", "/root/"} {
		if strings.Contains(text, bad) {
			t.Errorf("dump 里出现机器相关路径 %q（不许出现家目录/用户名/主机名）", bad)
		}
	}
}

func treeParamByName(t *testing.T, path []string, name string) treeParam {
	t.Helper()
	n := lookupNode(path...)
	if n == nil {
		t.Fatalf("lookupNode(%q) = nil", path)
	}
	for _, p := range n.Params {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("%v 里没有参数 %q", path, name)
	return treeParam{}
}

// TestTreeParserFieldInvariants 钉住解析侧要用的字段（Nargs / Multiple / IsFlag / Count / ArgName）。
// 这些取值都在生成 dump 时用**真 click 对象**核过（_scratch/round_p3_2/tree_probe_extra.py +
// tree_check_newfields.py），这里把核过的事实钉成断言，防"抽取退化成恒 0 / 恒 false"：
//   - 213 个参数里 nargs != 1 的只有 config set 的 pairs（list[str] → -1）；
//   - multiple == true 只有两处：remote add 的 --tag、remote capabilities 的 --name；
//   - count == true 一处也没有（本树没有计数开关）；
//   - is_flag == true 的 121 个参数，类型格一律为空（bool 被 _print_options_panel 滤掉）；
//   - 每个叫 help 的参数都是 flag；
//   - ArgName 口径：argument 写 click 的 param.name，option 一律 ""。
func TestTreeParserFieldInvariants(t *testing.T) {
	// ① config set 的 pairs argument：list[str] ⇒ Nargs = -1、Required。
	pairs := treeParamByName(t, []string{"config", "set"}, "pairs")
	if pairs.Kind != "argument" {
		t.Errorf("config/set.pairs.Kind = %q, want argument", pairs.Kind)
	}
	if pairs.Nargs != -1 {
		t.Errorf("config/set.pairs.Nargs = %d, want -1", pairs.Nargs)
	}
	if !pairs.Required {
		t.Errorf("config/set.pairs.Required = false, want true")
	}
	if pairs.ArgName != "pairs" {
		t.Errorf("config/set.pairs.ArgName = %q, want %q", pairs.ArgName, "pairs")
	}

	// ② service plan 的 name argument。
	plan := treeParamByName(t, []string{"service", "plan"}, "name")
	if plan.Kind != "argument" {
		t.Errorf("service/plan.name.Kind = %q, want argument", plan.Kind)
	}
	if plan.Nargs != 1 {
		t.Errorf("service/plan.name.Nargs = %d, want 1", plan.Nargs)
	}
	if !plan.Required {
		t.Errorf("service/plan.name.Required = false, want true")
	}
	if plan.ArgName != "name" {
		t.Errorf("service/plan.name.ArgName = %q, want %q", plan.ArgName, "name")
	}
	if got := lookupNode("service", "plan").UsageSuffix; got != "[OPTIONS] {name}" {
		t.Errorf("service/plan.UsageSuffix = %q, want %q", got, "[OPTIONS] {name}")
	}

	// ③ 全树：字段的取值面 + 口径一致性。
	var (
		nParams, nFlag int
		oddNargs       []string
		multiples      []string
		counts         []string
	)
	var walk func(n *treeNode, path string)
	walk = func(n *treeNode, path string) {
		for i, p := range n.Params {
			where := fmt.Sprintf("%s.Params[%d](%s)", path, i, p.Name)
			short := p.Name
			if path != "<root>" {
				short = path + "." + p.Name
			}
			nParams++
			switch p.Kind {
			case "argument":
				if p.ArgName != p.Name {
					t.Errorf("%s: argument 的 ArgName = %q, want = Name %q", where, p.ArgName, p.Name)
				}
				if p.Nargs != 1 {
					oddNargs = append(oddNargs, fmt.Sprintf("%s=%d", short, p.Nargs))
				}
			case "option":
				if p.ArgName != "" {
					t.Errorf("%s: option 的 ArgName = %q, want \"\"", where, p.ArgName)
				}
			default:
				t.Errorf("%s: Kind = %q, want option|argument", where, p.Kind)
			}
			if p.Nargs == 0 {
				t.Errorf("%s: Nargs = 0（click 的 nargs 不会是 0）", where)
			}
			if p.IsFlag {
				nFlag++
				if p.TypesText != "" {
					t.Errorf("%s: IsFlag == true 但 TypesText = %q（bool 的类型格必须是空）", where, p.TypesText)
				}
			}
			if p.Multiple {
				multiples = append(multiples, short)
			}
			if p.Count {
				counts = append(counts, short)
			}
			if p.Name == "help" && !p.IsFlag {
				t.Errorf("%s: 叫 help 的参数不是 flag", where)
			}
		}
		for _, sub := range n.Subs {
			next := ""
			if path != "<root>" {
				next = path + "/"
			}
			walk(sub, next+sub.Name)
		}
	}
	walk(commandTree, "<root>")

	if nParams != 214 {
		// 213 是参考实现（Python / typer）树里的参数数；**214 = 213 + 1**：
		// v0.56.65 加的那一个 `client --close-action`（用户第 3 条：关窗动作偏好）。
		// 它是**隐藏开关**（`Hidden=true`）⇒ 不进 `--help`，`help_client` 金标因此逐字节不变；
		// 隐藏的理由与"重生成之后必须加回来"的提醒写在 `testdata/command_tree.json` 的 `_go_extras`。
		t.Errorf("参数总数 = %d, want 214（213 参考 + 1 个 Go 侧隐藏项 close_action）", nParams)
	}
	if nFlag != 121 {
		t.Errorf("IsFlag == true 的参数数 = %d, want 121", nFlag)
	}
	sort.Strings(oddNargs)
	wantOdd := []string{"config/set.pairs=-1"}
	if strings.Join(oddNargs, ",") != strings.Join(wantOdd, ",") {
		t.Errorf("argument 里 Nargs != 1 的 = %q, want %q", oddNargs, wantOdd)
	}
	sort.Strings(multiples)
	wantMultiples := []string{"remote/add.tag", "remote/capabilities.name"}
	if strings.Join(multiples, ",") != strings.Join(wantMultiples, ",") {
		t.Errorf("Multiple == true 的 = %q, want %q", multiples, wantMultiples)
	}
	if len(counts) != 0 {
		t.Errorf("Count == true 的 = %q, want 空（本树没有计数开关）", counts)
	}
}
