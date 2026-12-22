// 命令：33 —— P3 第三块（`internal/engine`）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、平台原语接没接上、
// 登记表有没有真的写进进程、真文件系统给不给同一批字节）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/engine/…`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p3_3/build_33.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_3\accept_33.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// **安全铁律**（本机被断网两次的事故原型）：验收**只跑闸门关着的那条路**。
// 真起引擎进程 / 真 TCP 探端口 / 真出网 / 真跑 docker **一律不做**；缺的能力如实 WARN。
// 允许的真 IO 只有：临时目录里的文件读写（`os.MkdirTemp`，跑完删掉）、读自己的 `/proc`、
// 读时钟、生成随机 token —— 一个字节都不写用户目录。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/pyjson"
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

// warn 是**如实登记的"没做"**：它不算失败，但必须带理由（不许拿 WARN 掩盖缺口）。
func warn(name string, detail string) {
	warnings = append(warnings, name)
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "engine")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkGates()
	checkGoldenCount(goldenDir)
	checkRealFilesystem(goldenDir)
	checkRealDecoding()
	checkRealClockAndLog()
	checkCliWiring(goldenDir)
	checkMasking(goldenDir)

	fmt.Println()
	if len(warnings) > 0 {
		fmt.Printf("WARN 项数：%d（逐条见上，**都不是失败**，但都有理由）\n", len(warnings))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）：%s\n", len(failures), strings.Join(failures, "、"))
	os.Exit(1)
}

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────
func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.1 System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	home, err := os.MkdirTemp("", "df-engine-accept-")
	if err != nil {
		check("①.0 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()

	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	check("①.1 System() 不 panic（23 个注入点全接上）", true, "")

	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"Paths", system.Paths}, {"Spawn", system.Spawn},
		{"PortFree", system.PortFree}, {"PortDenied", system.PortDenied},
		{"PortRanges", system.PortRanges},
		{"HTTPGet", system.HTTPGet},
		{"PidAlive", system.PidAlive}, {"Cmdline", system.Cmdline},
		{"Signals", system.Signals}, {"TokenHex", system.TokenHex},
		{"Clock", system.Clock}, {"Environ", system.Environ},
		{"Executable", system.Executable}, {"Frozen", system.Frozen},
		{"AppDir", system.AppDir}, {"BootstrapHome", system.BootstrapHome},
		{"EnsureHiddenConsole", system.EnsureHiddenConsole}, {"Warn", system.Warn},
		{"CreateApp", system.CreateApp}, {"RunApp", system.RunApp},
		{"Children", system.Children}, {"GateEnv", system.GateEnv},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.2 注入点逐项非 nil", len(missing) == 0, strings.Join(missing, "、"))
	check("①.3 注入点条数与 InjectionPointCount() 对账",
		len(points) == engine.InjectionPointCount(),
		fmt.Sprintf("程序列了 %d、包自报 %d", len(points), engine.InjectionPointCount()))
	check("①.4 Version 传下去了（它会写进 engine.json）", system.Version == "0.56.55",
		system.Version)
	check("①.5 三个子原语结构体的字段都非 nil",
		system.Paths.Join != nil && system.Paths.JoinAll != nil && system.Paths.Parent != nil &&
			system.Paths.Name != nil && system.Paths.ExpandUser != nil &&
			system.Signals.Graceful != nil && system.Signals.Force != nil &&
			system.Signals.Send != nil &&
			system.Clock.NowISO != nil && system.Clock.Monotonic != nil &&
			system.Clock.Sleep != nil, "")

	// 逐项 drop → 必须 panic 且**点名那一个**（与 `assembly_test.go` 同一份清单）。
	drops := []struct {
		name string
		drop func(d *engine.Deps)
	}{
		{"FS", func(d *engine.Deps) { d.FS = nil }},
		{"Paths", func(d *engine.Deps) { d.Paths = nil }},
		{"Spawn", func(d *engine.Deps) { d.Spawn = nil }},
		{"PortFree", func(d *engine.Deps) { d.PortFree = nil }},
		{"PortDenied", func(d *engine.Deps) { d.PortDenied = nil }},
		{"PortRanges", func(d *engine.Deps) { d.PortRanges = nil }},
		{"HTTPGet", func(d *engine.Deps) { d.HTTPGet = nil }},
		{"PidAlive", func(d *engine.Deps) { d.PidAlive = nil }},
		{"Cmdline", func(d *engine.Deps) { d.Cmdline = nil }},
		{"Signals", func(d *engine.Deps) { d.Signals = nil }},
		{"TokenHex", func(d *engine.Deps) { d.TokenHex = nil }},
		{"Clock", func(d *engine.Deps) { d.Clock = nil }},
		{"Environ", func(d *engine.Deps) { d.Environ = nil }},
		{"Executable", func(d *engine.Deps) { d.Executable = nil }},
		{"Frozen", func(d *engine.Deps) { d.Frozen = nil }},
		{"AppDir", func(d *engine.Deps) { d.AppDir = nil }},
		{"BootstrapHome", func(d *engine.Deps) { d.BootstrapHome = nil }},
		{"EnsureHiddenConsole", func(d *engine.Deps) { d.EnsureHiddenConsole = nil }},
		{"Warn", func(d *engine.Deps) { d.Warn = nil }},
		{"CreateApp", func(d *engine.Deps) { d.CreateApp = nil }},
		{"RunApp", func(d *engine.Deps) { d.RunApp = nil }},
		{"Children", func(d *engine.Deps) { d.Children = nil }},
		{"GateEnv", func(d *engine.Deps) { d.GateEnv = nil }},
	}
	check("①.6 逐项 drop 的条数与 InjectionPointCount() 一致",
		len(drops) == engine.InjectionPointCount(), strconv.Itoa(len(drops)))
	silent := []string{}
	unnamed := []string{}
	for _, drop := range drops {
		func() {
			broken := system
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					silent = append(silent, drop.name)
					return
				}
				message := fmt.Sprint(recovered)
				if !strings.Contains(message, drop.name) {
					unnamed = append(unnamed, drop.name)
				}
			}()
			broken.Require()
		}()
	}
	check("①.7 少一个注入点 → Require() 当场 panic", len(silent) == 0,
		"没有 panic 的："+strings.Join(silent, "、"))
	check("①.8 panic 文案逐项点名那一个", len(unnamed) == 0,
		"没点名的："+strings.Join(unnamed, "、"))
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────
func checkGates() {
	pattern := regexp.MustCompile(`^DEPLOYFIX_[A-Z0-9_]+_ALLOW_[A-Z0-9_]+$`)
	names := []string{engine.EnvAllowSubprocess, engine.EnvAllowNetwork, engine.EnvAllowWrite}
	bad := []string{}
	for _, name := range names {
		if !pattern.MatchString(name) {
			bad = append(bad, name)
		}
	}
	check("②.1 三道闸门名都在家族里（DEPLOYFIX_*_ALLOW_*）", len(bad) == 0,
		strings.Join(bad, "、"))
	check("②.2 三道闸门互不同名",
		engine.EnvAllowSubprocess != engine.EnvAllowNetwork &&
			engine.EnvAllowNetwork != engine.EnvAllowWrite &&
			engine.EnvAllowSubprocess != engine.EnvAllowWrite, "")
	check("②.3 端口/写盘两道是本层新增（不与 verify/deps/selfcheck 撞名）",
		engine.EnvAllowNetwork != "DEPLOYFIX_VERIFY_ALLOW_NETWORK" &&
			engine.EnvAllowWrite != "DEPLOYFIX_DEPS_ALLOW_WRITE" &&
			engine.EnvAllowWrite != "DEPLOYFIX_SELFCHECK_ALLOW_WRITE", "")

	home, err := os.MkdirTemp("", "df-engine-gate-")
	if err != nil {
		check("②.4 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	engine.ResetSentinels()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	config := map[string]any{"home": home}

	// ②.5 三条业务入口都如实回"未执行（闸门未开：…=1）"，且**不落进**"试过了但起不来"。
	_, startErr := system.Start(config, engine.StartOptions{})
	_, stopErr := system.Stop(config, engine.StopOptions{})
	serveErr := system.Serve("127.0.0.1", 8988)
	stopClosed := system.Status(config)
	_, portErr := system.PickPort("127.0.0.1", 0, config)
	for _, item := range []struct {
		what string
		err  error
	}{
		{"Start", startErr}, {"Stop", stopErr}, {"Serve", serveErr},
	} {
		if item.err == nil {
			check("②.5 "+item.what+" 闸门关着时如实回错", false, "竟然没报错")
			continue
		}
		message := item.err.Error()
		ok := strings.Contains(message, "未执行（闸门未开：") &&
			strings.Contains(message, "=1）")
		for _, forbidden := range []string{"引擎启动超时", "引擎进程拉起失败", "全部被占用"} {
			if strings.Contains(message, forbidden) {
				ok = false
			}
		}
		check("②.5 "+item.what+" 闸门关着时是「未执行（闸门未开：…=1）」", ok, message)
	}
	check("②.6 Start 的闸门文案逐条点名三道环境变量",
		startErr != nil &&
			strings.Contains(startErr.Error(), engine.EnvAllowSubprocess+"=1") &&
			strings.Contains(startErr.Error(), engine.EnvAllowNetwork+"=1") &&
			strings.Contains(startErr.Error(), engine.EnvAllowWrite+"=1"),
		fmt.Sprint(startErr))
	check("②.7 闸门关着时 Status 不报可用实例", stopClosed == nil, "")
	check("②.8 闸门关着时 PickPort 走「全被占用」那条**真实分支**（不是凭空成功）",
		portErr != nil && strings.Contains(portErr.Error(), "8988-8998 全部被占用"),
		fmt.Sprint(portErr))

	// ②.9 零落痕 + 零落盘。
	check("②.9 闸门关着：零子进程", engine.ExternalCalls() == 0,
		strconv.FormatInt(engine.ExternalCalls(), 10))
	check("②.10 闸门关着：零连接", engine.NetworkCalls() == 0,
		strconv.FormatInt(engine.NetworkCalls(), 10))
	check("②.11 闸门关着：零写盘", engine.WriteCalls() == 0,
		strconv.FormatInt(engine.WriteCalls(), 10))
	if _, statErr := os.Stat(filepath.Join(home, "engine")); statErr == nil {
		check("②.12 闸门关着：用户目录里一个文件都没落", false, "engine 目录被建了")
	} else {
		check("②.12 闸门关着：用户目录里一个文件都没落", true, "")
	}

	// ②.13 闸门措辞（点名环境变量）。
	check("②.13 GateNote 逐字点名环境变量",
		engine.GateNote(engine.EnvAllowWrite) ==
			"（未执行：闸门未开："+engine.EnvAllowWrite+"=1）", engine.GateNote(engine.EnvAllowWrite))

	// ②.14 **闸门开着走假件**：证明闸门不是写死的（一个真原语都不起）。
	engine.ResetSentinels()
	open := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: gateEnvFor(engine.EnvAllowSubprocess, engine.EnvAllowNetwork, engine.EnvAllowWrite),
		AppDir:  func() string { return home },
	})
	reached := map[string]bool{}
	open.FS = acceptFakeFS{home: home, reached: reached}
	open.PortFree = func(host string, port int) bool { reached["port"] = true; return port != 8988 }
	// v0.56.133：`PortDenied` 也走假件 —— 闸门开着时它是**真** bind，会让这条用例
	// 取决于本机 8988 到底是不是被系统保留（同一份代码在不同机器上判据不同 = 假绿/假红）。
	open.PortDenied = func(string, int) bool { return false }
	// 同族：`PortRanges` 闸门开着时会真跑 netsh（换台机器就没有这段），也换假件。
	open.PortRanges = func() ([]engine.PortRange, error) { return nil, nil }
	open.HTTPGet = func(string, float64, bool, map[string]string) (int, error) {
		reached["http"] = true
		return 200, nil
	}
	open.Spawn = func([]string, map[string]string, engine.File, engine.File,
		engine.SpawnOptions) (engine.Process, error) {
		reached["spawn"] = true
		return acceptFakeProcess{pid: 5150}, nil
	}
	open.BootstrapHome = func() { reached["bootstrap"] = true }
	info, startErr := open.Start(config, engine.StartOptions{})
	check("②.14 闸门开着时三条原语都被走到（端口顺延 8988→8989）",
		startErr == nil && info != nil && info.Port == 8989 &&
			reached["port"] && reached["http"] && reached["spawn"] && reached["bootstrap"],
		fmt.Sprintf("err=%v info=%v reached=%v", startErr, info, reached))
	check("②.15 假件不动生产哨兵（哨兵只在生产原语里 +1）",
		engine.ExternalCalls() == 0 && engine.NetworkCalls() == 0,
		fmt.Sprintf("ext=%d net=%d", engine.ExternalCalls(), engine.NetworkCalls()))
}

