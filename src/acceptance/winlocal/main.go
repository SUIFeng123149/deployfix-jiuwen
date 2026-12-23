// Command winlocal 是 **P1 出口的真机验收**：`internal/deployed` 本地形态的启停三场景。
//
// 为什么单独放 `acceptance/`（而不是写成 `internal/deployed` 的测试）：
//   - 金标测试靠 `runtime.Caller` 定位 `testdata/`（交叉编译到 Windows 后那条源码路径不存在），
//     而这些场景**必须在真机上跑**（真进程、真端口、真 `tasklist`/CIM/`taskkill`）；
//   - 三个场景要的判据在 Linux 金标里已经冻死了，真机这一步验的是**装配**：
//     平台原语有没有接错、`procs.json` 有没有真的写进进程、`Status`/`Start` 在真实系统上怎么报。
//
// 用法（`_scratch/accept_deployed_local.ps1` 会先交叉编译再跑到沙箱进程树之外）：
//
//	winlocal.exe                 跑全部场景，逐条打印 PASS/FAIL，全通过退出码 0
//	winlocal.exe --svc <port>    服务模式：监听 127.0.0.1:<port> 直到被杀（被 Start() 拉起）
//
// **平台**：本程序只在 **Windows（原生）** 上有意义 —— 被测对象是 `tasklist` / CIM 进程创建时间 /
// `taskkill` / "端口占用者是不是本项目"这些**Windows 原语**；非 Windows 上它们退化成桩，
// 判据必然红（实测：5 条红），而且会拉起一个永远收不掉的 `--svc` 监听进程。
// 所以非 Windows 平台**响亮 SKIP**（打印原因 + `ACCEPT_RESULT=SKIP` + 退出码 0）：
// 既不是通过、也不是失败 —— 见 `_scratch/run_all_acceptance.sh` 的 `SKIP` 判读。
// 判定用 `runtime.GOOS`（**不是** `winhost.IsWindows()`：后者在 WSL 的 interop 下也是 true）。
//
// 三场景（对应 handoff / docs §11.5 的出口判据）：
//  1. 起 A → B 报冲突：A 真的被起来并占住端口；B（登记了同一个端口）**必须报 conflict**，
//     且点「启动」被拦下并给出三条出路（绝不能去动 A 的进程）；
//  2. 已跑不重复起：再点一次 A 的「启动」→ `already_running`，**不许起出第二份**；
//  3. 手工占用不误报：端口被**没登记**的进程占着、而另一个登记项目也声明了它 → `conflict`
//     （不是 running），点「启动」也被拦下（"认不出是不是本项目"）。
//
// 附带第 4 条（顺手把"目录删不掉的正解"也验了）：停掉 A 之后状态必须回到 `stopped`。
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/winhost"
)

const svcFlag = "--svc"

var failures int

// spawned 记录**本程序自己拉起的**服务进程 pid（`env.Start` 起的 + 场景 3 手工起的）。
//
// 为什么要单独记：`Stop` 依赖**登记表**（装配坏掉时它看不到任何登记进程 —— 缺口版反证里
// 就是这样把服务进程留在机器上的），而"验收留下监听进程"会污染闸门状态、还会让下一次
// 交叉编译因为 exe 被占用而失败。所以**任何返回路径**（含提前 `return 1`、panic）都要按 pid 兜底杀。
var spawned []int

func trackPID(pid int) {
	if pid > 0 {
		spawned = append(spawned, pid)
	}
}

// killSpawned 兜底收尾（幂等）：`defer` 在 run() 的**每一条**返回路径上都跑。
func killSpawned() {
	for _, pid := range spawned {
		killQuietly(pid)
	}
	spawned = nil
}

