// 命令：35 —— P3 第五块（`internal/agentstdio`）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（注入点在不在生产装配上、闸门转发有没有被自己造一道、
// 真 SQLite / 真能力表 / 真归一化给不给同一批结果）—— 那部分只能在真机上验。
//
// 本层还有一个**别的层没有**的东西：它的"本体"就是 **stdin/stdout 管道**。
// 所以这一轮的验收必须**真起自己的二进制、用真管道喂字节**（其余动作一律只读、不出网）。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/agentstdio/…`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/build_35.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\accept_35.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// 纪律（`docs/dev/go-lessons.md` 第 55 条）：**绝不做会打断宿主的动作** —— 真探本机端口 /
// 真出网 / `git clone` / `docker info` 一件都不做。真起的进程**只有自己**
// （`_scratch/build/35-deployfix[.exe] agent --stdio`），它的 stdin/stdout 就是被测通道。
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/toolchain"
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

func warn(name string, detail string) {
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "agentstdio")
	version := projectVersion(filepath.Join(root, "pyproject.toml"))
	fmt.Printf("平台：%s/%s  金标：%s  版本：%s\n\n", runtime.GOOS, runtime.GOARCH, goldenDir, version)

	checkAssembly(root)
	checkGates(root)
	checkGoldenOnRealMachine(root, goldenDir, version)
	checkMasking(goldenDir)
	checkRealPipe(root, version)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	for _, name := range failures {
		fmt.Println("  - " + name)
	}
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

// checkAssembly 逐项非 nil + 与 InjectionPointCount() 对账 + **逐项 drop 必须点名 panic**。
//
// 注意"值类型装箱坑"：`Deps` 的字段有接口/函数/指针三种，装箱进 `any` 之后都不等于 nil ——
// 所以"逐项 drop"这条必须在 `*agentstdio.Deps` 上直接置 nil 再判。
func checkAssembly(root string) {
	fmt.Println("== ① 生产装配 ==")
	deps := agentstdio.System(agentstdio.SystemOptions{
		Version: "0.0.0-accept35",
		Stdin:   strings.NewReader(""),
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: func(string) string { return "" },
	})
	points := []struct {
		name  string
		value any
		drop  func(*agentstdio.Deps)
	}{
		{"Stdin", deps.Stdin, func(d *agentstdio.Deps) { d.Stdin = nil }},
		{"Stdout", deps.Stdout, func(d *agentstdio.Deps) { d.Stdout = nil }},
		{"Stderr", deps.Stderr, func(d *agentstdio.Deps) { d.Stderr = nil }},
		{"PID", deps.PID, func(d *agentstdio.Deps) { d.PID = nil }},
		{"RuntimeVersion", deps.RuntimeVersion, func(d *agentstdio.Deps) { d.RuntimeVersion = nil }},
		{"Clock", deps.Clock, func(d *agentstdio.Deps) { d.Clock = nil }},
		{"UUID", deps.UUID, func(d *agentstdio.Deps) { d.UUID = nil }},
		{"Spawn", deps.Spawn, func(d *agentstdio.Deps) { d.Spawn = nil }},
		{"WorkerFactory", deps.WorkerFactory, func(d *agentstdio.Deps) { d.WorkerFactory = nil }},
		{"Store", deps.Store, func(d *agentstdio.Deps) { d.Store = nil }},
		{"Capabilities", deps.Capabilities, func(d *agentstdio.Deps) { d.Capabilities = nil }},
		{"NormalizeLocation", deps.NormalizeLocation, func(d *agentstdio.Deps) { d.NormalizeLocation = nil }},
		{"Classify", deps.Classify, func(d *agentstdio.Deps) { d.Classify = nil }},
		{"Selfcheck", deps.Selfcheck, func(d *agentstdio.Deps) { d.Selfcheck = nil }},
		{"GateEnv", deps.GateEnv, func(d *agentstdio.Deps) { d.GateEnv = nil }},
		{"Config", deps.Config, func(d *agentstdio.Deps) { d.Config = nil }},
		{"LoadConfig", deps.LoadConfig, func(d *agentstdio.Deps) { d.LoadConfig = nil }},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 生产装配逐项非 nil（17 个注入点）", len(missing) == 0, strings.Join(missing, "、"))
	check("①.2 注入点个数与包自报一致",
		len(points) == agentstdio.InjectionPointCount(),
		fmt.Sprintf("验收列了 %d 个、包自报 %d 个", len(points), agentstdio.InjectionPointCount()))
	check("①.3 Version 是值输入且原样接上", deps.Version == "0.0.0-accept35", deps.Version)
	check("①.4 Clock 的两件事都非 nil", deps.Clock != nil && deps.Clock.Now != nil && deps.Clock.Sleep != nil, "")

	badNames := []string{}
	for _, point := range points {
		broken := deps
		point.drop(&broken)
		panicked, message := panics(func() { broken.Require() })
		if !panicked || !strings.Contains(message, point.name) {
			badNames = append(badNames, point.name)
		}
	}
	check("①.5 逐项 drop 必须 panic 且点名那一个", len(badNames) == 0, strings.Join(badNames, "、"))
	check("①.6 空 Version 当场 panic",
		panicsBool(func() {
			agentstdio.System(agentstdio.SystemOptions{GateEnv: func(string) string { return "" }})
		}), "")
	check("①.7 生产装配自检 SystemSmoke", agentstdio.SystemSmoke() == nil, "")
	fmt.Println()
}

// upstreamSeam 一条上游缝的判据状态（③.9 用）：
// `wired=true` ⇒ 必须回非空真值；`wired=false` ⇒ 必须响亮回错且点名 `module`。
type upstreamSeam struct {
	name    string
	wired   bool
	module  string
	value   bool
	problem error
	detail  string
}

// panics 跑一个函数，返回它是否 panic 以及 recover 出来的文本。
func panics(run func()) (bool, string) {
	panicked := false
	message := ""
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				panicked = true
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message = fmt.Sprint(recovered)
				}
			}
		}()
		run()
	}()
	return panicked, message
}