// ── ③ 金标（真机重放对账）───────────────────────────────────────────────────
func checkGoldenCount(goldenDir string) {
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	rows, _ := cases["cases"].([]any)
	const wantCases = 79
	check("③.1 用例条数（cases.json）", len(rows) == wantCases,
		"实际 "+strconv.Itoa(len(rows))+" 条、期望 "+strconv.Itoa(wantCases)+" 条")
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	bucket, _ := expected["cases"].(map[string]any)
	check("③.2 expected.json 的用例条数与 cases.json 一致",
		bucket != nil && len(bucket) == len(rows),
		fmt.Sprintf("expected %d / cases %d", len(bucket), len(rows)))
	ids := []string{}
	for _, row := range rows {
		if item, ok := row.(map[string]any); ok {
			ids = append(ids, fmt.Sprint(item["id"]))
		}
	}
	sort.Strings(ids)
	missing := []string{}
	for _, id := range []string{"constants", "write_info_bytes", "write_token_default_home",
		"pick_port_second_candidate", "start_idempotent_reuse", "start_timeout_terminates",
		"stop_graceful_then_force", "serve_writes_missing_token"} {
		index := sort.SearchStrings(ids, id)
		if index >= len(ids) || ids[index] != id {
			missing = append(missing, id)
		}
	}
	check("③.3 八条关键用例都在金标里（布局 / 字节形状 / 顺延 / 幂等 / 超时 / 停止 / serve）",
		len(missing) == 0, strings.Join(missing, "、"))
}

