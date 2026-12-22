// 命令：54 —— P4 第八块（`internal/ui`）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（注入点接没接上、宿主 Console 缺了会不会静默退回、
// "本层没有原语所以不加闸门"这句话是不是真的、真 IO 与假件给的不是同一批结果）——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/ui/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_8/build_54.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_8\accept_54.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 四组（与简报的四组起手一一对应）：
//
//	① 装配 —— 五个注入点逐项非 nil / 与 InjectionPointCount 对账 / 缺一个必须点名 panic /
//	          `MakeConsole(nil)` 必须响亮
//	② **闸门（如实写「本层无原语」）** —— 全包零个 `DEPLOYFIX_` 字面量、零个闸门形状标识符、
//	          危险原语调用逐个白名单、不许 import 起子进程/出网/数据库那几个包
//	③ 金标对账 —— 三组条数 / id 唯一 / expected 全覆盖 / **真 IO 回放**（真临时目录 + 真
//	          `os.ReadFile`）/ 常量表逐字节 / 真 Writer 落点
//	④ 掩码与编码自查 —— utf-8 / ascii（不可解码字节）/ 编解码器不可用三档**用真值喂**；
//	          cp936 那一档按 `runtime.GOOS` **自报**；金标里没有本机 home/用户名/主机名，
//	          而且**掩码真的被真值喂过**（`<HOME>` 那一串是 `<REAL_HOME>` 用例的落点）
//
// 纪律：本程序**只读**（除了写一个自己的临时目录），不起子进程、不出网、不碰注册表 ⇒
// 与 `internal/ui` 一样**不需要闸门**。
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	// 只用 `golden` 的**取值助手**（Arr/Obj/Value/Str/Has）—— 它们不碰路径；
	// `golden.Load` / `golden.Root()` **不用**（它们按编译时源码路径推仓库根）。
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/ui"
)

var failures []string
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