func panicsBool(run func()) bool {
	panicked, _ := panics(run)
	return panicked
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────

// checkGates 本层**没有危险原语 ⇒ 不新增闸门**（第 176 / 193 条），只转发既有家族。
//
// 判据三条：源码里 `DEPLOYFIX_` 只出现在注释里；转发的那几个名字**逐字节**还是既有那几个；
// 闸门全关时装配照常成功、读取不被伪造。
func checkGates(root string) {
	fmt.Println("== ② 闸门（本层不新增，只转发）==")
	offenders := []string{}
	files, err := filepath.Glob(filepath.Join(root, "src", "internal", "agentstdio", "*.go"))
	if err != nil || len(files) == 0 {
		check("②.0 扫到包源码", false, fmt.Sprintf("%v（%d 个）", err, len(files)))
	} else {
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				offenders = append(offenders, path+": "+err.Error())
				continue
			}
			for index, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, "DEPLOYFIX_") &&
					!strings.HasPrefix(strings.TrimSpace(line), "//") {
					offenders = append(offenders, filepath.Base(path)+":"+strconv.Itoa(index+1))
				}
			}
		}
	}
	check("②.1 本层没有自己的闸门（DEPLOYFIX_ 只出现在注释里）", len(offenders) == 0,
		strings.Join(offenders, "、"))

	family := []string{
		capabilities.EnvAllowContainer,
		capabilities.EnvAllowLocalHTTP,
		toolchain.EnvAllowProbe,
		intake.EnvAllowSubprocess,
	}
	badFamily := []string{}
	for _, name := range family {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") ||
			strings.Contains(name, "AGENTSTDIO") {
			badFamily = append(badFamily, name)
		}
	}
	check("②.2 转发的闸门仍是既有家族的名字", len(badFamily) == 0, strings.Join(badFamily, "、"))

	deps := agentstdio.System(agentstdio.SystemOptions{
		Version: "0.0.0-accept35",
		Stdin:   strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
		GateEnv: func(string) string { return "" },
	})
	closed := true
	for _, name := range family {
		if deps.GateEnv(name) != "" {
			closed = false
		}
	}
	check("②.3 闸门全关时装配成功且读取不被伪造（关着 = 空串）", closed, "")
	fmt.Println()
}

// ── ③ 金标在真机上的那一份（真原语 / 真 IO / 真 SQLite）────────────────────────