// goldenCalls 取某条用例的 `calls`。
func goldenCalls(goldenDir, id string) []any {
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	bucket, _ := expected["cases"].(map[string]any)
	row, _ := bucket[id].(map[string]any)
	calls, _ := row["calls"].([]any)
	return calls
}

// goldenWriteText 取某条用例里对某个后缀的 `write_text` 文本。
func goldenWriteText(goldenDir, id, suffix string) (string, string, bool) {
	for _, raw := range goldenCalls(goldenDir, id) {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		value, present := item["write_text"]
		if !present {
			continue
		}
		pair, ok := value.([]any)
		if !ok || len(pair) != 2 {
			continue
		}
		path, _ := pair[0].(string)
		if !strings.HasSuffix(path, suffix) {
			continue
		}
		text, _ := pair[1].(string)
		return path, text, true
	}
	return "", "", false
}

// checkRealFilesystem 用**真文件系统**把金标里那两条字节形状判据复算一遍。
func checkRealFilesystem(goldenDir string) {
	home, err := os.MkdirTemp("", "df-engine-io-")
	if err != nil {
		check("③.4 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	open := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		// **只开写闸门**：真文件 IO 全在临时目录里；子进程/网络两道关着（见 gateEnvFor）。
		GateEnv: gateEnvFor(engine.EnvAllowWrite),
		AppDir:  func() string { return home },
	})
	config := map[string]any{"home": home}

	// ③.4 真写 engine.json：与已提交金标 `write_info_bytes` 的 `write_text` **逐字节**一致。
	_, goldenText, found := goldenWriteText(goldenDir, "write_info_bytes", "engine.json.tmp")
	check("③.4 金标里有 engine.json 的字节形状", found, "找不到 write_info_bytes 的 write_text")
	info := &engine.Info{
		Host: "127.0.0.1", Port: 8989, Pid: 4242,
		StartedAt: "2026-01-02T03:04:05Z", Version: "0.56.55", Home: home,
	}
	if err := open.WriteInfo(config, info); err != nil {
		check("③.5 真机写 engine.json", false, err.Error())
	} else {
		raw, readErr := os.ReadFile(filepath.Join(home, "engine", "engine.json"))
		if readErr != nil {
			check("③.5 真机写 engine.json", false, readErr.Error())
		} else {
			want := strings.ReplaceAll(goldenText, "<HOME>/data", jsonBody(home))
			check("③.5 真机写出的 engine.json 与金标逐字节一致（键序 / indent=2 / 末换行）",
				string(raw) == want, diffText(want, string(raw)))
			check("③.6 engine.json 里**没有** token", !strings.Contains(string(raw), "token"), "")
			check("③.7 engine.pid 的字节形状（\"<pid>\\n\"）",
				func() bool {
					pidRaw, pidErr := os.ReadFile(filepath.Join(home, "engine", "engine.pid"))
					return pidErr == nil && string(pidRaw) == "4242\n"
				}(), "")
		}
	}

	// ③.8 真写 token：32 hex + 读回一致 + 权限 0600（Windows 上如实 WARN）。
	token, tokenErr := open.WriteToken(config)
	if tokenErr != nil {
		check("③.8 真机写 token", false, tokenErr.Error())
	} else {
		check("③.9 token 是 32 个 hex 字符",
			len(token) == 32 && regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(token), token)
		readBack, present := open.ReadToken(config)
		check("③.10 真机读回同一个 token", present && readBack == token, readBack)
		if infoRaw, readErr := os.ReadFile(filepath.Join(home, "engine", "engine.json")); readErr == nil {
			check("③.11 token 不在 engine.json 里（机密不落权限更松的文件）",
				!strings.Contains(string(infoRaw), token), "")
		} else {
			check("③.11 token 不在 engine.json 里（机密不落权限更松的文件）", false, readErr.Error())
		}
		if runtime.GOOS == "windows" {
			warn("③.12 token 的 0600 权限", "Windows 没有 POSIX 权限位，这一项只在 Linux 侧验")
		} else {
			mode, statErr := os.Stat(filepath.Join(home, "engine", "token"))
			check("③.12 token 是 0600", statErr == nil && mode.Mode().Perm() == 0o600,
				fmt.Sprintf("%v / %v", mode, statErr))
		}
	}

	// ③.13 真机 LogTail：真读文件 + 按**码位**切。
	logPath := filepath.Join(home, "engine", "engine.log")
	if writeErr := os.WriteFile(logPath, []byte("引擎启动失败：端口被占用"), 0o644); writeErr != nil {
		check("③.13 真机 LogTail", false, writeErr.Error())
	} else {
		check("③.13 真机 LogTail 按码位切（末尾 3 个码位 = 「被占用」）",
			open.LogTail(config, 3) == "被占用", open.LogTail(config, 3))
	}

	// ③.14 真机 CleanupFiles：删 engine.json / engine.pid，**保留** token 与 log。
	open.CleanupFiles(config)
	_, jsonErr := os.Stat(filepath.Join(home, "engine", "engine.json"))
	_, pidErr := os.Stat(filepath.Join(home, "engine", "engine.pid"))
	_, tokenErr2 := os.Stat(filepath.Join(home, "engine", "token"))
	_, logErr := os.Stat(logPath)
	check("③.14 真机 CleanupFiles 删 engine.json/pid 而保留 token/log",
		os.IsNotExist(jsonErr) && os.IsNotExist(pidErr) && tokenErr2 == nil && logErr == nil,
		fmt.Sprintf("json=%v pid=%v token=%v log=%v", jsonErr, pidErr, tokenErr2, logErr))
}

