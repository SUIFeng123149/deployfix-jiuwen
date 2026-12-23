// 命令：38 —— P3 第八块（`internal/webstatic` + `engine serve` 接线）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（生产装配接没接上、闸门关着时那一步到底做没做、
// 真引擎起在真端口上之后 `/` 回的字节是不是那一份）—— 那部分只能在真机上验。
//
// 这个程序做五件事：
//
//	① **装配**：`webstatic.System()` 逐项非 nil + 逐项 drop 点名 panic + 嵌入副本在 +
//	   `web.Build(...).Handler()` 真的用 `internal/webstatic` 接 `/` +
//	   `engine.System()` 在**没给** `CreateApp` 时仍然响亮回错（未接不许静默起空壳）；
//	② **闸门**：本层不新增闸门（源码级）+ 引擎那三道与家族逐字一致 +
//	   **闸门全关时 `engine serve` 一步都不做**（退出码 / 文案 / 零落痕 / 端口没被占）；
//	③ **金标**：把 `testdata/golden/webstatic` 的 13 条用例在**生产 Handler** 上重放一遍
//	   （`web.Build` 出来的那个 `http.Handler`，不是测试自己拼的）；
//	④ **真起引擎**：跑真 `deployfix engine start`（它会用 `[自己, engine, serve, host, port]`
//	   拉起子进程）→ 真请求 `/`（逐字节核 sha256 与字节数、四个头）→ HEAD/POST/未知路径/
//	   静态资源路径 → **裸 TCP 请求行**打路径遍历 → `engine status` → `engine stop`；
//	⑤ **掩码 / 诚实登记**：已提交金标里没有这台机器的 home / 用户名 / 主机名，也**没有任何
//	   绝对路径**（这一域只记状态码与字节数）+ 未迁移表里**没有** engine 那四条。
//
// 纪律（`docs/dev/go-architecture.md` §10.4 第 55 条的同族，本轮由任务书显式授权）：
//
//   - **不出网**：只连 `127.0.0.1`；HTTP 客户端 `Proxy = nil`（本机 `http_proxy` 指向未启动的
//     Clash，走它会得到假失败 —— 工作区 AGENTS §2 实测过）；
//   - **不碰用户目录**：`DEPLOYFIX_HOME` 指向 `os.MkdirTemp` 造的临时目录，`engine start` 的
//     子进程只继承这个环境；不读 `~/.deployfix/home.txt`（`config.AppDirOf` 的环境变量优先）；
//   - **起的是自己的二进制**（`ACCEPT38_EXE` 指到本轮交叉编译出来的那个 CLI），
//     **绑本机端口**（由 `engine start` 自己在 8988..8998 里挑）—— 这是本轮唯一一处
//     "会碰本机端口"的判据，任务书点名授权（`/` 白屏这种事只有真起引擎才看得见）；
//   - **跑完即杀**：`engine stop` + 兜底按 `engine.json` 的 pid 杀 + 删临时目录；
//   - 全程**不碰 docker / 不起 GUI / 不写任何用户可见的位置**。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/web"
	"deployfix/src/internal/webstatic"
)

var failures []string
var maskList []string
var checks int

// check 记一条判据（`detail` 为空表示"只判真假"）。
func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", mask(name))
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", mask(name), mask(detail))
}

func mask(text string) string {
	out := text
	for _, needle := range maskList {
		if needle != "" {
			out = strings.ReplaceAll(out, needle, "<MASKED>")
		}
	}
	return out
}

func sensitiveValues() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, home, filepath.ToSlash(home))
	}
	for _, name := range []string{"USERNAME", "USER", "LOGNAME"} {
		if value := os.Getenv(name); value != "" && len(value) >= 3 {
			out = append(out, value)
		}
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 3 {
		out = append(out, host)
	}
	return out
}