// checkGoldenOnRealMachine 把已提交金标里每一条**能真机复算**的判据重算一遍。
func checkGoldenOnRealMachine(root string, goldenDir string, version string) {
	fmt.Println("== ③ 金标在真机上的对账 ==")
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	const wantCases = 99
	rows := asList(cases["cases"])
	check("③.1 用例条数（cases.json）", len(rows) == wantCases,
		"实际 "+strconv.Itoa(len(rows))+" 条、期望 "+strconv.Itoa(wantCases)+" 条")
	bucket := asObject(expected["cases"])

	// ③.2 常量表：真机上重算 `Constants()`，与金标里 `constants` 那条逐字对平。
	found := asObject(bucket["constants"])
	wantConstants := asObject(found["result"])
	check("③.2 常量表与金标一致（真机重算 Constants()）",
		pyjson.CanonicalString(agentstdio.Constants()) == pyjson.CanonicalString(wantConstants),
		"got="+pyjson.CanonicalString(agentstdio.Constants())+"\n        want="+
			pyjson.CanonicalString(wantConstants))

	// ③.3 真 SQLite：种子一条会话 → 走**生产** Store 适配器读回来。
	//
	// 注意这一层与 agent 的分工：适配器交回的是**原始行**（九个列），投影成五键
	// （`id/state/created_at/summary/project_root`）是 `session.list` 那一层的事 ——
	// 后者在 ⑤.10 的**真管道**上用同一条真 SQLite 验。
	home, err := os.MkdirTemp("", "deployfix35-")
	if err != nil {
		check("③.3 真 SQLite 会话清单", false, err.Error())
	} else {
		defer func() { _ = os.RemoveAll(home) }()
		seeded := seedSession(filepath.Join(home, "sessions.db"))
		deps := agentstdio.System(agentstdio.SystemOptions{
			Version: version, Home: home,
			Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
			GateEnv: func(string) string { return "" },
		})
		got, listErr := deps.Store.List(20)
		detail := "seeded=" + strconv.FormatBool(seeded)
		ok := listErr == nil && len(got) == 1
		if ok {
			keys := []string{}
			for _, field := range got[0].Fields() {
				keys = append(keys, field.Key)
			}
			// 四个投影源列必须真在（少一个，`session.list` 那一格就只能给 null）。
			for _, need := range []string{"id", "state", "created_at", "project_root"} {
				if !strings.Contains(strings.Join(keys, ","), need) {
					ok = false
				}
			}
			detail += " keys=" + strings.Join(keys, ",")
		} else {
			detail += " err=" + fmt.Sprint(listErr) + " rows=" + strconv.Itoa(len(got))
		}
		check("③.3 真 SQLite：生产 Store 适配器读回那条会话（投影源列齐备）", ok, detail)
	}

	// ③.4 真能力表：走**生产** provider（闸门全关 ⇒ 一次真出网 / 真起进程都没有）。
	deps := agentstdio.System(agentstdio.SystemOptions{
		Version: version,
		Stdin:   strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
		GateEnv: func(string) string { return "" },
	})
	caps := asObject(deps.Capabilities())
	engine := asObject(caps["engine"])
	check("③.4 真能力表：protocol=1 且 engine.version == 注入的版本",
		caps != nil && engine != nil &&
			pyjson.CanonicalString(caps["protocol"]) == "1" &&
			fmt.Sprint(engine["version"]) == version,
		"protocol="+pyjson.CanonicalString(caps["protocol"])+" version="+fmt.Sprint(engine["version"]))

	// ③.5 真归一化（`intake.NormalizeLocation` 的那条路）：URL 后面的说明文字要切掉。
	normalized := deps.NormalizeLocation("https://github.com/a/b 帮我部署")
	check("③.5 真归一化：URL 后面的说明文字被切掉", normalized == "https://github.com/a/b", normalized)

	// ③.6 真时钟 / 真随机源 / 真进程事实。
	now := deps.Clock.Now()
	uuid := deps.UUID()
	check("③.6 真时钟给出可信的 Unix 时间戳（> 1.6e9 且 != 0）", now > 1.6e9, fmt.Sprintf("%f", now))
	check("③.7 真 UUID 是 32 位十六进制", len(uuid) == 32 && isHex(uuid), uuid)
	check("③.8 真 PID / 运行时版本非空", deps.PID() > 0 && deps.RuntimeVersion() != "",
		fmt.Sprintf("pid=%d runtime=%q", deps.PID(), deps.RuntimeVersion()))

	// ③.9 上游缝的**不变式**：每一条要么是"真实现"、要么"响亮回错并点名模块"——
	// 绝不出现"静默返回空值冒充成功"。**不是**硬编码名单。
	//
	// 为什么换成不变式（P3 第十五块）：名单会随每一块迁移过期 —— `Classify` 在 P3 第十块、
	// `WorkerFactory` 在 **P3 第十五块**先后从"未迁移"变成"真实现"，两次都是**这一条判据自己**
	// 把过期暴露出来的。这里钉的是**性质**，并显式钉住"两条缝各自的档位"（一处真实现、
	// 一处未迁移 ⇒ 谁偷偷回退都会红；判据强度没降，也不放宽成"≥0"）。
	//
	// ⚠ 判据强度靠这三条一起保证：① 返回值非空才算真实现（空值 = 静默失败）；
	// ② 未迁移那一条必须响亮**且点名模块**；③ 两档的条数（1 / 1）。
	// 唯一需要同步的点：缝的**条数**变了（新增/删除上游缝）时这里要跟着加一条 ——
	// 与 `agentstdio.Deps` 的注入点数无关（那是 ①.1/①.2 的账）。
	seamHome, seamErr := os.MkdirTemp("", "deployfix35-seam-")
	seams := []upstreamSeam{}
	if seamErr != nil {
		check("③.9 建上游缝的临时数据目录", false, seamErr.Error())
	} else {
		defer func() { _ = os.RemoveAll(seamHome) }()
		seamDeps := agentstdio.System(agentstdio.SystemOptions{
			Version: version, Home: seamHome,
			ConfigPath: filepath.Join(seamHome, "config.toml"),
			Stdin:      strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
			GateEnv: func(string) string { return "" },
		})
		// W7（P3 第十五块）：会话执行器 = `internal/web` 那一份（参考实现
		// `_default_worker_factory` 就是惰性 import 它）。**只造不 Start** ⇒ 一条真会话都不跑。
		worker, workerErr := seamDeps.WorkerFactory("s1", "/proj", "", false)
		detail := ""
		if worker != nil {
			detail = "session_id=" + worker.SessionID()
		}
		seams = append(seams, upstreamSeam{name: "WorkerFactory", wired: true,
			value: worker != nil, problem: workerErr, detail: detail})

		payload, selfErr := seamDeps.Selfcheck("/proj", true)
		seams = append(seams, upstreamSeam{name: "Selfcheck", wired: false,
			module: "web/app.py::_selfcheck_payload", value: payload != nil, problem: selfErr})

		bad := []string{}
		wiredCount, loudCount := 0, 0
		for _, seam := range seams {
			if seam.problem == nil {
				// 走"真实现"那一支：返回值必须非空，且这一条必须被登记成"已接线"。
				if !seam.value || !seam.wired {
					bad = append(bad, seam.name+"（静默/档位不符）")
					continue
				}
				wiredCount++
				continue
			}
			// 走"未迁移"那一支：必须响亮、必须点名模块，且**不许**同时交出真值。
			if seam.value || seam.module == "" ||
				!strings.Contains(seam.problem.Error(), seam.module) {
				bad = append(bad, seam.name+"（未响亮/没点名）")
				continue
			}
			loudCount++
		}
		check("③.9 上游缝不变式：要么真实现（返回非空）、要么响亮登记并点名（真实现 1 / 未迁移 1）",
			len(bad) == 0 && wiredCount == 1 && loudCount == 1,
			strings.Join(bad, "、")+"（bad="+strconv.Itoa(len(bad))+" wired="+strconv.Itoa(wiredCount)+
				" loud="+strconv.Itoa(loudCount)+"）")
	}

	// ③.10 `Classify`（P3 第十块**已接线**）判"**真跑**"：不报错 + 给出非空意图 + 不回「未迁移」。
	//
	// 为什么这条判据还有意义：它是**真机**上的行为判据（真 `agentstdio.System()` 装配、
	// 真 `intentClassify` → 真 `intake.ClassifyIntent`）。原来那条"必须响亮回未迁移"只管
	// "接没接上"这一件事，接上之后它就是一条永远红的过期判据；换成"真跑"之后，
	// 接线一旦被回退（Classify 又变回 notMigrated）它**立刻**红。
	intent, location, classifyErr := deps.Classify("看看 /proj", map[string]any{})
	check("③.10 Classify（已接线）真跑：不报错 + 非空意图 + 不出现「未迁移」",
		classifyErr == nil && strings.TrimSpace(intent) != "" &&
			!strings.Contains(intent, "未迁移") && !strings.Contains(fmt.Sprint(location), "未迁移"),
		fmt.Sprintf("intent=%q location=%v err=%v", intent, location, classifyErr))
	_ = root
	fmt.Println()
}