func main() {
	if port := servicePort(); port > 0 {
		runService(port)
		return
	}
	if runtime.GOOS != "windows" {
		// 响亮 SKIP（不是静默 PASS、也不是红）：
		//   ① 被测对象是 Windows 原语（tasklist / CIM 创建时间 / taskkill / 端口占用者识别），
		//      非 Windows 上全是桩 ⇒ 五条判据（1.4/1.6/2.1/2.2/4.2）**必然红**，红的是"平台错"不是缺陷；
		//   ② 桩还会让场景提前中止在"认不出是不是本项目"，清理逻辑走不到 ⇒ 实测在机器上留下两个
		//      `winlocal --svc <port>` 监听进程。
		// 与其让"扫全"的人靠经验记住它，不如让程序自己说清楚 —— 平台专属程序要自己声明平台。
		//
		// ⚠ **判据用 `runtime.GOOS`，不是 `winhost.IsWindows()`**：后者是
		// `NativeWindows || InteropOnly` —— **WSL 里也是 true**（能调 Windows exe），
		// 而本程序真正依赖的是 `procs.System()` 的**进程身份原语**，在 WSL 下走的是 POSIX 分支
		// （实测：`PidAlive(自己)=false`、`Command(自己)=""`、`Created=取不到`）⇒ 判据必然红。
		// 这条实测踩过一次：第一版用了 `winhost.IsWindows()`，于是在 WSL 里**没有跳过**、照旧红 + 照旧漏进程。
		fmt.Println("== internal/deployed 本地启停 · 真机三场景 ==")
		fmt.Printf("  平台      : %s/%s\n", runtime.GOOS, runtime.GOARCH)
		fmt.Println("SKIP  本程序只在 **Windows（原生）** 上有意义：被测对象是 tasklist / CIM 进程创建时间 /")
		fmt.Println("      taskkill / 「端口占用者是不是本项目」这些 Windows 原语；非 Windows 上它们是桩，")
		fmt.Println("      判据必然红、还会留下收不掉的 --svc 监听进程。")
		fmt.Println("      （WSL 的 interop 不算：`procs` 的进程身份原语在 WSL 下走 POSIX 分支。）")
		fmt.Println("      Windows 原生跑法见程序头注释（交叉编译后在真机上跑）。")
		fmt.Println("ACCEPT_RESULT=SKIP")
		return
	}
	os.Exit(run())
}

// servicePort 解析 `--svc <port>`（服务模式）。
func servicePort() int {
	for index, arg := range os.Args {
		if arg == svcFlag && index+1 < len(os.Args) {
			port, err := strconv.Atoi(os.Args[index+1])
			if err == nil {
				return port
			}
		}
	}
	return 0
}

// runService 监听 127.0.0.1:port 直到被杀 —— 这就是"本项目的服务"（真监听，`PortOpen` 探得到）。
func runService(port int) {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		fmt.Fprintf(os.Stderr, "服务模式起不来（端口 %d）：%v\n", port, err)
		os.Exit(3)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	<-ctx.Done()
}