func main() {
	maskList = sensitiveValues()
	tmp, err := os.MkdirTemp("", "df-p38-")
	if err != nil {
		fmt.Println("FAIL  建临时目录:", mask(err.Error()))
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", mask(err.Error()))
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "webstatic")
	exe := acceptExe(root)

	fmt.Printf("平台：%s/%s\n金标：%s\n临时目录：%s\n引擎 CLI：%s\n\n",
		runtime.GOOS, runtime.GOARCH, mask(goldenDir), mask(tmp), mask(exe))

	checkAssembly(tmp)
	checkGates(tmp, root, exe)
	checkGolden(tmp, goldenDir)
	checkLiveEngine(root, exe, tmp)
	checkMasking(root, goldenDir)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）: %s\n", len(failures),
		mask(strings.Join(failures, " / ")))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly(tmp string) {
	fmt.Println("== ① 生产装配 ==")

	// ①.1 逐项非 nil + 与包自报的注入点条数对账。
	system := webstatic.System(webstatic.SystemOptions{GateEnv: func(string) string { return "" }})
	points := []struct {
		name  string
		value any
	}{
		{"GateEnv", system.GateEnv},
		{"Index", system.Index},
		{"Favicon", system.Favicon},
		{"Stat", system.Stat},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check(fmt.Sprintf("①.1 webstatic 注入点逐项非 nil（%d 项，与包自报 %d 对账）",
		len(points), webstatic.InjectionPointCount()),
		len(missing) == 0 && len(points) == webstatic.InjectionPointCount(),
		"缺："+strings.Join(missing, "、"))

	// ①.2 逐项 drop → `Require()` 必须 panic 且**点名那一个**。
	drops := []struct {
		name string
		drop func(d *webstatic.Deps)
	}{
		{"GateEnv", func(d *webstatic.Deps) { d.GateEnv = nil }},
		{"Index", func(d *webstatic.Deps) { d.Index = nil }},
		{"Favicon", func(d *webstatic.Deps) { d.Favicon = nil }},
		{"Stat", func(d *webstatic.Deps) { d.Stat = nil }},
	}
	bad := []string{}
	for _, drop := range drops {
		broken := system
		drop.drop(&broken)
		message := panicMessage(func() { broken.Require() })
		if !strings.Contains(message, drop.name) {
			bad = append(bad, drop.name+"→"+message)
		}
	}
	check("①.2 逐项 drop 之后 Require() 点名 panic（漏一个就是假判据）",
		len(bad) == 0 && len(drops) == webstatic.InjectionPointCount(),
		strings.Join(bad, " / "))

	// ①.3 嵌入副本在，且字节数 / sha256 与常量表一致。
	dirOK, fileOK := system.Stat()
	data, err := system.Index()
	sum := ""
	if err == nil {
		digest := sha256.Sum256(data)
		sum = hex.EncodeToString(digest[:])
	}
	check("①.3 嵌入副本在 + 字节数/sha256 与常量表一致",
		dirOK && fileOK && err == nil && len(data) == webstatic.IndexBytes &&
			sum == webstatic.IndexSHA256,
		fmt.Sprintf("dirOK=%v fileOK=%v bytes=%d sha=%s err=%v",
			dirOK, fileOK, len(data), sum[:16], err))

	// ①.4 `web.Build(...).Handler()` 真的把 `/` 接到 `internal/webstatic`。
	built, err := buildSystem(tmp)
	if err != nil {
		check("①.4 web.Build 装配（会话库在临时目录里开）", false, err.Error())
		return
	}
	defer func() { _ = built.Sessions.Close() }()
	check("①.4 web.Build 的生产 Handler 接上了 internal/webstatic（Static 非 nil + IndexHTML 空）",
		built.Static.Index != nil && built.Options.IndexHTML == "",
		fmt.Sprintf("Static.Index=%v IndexHTML=%q", built.Static.Index != nil, built.Options.IndexHTML))

	// ①.5 没给 `CreateApp` 时 `engine.System()` 仍然**响亮**（不许静默起空壳）。
	stub := engine.System(engine.SystemOptions{Version: "0.0.0-accept38",
		GateEnv: func(string) string { return "" }, AppDir: func() string { return tmp }})
	_, stubErr := stub.CreateApp()
	check("①.5 engine.System 没给 CreateApp 时响亮回错（点名未迁移）",
		stubErr != nil && strings.Contains(stubErr.Error(), engine.CreateAppNotMigrated),
		fmt.Sprintf("err=%v", stubErr))

	// ①.6 给了 CreateApp 之后 `Serve` 拿到的是**真 `http.Handler`**。
	wired := engine.System(engine.SystemOptions{Version: "0.0.0-accept38",
		GateEnv: func(string) string { return "" }, AppDir: func() string { return tmp },
		CreateApp: func() (any, error) { return built.Handler(), nil }})
	app, appErr := wired.CreateApp()
	_, isHandler := app.(http.Handler)
	check("①.6 接上 CreateApp 之后 Serve 拿到真 http.Handler（RunApp 的断言能过）",
		appErr == nil && isHandler, fmt.Sprintf("err=%v type=%T", appErr, app))
	check("①.7 引擎三道闸门默认全关（闸门关着时不许碰机器）",
		len(wired.ClosedGates()) == 3, strings.Join(wired.ClosedGates(), "、"))
}

func panicMessage(run func()) string {
	out := ""
	func() {
		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			if err, ok := recovered.(error); ok {
				out = err.Error()
				return
			}
			out = fmt.Sprint(recovered)
		}()
		run()
	}()
	return out
}