// seedSession 用真 SQLite 建库并写一条会话（**临时目录**，用完删）。
func seedSession(dbPath string) bool {
	db, err := store.Open(dbPath)
	if err != nil {
		return false
	}
	defer func() { _ = db.Close() }()
	return db.Create("s-accept-35", "/proj", "compose", nil) == nil
}

// ── ④ 掩码自查 ──────────────────────────────────────────────────────────────

// checkMasking 已提交金标里不许有这台机器的 home / 用户名 / 主机名，且掩码**真的生效过**。
//
// 后一条同样重要：掩码坏了与"没有敏感值"长得一模一样 ——
// `session_start_real_home_masked` 那条用例就是拿**真 home** 喂进去的，
// 所以金标里必须出现 `<HOME>`（掩码跑过的证据）。
func checkMasking(goldenDir string) {
	fmt.Println("== ④ 掩码自查 ==")
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("④.1 读 expected.json", false, err.Error())
		fmt.Println()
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
	check("④.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("④.2 掩码真的生效过（真 home 被喂过 → 金标里出现 <HOME>）",
		strings.Contains(text, "<HOME>"), "")
	check("④.3 解码器措辞掩码生效过（出现 <JSONERR>）",
		strings.Contains(text, "<JSONERR>"), "")
	fmt.Println()
}