func run() int {
	// **兜底收尾放在最前面**：后面每一条 `return 1`（建目录失败 / 取自身路径失败 / 找不到空闲端口 /
	// 写 deployed.json 失败 …）都不该把已经拉起的服务留给机器。
	defer killSpawned()
	home, err := os.MkdirTemp("", "df-accept-")
	if err != nil {
		fmt.Println("FAIL  建临时数据目录失败:", err)
		return 1
	}
	defer os.RemoveAll(home)
	self, err := os.Executable()
	if err != nil {
		fmt.Println("FAIL  取自身路径失败:", err)
		return 1
	}

	portA, err := freePort()
	if err != nil {
		fmt.Println("FAIL  找不到空闲端口:", err)
		return 1
	}
	portC, err := freePort()
	if err != nil {
		fmt.Println("FAIL  找不到空闲端口:", err)
		return 1
	}

	env := deployed.SystemEnv(home)
	env.Home = home
	env.AppDir = home

	fmt.Println("== internal/deployed 本地启停 · 真机三场景 ==")
	fmt.Printf("  平台      : %s/%s\n", hostOS(), hostArch())
	fmt.Printf("  本程序    : %s\n", self)
	fmt.Printf("  数据目录  : %s\n", home)
	fmt.Printf("  端口      : A/B 用 %d，C/D 用 %d\n", portA, portC)
	fmt.Printf("  平台原语  : %s\n", primitiveProbe(home))
	warnCreationLock(os.Getpid())
	fmt.Println()

	rootA := filepath.Join(home, "projA")
	rootB := filepath.Join(home, "projB")
	rootC := filepath.Join(home, "projC")
	rootD := filepath.Join(home, "projD")
	itemA := localItem(self, "A", rootA, portA)
	itemB := localItem(self, "B", rootB, portA) // 故意与 A 撞端口
	itemC := localItem(self, "C", rootC, portC)
	itemD := localItem(self, "D", rootD, portC) // 与 C 登记重叠（给场景 3 用）
	if err := registry.Deployed.Save(home, []*registry.Item{itemA, itemB, itemC, itemD},
		"2026-09-20T00:00:00Z"); err != nil {
		fmt.Println("FAIL  写 deployed.json 失败:", err)
		return 1
	}

	// ── 场景 1：起 A → B 报冲突 ────────────────────────────────────────────────
	fmt.Println("-- 场景 1：起 A → B 报冲突 --")
	resA := env.Start(itemA)
	check("1.1 起项目 A 成功", truthy(resA["ok"]), evidence(resA, "message"))
	startedPID := intOf(resA["pid"])
	trackPID(startedPID)

	up := waitPort(portA, 15*time.Second)
	check("1.2 A 的端口真的被占住（真监听）", up,
		fmt.Sprintf("127.0.0.1:%d %s", portA, map[bool]string{true: "可连", false: "连不上"}[up]))

	stateB := env.Status(itemB, nil, nil)
	check("1.3 B 的状态是 conflict（不是「运行中」）", str(stateB["state"]) == "conflict",
		fmt.Sprintf("state=%v detail=%v", stateB["state"], stateB["detail"]))
	check("1.4 B 的说明里点明「本项目没在跑」", strings.Contains(str(stateB["detail"]), "本项目没在跑"),
		truncate(str(stateB["detail"]), 120))

	resB := env.Start(itemB)
	blocked := !truthy(resB["ok"]) && str(resB["blocked"]) == "port_conflict"
	check("1.5 启动 B 被拦下（blocked=port_conflict）", blocked,
		fmt.Sprintf("ok=%v blocked=%v", resB["ok"], resB["blocked"]))
	message := str(resB["message"])
	check("1.6 拦下时给出三条出路且不去动 A 的进程",
		strings.Contains(message, "换端口") && strings.Contains(message, "不会"),
		truncate(message, 200))

	// ── 场景 2：已跑不重复起 ──────────────────────────────────────────────────
	fmt.Println("\n-- 场景 2：已跑不重复起 --")
	again := env.Start(itemA)
	check("2.1 再点 A 的启动 → already_running", truthy(again["ok"]) && truthy(again["already_running"]),
		truncate(str(again["message"]), 160))
	rowsA := procs.ForRoot(home, rootA, env.ProcDeps, false)
	check("2.2 A 名下只有一条登记进程（没起出第二份）", len(rowsA) == 1,
		fmt.Sprintf("procs.json 里 A 的记录数 = %d", len(rowsA)))

	// ── 场景 3：手工占用不误报 ────────────────────────────────────────────────
	fmt.Println("\n-- 场景 3：手工占用不误报 --")
	var manualPID int
	manual, err := proc.Start([]string{self, svcFlag, strconv.Itoa(portC)}, proc.Options{}, io.Discard)
	if err != nil {
		check("3.0 手工起一个「没登记」的服务", false, err.Error())
	} else {
		manualPID = manual.PID()
		trackPID(manualPID)
		check("3.0 手工起一个「没登记」的服务", waitPort(portC, 15*time.Second),
			fmt.Sprintf("pid=%d（**不写 procs.json**，模拟手工起的 / 重启后登记表空掉）", manual.PID()))
		stateD := env.Status(itemD, nil, nil)
		check("3.1 D 的状态是 conflict（不是 running）", str(stateD["state"]) == "conflict",
			fmt.Sprintf("state=%v detail=%v", stateD["state"], stateD["detail"]))
		check("3.2 说明里如实说「认不出是不是本项目」",
			strings.Contains(str(stateD["detail"]), "认不出"), truncate(str(stateD["detail"]), 120))
		resD := env.Start(itemD)
		check("3.3 启动 D 同样被拦下（不硬起半死的服务）",
			!truthy(resD["ok"]) && str(resD["blocked"]) == "port_conflict",
			truncate(str(resD["message"]), 200))
	}

	// ── 场景 4（附）：停掉之后真的回到 stopped ────────────────────────────────
	fmt.Println("\n-- 场景 4（附）：停掉 A 之后回到 stopped --")
	stopped := env.Stop(itemA)
	check("4.1 停止 A 报成功", truthy(stopped["ok"]), truncate(str(stopped["message"]), 160))
	time.Sleep(700 * time.Millisecond) // 等端口真的释放
	stateA := env.Status(itemA, nil, nil)
	check("4.2 A 的状态回到 stopped", str(stateA["state"]) == "stopped",
		fmt.Sprintf("state=%v detail=%v", stateA["state"], stateA["detail"]))

	// 收尾：不留残留进程。
	//
	// **按 pid 兜底**（而不是只靠 `Stop`）：装配坏掉时 `Stop` 看不到任何登记进程
	// （这正是缺口版反证里发生的事：验收变红的同时把服务进程留在了机器上）——
	// 验收脚本自己必须能收干净，否则下次交叉编译会因为 exe 被占用而失败。
	killQuietly(manualPID)
	killQuietly(startedPID)
	for _, item := range []*registry.Item{itemA, itemB, itemC, itemD} {
		env.Stop(item)
	}

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// ── 断言与工具 ───────────────────────────────────────────────────────────────

func check(name string, ok bool, evidence string) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, evidence)
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, evidence)
}