// buildSystem 用**生产装配**建一个真系统（数据目录 = 临时目录；闸门读取全空）。
func buildSystem(tmp string) (*web.System, error) {
	sessions, err := web.OpenSessions(tmp)
	if err != nil {
		return nil, err
	}
	return web.Build(web.SystemOptions{
		Version:    "0.0.0-accept38",
		Home:       tmp,
		ConfigFile: filepath.Join(tmp, "config.toml"),
		Token:      func() string { return "tok-accept38" },
		PID:        4242,
		GateEnv:    func(string) string { return "" },
		Sessions:   sessions,
		Environ:    func() map[string]string { return map[string]string{} },
	}), nil
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────

func checkGates(tmp, root, exe string) {
	fmt.Println("\n== ② 闸门 ==")

	// ②.1 本层不新增闸门：`internal/webstatic` 的**非注释行**里不许出现 `DEPLOYFIX_`。
	// （与 `internal/webstatic/assembly_test.go` 的源码守卫同一判据，真机侧再复算一遍。）
	scanned := 0
	violations := []string{}
	files, _ := filepath.Glob(filepath.Join(root, "src", "internal", "webstatic", "*.go"))
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			violations = append(violations, filepath.Base(path)+":"+err.Error())
			continue
		}
		scanned++
		for number, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if strings.Contains(line, "DEPLOYFIX_") || strings.Contains(line, `"os"`) ||
				strings.Contains(line, "filepath.") || strings.Contains(line, "time.Now(") {
				violations = append(violations,
					fmt.Sprintf("%s:%d %s", filepath.Base(path), number+1, strings.TrimSpace(line)))
			}
		}
	}
	check(fmt.Sprintf("②.1 本层不新增闸门、不许碰机器（源码级，扫了 %d 个源文件）", scanned),
		scanned >= 2 && len(violations) == 0, strings.Join(violations, " / "))

	// ②.2 引擎那三道闸门名与家族逐字一致（同一根原语只有一个名字）。
	names := []string{engine.EnvAllowSubprocess, engine.EnvAllowNetwork, engine.EnvAllowWrite}
	ok := true
	for _, name := range names {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			ok = false
		}
	}
	check("②.2 引擎三道闸门名属于家族（DEPLOYFIX_*_ALLOW_*）", ok, strings.Join(names, "、"))

	// ②.3 闸门全关时 `engine serve` **一步都不做**：非 0 退出 + 「未执行（闸门未开：…）」
	// + 临时数据目录**零落痕**（一个文件都没写）+ 端口没被监听。
	closedHome := filepath.Join(tmp, "gates-closed")
	if err := os.MkdirAll(closedHome, 0o755); err != nil {
		check("②.3 闸门关着时 engine serve 零动作", false, err.Error())
		return
	}
	pt := freePort()
	logPath := filepath.Join(tmp, "serve-closed.log")
	code, output := runChild(exe, []string{"engine", "serve", "127.0.0.1", strconv.Itoa(pt)},
		gateEnv(closedHome, false), root, logPath, 30*time.Second)
	entries, _ := os.ReadDir(closedHome)
	check("②.3 闸门关着时 engine serve 一步都不做（退出码 + 文案 + 零落痕）",
		code != 0 &&
			strings.Contains(output, "未执行（闸门未开") &&
			strings.Contains(output, engine.EnvAllowNetwork) &&
			strings.Contains(output, engine.EnvAllowWrite) &&
			len(entries) == 0,
		fmt.Sprintf("rc=%d 落痕=%d 输出=%s", code, len(entries), firstLines(output, 3)))
	check("②.4 闸门关着时端口没有被占用（bind 一次都不做）",
		!portListening("127.0.0.1", pt), "端口被监听")
}