// ── ⑤ 真管道跑真进程（本层的"本体"）─────────────────────────────────────────

// checkRealPipe 用**真子进程 + 真管道**把协议面走一遍。
//
// 被测二进制由 `_scratch/build_35.sh` 交叉编译到 `_scratch/build/35-deployfix[.exe]`
// （`DEPLOYFIX35_AGENT_BIN` 可覆盖路径）。它**只跟自己说话**：不出网、不碰用户目录
// （`DEPLOYFIX_HOME` 指向临时目录）。
func checkRealPipe(root string, version string) {
	fmt.Println("== ⑤ 真管道 / 真进程（agent --stdio）==")
	bin := os.Getenv("DEPLOYFIX35_AGENT_BIN")
	if bin == "" {
		name := "35-deployfix"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		bin = filepath.Join(filepath.Dir(root), "_scratch", "build", name)
	}
	if _, err := os.Stat(bin); err != nil {
		check("⑤.0 找到被测二进制", false, bin+"（先跑 _scratch/build_35.sh）")
		fmt.Println()
		return
	}
	check("⑤.0 找到被测二进制", true, bin)

	home, err := os.MkdirTemp("", "deployfix35-pipe-")
	if err != nil {
		check("⑤.1 建临时数据目录", false, err.Error())
		fmt.Println()
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	options := proc.Options{
		Dir: root,
		Env: proc.EnvironWith(map[string]string{"DEPLOYFIX_HOME": home, "NO_PROXY": "*", "no_proxy": "*"}),
	}
	// 先在**真实的 SQLite** 里种一条会话：这样 `session.list` 走的是"真库 → 真进程 →
	// 真投影"的完整链（不是空库那条看着也对的路径）。
	check("⑤.0.1 真 SQLite 种一条会话（给 session.list 用）",
		seedSession(filepath.Join(home, "sessions.db")), "")

	inputs := realPipeInput()
	frames, rc, err := runAgent(bin, options, inputs)
	if err != nil {
		check("⑤.1 起 agent --stdio 并跑完一轮", false, err.Error())
		fmt.Println()
		return
	}
	check("⑤.1 正常 EOF 退出码 0", rc == 0, "rc="+strconv.Itoa(rc))
	// ⑤.2 **按帧的类别计数**（P3 第十五块翻转）：`session.start` 现在**真的开了一条会话**，
	// 于是 stdout 上会多出若干条**无 id 的 `event` 通知**（数量不定：真 Runner 在跑）——
	// 原来那句"帧总数 == 11"会把它们算成"通知被回应了"，是**过期判据**。
	//
	// 现在钉的是三条**确定**的性质：
	//   ① 12 条输入里 **9 条带 id** 的必须逐条有响应（`len(frames) == 11` 里的 9 条响应）；
	//   ② 无 id 的通知（`method=nope`）**一帧响应都没有** —— 若它被回应，就会多出一条
	//      `id: null` 的**错误**帧（③ 那条计数立刻红）；
	//   ③ `id: null` 的**协议错误帧恰好 2 条**（坏 JSON + 半帧）。
	// `event` 通知（真会话在跑）**另行计数**，不参与上面三条。
	idResponses := 0
	idNullErrors := 0
	eventFrames := 0
	for _, frame := range frames {
		value, found := frame.message["id"]
		switch {
		case found && value != nil:
			idResponses++
		case fmt.Sprint(frame.message["method"]) == "event":
			eventFrames++
		default:
			idNullErrors++
		}
	}
	check("⑤.2 带 id 的输入逐条有响应（9/9）+ 无 id 的通知一帧都不回（id:null 错误帧恰好 2 条）",
		idResponses == 9 && idNullErrors == 2 && len(frames) == 11+eventFrames,
		fmt.Sprintf("responses=%d idNullErrors=%d events=%d total=%d",
			idResponses, idNullErrors, eventFrames, len(frames)))

	// 每一帧都必须单独成行且不含裸控制字符（NDJSON 单行不变量）。
	pure := true
	for _, frame := range frames {
		if !frame.singleLine {
			pure = false
		}
	}
	check("⑤.3 每一帧都是单行且无裸 \\r / U+2028 / U+2029 / NUL", pure, "")

	get := func(id string) map[string]any { return frameByID(frames, id) }
	ping := get("1")
	check("⑤.4 ping → pong=true 且 ts 是真时钟（> 1.6e9）",
		ping != nil && asObject(ping["result"]) != nil &&
			pyjson.CanonicalString(asObject(ping["result"])["pong"]) == "true" &&
			toFloat(asObject(ping["result"])["ts"]) > 1.6e9,
		pyjson.CanonicalString(ping))

	hello := get("2")
	helloResult := asObject(hello["result"])
	agentInfo := asObject(helloResult["agent"])
	check("⑤.5 hello → protocol=1 / agent.name=agent / **agent.version == 真版本**（版本是注入的）",
		helloResult != nil &&
			pyjson.CanonicalString(helloResult["protocol"]) == "1" &&
			fmt.Sprint(agentInfo["name"]) == "agent" &&
			fmt.Sprint(agentInfo["version"]) == version,
		"version="+fmt.Sprint(agentInfo["version"])+" 期望="+version)
	check("⑤.6 hello → capabilities 是对象且带 client（客户端自报只进能力表）",
		asObject(helloResult["capabilities"]) != nil &&
			fmt.Sprint(asObject(helloResult["capabilities"])["client"]) ==
				"deployfix-client/0.0.0-accept",
		pyjson.CanonicalString(helloResult["capabilities"]))
	check("⑤.7 hello → agent.pid 就是真进程 pid（> 0）", toFloat(agentInfo["pid"]) > 0,
		fmt.Sprint(agentInfo["pid"]))

	unknown := get("4")
	check("⑤.8 未知方法 → -32601 + kind=protocol + 列出 v1 的方法",
		errorCode(unknown) == -32601 && errorKind(unknown) == "protocol" &&
			strings.Contains(errorMessage(unknown), "未知方法: nope") &&
			strings.Contains(errorMessage(unknown), "session.start"),
		pyjson.CanonicalString(unknown))

	badJSON := frameByIDNull(frames, 0)
	check("⑤.9 坏 JSON → -32700 + kind=protocol（且**继续服务**：后面的帧都有回应）",
		errorCode(badJSON) == -32700 && errorKind(badJSON) == "protocol", pyjson.CanonicalString(badJSON))

	list := get("7")
	listResult := asObject(list["result"])
	listRows := asArray(listResult["sessions"])
	projectionKeys := ""
	if len(listRows) == 1 {
		if row := asObject(listRows[0]); row != nil {
			keys := []string{}
			for _, need := range []string{"id", "state", "created_at", "summary", "project_root"} {
				if _, found := row[need]; found {
					keys = append(keys, need)
				}
			}
			projectionKeys = strings.Join(keys, ",")
		}
	}
	check("⑤.10 真 SQLite 会话清单 → 真库那一条被投影成五键（count=1）",
		listResult != nil &&
			pyjson.CanonicalString(listResult["count"]) == "1" &&
			projectionKeys == "id,state,created_at,summary,project_root",
		pyjson.CanonicalString(list)+" keys="+projectionKeys)

	replay := get("8")
	check("⑤.11 未知会话回放 → events=[] + note（不报错）",
		asObject(replay["result"]) != nil &&
			len(asArray(asObject(replay["result"])["events"])) == 0 &&
			fmt.Sprint(asObject(replay["result"])["note"]) != "",
		pyjson.CanonicalString(replay))

	resolve := get("9")
	check("⑤.12 未知会话的审批回传 → resolved=false（不报错）",
		pyjson.CanonicalString(asObject(resolve["result"])["resolved"]) == "false",
		pyjson.CanonicalString(resolve))

	// ⑤.13 `session.start` **已接线**（P3 第十五块翻转）：id=10 那一帧必须是 **result**
	// （含非空 `session_id`），**不再是** `-32603 + 未迁移`。
	//
	// 判据写成"性质"而不是"文案"：`error` 里不许出现那个未迁移的模块名；`result` 必须是个对象
	// 且 `session_id` 非空（这两条同时成立才算真接线 —— 只判"没有 error"会被"回了空 result"骗过）。
	start := get("10")
	startResult := asObject(start["result"])
	startSessionID := ""
	if startResult != nil {
		startSessionID = fmt.Sprint(startResult["session_id"])
	}
	check("⑤.13 session.start 已接线：回 result 且 session_id 非空（不再是 -32603 未迁移）",
		errorObject(start) == nil && startResult != nil && startSessionID != "" &&
			!strings.Contains(errorMessage(start), "未迁移") &&
			!strings.Contains(errorMessage(start), "SessionWorker"),
		pyjson.CanonicalString(start)+" session_id="+startSessionID)

	selfcheck := get("11")
	check("⑤.14 selfcheck 响亮报未迁移（点名 web/app.py::_selfcheck_payload）",
		errorCode(selfcheck) == -32603 &&
			strings.Contains(errorMessage(selfcheck), "web/app.py::_selfcheck_payload"),
		pyjson.CanonicalString(selfcheck))

	// 半帧**解析不出 id**（这正是它区别于"坏 JSON"的地方之一：两者都回 `id: null`）——
	// 所以取的是第 2 条空 id 帧（第 1 条是上面那条坏 JSON）。
	half := frameByIDNull(frames, 1)
	check("⑤.15 半帧（无换行结尾）→ -32700 且文案是「帧超长或未以换行结尾」（**不是**静默 EOF）",
		errorCode(half) == -32700 &&
			strings.Contains(errorMessage(half), "帧超长或未以换行结尾") &&
			errorKind(half) == "protocol",
		pyjson.CanonicalString(half))

	// ⑤.16 8 MiB 单帧上限：真管道里喂 8 MiB+1 个字节（无换行）→ 必须被拒。
	oversize := bytes.Repeat([]byte("a"), protocol.MaxLineBytes+1)
	bigFrames, bigRC, bigErr := runAgent(bin, options, oversize)
	if bigErr != nil {
		check("⑤.16 8 MiB 单帧上限（真管道）", false, bigErr.Error())
	} else {
		frame := frameByIDNull(bigFrames, 0)
		check("⑤.16 8 MiB 单帧上限（真管道）→ 一帧 -32700 + 报出真实字节数",
			bigRC == 0 && errorCode(frame) == -32700 &&
				strings.Contains(errorMessage(frame), strconv.Itoa(protocol.MaxLineBytes+1)),
			pyjson.CanonicalString(frame))
	}
	fmt.Println()
}

// realPipeInput 拼出这一轮喂给真进程的字节序列（帧由协议层序列化，坏帧走原文）。
func realPipeInput() []byte {
	var out bytes.Buffer
	write := func(frame *pyjson.Object) {
		text, err := protocol.Dumps(frame)
		if err != nil {
			panic(err)
		}
		out.WriteString(text)
	}
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 1), pyjson.F("method", "ping")))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 2), pyjson.F("method", "hello"),
		pyjson.F("params", pyjson.NewObjectFrom(
			pyjson.F("protocol", 1), pyjson.F("client", "deployfix-client/0.0.0-accept")))))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 3), pyjson.F("method", "capabilities")))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 4), pyjson.F("method", "nope")))
	out.WriteString("{oops\n")  // 坏 JSON（第 5 个输入）
	write(pyjson.NewObjectFrom( // 通知：**一帧都不该回**
		pyjson.F("jsonrpc", "2.0"), pyjson.F("method", "nope")))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 7), pyjson.F("method", "session.list")))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 8), pyjson.F("method", "session.replay"),
		pyjson.F("params", pyjson.NewObjectFrom(pyjson.F("session_id", "sNope")))))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 9), pyjson.F("method", "approval.resolve"),
		pyjson.F("params", pyjson.NewObjectFrom(
			pyjson.F("session_id", "sNope"), pyjson.F("request_id", "r1"), pyjson.F("allow", true)))))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 10), pyjson.F("method", "session.start"),
		pyjson.F("params", pyjson.NewObjectFrom(pyjson.F("location", "/proj")))))
	write(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 11), pyjson.F("method", "selfcheck")))
	// 最后一条是**半帧**（没有换行结尾）：agent 必须回一帧 -32700 然后 EOF 收尾。
	out.WriteString(`{"jsonrpc":"2.0","id":12,"method":"ping"}`)
	return out.Bytes()
}

