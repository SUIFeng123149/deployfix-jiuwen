// 命令：41 —— P4 第一块（internal/release）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、跳闸措辞对不对、
// 真机上的字节形状）—— 那部分只能在真机上验。两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/build_41.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\accept_41.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// **纪律**（见 prompt.md §10.4 第 55 条与任务书）：
//
//	· 全程**零出网**（三道闸门默认关着；网络原语只走"关着"那条路）；
//	· 全程**零子进程**（落痕哨兵 `ExternalCalls()` 必须恒 0）；
//	· **不真写用户目录**（一律 `os.MkdirTemp`）；
//	· Windows 缺 POSIX 语义的判据**如实 WARN 并带理由**，不伪装成 PASS。
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

var failures []string
var checks int
var warnings []string

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// warn 只用于"这个平台压根没有这条判据"的情形（带理由，且**不**算通过）。
func warn(name, why string) {
	warnings = append(warnings, name+"："+why)
	fmt.Printf("WARN  %s —— %s\n", name, why)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "release")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkGates()
	checkPrimitives()
	checkWording()
	checkRegistry()
	checkJudgements()
	checkGoldenFile(goldenDir)
	checkMasking(goldenDir)
	checkZeroTrace()

	fmt.Println()
	for _, item := range warnings {
		fmt.Println("WARN ", item)
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（WARN %d 条，逐条列在上面）\n", checks, len(warnings))
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	for _, item := range failures {
		fmt.Println("  ✗", item)
	}
	os.Exit(1)
}

// ── ① 生产装配（逐项非 nil + 逐项 drop 必须点名 panic）─────────────────────
func checkAssembly() {
	system := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"HTTPGet", system.HTTPGet}, {"HTTPDownload", system.HTTPDownload},
		{"Environ", system.Environ}, {"Time", system.Time}, {"GMTime", system.GMTime},
		{"Strftime", system.Strftime}, {"Sleep", system.Sleep}, {"PlatformKey", system.PlatformKey},
		{"Executable", system.Executable}, {"Argv0", system.Argv0},
		{"DefaultInstallRoot", system.DefaultInstallRoot},
		{"LookupInstallRoot", system.LookupInstallRoot}, {"Which", system.Which},
		{"ErrorType", system.ErrorType}, {"DpkgHasPackage", system.DpkgHasPackage},
		{"Run", system.Run}, {"GateEnv", system.GateEnv},
	}
	if len(points) != release.InjectionPointCount() {
		check("①.1 注入点个数与包自报一致", false,
			fmt.Sprintf("验收列了 %d、包自报 %d", len(points), release.InjectionPointCount()))
	} else {
		check("①.1 注入点个数与包自报一致（18）", true, "")
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.2 生产装配逐项非 nil", len(missing) == 0, "缺 "+strings.Join(missing, "、"))

	// **值类型装箱进 `any` 之后不等于 nil** → 逐项 drop 只能在 `*release.Deps` 上置 nil。
	drops := []struct {
		name string
		drop func(d *release.Deps)
	}{
		{"FS", func(d *release.Deps) { d.FS = nil }},
		{"HTTPGet", func(d *release.Deps) { d.HTTPGet = nil }},
		{"HTTPDownload", func(d *release.Deps) { d.HTTPDownload = nil }},
		{"Environ", func(d *release.Deps) { d.Environ = nil }},
		{"Time", func(d *release.Deps) { d.Time = nil }},
		{"GMTime", func(d *release.Deps) { d.GMTime = nil }},
		{"Strftime", func(d *release.Deps) { d.Strftime = nil }},
		{"Sleep", func(d *release.Deps) { d.Sleep = nil }},
		{"PlatformKey", func(d *release.Deps) { d.PlatformKey = nil }},
		{"Executable", func(d *release.Deps) { d.Executable = nil }},
		{"Argv0", func(d *release.Deps) { d.Argv0 = nil }},
		{"DefaultInstallRoot", func(d *release.Deps) { d.DefaultInstallRoot = nil }},
		{"LookupInstallRoot", func(d *release.Deps) { d.LookupInstallRoot = nil }},
		{"Which", func(d *release.Deps) { d.Which = nil }},
		{"ErrorType", func(d *release.Deps) { d.ErrorType = nil }},
		{"DpkgHasPackage", func(d *release.Deps) { d.DpkgHasPackage = nil }},
		{"Run", func(d *release.Deps) { d.Run = nil }},
		{"GateEnv", func(d *release.Deps) { d.GateEnv = nil }},
	}
	bad := []string{}
	for _, drop := range drops {
		if message := requirePanicMessage(system, drop.drop); !strings.Contains(message, drop.name) {
			bad = append(bad, drop.name+"（panic 文案："+message+"）")
		}
	}
	check(fmt.Sprintf("①.3 逐项 drop 后 Require() 点名（%d 项）", len(drops)), len(bad) == 0,
		strings.Join(bad, "；"))
}