// checkRealDecoding 真文件 + 真解码器（`json.Number` 那一档，§10.4 第 158 条）。
func checkRealDecoding() {
	home, err := os.MkdirTemp("", "df-engine-decode-")
	if err != nil {
		check("③.15 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	pid := os.Getpid()
	engine.ResetSentinels()
	open := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		// 写闸门开着只为铺那个 fixture；**网络闸门关着** —— ③.20 的 `Status` 因此
		// 连一次 localhost 连接都不会发（闸门把它折成"没探到"）。
		GateEnv: gateEnvFor(engine.EnvAllowWrite),
		AppDir:  func() string { return home },
	})
	config := map[string]any{"home": home}
	engineDir := filepath.Join(home, "engine")
	if mkErr := os.MkdirAll(engineDir, 0o755); mkErr != nil {
		check("③.16 建 engine 目录", false, mkErr.Error())
		return
	}
	// 真解码器：`port` 是 JSON **整数** —— 漏了 `json.Number` 那一档就会整段静默变成"无实例"。
	payload := "{\n  \"host\": \"127.0.0.1\",\n  \"port\": 8988,\n  \"pid\": " +
		strconv.Itoa(pid) + ",\n  \"started_at\": \"2026-01-02T03:04:05Z\",\n" +
		"  \"version\": \"0.56.55\",\n  \"home\": " + pyjson.Quote(home) + "\n}\n"
	if writeErr := os.WriteFile(filepath.Join(engineDir, "engine.json"), []byte(payload), 0o644); writeErr != nil {
		check("③.16 写真 engine.json", false, writeErr.Error())
		return
	}
	info := open.ReadInfo(config)
	if info == nil {
		check("③.16 真机读回 engine.json（真解码器）", false, "ReadInfo 回了 nil —— json.Number 那一档漏了？")
	} else {
		check("③.16 真机读回 engine.json（真解码器，port 是整数 8988 不是 8988.0）",
			info.Port == 8988 && info.Pid == pid && info.Host == "127.0.0.1" &&
				info.Version == "0.56.55" && info.Home == home,
			fmt.Sprintf("%+v", info))
	}

	// ③.17 真 pid 存活判定（读自己的 /proc；Windows 上会起 tasklist 子进程 → 如实 WARN）。
	if runtime.GOOS == "windows" {
		warn("③.17 真 pid 存活判定",
			"Windows 侧走 winhost.PidAlive → 要起 tasklist 子进程；本程序**全程不起子进程**，故只验 Linux 侧")
	} else {
		check("③.17 真 pid 存活判定（自己的 pid 活着）", open.PidAlive(pid), strconv.Itoa(pid))
		check("③.18 一个不可能存在的 pid 判成死的", !open.PidAlive(2147483646), "")
		cmdline := open.Cmdline(pid)
		check("③.19 真 cmdline（读自己的 /proc/<pid>/cmdline，包含可执行名）",
			strings.Contains(cmdline, filepath.Base(os.Args[0])) || strings.Contains(cmdline, "33-accept"),
			cmdline)
	}

	// ③.20 真机 `Status`：关着网络闸门 → health 探不了 → **保留** engine.json + 回 nil。
	before := time.Now()
	status := open.Status(config)
	_, keepErr := os.Stat(filepath.Join(engineDir, "engine.json"))
	check("③.20 网络闸门关着时 Status 回 nil 但**保留** engine.json（僵死不清文件）",
		status == nil && keepErr == nil, fmt.Sprintf("status=%v statErr=%v", status, keepErr))
	check("③.21 Status 没有起子进程 / 没有出网（落痕哨兵）",
		engine.ExternalCalls() == 0 && engine.NetworkCalls() == 0,
		fmt.Sprintf("ext=%d net=%d", engine.ExternalCalls(), engine.NetworkCalls()))
	_ = before
}