// realFrame 是读到的一帧（原文 + 解析结果）。
type realFrame struct {
	text       string
	singleLine bool
	message    map[string]any
}

// runAgent 起 `agent --stdio`，把 stdin 全喂进去，读完 stdout，等它退出。
func runAgent(bin string, options proc.Options, stdin []byte) ([]realFrame, int, error) {
	pipe, err := proc.Open([]string{bin, "agent", "--stdio"}, options)
	if err != nil {
		return nil, 0, err
	}
	if _, err := pipe.Writer().Write(stdin); err != nil {
		return nil, 0, fmt.Errorf("写 stdin：%w", err)
	}
	if err := pipe.CloseStdin(); err != nil {
		return nil, 0, fmt.Errorf("关 stdin：%w", err)
	}
	frames := []realFrame{}
	for {
		message, err := protocol.ReadMessage(pipe.Reader())
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return frames, 0, fmt.Errorf("读一帧：%w", err)
		}
		text, err := protocol.Dumps(message)
		if err != nil {
			return frames, 0, fmt.Errorf("回写帧：%w", err)
		}
		frames = append(frames, realFrame{
			text:       strings.TrimSuffix(text, "\n"),
			singleLine: !strings.ContainsAny(text, "\r\u2028\u2029\x00"),
			message:    message,
		})
	}
	return frames, pipe.Wait(), nil
}