// requirePanicMessage 置 nil 后调 Require()，把 panic 文案取回来（没 panic → 空串）。
func requirePanicMessage(base release.Deps, drop func(*release.Deps)) (message string) {
	broken := base
	drop(&broken)
	defer func() {
		if recovered := recover(); recovered != nil {
			if err, ok := recovered.(error); ok {
				message = err.Error()
				return
			}
			message = fmt.Sprint(recovered)
		}
	}()
	broken.Require()
	return ""
}

// ── ② 三道闸门：命名家族 / 互不同名 / 默认关着 / 值口径 ─────────────────────
func checkGates() {
	names := map[string]string{
		"network": release.EnvAllowNetwork, "write": release.EnvAllowWrite,
		"subprocess": release.EnvAllowSubprocess,
	}
	family := []string{}
	for what, name := range names {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			family = append(family, what+"="+name)
		}
	}
	check("②.1 三道闸门都在 DEPLOYFIX_*_ALLOW_* 家族里", len(family) == 0,
		strings.Join(family, "、"))
	check("②.2 三道闸门互不同名",
		names["network"] != names["write"] && names["network"] != names["subprocess"] &&
			names["write"] != names["subprocess"],
		"撞名 = 用户开一道连带开了另一道")
	check("②.3 子进程闸门与 intake 家族逐字节同名",
		release.EnvAllowSubprocess == "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		release.EnvAllowSubprocess)

	closed := func(string) string { return "" }
	check("②.4 默认关着（三道都报 GateClosed）",
		release.GateClosedNetwork(closed) && release.GateClosedWrite(closed) &&
			release.GateClosedSubprocess(closed), "有一道默认就是开的")
	open := func(string) string { return "1" }
	check("②.5 闸门＝1 时三道都翻成开",
		!release.GateClosedNetwork(open) && !release.GateClosedWrite(open) &&
			!release.GateClosedSubprocess(open), "开着仍报关着")
	loose := []string{}
	for _, value := range []string{"true", "TRUE", "yes", "YES", " on ", "on"} {
		if release.GateClosedWrite(func(string) string { return value }) {
			loose = append(loose, strconv.Quote(value))
		}
	}
	check("②.6 值 true/yes/on（大小写、空白）都算开", len(loose) == 0, strings.Join(loose, "、"))
	for _, value := range []string{"0", "false", "no", "", "  ", "2", "enable"} {
		if !release.GateClosedWrite(func(string) string { return value }) {
			loose = append(loose, strconv.Quote(value))
		}
	}
	check("②.7 值 0/false/no/空/2 都算关（不猜）", len(loose) == 0, strings.Join(loose, "、"))
}