// checkRealClockAndLog 真时钟与真 `self_command`。
func checkRealClockAndLog() {
	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: gateEnvFor(),
		AppDir:  func() string { return os.TempDir() },
	})
	stamp := system.Clock.NowISO()
	pattern := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)
	ok := pattern.MatchString(stamp)
	if ok {
		parsed, parseErr := time.Parse("2006-01-02T15:04:05Z", stamp)
		ok = parseErr == nil && time.Since(parsed) < 2*time.Minute && time.Since(parsed) > -2*time.Minute
	}
	check("③.22 真机 Clock.NowISO 的形状（ISO8601 UTC `…Z`，且是现在）", ok, stamp)

	argv := system.SelfCommand("127.0.0.1", 8988)
	check("③.23 真机 self_command 走**冻结态**那一支（`<产物> engine serve host port`）",
		len(argv) == 5 && argv[1] == "engine" && argv[2] == "serve" &&
			argv[3] == "127.0.0.1" && argv[4] == "8988",
		strings.Join(argv, " "))

	// 真时钟不跳变（monotonic 单调不减）。
	first := system.Clock.Monotonic()
	second := system.Clock.Monotonic()
	check("③.24 真机 Monotonic 非递减", second >= first,
		fmt.Sprintf("%v → %v", first, second))
}