// freePort 取一个本机空闲端口（bind :0 拿号再放掉；只用 127.0.0.1，不出网）。
func freePort() int {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 18988
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

// gateEnv 造一份"干净"的引擎环境：`DEPLOYFIX_HOME` 指向临时目录，
// 三道闸门按 `open` 显式开关。
func gateEnv(home string, open bool) []string {
	env := []string{}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "DEPLOYFIX_HOME", engine.EnvAllowSubprocess, engine.EnvAllowNetwork,
			engine.EnvAllowWrite:
			continue
		}
		env = append(env, item)
	}
	env = append(env, "DEPLOYFIX_HOME="+home)
	if open {
		env = append(env, engine.EnvAllowSubprocess+"=1", engine.EnvAllowNetwork+"=1",
			engine.EnvAllowWrite+"=1")
	}
	return env
}

// runChild 起一个子进程并等它结束（**标准输出走文件，不走管道** —— 沙盒里管道会 EPERM，
// 工作区约定也是"原生命令输出重定向到文件、只看退出码"）。带看门狗，超时就杀掉。
func runChild(exe string, args []string, env []string, dir, logPath string, timeout time.Duration) (int, string) {
	handle, err := os.Create(logPath)
	if err != nil {
		return -1, "建日志失败：" + err.Error()
	}
	// 这是一处**有理由的** `//proc-allow-exec` 例外（`internal/proc` 是全树唯一的子进程入口），
	// 不改走 `internal/proc` 的三条理由：
	//   · 真机验收把**冻结的 CLI 当外部黑盒**跑（只看退出码 + 输出直落文件），不是产品代码；
	//   · 输出**必须直落 `*os.File`**（走管道在本环境会 EPERM），"超时"由本函数的看门狗自己做；
	//   · `internal/proc.Child` 没有 `Kill()`（看门狗必须能杀它），而 `RunText` / `Open` 都走管道。
	//proc-allow-exec: 真机验收的黑盒 CLI 调用（`*os.File` 重定向 + 自建看门狗）
	command := exec.Command(exe, args...)
	command.Dir = dir
	command.Env = env
	command.Stdout = handle
	command.Stderr = handle
	if err := command.Start(); err != nil {
		_ = handle.Close()
		return -1, "起子进程失败：" + err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	code := 0
	select {
	case err := <-done:
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else {
				code = -1
			}
		}
	case <-time.After(timeout):
		_ = command.Process.Kill()
		<-done
		code = -2
	}
	_ = handle.Close()
	raw, _ := os.ReadFile(logPath)
	return code, string(raw)
}

func firstLines(text string, limit int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > limit {
		lines = lines[:limit]
	}
	return strings.Join(lines, " ⏎ ")
}

// portListening 真连一次本机端口（**只连 127.0.0.1**，不出网）。
func portListening(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 800*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ── ③ 金标（生产 Handler 重放）──────────────────────────────────────────────

func checkGolden(tmp, goldenDir string) {
	fmt.Println("\n== ③ 金标（生产 Handler 重放）==")

	// **不许用 `internal/golden.Load`**：它的根是按 `runtime.Caller` 推的**编译期源码路径**
	// —— 交叉编译到 Windows 的二进制里那个路径是 Linux 沙盒的
	// （实测红：`open \home\suifeng\new_project\...\cases.json: The system cannot find the path`）。
	// 真机验收一律按 **cwd**（仓库根）读，与 acceptance/32–44 同一套做法。
	cases, err := loadObject(filepath.Join(goldenDir, "cases.json"))
	if err != nil {
		check("③.1 读 cases.json（请在仓库根跑）", false, err.Error())
		return
	}
	expected, err := loadObject(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("③.1 读 expected.json（先跑参考侧 regen）", false, err.Error())
		return
	}
	rows := golden.Arr(cases, "cases")
	check("③.1 cases.json 用例条数 == 13", len(rows) == 13, strconv.Itoa(len(rows)))

	goldenHome := filepath.Join(tmp, "golden")
	if err := os.MkdirAll(goldenHome, 0o755); err != nil {
		check("③.2 建金标重放的数据目录", false, err.Error())
		return
	}
	system, err := buildSystem(goldenHome)
	if err != nil {
		check("③.2 建生产系统", false, err.Error())
		return
	}
	defer func() { _ = system.Sessions.Close() }()
	handler := system.Handler()
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		check("③.2 金标里有 cases", false, "expected.json 没有 cases")
		return
	}
	for _, raw := range rows {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			check("③."+id, false, "金标里没有这条用例的期望值")
			continue
		}
		got := recordRow(c, handler)
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		check("③ 金标重放 "+id, gotCanon == wantCanon,
			"参考="+shorten(wantCanon, 300)+" Go="+shorten(gotCanon, 300))
	}
	// ③.3 这一层没有注入的机器原语 ⇒ 每条用例的 `calls` 都必须为空表。
	nonEmpty := []string{}
	for _, raw := range rows {
		id := golden.Str(golden.Obj(raw), "id")
		row := golden.Obj(golden.Value(bucket, id))
		if row == nil || len(golden.Arr(row, "calls")) != 0 {
			nonEmpty = append(nonEmpty, id)
		}
	}
	check("③.4 每条用例的 calls 恒为空表（这一层没有可注入的机器原语）",
		len(nonEmpty) == 0, strings.Join(nonEmpty, "、"))
}