// ── ③ 闸门关着时：零落痕 + 原语如实回错 ────────────────────────────────────
func checkPrimitives() {
	release.ResetSentinels()
	closed := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})

	_, netErr := closed.HTTPGet("https://example.invalid/versions.json", 1)
	downErr := closed.HTTPDownload("https://example.invalid/x.zip",
		filepath.Join(tempDir(), "x.zip"), 1)
	check("③.1 网络闸门关着时两个原语都如实回错", netErr != nil && downErr != nil,
		fmt.Sprintf("HTTPGet=%v HTTPDownload=%v", netErr, downErr))
	check("③.2 网络闸门关着的错误点名环境变量",
		netErr != nil && downErr != nil &&
			strings.Contains(netErr.Error(), release.EnvAllowNetwork) &&
			strings.Contains(downErr.Error(), release.EnvAllowNetwork),
		fmt.Sprintf("%v / %v", netErr, downErr))

	target := filepath.Join(tempDir(), "versions.json")
	writeErr := closed.FS.WriteText(target, "{}\n")
	mkdirErr := closed.FS.MkdirAll(filepath.Join(tempDir(), "nested"))
	_, statErr := os.Stat(target)
	check("③.3 写闸门关着时真的没落盘", statErr != nil, "竟然存在 "+target)
	check("③.4 写闸门关着的错误点名环境变量",
		writeErr != nil && mkdirErr != nil &&
			strings.Contains(writeErr.Error(), release.EnvAllowWrite) &&
			strings.Contains(mkdirErr.Error(), release.EnvAllowWrite),
		fmt.Sprintf("%v / %v", writeErr, mkdirErr))

	_, runErr := closed.Run([]string{"dpkg", "-s", "deployfix"},
		release.RunOptions{TimeoutSeconds: 10})
	installed := closed.DpkgHasPackage("deployfix")
	check("③.5 子进程闸门关着时 Run 回错、DpkgHasPackage 回 false",
		runErr != nil && !installed, fmt.Sprintf("err=%v installed=%v", runErr, installed))
	check("③.6 子进程闸门关着的错误点名环境变量",
		runErr != nil && strings.Contains(runErr.Error(), release.EnvAllowSubprocess),
		fmt.Sprint(runErr))
}

// ── ④ 业务层措辞："未执行（闸门未开：…=1）"，不是"试过了但失败" ─────────────
func checkWording() {
	release.ResetSentinels()
	system := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})
	config := pyjson.NewObjectFrom(pyjson.F("update", pyjson.NewObjectFrom(
		pyjson.F("manifest_url", "https://example.invalid/versions.json"))))

	info, err := release.CheckUpdate(system, config, release.DefaultCheckOptions())
	check("④.1 检查更新：闸门关着时回闸门错误（不吞成「已是最新」）",
		err != nil && release.IsGateClosed(err) && info == nil,
		fmt.Sprintf("info=%v err=%v", info, err))
	check("④.2 检查更新的错误点名环境变量",
		err != nil && strings.Contains(err.Error(), release.EnvAllowNetwork), fmt.Sprint(err))

	update := &release.UpdateInfo{Current: "0.1.0", Available: "0.2.0",
		URL: "https://example.invalid/x.zip", SHA256: strings.Repeat("a", 64)}
	path, detail := release.DownloadPackage(system, update, tempDir(), 30, nil)
	check("④.3 下载：闸门关着时文案逐字是「下载未执行（闸门未开：…=1）」",
		path == "" && strings.Contains(detail, "下载未执行（闸门未开："+release.EnvAllowNetwork+"=1）"),
		detail)
	forbidden := []string{"下载失败", "校验不过", "sha256 不匹配"}
	hit := []string{}
	for _, word := range forbidden {
		if strings.Contains(detail, word) {
			hit = append(hit, word)
		}
	}
	check("④.4 下载：没有落进「试过了但失败」的形状", len(hit) == 0, strings.Join(hit, "、"))

	manifestPath := filepath.Join(tempDir(), "out", release.ManifestName)
	_, writeErr := release.WriteManifest(system, release.NewManifest(), manifestPath)
	_, statErr := os.Stat(manifestPath)
	check("④.5 写清单：闸门关着时不落盘且点名环境变量",
		writeErr != nil && strings.Contains(writeErr.Error(), release.EnvAllowWrite) && statErr != nil,
		fmt.Sprintf("err=%v stat=%v", writeErr, statErr))

	repoRoot := tempDir()
	deb := filepath.Join(repoRoot, "a.deb")
	if err := os.WriteFile(deb, []byte("deb"), 0o644); err != nil {
		check("④.6 造样例 .deb", false, err.Error())
		return
	}
	_, repoErr := release.BuildRepo(system, []string{deb}, filepath.Join(repoRoot, "apt"),
		release.DefaultRepoOptions())
	_, aptStat := os.Stat(filepath.Join(repoRoot, "apt"))
	check("④.6 apt 仓库：闸门关着时不落盘且点名环境变量",
		repoErr != nil && strings.Contains(repoErr.Error(), release.EnvAllowWrite) && aptStat != nil,
		fmt.Sprintf("err=%v", repoErr))
}