// ── 断言小工具 ──────────────────────────────────────────────────────────────

func frameByID(frames []realFrame, id string) map[string]any {
	for _, frame := range frames {
		if value, found := frame.message["id"]; found && fmt.Sprint(value) == id {
			return frame.message
		}
	}
	return nil
}

// frameByIDNull 取第一条 `id: null` 的帧（坏帧 / 超长帧都是 `id: null`）。
// `skip` 用来跳过前面已经用过的同类帧。
func frameByIDNull(frames []realFrame, skip int) map[string]any {
	seen := 0
	for _, frame := range frames {
		if value, found := frame.message["id"]; !found || value == nil {
			if seen == skip {
				return frame.message
			}
			seen++
		}
	}
	return nil
}

func errorObject(frame map[string]any) map[string]any {
	if frame == nil {
		return nil
	}
	value, _ := frame["error"].(map[string]any)
	return value
}

func errorCode(frame map[string]any) int {
	if object := errorObject(frame); object != nil {
		return int(toFloat(object["code"]))
	}
	return 0
}

func errorMessage(frame map[string]any) string {
	if object := errorObject(frame); object != nil {
		return fmt.Sprint(object["message"])
	}
	return ""
}

func errorKind(frame map[string]any) string {
	if object := errorObject(frame); object != nil {
		if data, ok := object["data"].(map[string]any); ok {
			return fmt.Sprint(data["kind"])
		}
	}
	return ""
}

func toFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	}
	if parsed, err := strconv.ParseFloat(fmt.Sprint(value), 64); err == nil {
		return parsed
	}
	return 0
}

// asObject 把一个"对象形状"的值折成 `map[string]any`（**两种容器都要认**：
// `pyjson` 的保序对象与 `protocol.Loads` 的 map —— 只认一种会让断言静默拿到零值，
// 那是 §10.4 第 76 条那一族）。
func asObject(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case *pyjson.Object:
		if typed == nil {
			return nil
		}
		out := map[string]any{}
		for _, field := range typed.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return nil
}

func asList(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func asArray(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func isHex(text string) bool {
	for _, char := range text {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	object, ok := decoded.(*pyjson.Object)
	if !ok {
		fmt.Println("FAIL  金标顶层不是对象:", path)
		os.Exit(1)
	}
	out := map[string]any{}
	for _, field := range object.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// projectVersion 从 pyproject.toml 里取 `version = "X.Y.Z"`（缺省 `0.0.0-unknown`）。
func projectVersion(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "0.0.0-unknown"
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "version") {
			continue
		}
		parts := strings.SplitN(trimmed, "=", 2)
		if len(parts) != 2 {
			continue
		}
		value := strings.Trim(strings.TrimSpace(parts[1]), "\"")
		if value != "" {
			return value
		}
	}
	return "0.0.0-unknown"
}