// recordRow 是 regen 侧 `record_of(response)` 的 Go 对位（与 `internal/webstatic` 的
// 金标重放同一口径：HEAD 按服务器语义丢体、`Content-Length` 头缺了就按服务器会写的值补）。
func recordRow(c *pyjson.Object, handler http.Handler) *pyjson.Object {
	if golden.Str(c, "fn") == "constants" {
		return pyjson.NewObjectFrom(
			pyjson.F("result", webstatic.Constants()), pyjson.F("calls", []any{}))
	}
	method, path := golden.Str(c, "method"), golden.Str(c, "path")
	request, err := http.NewRequest(method, "http://127.0.0.1"+path, nil)
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("result", pyjson.NewObject()),
			pyjson.F("calls", []any{}))
	}
	recorder := &responseRecorder{header: http.Header{}, status: 200}
	handler.ServeHTTP(recorder, request)
	body := recorder.body.Bytes()
	written := len(body)
	if method == http.MethodHead {
		body = nil
	}
	contentLength := recorder.header.Get("Content-Length")
	if contentLength == "" {
		contentLength = strconv.Itoa(written)
	}
	contentType := recorder.header.Get("Content-Type")
	fields := []pyjson.Field{
		pyjson.F("status", recorder.status),
		pyjson.F("content_type", contentType),
		pyjson.F("cache_control", recorder.header.Get("Cache-Control")),
		pyjson.F("allow", recorder.header.Get("Allow")),
	}
	// ⚠ **`text/html` 的响应不记"页面身份"**（v0.56.56 界面换锚，`DECISIONS` D66）：
	// 掩码口径必须与 `internal/webstatic/golden_test.go` 的 `recordResponse` 和
	// `testdata/golden/webstatic/regen.py` 的 `record_of` **逐字对齐** ——
	// 这是同一口径的**第三份副本**（第十九条轨道 教训 **269** 抓过一次同族问题：
	// 金标注入点清单有三份，只改了两份 ⇒ 单测全绿、验收红）。本轮就是它抓到了这里。
	if !strings.HasPrefix(contentType, "text/html") {
		fields = append(fields,
			pyjson.F("content_length", contentLength),
			pyjson.F("bytes", len(body)),
			pyjson.F("sha256", sha256Hex(body)))
	}
	if len(body) > 0 && len(body) <= webstatic.TextLimit {
		fields = append(fields, pyjson.F("text", string(body)))
	}
	return pyjson.NewObjectFrom(pyjson.F("result", pyjson.NewObjectFrom(fields...)),
		pyjson.F("calls", []any{}))
}

// responseRecorder 是一个**最小**的 ResponseWriter（不用 `httptest`：验收程序里
// 只想要"头 + 状态 + 体"三样，且要能区分 HEAD 的体）。
type responseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
	wrote  bool
}

func (r *responseRecorder) Header() http.Header { return r.header }

func (r *responseRecorder) WriteHeader(status int) {
	if !r.wrote {
		r.status = status
		r.wrote = true
	}
}

func (r *responseRecorder) Write(data []byte) (int, error) {
	r.wrote = true
	return r.body.Write(data)
}