func main() {
	fmt.Printf("平台：%s/%s\n", runtime.GOOS, runtime.GOARCH)
	// ⚠ **不用 `golden.Load`**：它按 `runtime.Caller` 推仓库根 = **编译时**的源码路径 ——
	// 交叉编译是在 ext4 沙盒里做的，Windows 上跑起来会去找 `/home/…`。
	// 验收程序一律认**运行时的相对路径**（这也是模板里 `os.Getwd()` 那条纪律）。
	cases, err := loadGolden(filepath.Join("src", "testdata", "golden", "ui", "cases.json"))
	if err != nil {
		fmt.Println("FAIL  读 cases.json 失败（请在**仓库根**跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	expected, err := loadGolden(filepath.Join("src", "testdata", "golden", "ui", "expected.json"))
	if err != nil {
		fmt.Println("FAIL  读 expected.json 失败（请在**仓库根**跑）:", err)
		os.Exit(1)
	}

	checkAssembly()
	checkGates()
	checkGolden(cases, expected)
	checkEncoding()

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// loadGolden 读一份保序 JSON 对象（**运行时相对路径**，不用 `golden.Root()`）。
func loadGolden(path string) (*pyjson.Object, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return pyjson.DecodeObject(raw)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	deps := ui.System(ui.SystemOptions{Stdout: io.Discard})
	points := []struct {
		name  string
		value any
	}{
		{"TargetEncoding", deps.TargetEncoding},
		{"CanEncode", deps.CanEncode},
		{"ReadFile", deps.ReadFile},
		{"Sleep", deps.Sleep},
		{"Stdout", deps.Stdout},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 生产装配逐项非 nil（ui.System）", len(missing) == 0, strings.Join(missing, "、"))
	check("①.2 注入点个数与包自报对账",
		len(points) == ui.InjectionPointCount,
		"单测列了 "+strconv.Itoa(len(points))+" 个、包自报 "+strconv.Itoa(ui.InjectionPointCount))

	// **逐项 drop**：值类型装箱进 `any` 之后不等于 nil ⇒ 必须在 `*Deps` 上直接置 nil。
	drops := []struct {
		name string
		drop func(*ui.Deps)
	}{
		{"TargetEncoding", func(d *ui.Deps) { d.TargetEncoding = nil }},
		{"CanEncode", func(d *ui.Deps) { d.CanEncode = nil }},
		{"ReadFile", func(d *ui.Deps) { d.ReadFile = nil }},
		{"Sleep", func(d *ui.Deps) { d.Sleep = nil }},
		{"Stdout", func(d *ui.Deps) { d.Stdout = nil }},
	}
	unnamed := []string{}
	for _, drop := range drops {
		broken := deps
		drop.drop(&broken)
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					unnamed = append(unnamed, drop.name+"(没 panic)")
					return
				}
				if message := fmt.Sprint(recovered); !strings.Contains(message, drop.name) {
					unnamed = append(unnamed, drop.name+"(没点名)")
				}
			}()
			broken.Require()
		}()
	}
	check("①.3 逐项 drop ⇒ Require() panic 且点名那一个", len(unnamed) == 0,
		strings.Join(unnamed, "、"))

	nilHostPanicked := false
	func() {
		defer func() { nilHostPanicked = recover() != nil }()
		ui.MakeConsole(ui.System(ui.SystemOptions{Stdout: io.Discard}), nil)
	}()
	check("①.4 MakeConsole(nil 宿主) 响亮（不静默退回「什么都不打印」）", nilHostPanicked, "没有 panic")

	// `TargetEncoding` 必须自己兜底，而且解析出来的名字本包要认识。
	encoding := ui.TargetEncoding(deps, "stdout")
	kind, _ := ui.CanonicalEncoding(encoding)
	check("①.5 生产 TargetEncoding 自兜底且本包认识", encoding != "" && kind != ui.EncodingUnknown,
		"解析出 "+strconv.Quote(encoding))
	fmt.Printf("      本机目标编码自报：%s（%s/%s）\n", encoding, runtime.GOOS, runtime.GOARCH)
}

// ── ② 闸门：**本层没有原语 ⇒ 一道闸门都不许造** ────────────────────────────

// 危险原语调用的白名单（与 `internal/ui/assembly_test.go` 的 `allowedCalls` 同一份口径）。
var allowedCalls = map[string]bool{
	"os.ReadFile":             true,
	"os.Getenv":               true,
	"os.Stdout":               true,
	"os.IsNotExist":           true,
	"syscall.NewLazyDLL":      true,
	"syscall.UTF16FromString": true,
	"syscall.Stdout":          true,
	"syscall.Stderr":          true,
}

func checkGates() {
	files, err := filepath.Glob("src/internal/ui/*.go")
	if err != nil || len(files) == 0 {
		check("②.0 列 internal/ui 的包文件", false, "glob 失败或为空（在仓库根跑？）")
		return
	}
	literals, gateNames, offenders, forbiddenImports := []string{}, []string{}, []string{}, []string{}
	scanned := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		scanned++
		source, err := os.ReadFile(path)
		if err != nil {
			check("②.0 读 "+path, false, err.Error())
			return
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
		if err != nil {
			check("②.0 解析 "+path, false, err.Error())
			return
		}
		for _, item := range parsed.Imports {
			switch name := strings.Trim(item.Path.Value, `"`); name {
			case "os/exec", "net", "net/http", "database/sql":
				forbiddenImports = append(forbiddenImports, filepath.Base(path)+":"+name)
			}
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch item := node.(type) {
			case *ast.BasicLit:
				if item.Kind == token.STRING && strings.Contains(item.Value, "DEPLOYFIX_") {
					literals = append(literals, filepath.Base(path)+":"+item.Value)
				}
			case *ast.FuncDecl:
				if strings.HasPrefix(item.Name.Name, "Gate") || strings.Contains(item.Name.Name, "Allow") {
					gateNames = append(gateNames, item.Name.Name)
				}
			case *ast.SelectorExpr:
				pkg, ok := item.X.(*ast.Ident)
				if !ok {
					return true
				}
				call := pkg.Name + "." + item.Sel.Name
				switch {
				case strings.HasPrefix(call, "os."), strings.HasPrefix(call, "exec."),
					strings.HasPrefix(call, "net."), strings.HasPrefix(call, "syscall."):
					if !allowedCalls[call] {
						offenders = append(offenders, filepath.Base(path)+":"+call)
					}
				}
			}
			return true
		})
	}
	check("②.1 扫到的包文件数 ≥ 6（守卫自己的作用域对不对）", scanned >= 6,
		"只扫到 "+strconv.Itoa(scanned)+" 个")
	check("②.2 全包零个 `DEPLOYFIX_` 字面量（「本层无原语 ⇒ 不新增闸门」）", len(literals) == 0,
		strings.Join(literals, "、"))
	check("②.3 全包零个闸门形状的标识符（Gate* / Allow*）", len(gateNames) == 0,
		strings.Join(gateNames, "、"))
	check("②.4 危险原语调用逐个在白名单里（起子进程 / 写盘 / 出网 / 注册表 / 提权 都是 0）",
		len(offenders) == 0, strings.Join(offenders, "、"))
	check("②.5 不许 import os/exec · net · net/http · database/sql", len(forbiddenImports) == 0,
		strings.Join(forbiddenImports, "、"))
	fmt.Println("      ② 如实登记：internal/ui 的危险原语计数 = 0（只有「往调用方给的 Writer 写字」+ 一次 Sleep）")
	fmt.Println("      ② 如实登记：**本层没有原语 ⇒ 不新增闸门**（造一个没原语挂着的闸门 = 一条假账）")
}