// ── ④ CLI 接线（真机跑一次 `engine status` / `engine start` / `engine stop` / `engine serve`）──
func checkCliWiring(goldenDir string) {
	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	check("④.1 CLI：engine start/stop/status 已在「已实现」清单里",
		implemented["engine start"] && implemented["engine stop"] && implemented["engine status"],
		strings.Join(cli.ImplementedCommands(), "、"))
	// ④.2 `engine serve` **已销账**（P3 第八块）：不在未迁移登记里 + 在已实现清单里。
	//
	// 旧判据是"`engine serve` 仍响亮登记（点名缺的那一层 `web/app.py`）"—— 那是它**还没接上**
	// 时的形状（`web.Build(...).Handler()` + `internal/webstatic` 的内嵌首页还没到位）。
	// 事实变了 ⇒ 期望值同步（与 `internal/cli/notmigrated_test.go::TestEngineServeIsNotRegisteredAsNotMigrated`
	// 是同一条），判据强度没降：仍是**两边同时判**（登记表里不许有 + 已实现清单里必须有），
	// 还留在登记表里就说明接线被回退了。
	module, what, found := cli.ResolveNotMigrated("engine serve")
	check("④.2 CLI：engine serve 已销账（不在未迁移登记里 + 在已实现清单里）",
		!found && implemented["engine serve"], module+" / "+what)

	home, err := os.MkdirTemp("", "df-engine-cli-")
	if err != nil {
		check("④.3 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	deps := cli.System(cli.SystemOptions{
		Version:    "0.56.55",
		ProgName:   "deployfix",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		// **闸门全关**：CLI 侧只跑"这一步没做"那条路（不起引擎、不出网、不写盘）。
		Environ: func(string) string { return "" },
		Stdout:  &strings.Builder{},
		Stderr:  &strings.Builder{},
	})

	run := func(argv ...string) (int, string, string) {
		stdout, stderr := &strings.Builder{}, &strings.Builder{}
		deps.Stdout, deps.Stderr = stdout, stderr
		code := cli.Run(deps, argv)
		return code, stdout.String(), stderr.String()
	}

	// ④.3 `engine status` 与金标 `engine_status` **逐字节**一致（这条本轮刚从 cliNotYet 挪出来）。
	expected := loadObject(filepath.Join(goldenDir, "..", "cli", "expected.json"))
	bucket, _ := expected["invocations"].(map[string]any)
	wantRow, _ := bucket["engine_status"].(map[string]any)
	wantStdout, _ := wantRow["stdout"].(string)
	wantCode := int(wantRow["exit_code"].(float64))
	code, stdout, stderr := run("engine", "status")
	check("④.3 真机 CLI `engine status` 与 cli 金标逐字节一致（退出码 + stdout + stderr）",
		code == wantCode && stdout == wantStdout && stderr == "",
		fmt.Sprintf("code=%d/%d stdout=%q/%q stderr=%q", code, wantCode, stdout, wantStdout, stderr))
	check("④.4 真机 CLI `engine status` 没建 engine 目录（闸门关着不落盘）",
		func() bool { _, statErr := os.Stat(filepath.Join(home, "engine")); return statErr != nil }(), "")

	// ④.5 `engine start` / `engine stop`：闸门关着 → 如实回"未执行"，退出码 1。
	code, stdout, stderr = run("engine", "start")
	check("④.5 真机 CLI `engine start` 闸门关着时如实回「未执行（闸门未开：…=1）」+ 退出码 1",
		code == cli.ExitBusiness && stderr == "" &&
			strings.Contains(stdout, "引擎启动失败：") &&
			strings.Contains(stdout, "未执行（闸门未开：") &&
			strings.Contains(stdout, engine.EnvAllowWrite+"=1"),
		fmt.Sprintf("code=%d stdout=%q", code, stdout))
	code, stdout, stderr = run("engine", "stop")
	check("④.6 真机 CLI `engine stop` 同样如实回「未执行」+ 退出码 1",
		code == cli.ExitBusiness && stderr == "" &&
			strings.Contains(stdout, "未执行（闸门未开："),
		fmt.Sprintf("code=%d stdout=%q", code, stdout))

	// ④.7 `engine serve` **已迁**（P3 第八块）⇒ 真机跑它走的是**真实现**：闸门全关时
	// `internal/engine.Serve` 的 `requireGates("前台运行引擎", EnvAllowNetwork, EnvAllowWrite)`
	// 如实回错（退出码 1 = 业务失败），**不再是**"未迁移"（退出码 3 + 点名 web/app.py）。
	//
	// 判据强度没降：仍旧要求"用户可见的**响亮**形状"（点名**哪一道闸门**关着）+ 不静默、
	// 不落盘，只是期望值从"未迁移"换成"闸门关着"；并**显式**判"不是「这一步没做」"，
	// 免得哪天接线被回退成"未迁移"还被这条判绿。
	code, stdout, stderr = run("engine", "serve")
	check("④.7 真机 CLI `engine serve` 闸门关着 → 如实回错（退出码 1 + 点名闸门，不是「这一步没做」）",
		code == cli.ExitBusiness && stderr == "" &&
			strings.Contains(stdout, "引擎前台运行失败：") &&
			strings.Contains(stdout, engine.EnvAllowNetwork+"=1") &&
			!strings.Contains(stdout, "这一步没做") && !strings.Contains(stderr, "这一步没做"),
		fmt.Sprintf("code=%d stdout=%q stderr=%q", code, stdout, stderr))
	check("④.8 四条 CLI 命令跑完都没在用户目录落任何文件",
		func() bool { _, statErr := os.Stat(filepath.Join(home, "engine")); return statErr != nil }(), "")
}