func evidence(result map[string]any, key string) string {
	return truncate(str(result[key]), 160)
}

func localItem(self, name, root string, port int) *registry.Item {
	_ = os.MkdirAll(root, 0o777)
	argv := []any{self, svcFlag, strconv.Itoa(port)}
	item := registry.NewItem(registry.Deployed)
	item.Set("id", name)
	item.Set("name", name)
	item.Set("form", "local")
	item.Set("root", root)
	item.Set("port", port)
	item.Set("ports", []any{port})
	item.Set("start_cmd", append([]any{}, argv...))
	item.Set("start_cmds", []any{argv})
	return item
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func waitPort(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}

// killQuietly 杀一个**自己拉起的**服务进程。
//
// Windows：走 `winhost`（`taskkill` + PID 复用防护）。
// 其它平台：退化成 `os.FindProcess(pid).Kill()` 的兜底 —— 正常路径上走不到（本程序在
// 非 Windows 平台**响亮 SKIP**，见 `main`），留它是为了"平台判定被绕过 / 环境报错成 Windows"
// 时不至于把监听进程留在机器上（实测：这正是一开始漏两个 `--svc` 进程的那条路）。
func killQuietly(pid int) {
	if pid <= 0 {
		return
	}
	if winhost.IsWindows(winhost.System()) {
		winhost.KillPID(winhost.System(), pid, true, true)
		return
	}
	if process, err := os.FindProcess(pid); err == nil {
		_ = process.Kill()
	}
}

// primitiveProbe 打印"平台原语到底通不通"——装配错的时候一眼能看出来（本轮就靠它定位
// `deployed.System` 没接 `procs.System()` 的缺口）。
func primitiveProbe(home string) string {
	env := deployed.SystemEnv(home)
	self, _ := os.Executable()
	system := procs.System()
	parts := []string{
		fmt.Sprintf("本进程 pid=%d", os.Getpid()),
		fmt.Sprintf("PidAlive(自己)=%v", system.Alive(os.Getpid())),
		fmt.Sprintf("Command(自己)=%q", procs.FirstToken(system.Command(os.Getpid()))),
		fmt.Sprintf("Listeners=%d 条", len(deployed.ListenRows(env.Deps))),
	}
	if created, ok := system.Created(os.Getpid()); ok {
		parts = append(parts, fmt.Sprintf("Created(自己)=%.0f", created))
	} else {
		parts = append(parts, fmt.Sprintf("Created(自己)=取不到（CIM 原文 %q）", rawCreationDate(os.Getpid())))
	}
	parts = append(parts, fmt.Sprintf("exe=%s", filepath.Base(self)))
	return strings.Join(parts, "；")
}

// warnCreationLock 如实报告"pid 复用第二把锁"在**真机**上通不通。
//
// 这条检查是 v0.56.54 的来源：真机验收发现中文 Windows 上
// `(Get-CimInstance …).CreationDate` 经 PowerShell 默认格式化后是 `2026年9月19日 10:36:09`
// （本地化串），而两侧解析器只认 `2026/9/15 22:11:19` / DMTF 两种形式 → 返回"取不到"，
// 于是 `procs.Verdict` 的**第一把锁（创建时间）永不触发**，只剩第二把锁（命令行首 token）。
//
// v0.56.54 已修（命令改成文化无关的 `…ToUnixTimeSeconds()`，两侧一起改并重新冻金标）——
// 所以现在**期望看到 `OK`**；一旦又变成 `WARN`，说明命令形态或解析器被改回去了。
func warnCreationLock(pid int) {
	system := procs.System()
	if _, ok := system.Created(pid); ok {
		fmt.Println("OK    pid 复用第二把锁（进程创建时间）在真机上可用")
		return
	}
	if !winhost.IsWindows(winhost.System()) {
		fmt.Println("SKIP  pid 复用第二把锁：本平台不是 Windows（POSIX 分支读 /proc/<pid>/stat）")
		return
	}
	fmt.Printf("WARN  pid 复用第二把锁（进程创建时间）在真机上**取不到** —— 只剩第一把锁（命令行首 token）。\n")
	fmt.Printf("      CIM 原文：%q（本地化，两侧解析器都不认）\n", rawCreationDate(pid))
	fmt.Printf("      这是 v0.56.54 修过的缺口，又回来了？见 docs/go-architecture.md §10.4 第 35 条。\n")
}

// rawCreationDate 把 `process_created` 用的那条命令的原样输出抓出来（诊断用）。
func rawCreationDate(pid int) string {
	wh := winhost.System()
	if !winhost.IsWindows(wh) {
		return "(非 Windows：读 /proc/<pid>/stat)"
	}
	code, output := winhost.RunWindows(wh, []string{"powershell", "-NoProfile", "-NonInteractive",
		"-Command",
		fmt.Sprintf("(Get-CimInstance Win32_Process -Filter 'ProcessId=%d').CreationDate", pid)},
		20*time.Second)
	if code != 0 {
		return fmt.Sprintf("(命令退出码 %d)", code)
	}
	return strings.TrimSpace(output)
}

func truthy(value any) bool {
	switch x := value.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	}
	return true
}

func str(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}

func intOf(value any) int {
	switch x := value.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		number, _ := strconv.Atoi(x)
		return number
	}
	return 0
}

func truncate(text string, limit int) string {
	runes := []rune(strings.ReplaceAll(text, "\n", "⏎"))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

func hostOS() string   { return runtime.GOOS }
func hostArch() string { return runtime.GOARCH }