// ── ③ 金标对账 ──────────────────────────────────────────────────────────────

func checkGolden(cases *pyjson.Object, expected *pyjson.Object) {
	want := []struct {
		group string
		count int
	}{
		{"console_cases", 46},
		{"render_cases", 69},
		{"approve_cases", 45},
	}
	seen := map[string]string{}
	total, covered := 0, 0
	for _, group := range want {
		rows := golden.Arr(cases, group.group)
		bucket := golden.Obj(golden.Value(expected, group.group))
		if bucket == nil {
			check("③.1 "+group.group+" 在金标里有分组", false, "expected.json 里没有它")
			continue
		}
		problems := []string{}
		if len(rows) != group.count {
			problems = append(problems, "条数 "+strconv.Itoa(len(rows))+"≠"+strconv.Itoa(group.count))
		}
		for _, raw := range rows {
			id := golden.Str(golden.Obj(raw), "id")
			if _, dup := seen[id]; dup {
				problems = append(problems, id+"(跨组重名)")
			}
			seen[id] = group.group
			total++
			if golden.Has(bucket, id) {
				covered++
			} else {
				problems = append(problems, id+"(expected 缺)")
			}
		}
		check("③.1 "+group.group+" 条数 + id 唯一 + expected 全覆盖", len(problems) == 0,
			strings.Join(problems, "、"))
	}
	check("③.2 三组总计 160 条、expected 覆盖 160 条", total == 160 && covered == total,
		"cases="+strconv.Itoa(total)+" covered="+strconv.Itoa(covered))

	// ③.3 **真 IO 回放**：真临时目录 + 真 transcript.jsonl + 真 `os.ReadFile`（生产注入面），
	// 渲染出来的行必须与金标里同一条用例的 `print` 载荷**逐字节**一致。
	dir, err := os.MkdirTemp("", "df-ui-accept-")
	if err != nil {
		check("③.3 造临时会话目录", false, err.Error())
		return
	}
	defer os.RemoveAll(dir)
	transcript := "{\"kind\": \"run_start\", \"session_id\": \"s1\", \"project\": \"demo\"}\n" +
		"{\"kind\": \"llm\", \"content\": \"我先看看\\n日志\", \"tool_calls\": [{\"name\": \"read_file\", \"args\": {\"path\": \"/a/b\"}}, {\"name\": \"search\", \"arguments\": \"git\"}]}\n" +
		"{\"kind\": \"tool\", \"name\": \"read_file\", \"ok\": true, \"output_tail\": \"line1\\nline2\"}\n" +
		"{\"kind\": \"tool\", \"name\": \"broken\", \"ok\": false, \"output_tail\": \"boom\"}\n"
	if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(transcript), 0o644); err != nil {
		check("③.3 写临时 transcript", false, err.Error())
		return
	}
	recorder := &recordingPrinter{}
	deps := ui.System(ui.SystemOptions{Stdout: io.Discard})
	shown, err := ui.ReplayTranscript(deps, ui.MakeConsole(deps, recorder), dir, true)
	if err != nil {
		check("③.3 真 IO 回放不报错", false, err.Error())
		return
	}
	wantLines := goldenPrintLines(expected, "render_cases", "replay_full_sequence")
	gotLines := recorder.prints
	// ⚠ 金标冻的是**编码无关的 markup 原文**（UTF-8 那台机器上生成的）；真机上的输出还要过
	// **本机**的降级链。所以比之前先把金标那一行过一遍 `SafeText` —— 否则在 cp936 控制台上
	// 这条判据会把"正确降级"（`✓`→`OK`、`⏎`→`?`）报成失败（Windows 原生第一次跑就是这么红的）。
	for index := range wantLines {
		wantLines[index] = ui.SafeText(deps, wantLines[index], "")
	}
	lineOK := len(wantLines) == len(gotLines)
	detail := ""
	if !lineOK {
		detail = "参考 " + strconv.Itoa(len(wantLines)) + " 行、真机 " + strconv.Itoa(len(gotLines)) + " 行"
	} else {
		for index := range wantLines {
			if wantLines[index] != gotLines[index] {
				lineOK = false
				detail = "第 " + strconv.Itoa(index+1) + " 行：\n  参考: " + wantLines[index] +
					"\n  真机: " + gotLines[index]
				break
			}
		}
	}
	check("③.3 真 IO 回放（真临时文件 + 真 os.ReadFile）与金标逐行一致"+
		"（金标那一侧先过本机降级链 ⇒ 两平台都可判）", lineOK, detail)
	check("③.4 回放条数 = 4（真文件里 4 条合法记录）", shown == 4, "实际 "+strconv.Itoa(shown))

	// ③.5 常量表逐字节（`constants` 用例的 result）。
	constantsRow := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, "console_cases")),
		"constants"))
	wantCanon := pyjson.CanonicalString(golden.Value(constantsRow, "result"))
	gotCanon := pyjson.CanonicalString(ui.Constants())
	check("③.5 常量表（符号表 / 判定标题 / 同义词 / 徽章 / 魔法词）与金标逐字节",
		gotCanon == wantCanon, "Go: "+shorten(gotCanon)+"\n             参考: "+shorten(wantCanon))

	// ③.6 真 Writer 落点：`SafePrint` 写到真 `*bytes.Buffer`（逐字节 + 逐次 write）。
	buffer := &bytes.Buffer{}
	writer := &countingWriter{inner: buffer}
	if err := ui.SafePrint(deps, writer, "✓", 1, true, nil); err != nil {
		check("③.6 SafePrint 写真 Writer", false, err.Error())
		return
	}
	symbol := "✓"
	if !deps.CanEncode("✓", ui.TargetEncoding(deps, "stdout")) {
		symbol = "OK" // 本机目标编码表示不了它（例如 Windows 的 cp936 控制台）⇒ 按降级链期望
	}
	wantText := symbol + " 1 True None\n"
	check("③.6 SafePrint 写真 Writer（逐字节 + 逐次 write：4 段 + 3 个 sep + end = 8 次）",
		buffer.String() == wantText && writer.writes == 8,
		fmt.Sprintf("字节=%q writes=%d（期望 %q / 8）", buffer.String(), writer.writes, wantText))
}