// ── ⑤ 掩码自查 ──────────────────────────────────────────────────────────────
func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, hostErr := os.Hostname(); hostErr == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑤.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
	check("⑤.3 token 被掩码成 <SECRET>（金标里出现过它）", strings.Contains(text, "<SECRET>"), "")
	// token 是 32 hex —— 金标里**一个都不许有**（掩码坏了就会留下一个）。
	hexes := regexp.MustCompile(`\b[0-9a-f]{32}\b`).FindAllString(text, -1)
	check("⑤.4 金标里没有任何 32 hex 的疑似 token", len(hexes) == 0,
		strings.Join(hexes, "、"))
	check("⑤.5 金标里没有明文 llm key（sk- 形状）", !strings.Contains(text, "sk-"), "")
}

// gateEnvFor 造一个"只开这几道闸门"的读环境函数。
//
// **验收全程只开写闸门**（临时目录里的真文件 IO）；子进程与网络两道**一律关着** ——
// 真起引擎 / 真探端口 / 真出网是被明令禁止的（本机被断网两次的事故原型）。
func gateEnvFor(open ...string) func(string) string {
	allowed := map[string]bool{}
	for _, name := range open {
		allowed[name] = true
	}
	return func(name string) string {
		if allowed[name] {
			return "1"
		}
		return ""
	}
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// jsonBody 把一个字符串按 JSON 引号规则转义（去掉外层引号）—— 用来把金标里的
// `<HOME>/data` 换成真机临时目录。
func jsonBody(text string) string {
	quoted := pyjson.Quote(text)
	return strings.TrimSuffix(strings.TrimPrefix(quoted, `"`), `"`)
}

func diffText(want, got string) string {
	if want == got {
		return ""
	}
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	for index := 0; index < len(wantLines) || index < len(gotLines); index++ {
		wantLine, gotLine := "", ""
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if wantLine != gotLine {
			return fmt.Sprintf("第 %d 行不同\n  参考: %q\n  真机: %q", index+1, wantLine, gotLine)
		}
	}
	return "行数相同但整体不同"
}

// acceptFakeFS 是验收里用的**假文件系统**（只在"闸门开着走假件"那一项用：
// 真起引擎进程 / 真探端口是被明令禁止的，见文件头）。
type acceptFakeFS struct {
	home    string
	reached map[string]bool
	files   map[string]string
}

func (f acceptFakeFS) MkdirAll(string) error           { return nil }
func (f acceptFakeFS) ReadText(string) (string, error) { return "", os.ErrNotExist }
func (f acceptFakeFS) WriteText(string, string) error  { f.reached["write"] = true; return nil }
func (f acceptFakeFS) WriteFileMode(string, string, uint32) error {
	f.reached["write"] = true
	return nil
}
func (f acceptFakeFS) Replace(string, string) error { return nil }
func (f acceptFakeFS) Unlink(string) error          { return nil }
func (f acceptFakeFS) Chmod(string, uint32) error   { return nil }
func (f acceptFakeFS) OpenDevNull() (engine.File, error) {
	return acceptFakeFile{name: "/dev/null"}, nil
}
func (f acceptFakeFS) OpenAppend(path string, mode uint32) (engine.File, error) {
	f.reached["write"] = true
	return acceptFakeFile{name: path}, nil
}

type acceptFakeFile struct{ name string }

func (f acceptFakeFile) Name() string { return f.name }
func (f acceptFakeFile) Close() error { return nil }

// acceptFakeProcess 是验收里的假子进程（`poll` 立刻回"还活着"）。
type acceptFakeProcess struct{ pid int }

func (p acceptFakeProcess) PID() int          { return p.pid }
func (p acceptFakeProcess) Poll() (int, bool) { return 0, false }
func (p acceptFakeProcess) Terminate() error  { return nil }
func (p acceptFakeProcess) Kill() error       { return nil }
func (p acceptFakeProcess) Wait(float64) error {
	return nil
}