func sha256Hex(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// ── ④ 真起引擎 ──────────────────────────────────────────────────────────────

func checkLiveEngine(root, exe, tmp string) {
	fmt.Println("\n== ④ 真起引擎 ==")
	if exe == "" {
		check("④.0 引擎 CLI 存在", false, "没有 ACCEPT38_EXE，也没找到 _scratch/build/38-deployfix")
		return
	}
	home := filepath.Join(tmp, "live-home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		check("④.0 建引擎数据目录", false, err.Error())
		return
	}
	env := gateEnv(home, true)

	code, output := runChild(exe, []string{"engine", "start", "--wait", "30"}, env, root,
		filepath.Join(tmp, "engine-start.log"), 90*time.Second)
	check("④.1 engine start 真起成功（退出码 0 + 「引擎已就绪」）",
		code == 0 && strings.Contains(output, "引擎已就绪"),
		fmt.Sprintf("rc=%d 输出=%s", code, firstLines(output, 4)))
	if code != 0 {
		return
	}

	info, err := readEngineInfo(home)
	if err != nil {
		check("④.2 读 engine.json", false, err.Error())
		return
	}
	host, port := engineHostPort(info)
	rawToken, _ := os.ReadFile(filepath.Join(home, "engine", "token"))
	token := strings.TrimSpace(string(rawToken))
	base := "http://" + net.JoinHostPort(host, strconv.Itoa(port))
	check("④.2 engine.json 与 CLI 打印的 base_url 一致（启动参数/端口契约）",
		strings.Contains(output, base) && port != 0,
		fmt.Sprintf("engine.json=%s:%d 输出=%s", host, port, firstLines(output, 2)))

	// 跑完必须收干净（无论后面哪一条红）。
	defer stopLiveEngine(exe, root, home, host, port, env)

	client := localClient()
	status, headers, body := request(client, base, token, "GET", "/api/v1/health")
	check("④.3 /api/v1/health 200（无鉴权；引擎真的在服务）",
		status == 200, fmt.Sprintf("status=%d body=%s", status, shorten(string(body), 120)))

	status, headers, body = request(client, base, token, "GET", "/")
	check("④.4 真请求 `GET /` == 200（**不再是 404 白屏**）", status == 200,
		fmt.Sprintf("status=%d", status))
	check("④.5 `GET /` Content-Type == text/html; charset=utf-8",
		headers.Get("Content-Type") == webstatic.IndexContentType, headers.Get("Content-Type"))
	check("④.6 `GET /` Cache-Control == no-store",
		headers.Get("Cache-Control") == webstatic.IndexCacheControl, headers.Get("Cache-Control"))
	check(fmt.Sprintf("④.7 `GET /` 字节数 == %d", webstatic.IndexBytes),
		len(body) == webstatic.IndexBytes, strconv.Itoa(len(body)))
	check(fmt.Sprintf("④.8 `GET /` sha256 == %s…（金标 constants 同一个值）",
		webstatic.IndexSHA256[:16]),
		sha256Hex(body) == webstatic.IndexSHA256, sha256Hex(body))
	// v0.56.56 换锚（`DECISIONS` D66）：界面的单一事实来源是 Go 侧那份（本包 `go:embed`
	// 的同一个文件），不再跨到 Python 备份里的 `src/deployfix/web/static/index.html`。
	// 路径直接取 `webstatic.SourceRelativePath` —— 它由 `assembly_test.go` 钉成
	// "嵌入目录 + 首页文件名"，所以这条判据同时覆盖"换锚只改了一半"。
	// ⚠ 2026-10-07 布局变更（`DECISIONS` D72）：**Go 模块根搬进了 `src/`**，而这里的 `root`
	// 是**仓库根**（验收程序按 cwd 定位被测面）⇒ `SourceRelativePath`（模块相对）要额外拼
	// `src`。老布局仍留一个候选，免得在 `src/` 里跑时反而红。
	var source []byte
	var sourceErr error
	sourceUsed := ""
	for _, candidate := range []string{
		filepath.Join(root, "src", filepath.FromSlash(webstatic.SourceRelativePath)),
		filepath.Join(root, filepath.FromSlash(webstatic.SourceRelativePath)),
	} {
		source, sourceErr = os.ReadFile(candidate)
		if sourceErr == nil {
			sourceUsed = candidate
			break
		}
	}
	check("④.9 `GET /` 的字节与**界面源**逐字节相同（embed 副本 == 产品界面源）",
		sourceErr == nil && bytes.Equal(body, source),
		fmt.Sprintf("源 %s err=%v 源 %d 字节 / 回包 %d 字节",
			sourceUsed, sourceErr, len(source), len(body)))

	status, headers, body = request(client, base, token, "HEAD", "/")
	check("④.10 真请求 `HEAD /` == 405 + Allow: GET + 空体 + Content-Length 31（HEAD 不是 GET）",
		status == 405 && headers.Get("Allow") == "GET" &&
			len(body) == 0 && headers.Get("Content-Length") == "31",
		fmt.Sprintf("status=%d allow=%q bytes=%d cl=%q",
			status, headers.Get("Allow"), len(body), headers.Get("Content-Length")))

	status, headers, body = request(client, base, token, "POST", "/")
	check("④.11 真请求 `POST /` == 405 + `{\"detail\":\"Method Not Allowed\"}`",
		status == 405 && headers.Get("Allow") == "GET" &&
			string(body) == webstatic.MethodNotAllowedBody,
		fmt.Sprintf("status=%d body=%q", status, string(body)))

	status, _, body = request(client, base, token, "GET", "/nope")
	check("④.12 真请求 `GET /nope` == 404 + `{\"detail\":\"Not Found\"}`（形状归 httpapi）",
		status == 404 && string(body) == `{"detail":"Not Found"}`,
		fmt.Sprintf("status=%d body=%q", status, string(body)))

	status, _, body = request(client, base, token, "GET", "/static/index.html")
	check("④.13 真请求 `GET /static/index.html` == 404（没有 mount；文件真在包里也一样）",
		status == 404, fmt.Sprintf("status=%d body=%q", status, shorten(string(body), 80)))

	// ④.14/④.15 **裸 TCP 请求行**的路径遍历（绕开客户端规范化）——响应里绝不许出现首页字节。
	for index, rawPath := range []string{
		"/../src/deployfix/web/static/index.html",
		"/..%2f..%2findex.html",
	} {
		raw, err := rawRequest(host, port, rawPath)
		check(fmt.Sprintf("④.%d 裸 TCP %s 不吐首页字节（路径遍历被放行 = 白屏级的洞）",
			14+index, rawPath),
			err == nil && !strings.Contains(raw, "<!DOCTYPE html>") &&
				!strings.Contains(raw, webstatic.IndexSHA256) &&
				!strings.HasPrefix(raw, "HTTP/1.1 200"),
			fmt.Sprintf("err=%v 响应=%s", err, shorten(firstLines(raw, 1), 120)))
	}

	code, output = runChild(exe, []string{"engine", "status"}, env, root,
		filepath.Join(tmp, "engine-status.log"), 30*time.Second)
	check("④.16 engine status 报「运行中」且 pid 与 engine.json 一致",
		code == 0 && strings.Contains(output, "运行中") &&
			strings.Contains(output, strconv.Itoa(enginePID(info))),
		fmt.Sprintf("rc=%d 输出=%s", code, firstLines(output, 3)))
}

// stopLiveEngine 收尾：走真命令 `engine stop`，再兜底按 pid 杀并确认端口不再响应。
func stopLiveEngine(exe, root, home, host string, port int, env []string) {
	log := filepath.Join(home, "..", "engine-stop.log")
	_, _ = runChild(exe, []string{"engine", "stop"}, env, root, log, 60*time.Second)
	if portListening(host, port) {
		if info, err := readEngineInfo(home); err == nil {
			_ = killPID(enginePID(info))
		}
	}
	if portListening(host, port) {
		fmt.Printf("WARN  引擎端口 %s:%d 在 stop 之后仍在监听（请手工检查）\n", host, port)
	}
}

// acceptExe 定位本轮交叉编译出来的引擎 CLI（`ACCEPT38_EXE` 优先）。
func acceptExe(root string) string {
	if value := strings.TrimSpace(os.Getenv("ACCEPT38_EXE")); value != "" {
		return value
	}
	candidate := filepath.Join(filepath.Dir(root), "_scratch", "build", "38-deployfix")
	if runtime.GOOS == "windows" {
		candidate += ".exe"
	}
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return ""
}

// loadObject 按**绝对/相对路径**读一份 JSON（保序对象；数字保留字面量）。
// 为什么不用 `internal/golden.Load`：见 `checkGolden` 的注释（那个根是编译期路径）。
func loadObject(path string) (*pyjson.Object, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return pyjson.DecodeObject(raw)
}

func readEngineInfo(home string) (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(home, "engine", "engine.json"))
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func engineHostPort(info map[string]any) (string, int) {
	host, _ := info["host"].(string)
	port := 0
	if value, ok := info["port"].(float64); ok {
		port = int(value)
	}
	return host, port
}

func enginePID(info map[string]any) int {
	if value, ok := info["pid"].(float64); ok {
		return int(value)
	}
	return 0
}

// localClient 本机 HTTP 客户端：**Proxy = nil**（`http_proxy` 指向未启动的 Clash，
// 走代理会得到假失败 —— 工作区 AGENTS §2 实测过）。
func localClient() *http.Client {
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
}

func request(client *http.Client, base, token, method, path string) (int, http.Header, []byte) {
	req, err := http.NewRequest(method, base+path, nil)
	if err != nil {
		return 0, http.Header{}, []byte(err.Error())
	}
	req.Header.Set("X-DeployFix-Token", strings.TrimSpace(token))
	response, err := client.Do(req)
	if err != nil {
		return 0, http.Header{}, []byte(err.Error())
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<22))
	return response.StatusCode, response.Header, body
}