// recordingPrinter 收 `Print` 的载荷（宿主 Console 的替身）。
type recordingPrinter struct {
	prints  []string
	panels  []ui.Panel
	noMarku []string
}

func (p *recordingPrinter) Print(markup string) error {
	p.prints = append(p.prints, markup)
	return nil
}

func (p *recordingPrinter) PrintNoMarkup(text string) error {
	p.noMarku = append(p.noMarku, text)
	return nil
}

func (p *recordingPrinter) PrintPanel(panel ui.Panel) error {
	p.panels = append(p.panels, panel)
	return nil
}

func (p *recordingPrinter) PrintJSON(string) error { return nil }

func (p *recordingPrinter) Input(string) (string, error) { return "", ui.ErrEOF }

type countingWriter struct {
	inner  io.Writer
	writes int
}

func (w *countingWriter) Write(data []byte) (int, error) {
	w.writes++
	return w.inner.Write(data)
}

// goldenPrintLines 取某条用例金标里 `print` 载荷的顺序表。
func goldenPrintLines(expected *pyjson.Object, group string, id string) []string {
	row := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, group)), id))
	out := []string{}
	for _, raw := range golden.Arr(row, "calls") {
		if value, ok := golden.Obj(raw).Get("print"); ok {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
	}
	return out
}