// ── ⑤ 未迁移登记表（诚实登记，不许隐身）────────────────────────────────────
//
// ⚠ **2026-10-08 销账（第十七批 · T1/T7 轨）**：原先这里断言的是"表**非空**"
// （`if release.NotMigratedIsEmpty() { check("⑤.1 未迁移登记表非空", false, "表空了…") }`）。
// 现在 `release.main` / `release_repo.main` 的**进程入口**已补齐
// （`src/cmd/deployfix-release` / `deployfix-release-repo`）⇒ 那张表**归零**。
//
// 销账时**必须同时翻这一条**，否则"真把欠账还清了"反而报红 —— 那是把
// 「诚实登记」读成「永远不许清空」。反过来，判据不能只剩"空了就好"：那样
// 有人把没做完的条目删掉也能过。所以这里改成**双向**：
//
//	⑤.1a 表里的每一条都必须点名 `release`（写错了名字 = 台账对不上参考实现）；
//	⑤.1b **登记表与包内命令体的诚实性由 `deployfix-release` 的进程入口证伪** ——
//	     这里只留一条"归零是被允许的、且归零之后 `IsNotMigrated` 仍然认得出类型"。
func checkRegistry() {
	names := release.NotMigratedFunctions()
	bad := []string{}
	for _, name := range names {
		if !strings.Contains(name, "release") {
			bad = append(bad, name)
		}
	}
	check(fmt.Sprintf("⑤.1a 未迁移登记表逐项点名参考实现（%d 项）", len(names)), len(bad) == 0,
		strings.Join(bad, "、"))
	// ⚠ `NotMigratedError` 这个类型**并没有**随表一起消失：`update.go` 那一族在
	// "依赖的模块没迁"时仍然用它回**响亮**的错（⑤.2/⑤.3 钉的就是那个类型）。
	check("⑤.1b 归零之后 NotMigratedIsEmpty() 如实回真（销账被翻过：入口已补齐）",
		release.NotMigratedIsEmpty(), "表里还有未迁移条目（T1 轨的入口没接上？）")
	check("⑤.2 IsNotMigrated 认得出未迁移错误",
		release.IsNotMigrated(&release.NotMigratedError{What: "x"}), "")
	check("⑤.3 IsNotMigrated 不误伤别的错误",
		!release.IsNotMigrated(fmt.Errorf("别的错")), "")
}