// rawRequest 说**裸 HTTP/1.1**（不经任何客户端的 URL 规范化）——
// `/..%2f..%2findex.html` 这种目标只有这样才能原样送到服务端。
func rawRequest(host string, port int, rawPath string) (string, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 5*time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	request := "GET " + rawPath + " HTTP/1.1\r\nHost: " +
		net.JoinHostPort(host, strconv.Itoa(port)) + "\r\nConnection: close\r\n\r\n"
	if _, err := conn.Write([]byte(request)); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(conn, 1<<20))
	return string(data), err
}

// ── ⑤ 掩码 / 诚实登记 ───────────────────────────────────────────────────────

func checkMasking(root, goldenDir string) {
	fmt.Println("\n== ⑤ 掩码 / 诚实登记 ==")

	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	leaked := []string{}
	for _, needle := range maskList {
		if len(needle) >= 4 && strings.Contains(text, needle) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(needle))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home / 用户名 / 主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))

	// ⑤.2 这一域只记状态码与字节数 ⇒ 金标里**不该出现任何绝对路径**
	// （出现了就是"把内部布局漏进契约"，也是敏感值的前兆）。
	absolute := []string{}
	for _, needle := range []string{"/home/", "/Users/", "/mnt/", "/root/", `C:\`, `\\`, "/tmp/"} {
		if strings.Contains(text, needle) {
			absolute = append(absolute, needle)
		}
	}
	check("⑤.2 已提交金标里没有任何绝对路径", len(absolute) == 0,
		strings.Join(absolute, "、"))

	// ⑤.3 金标里出现的**相对**路径只有那两处落点常量（多一处就是有意外的路径进了契约）。
	// v0.56.56 换锚（`DECISIONS` D66）之后判据换成三条：
	//   ① **Python 备份那份的路径一次都不许再出现**（这是"换锚真的做完了"的判据）；
	//   ② `SOURCE_RELATIVE_PATH`（= Go 侧界面源）恰好一次；
	//   ③ `EMBED_RELATIVE_DIR` 恰好一次 —— **带引号**匹配，否则会被 ② 里的子串算成两次。
	// 路径本身从常量取（不再抄字面量）：抄一份就多一个漂移入口。
	oldSource := "src/deployfix/web/static/index.html"
	source := `"` + webstatic.SourceRelativePath + `"`
	embed := `"` + webstatic.EmbeddedRelDir + `"`
	check("⑤.3 金标里的相对路径只有那两处落点常量（各一次，且没有 Python 备份那份）",
		strings.Count(text, oldSource) == 0 &&
			strings.Count(text, source) == 1 && strings.Count(text, embed) == 1,
		fmt.Sprintf("旧源=%d source=%d embed=%d（source=%s）",
			strings.Count(text, oldSource), strings.Count(text, source),
			strings.Count(text, embed), webstatic.SourceRelativePath))

	// ⑤.4 未迁移表里**没有** engine 那四条，且 `engine serve` 在已实现清单里。
	notMigrated := cli.NotMigratedCommands()
	left := []string{}
	for _, path := range notMigrated {
		if strings.HasPrefix(path, "engine") {
			left = append(left, path)
		}
	}
	implemented := false
	for _, path := range cli.ImplementedCommands() {
		if path == "engine serve" {
			implemented = true
		}
	}
	check("⑤.4 未迁移表里没有 engine 那四条，且 engine serve 在已实现清单里（销账可断言）",
		len(left) == 0 && implemented, strings.Join(left, "、"))
}

// killPID 兜底杀（`engine stop` 失败时用；**只杀 engine.json 里那个 pid**）。
func killPID(pid int) error {
	if pid <= 0 {
		return errors.New("pid 非法")
	}
	if runtime.GOOS == "windows" {
		// 兜底杀只认 `taskkill`（`os.FindProcess(pid).Kill()` 对"不是本进程直接起的"目标
		// 在 Windows 上不可靠）；输出不看、只看退出码。
		//proc-allow-exec: 真机验收的兜底杀（`taskkill`，只认它）
		return exec.Command("taskkill", "/F", "/PID", strconv.Itoa(pid)).Run()
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Kill()
}