func shorten(text string) string {
	runes := []rune(text)
	if len(runes) <= 240 {
		return text
	}
	return string(runes[:240]) + "…"
}

// ── ④ 掩码与编码自查 ────────────────────────────────────────────────────────

func checkEncoding() {
	deps := ui.System(ui.SystemOptions{Stdout: io.Discard})

	// ④.1 UTF-8 档：能编码 ⇒ **原样**（一个字节都不许变）。
	unchanged := ui.SafeText(deps, "✓ 状态 ⚠ →", "utf-8")
	check("④.1 utf-8 档：能编码就原样", unchanged == "✓ 状态 ⚠ →", strconv.Quote(unchanged))

	// ④.2 不可解码字节档：符号表先降级，剩下的**逐字符** `?`。
	ascii := ui.SafeText(deps, "✓ 状态", "ascii")
	check("④.2 不可解码字节档（ascii）：符号降级 + 逐字符 `?`", ascii == "OK ??", strconv.Quote(ascii))

	// ④.3 编解码器不可用档：名字不认识 ⇒ **连 ASCII 也编不了** ⇒ 全 `?`。
	unavailable := ui.SafeText(deps, "✓ abc", "x-no-such-codec")
	check("④.3 编解码器不可用档：全 `?`（连 ASCII 也 false）",
		unavailable == "??????" && !deps.CanEncode("abc", "x-no-such-codec"),
		strconv.Quote(unavailable))

	// ④.4 cp936 档（v0.24.0 那次真机事故的现场）：**按平台自报**。
	//     Windows 上问的是真 OS 代码页表；POSIX 上 Go 标准库没有 GBK 编解码器（也不许加依赖），
	//     所以生产实现如实回 false ⇒ 这一档自报 SKIP 并说明原因（不是"假装验过"）。
	switch runtime.GOOS {
	case "windows":
		got := ui.SafeText(deps, "✓ 状态", "cp936")
		check("④.4 cp936 档（Windows 真跑）：汉字能表示、`✓` 不能 ⇒ `✓`→`OK`",
			deps.CanEncode("状态", "cp936") && !deps.CanEncode("✓", "cp936") && got == "OK 状态",
			strconv.Quote(got))
	default:
		fmt.Printf("SKIP  ④.4 cp936 档（程序自报）：%s 上 Go 标准库没有 GBK 编解码器，"+
			"生产 CanEncode 如实回 false ⇒ 本档在真机上跑不了\n", runtime.GOOS)
		check("④.4 cp936 档在非 Windows 上**如实自报**（不是静默跳过）",
			!deps.CanEncode("状态", "cp936"), "非 Windows 上不该猜「能编码」")
	}

	// ④.5 掩码自查：金标里没有本机 home / 用户名 / 主机名。
	raw, err := os.ReadFile(filepath.Join("src", "testdata", "golden", "ui", "expected.json"))
	if err != nil {
		check("④.5 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("④.5 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))

	// ④.6 **掩码真的被真值喂过**：`<REAL_HOME>` 那条用例的落点必须是 `<HOME>/…`
	//     （"掩码坏了"与"没有敏感值"长得一模一样 —— 这一条把两者分开）。
	marker := "<HOME>/.deployfix/sessions/s1/"
	check("④.6 掩码被真值喂过（`<REAL_HOME>` 用例落成 `<HOME>/…`）",
		strings.Contains(text, marker), "金标里找不到 "+strconv.Quote(marker))

	// ④.7 回放路径也走同一套掩码（`read_text` 的参数里不许留真 home）。
	check("④.7 回放路径同样被掩码（read_text 的参数里是 `<HOME>/sessions/…`）",
		strings.Contains(text, `"read_text"`) &&
			strings.Contains(text, "<HOME>/sessions/s-full/transcript.jsonl"),
		"read_text 那条 call 的路径没掩码")
}