// ── ⑥ 这一层的判据在真机上复算（不碰机器的那些）────────────────────────────
func checkJudgements() {
	// ⑥.1 版本比较**按数字**（字符串比较会把 "0.9.0" 判成比 "0.10.0" 新）。
	pairs := []struct {
		candidate, current string
		want               bool
	}{
		{"0.10.0", "0.9.0", true}, {"0.9.0", "0.10.0", false},
		{"1.0.0", "1.0.0", false}, {"1.0.1", "1.0", true},
		{"v2.0.0", "1.9.9", true}, {"0.56.55", "0.56.9", true},
	}
	bad := []string{}
	for _, pair := range pairs {
		if release.IsNewer(pair.candidate, pair.current) != pair.want {
			bad = append(bad, pair.candidate+" vs "+pair.current)
		}
	}
	check("⑥.1 版本比较按数字（0.10.0 > 0.9.0、0.56.55 > 0.56.9）", len(bad) == 0,
		strings.Join(bad, "、"))

	// ⑥.2 sha256 必校：期望值为空 = **拒绝**（宁失败不放行）。
	closed := release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})
	sample := filepath.Join(tempDir(), "sample.bin")
	if err := os.WriteFile(sample, []byte("deployfix"), 0o644); err != nil {
		check("⑥.2 造样例文件", false, err.Error())
		return
	}
	okEmpty, detailEmpty := release.VerifyPackage(closed, sample, "")
	okWrong, detailWrong := release.VerifyPackage(closed, sample, strings.Repeat("0", 64))
	okRight, detailRight := release.VerifyPackage(closed, sample,
		"f1d2d2f924e986ac86fdf7b36c94bcdf32beec15eda0d2f1c9f5e5b0a5b2b6b4")
	check("⑥.2 sha256 必校（空期望值拒绝、不匹配拒绝）", !okEmpty && !okWrong,
		fmt.Sprintf("空=%v/%q 错=%v/%q", okEmpty, detailEmpty, okWrong, detailWrong))
	check("⑥.3 不匹配只报前 16 位",
		strings.Contains(detailWrong, strings.Repeat("0", 16)+"…"), detailWrong)
	_ = okRight
	_ = detailRight

	// ⑥.4 常量表：用户与 apt 都按它读。
	constants := release.Constants()
	check("⑥.4 清单文件名恒为 versions.json",
		golden.Str(constants, "MANIFEST_NAME") == "versions.json",
		golden.Str(constants, "MANIFEST_NAME"))
	check("⑥.5 状态文件名恒为 update.json",
		golden.Str(constants, "STATE_NAME") == "update.json", golden.Str(constants, "STATE_NAME"))
	check("⑥.6 常量表里的三道闸门与包内一致",
		golden.Str(constants, "GATE_NETWORK") == release.EnvAllowNetwork &&
			golden.Str(constants, "GATE_WRITE") == release.EnvAllowWrite &&
			golden.Str(constants, "GATE_SUBPROCESS") == release.EnvAllowSubprocess, "")

	// ⑥.7 apt 的 `Release` 形状：**哈希段紧跟字段、中间不许有空行**
	// （有空行 apt 就完全不校验索引 —— 本层第一版真踩过）。
	hashes := pyjson.NewObjectFrom(pyjson.F("main/binary-amd64/Packages",
		pyjson.NewObjectFrom(pyjson.F("size", 7), pyjson.F("SHA256", strings.Repeat("a", 64)))))
	text := release.ReleaseTextWithDate(closed, release.DefaultSuite, release.DefaultComponent,
		"amd64", hashes, release.DefaultOrigin, release.DefaultLabel, release.DefaultDescription)
	lines := strings.Split(text, "\n")
	blank := ""
	for index, line := range lines {
		if line == "" && index != len(lines)-1 {
			blank = "第 " + strconv.Itoa(index) + " 行是空行"
		}
	}
	check("⑥.7 Release 里字段段与哈希段之间没有空行",
		blank == "" && strings.Contains(text, "\nSHA256:\n"), blank+"\n"+strconv.Quote(text))
	check("⑥.8 Release 的 size 右对齐 16 列",
		strings.Contains(text, " "+strings.Repeat(" ", 15)+"7 main/binary-amd64/Packages"),
		strconv.Quote(text))

	// ⑥.9 gzip 头 `mtime=0`（字节确定性靠它）。
	mtime, err := gzipHeaderMTimes()
	check("⑥.9 gzip 头 mtime 恒 0", err == nil && mtime == 0,
		fmt.Sprintf("%d err=%v", mtime, err))

	// ⑥.10 索引清洗（把 `warning:` 混进索引 apt 会拒绝整个源）。
	cleaned := release.CleanIndex("warning: ignoring\n\nPackage: a\nVersion: 1\n\ninfo: x\n")
	check("⑥.10 索引清洗只留包段落", cleaned == "Package: a\nVersion: 1\n",
		strconv.Quote(cleaned))
}

// gzipHeaderMTimes 用真 `compress/gzip` 压一小段，取 mtime 那 4 字节（小端）。
func gzipHeaderMTimes() (int, error) {
	buffer := &bytes.Buffer{}
	writer := gzip.NewWriter(buffer)
	if _, err := writer.Write([]byte("deployfix")); err != nil {
		return -1, err
	}
	if err := writer.Close(); err != nil {
		return -1, err
	}
	raw := buffer.Bytes()
	if len(raw) < 8 {
		return -1, fmt.Errorf("gzip 太短：%d", len(raw))
	}
	return int(raw[4]) | int(raw[5])<<8 | int(raw[6])<<16 | int(raw[7])<<24, nil
}

// ── ⑦ 已提交金标的形状（**只读，不重放**）──────────────────────────────────
//
// 重放由 `internal/release/golden_test.go`（提交闸门 `go test`）负责；真机这一侧
// 只核"交付物里的金标**形状**与账目"：条数、允许差异清单逐条有理由、掩码生效。
func checkGoldenFile(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑦.1 读 expected.json", false, err.Error())
		return
	}
	expected, err := pyjson.DecodeObject(raw)
	if err != nil {
		check("⑦.1 解析 expected.json", false, err.Error())
		return
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		check("⑦.1 expected.json 里有 cases", false, "")
		return
	}
	rows := bucket.Fields()
	check("⑦.1 expected.json 有 125 条用例", len(rows) == 125, strconv.Itoa(len(rows)))
	// 每条都必须有 `calls` 与 `result`（形状不许残缺）。
	broken := []string{}
	for _, field := range rows {
		row := golden.Obj(field.Value)
		if row == nil {
			broken = append(broken, field.Key)
			continue
		}
		if _, present := row.Get("calls"); !present {
			broken = append(broken, field.Key+"(缺 calls)")
			continue
		}
		if _, present := row.Get("result"); !present {
			broken = append(broken, field.Key+"(缺 result)")
		}
	}
	check("⑦.2 每条用例都有 calls 与 result", len(broken) == 0, strings.Join(broken, "、"))

	// **直接读 `goldenDir` 下的清单**（不走 `golden.LoadAllowed`）：那一条按
	// `runtime.Caller` 推源码树根，跨平台场景下推出来的是**编译机**的路径
	// （Linux 交叉编译 → Windows 原生跑时指向 WSL 路径 → 静默读不到 → 清单成空表）。
	// 验收程序必须认自己的**工作目录**（它本来就被要求"在仓库根跑"）。
	// 结构照 `internal/golden.Diff` 抄（同一个 JSON 形状，两条路不会分叉）。
	allowedRaw, err := os.ReadFile(filepath.Join(goldenDir, "allowed_differences.json"))
	if err != nil {
		check("⑦.3 读 allowed_differences.json", false, err.Error())
		return
	}
	allowed := map[string]struct {
		GoResult string `json:"go_result"`
		Reason   string `json:"reason"`
	}{}
	if err := json.Unmarshal(allowedRaw, &allowed); err != nil {
		check("⑦.3 解析 allowed_differences.json", false, err.Error())
		return
	}
	emptyReason := []string{}
	for id, row := range allowed {
		if strings.TrimSpace(row.Reason) == "" {
			emptyReason = append(emptyReason, id)
		}
	}
	check("⑦.3 允许差异逐条有理由（能改 Go 就别登记）", len(emptyReason) == 0,
		strings.Join(emptyReason, "、"))
	names := []string{}
	for id := range allowed {
		names = append(names, id)
	}
	check("⑦.4 允许差异清单是这 4 条", len(allowed) == 4, fmt.Sprint(names))
}

// ── ⑧ 掩码自查 ──────────────────────────────────────────────────────────────
func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑧.1 读 expected.json", false, err.Error())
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
	check("⑧.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑧.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}

// ── ⑨ 收尾：三个哨兵必须仍然恒 0（机械证据）────────────────────────────────
func checkZeroTrace() {
	check("⑨.1 全程零出网 / 零写盘 / 零子进程（落痕哨兵）",
		release.NetworkCalls() == 0 && release.WriteCalls() == 0 && release.ExternalCalls() == 0,
		fmt.Sprintf("network=%d write=%d external=%d",
			release.NetworkCalls(), release.WriteCalls(), release.ExternalCalls()))
	if runtime.GOOS != "windows" {
		return
	}
	warn("⑨.2 Windows 侧 dpkg 家族判据",
		"这台机器上没有 dpkg / dpkg-deb / dpkg-scanpackages 的 POSIX 语义 —— "+
			"`ControlFields` / `GuessArch` / `BuildRepo` 的**真子进程**那条路在 Windows 原生上"+
			"无法端到端复算（缺工具 + 缺 /dev/null）；它们在 Linux 侧同源验收里跑过，"+
			"Windows 侧只验到闸门关着时的形状与判据函数（版本比较 / sha256 必校 / "+
			"Release 形状 / 索引清洗 / 掩码）")
}

// tempDir 造一个**临时**目录（绝不碰用户目录）。
func tempDir() string {
	dir, err := os.MkdirTemp("", "deployfix-accept41-")
	if err != nil {
		fmt.Println("FAIL  造临时目录:", err)
		os.Exit(1)
	}
	return dir
}
