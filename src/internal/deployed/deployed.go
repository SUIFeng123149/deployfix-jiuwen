// Package deployed 是**已部署项目的登记 + 端口归属与冲突**（行为等价迁移自 src/deployfix/deployed.py
// 的登记/状态/冲突/占用者部分）。这一层承载 v0.56.52 与 v0.56.53 两个**用户报的**真机问题：
//
//   - **v0.56.52**「两个项目端口重合的冲突要在我的项目页面明显发现」→ `DeclaredConflicts`：
//     纯比较登记表（不跑 netstat、零子进程），把"谁跟谁会撞"摆在明面上；
//   - **v0.56.53**「起了 test，test2 也显示运行中」→ `PortAttribution`：端口现在归 **mine /
//     others / unknown** 谁 —— 只看 `procs.json` 里"还活着的登记进程"（一次遍历 + 2 秒缓存），
//     **列表页不跑 netstat、不查命令行**（那条路要几百毫秒到十几秒）。
//
// 另有一条硬纪律（v0.56.47 真机现场：模型直接 `taskkill` 掉了**另一个已登记项目**的服务）：
// "谁占着端口"必须查清**是不是妙手自己的项目**（`PortOwners` 三层判据 + 父链上溯），
// 是的话**不许静默 kill**，要交给用户选（停 / 换 / 取消）。
//
// 平台与探测全部经 `Deps` 注入 —— 于是这一层的全部判据都能被金标逐条驱动（真机行为在 P1 出口验收）。
package deployed

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/winhost"
)

// Listener 是监听表的一行。
type Listener struct {
	Proto string `json:"proto"`
	Local string `json:"local"`
	Port  int    `json:"port"`
	PID   int    `json:"pid"`
}

// TrackedInfo 是"妙手登记且还活着的进程"的映射。
type TrackedInfo struct {
	Ports map[string][]int
	PIDs  map[int]string
}

// Deps 是平台与探测的注入点（生产用 System()）。
type Deps struct {
	// Home 数据目录（`procs.json` / `deployed.json` 所在）。
	Home string
	// Win Windows 平台原语（`netstat`/CIM 那些）。
	Win winhost.Deps
	// ProcDeps 进程原语（活着/命令行/创建时间/杀）。
	ProcDeps procs.Deps
	// Listeners 本机监听表；nil → 真实现（Windows 走 netstat、POSIX 走 `ss -ltnpH`）。
	Listeners func() []Listener
	// Parents `{pid: ppid}`；**判据/金标注入用**。生产装配（`System()`）**不接它**（恒为 nil），
	// 需要父表的路径走 `Deps.parentsOf()`（见那里的注释：v0.56.99 真机抓到的接线缺口）。
	Parents map[int]int
	// Cmdline 某个 pid 的命令行；nil → 平台实现。
	Cmdline func(pid int) string
	// PortOpen 端口有没有人应（默认真连一次）；金标里注入确定性结果。
	PortOpen func(port int) bool
	// Norm 路径归一（默认与 `procs.Norm` 一致）。
	Norm func(path string) string
	// MiddlewareScan 问 Docker"这个部署有哪些容器"（v0.56.83，见 `middleware_scan.go`）。
	//
	// ⚠ **空缝 = 一步都不多做**（老行为逐字节不变）：手搓的 `Env{}`（单测、金标）不接它，
	// 于是那些用例跑起来连一次 `docker` 都不会调 —— 判据不会因为"跑判据的机器上有没有
	// Docker"而漂移。生产装配在 `System()` 里接真实现。
	MiddlewareScan func(root, name, project string) ([]MiddlewareContainer, error)
	// CommandCwds 某个会话里"每条命令真跑过的 cwd"（键 = argv 用 `\x00` 拼起来，v0.56.83）。
	//
	// 为什么需要它：`deployed.json` 的 `start_cwd` 只有**一格**（`registry.DeployedFields`
	// 冻结 22 格，不许加），而多组件项目每条启动命令的 cwd 各不相同 —— 现场那条
	// `cmd /c pnpm dev` 记在 `D:\yudao`，真跑过的却是 `D:\yudao\yudao-ui\yudao-ui-admin-vue3`
	// ⇒ 重放时 `ERR_PNPM_NO_IMPORTER_MANIFEST_FOUND`（`deploy-logs/yudao-1790947725-*.log`）。
	// **空缝 = 不重定位**（老行为逐字节不变）。
	CommandCwds func(sessionID string) map[string]string
}

// System 生产用 Deps。
//
// `ProcDeps` 必须显式接上 `procs.System()` —— 零值 `procs.Deps{}` 会让**每个**登记进程都被
// 判成"已退出"（`Verdict` 把 nil `Alive` 当 gone），于是启停/端口归属在生产装配下全错，
// 而金标（原语全部注入）一点都看不出来。这是本包真机验收抓到的第一个缺口。
func System(home string) Deps {
	deps := Deps{Home: home, Win: winhost.System(), ProcDeps: procs.System()}
	deps.Listeners = func() []Listener { return ListenRows(deps) }
	deps.Cmdline = func(pid int) string { return ProcessCmdline(pid) }
	deps.PortOpen = PortOpen
	// v0.56.83：中间件发现（`docker ps -a` + `docker inspect`）与会话命令 cwd，都只在
	// **生产装配**这一处接上 —— 于是"手搓 Env"的判据一条 docker 都不调（见 `Deps` 的注释）。
	deps.MiddlewareScan = func(root, name, project string) ([]MiddlewareContainer, error) {
		return ScanMiddlewareContainers(defaultRunner, root, name, project)
	}
	deps.CommandCwds = func(sessionID string) map[string]string {
		return ReadSessionCommandCwds(home, sessionID)
	}
	return deps
}

func (d Deps) win() winhost.Deps {
	if d.Win.Which == nil && d.Win.RunText == nil && d.Win.ReadFile == nil {
		return winhost.System()
	}
	return d.Win
}

func (d Deps) norm(path string) string {
	if d.Norm != nil {
		return d.Norm(path)
	}
	return procs.Norm(d.ProcDeps, path)
}

// parentsOf 解析「谁是谁的爹」：**显式注入优先**（判据/金标喂假件），否则读本机一次
// （`procs.ParentMapInt` → CIM / `ps`）。
//
// 为什么必须有这一格（**v0.56.99 的 Windows 真机验收抓到**）：`Deps.Parents` 的注释一直写着
// "nil → `procs.ParentMapInt`（CIM 查询）"，但**生产装配 `System()` 从来没接它** ⇒ 一直是 nil；
// 而 ⑧ 的 `ownTree`（认子孙）与 ⑨ 的 `listeningDescendants`（把真正在监听的后代登记下来）
// 都拿它当门 ⇒ **这两条修法在生产上一句都不跑**，`procs.json` 里永远只有壳进程那一行
// （真机实测：监听 80 的是 `node.exe` pid 35488，登记的是 `cmd.exe` pid 3992）。
// 单测全绿，因为它们自己注入了父表 —— 与 `go-lessons` 第 218 条同族（判据自己喂假件 ⇒ 证明不了接线）。
//
// 代价纪律：本函数每调一次 = **一次进程清单查询**，所以只在"已经付过探测成本"的地方调
// （起服务那一路已经拍了监听表快照），**显示路径（列表/详情）不许调它**。
func (d Deps) parentsOf() map[int]int {
	if len(d.Parents) > 0 {
		return d.Parents
	}
	return procs.ParentMapInt(d.ProcDeps)
}

// ── 监听表 ───────────────────────────────────────────────────────────────────

var ssPIDRe = regexp.MustCompile(`pid=(\d+)`)

// ParseSSListeners 解析 `ss -ltnpH`（POSIX 的监听表；拿不到 pid 的行也保留，pid=0）。
//
// 真样本：`LISTEN 0 4096 127.0.0.1:631 0.0.0.0:* users:(("cupsd",pid=1234,fd=7))`
func ParseSSListeners(text string) []Listener {
	rows := []Listener{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		local := fields[3]
		index := strings.LastIndex(local, ":")
		if index < 0 {
			continue
		}
		tail := strings.Trim(strings.TrimSpace(local[index+1:]), "[]")
		if _, err := strconv.Atoi(tail); err != nil {
			continue
		}
		port, _ := strconv.Atoi(tail)
		pid := 0
		if match := ssPIDRe.FindStringSubmatch(line); match != nil {
			pid, _ = strconv.Atoi(match[1])
		}
		rows = append(rows, Listener{Proto: "tcp", Local: local, Port: port, PID: pid})
	}
	return rows
}

// runCmd 跑一个命令（`ss` 之类）；`SetRunner` 可覆盖（金标/单测注入）。
var runCmd = func(args []string, timeout time.Duration) (int, string) {
	res, err := proc.RunText(args, proc.Options{Timeout: timeout})
	if res == nil {
		return -1, ""
	}
	if err != nil && res.ReturnCode == 0 {
		return -1, ""
	}
	return res.ReturnCode, res.Stdout + res.Stderr
}

// SetRunner 注入"跑命令"的实现（默认 `internal/proc`）。
func SetRunner(runner func(args []string, timeout time.Duration) (int, string)) {
	runCmd = runner
}

// ListenRows 本机监听表（Windows 走 `netstat -ano` 的 LISTENING 行，POSIX 走 `ss -ltnpH`）。
func ListenRows(deps Deps) []Listener {
	if rows := winhost.ListenersWithPID(deps.win(), 30*time.Second); len(rows) > 0 {
		out := make([]Listener, 0, len(rows))
		for _, row := range rows {
			out = append(out, Listener{Proto: row.Proto, Local: row.Local, Port: row.Port, PID: row.PID})
		}
		return out
	}
	code, output := runCmd([]string{"ss", "-ltnpH"}, 15*time.Second)
	if code != 0 {
		return []Listener{}
	}
	return ParseSSListeners(output)
}

// ── 快照与缓存（对应 Python 的两个模块级缓存）────────────────────────────────

const listenTTL = 2 * time.Second

var (
	listenMu     sync.Mutex
	listenCached []Listener
	listenAt     time.Time
	trackedMu    sync.Mutex
	trackedCache *TrackedInfo
	trackedAt    time.Time
)

// ListenersSnapshot 本机监听表快照（一次探测，`ttl` 内复用；失败 → 空，绝不抛）。
func ListenersSnapshot(deps Deps, ttl time.Duration) []Listener {
	if ttl <= 0 {
		ttl = listenTTL
	}
	listenMu.Lock()
	defer listenMu.Unlock()
	if len(listenCached) > 0 && time.Since(listenAt) < ttl {
		return append([]Listener{}, listenCached...)
	}
	rows := deps.Listeners
	if rows == nil {
		rows = func() []Listener { return ListenRows(deps) }
	}
	got := rows()
	listenCached, listenAt = got, time.Now()
	return append([]Listener{}, got...)
}

// InvalidateTrackedCache 丢掉"谁的端口"缓存（列表/详情每次请求重算，与 Python 一致）。
func InvalidateTrackedCache() {
	trackedMu.Lock()
	defer trackedMu.Unlock()
	trackedAt = time.Time{}
	trackedCache = nil
}

// InvalidateListenerCache 丢掉监听表快照（装上/卸掉服务后调用；金标与单测用来保证每个用例独立）。
func InvalidateListenerCache() {
	listenMu.Lock()
	defer listenMu.Unlock()
	listenCached, listenAt = nil, time.Time{}
}

// TrackedProcesses 妙手登记且**还活着**的进程：`{ports: {root: [port…]}, pids: {pid: root}}`。
//
// 判定"端口上的服务是不是**本项目的**"只需要这一份映射 —— 纯 `procs.json`（一次遍历 + 2 秒缓存），
// **不跑 netstat、不查命令行**。
func TrackedProcesses(deps Deps, ttl time.Duration, useCache bool) TrackedInfo {
	if ttl <= 0 {
		ttl = listenTTL
	}
	if useCache {
		trackedMu.Lock()
		if trackedCache != nil && time.Since(trackedAt) < ttl {
			cached := trackedCache
			trackedMu.Unlock()
			return *cached
		}
		trackedMu.Unlock()
	}
	info := TrackedInfo{Ports: map[string][]int{}, PIDs: map[int]string{}}
	allProcs, _ := registry.Procs.Load(deps.Home)
	roots := []string{}
	seenRoot := map[string]bool{}
	for _, row := range allProcs {
		root := row.Str("root")
		if root == "" {
			continue
		}
		key := deps.norm(root)
		if !seenRoot[key] {
			seenRoot[key] = true
			roots = append(roots, key)
		}
	}
	for _, root := range roots {
		for _, proc := range procs.ForRoot(deps.Home, root, deps.ProcDeps, true) {
			pid := proc.Int("pid")
			info.PIDs[pid] = root
			port := proc.Int("port")
			if port > 0 && !slices.Contains(info.Ports[root], port) {
				info.Ports[root] = append(info.Ports[root], port)
			}
		}
	}
	if useCache {
		trackedMu.Lock()
		copied := info
		trackedCache, trackedAt = &copied, time.Now()
		trackedMu.Unlock()
	}
	return info
}

// TrackedPorts `root(归一化) → 该项目名下活进程登记的端口`。
func TrackedPorts(deps Deps, ttl time.Duration) map[string][]int {
	return TrackedProcesses(deps, ttl, true).Ports
}

// ── 端口归属（v0.56.53）──────────────────────────────────────────────────────

// Attribution 是"本项目声明的端口现在归谁"的结论。
type Attribution struct {
	Mine      []int            `json:"mine"`
	Others    []map[string]any `json:"others"`
	Unknown   []int            `json:"unknown"`
	Listening map[int][]int    `json:"listening"`
	Parents   map[int]int      `json:"parents"`
}

// PortAttribution 本项目声明的端口现在**归谁**。
//
//   - `mine` = 端口上就是本项目的服务（活进程登记过这个端口，或监听 pid 属于本项目）；
//   - `others` = 端口被**别的已登记项目 / 别的进程**占着（本项目没在跑）；
//   - `unknown` = 端口有人应，但看不出是谁的（**看不到 ≠ 没占用**，两处都如实分类）。
//
// 成本纪律：不给 `Listeners` 时**一次子进程都不起**（只用 `procs.json` 的活进程端口）。
func PortAttribution(item *registry.Item, deps Deps, listeners []Listener, parents map[int]int,
	tracked *TrackedInfo) Attribution {
	info := TrackedInfo{Ports: map[string][]int{}, PIDs: map[int]string{}}
	if tracked != nil {
		info = *tracked
	} else {
		info = TrackedProcesses(deps, 0, true)
	}
	ownRoot := deps.norm(item.Str("root"))
	ownPorts := info.Ports[ownRoot]
	ownPIDs := map[int]bool{}
	for pid, root := range info.PIDs {
		if root == ownRoot {
			ownPIDs[pid] = true
		}
	}
	otherPorts := map[int]string{}
	for root, ports := range info.Ports {
		if root == ownRoot {
			continue
		}
		for _, port := range ports {
			otherPorts[port] = root
		}
	}
	listening := map[int][]int{}
	for _, row := range listeners {
		listening[row.Port] = append(listening[row.Port], row.PID)
	}
	// ownTree：本项目的进程**及其子孙**。真机现场（se10b382021 / LabSystem）里 `procs.json` 记的是
	// cmd 层（PID 29512），真正监听端口的是它的子进程 node.exe（PID 32624）—— 只认自己那一个 pid
	// 就永远认不出"实际端口是 8083"。`parents` 为 nil 时退化成"只认自己"（本地判据都是这么喂的）。
	ownTree := func(pid int) bool {
		for hops := 0; pid > 0 && hops < 32; hops++ {
			if ownPIDs[pid] {
				return true
			}
			parent, ok := parents[pid]
			if !ok || parent == pid {
				return false
			}
			pid = parent
		}
		return false
	}
	result := Attribution{Mine: []int{}, Others: []map[string]any{}, Unknown: []int{},
		Listening: listening, Parents: map[int]int{}}
	for pid, parent := range parents {
		result.Parents[pid] = parent
	}
	open := deps.PortOpen
	if open == nil {
		open = PortOpen
	}
	for _, port := range registry.KnownPorts(item) {
		if !open(port) {
			continue
		}
		if slices.Contains(ownPorts, port) {
			result.Mine = append(result.Mine, port)
			continue
		}
		pids := listening[port]
		ownedByUs := false
		for _, pid := range pids {
			if ownTree(pid) {
				ownedByUs = true
				break
			}
		}
		if ownedByUs {
			result.Mine = append(result.Mine, port)
			continue
		}
		ownerRoot := ""
		for _, pid := range pids {
			if root, ok := info.PIDs[pid]; ok {
				ownerRoot = root
				break
			}
		}
		if ownerRoot == "" {
			ownerRoot = otherPorts[port]
		}
		if ownerRoot != "" {
			pid := 0
			for _, candidate := range pids {
				if info.PIDs[candidate] == ownerRoot {
					pid = candidate
					break
				}
			}
			result.Others = append(result.Others, map[string]any{
				"port": port, "pid": pid, "root": ownerRoot,
				"project": NameForRoot(deps, ownerRoot), "registered": true,
			})
			continue
		}
		result.Unknown = append(result.Unknown, port)
	}
	// ⑧「端口冲突闸门看不见实际端口」（v0.56.99，真机 se10b382021 / LabSystem）：
	// 上面这个循环只遍历 registry.KnownPorts(item) —— 也就是**登记里声明过的**端口。
	// 于是"登记写 80、服务实际被 vite 一路退让到 8083"这种形态在闸门两侧同时失明：
	// 既不会被认成 mine（→ 一键启动判断"没在跑"，再起一个实例去抢端口），也不会被报成冲突。
	// 这里把**有证据属于本项目**的端口补进 mine：
	//   ① `procs.json` 记在本项目名下的端口（活进程的 port）；
	//   ② 监听表里 pid 就是本项目活进程的端口。
	// 注意这不是猜：两条都是登记在册的证据；③ `unknown` 的语义一个字不动（认不出仍旧 unknown），
	// 而且**别的已登记项目名下的端口一律不碰**（那种情况要交给 PortOwners 报冲突）。
	for _, port := range ownPorts {
		if port <= 0 || slices.Contains(result.Mine, port) || otherPorts[port] != "" || !open(port) {
			continue
		}
		result.Mine = append(result.Mine, port)
	}
	observed := []int{}
	for port, pids := range listening {
		if port <= 0 || slices.Contains(result.Mine, port) || otherPorts[port] != "" {
			continue
		}
		for _, pid := range pids {
			if ownTree(pid) {
				observed = append(observed, port)
				break
			}
		}
	}
	sort.Ints(observed) // map 迭代无序 ⇒ 必须排序，否则同一现场每次的 mine 顺序都不同
	result.Mine = append(result.Mine, observed...)
	return result
}

// ── 登记重叠冲突（v0.56.52，纯比较）──────────────────────────────────────────

// DeclaredConflicts 端口 → **也声明了它**的其它已登记项目（纯比较，不起子进程）。
//
// 只看本机登记（`target == ""`）：远程目标上的端口与本机不是一回事。
func DeclaredConflicts(rows []*registry.Item) map[int][]map[string]any {
	index := map[int][]map[string]any{}
	for _, row := range rows {
		if row.Str("target") != "" {
			continue
		}
		name := row.Str("name")
		if name == "" {
			name = filepath.Base(row.Str("root"))
		}
		for _, port := range registry.KnownPorts(row) {
			index[port] = append(index[port], map[string]any{
				"id": row.Str("id"), "name": name, "root": row.Str("root"),
			})
		}
	}
	out := map[int][]map[string]any{}
	for port, owners := range index {
		if len(owners) > 1 {
			out[port] = owners
		}
	}
	return out
}

// PortConflicts 这条登记的端口冲突（登记重叠 + 真实占用者），人话可直出。
//
// `listeners == nil` → 只做登记重叠比较（零子进程）；给了快照才会去问"谁在监听"。
func PortConflicts(item *registry.Item, rows []*registry.Item, deps Deps, listeners []Listener,
	parents map[int]int, tracked *TrackedInfo) []map[string]any {
	if item.Str("target") != "" {
		return []map[string]any{}
	}
	declared := DeclaredConflicts(rows)
	out := []map[string]any{}
	open := deps.PortOpen
	if open == nil {
		open = PortOpen
	}
	for _, port := range registry.KnownPorts(item) {
		others := []map[string]any{}
		for _, owner := range declared[port] {
			if owner["id"] != item.Str("id") {
				others = append(others, owner)
			}
		}
		holders := []map[string]any{}
		// 只有**真的在监听**才去查"谁占着"（`PortOwners` 要 netstat + 逐 pid 取命令行）。
		if listeners != nil && open(port) {
			for _, owner := range PortOwners(port, deps, listeners, parents) {
				root := strOf(owner["root"])
				if root != "" && deps.norm(root) == deps.norm(item.Str("root")) {
					continue // 自己占着自己的端口，不算冲突
				}
				cmdline := strOf(owner["cmdline"])
				if len(cmdline) > 160 {
					cmdline = cmdline[:160]
				}
				holders = append(holders, map[string]any{
					"pid": owner["pid"], "cmdline": cmdline,
					"project": owner["project"], "registered": owner["registered"],
				})
			}
		}
		if len(others) == 0 && len(holders) == 0 {
			continue
		}
		kind := "process"
		if len(others) > 0 && len(holders) > 0 {
			kind = "both"
		} else if len(others) > 0 {
			kind = "registry"
		}
		name := ""
		if len(others) > 0 {
			name = strOf(others[0]["name"])
		}
		var head string
		if len(others) > 0 {
			head = fmt.Sprintf("端口 %d 与已登记项目「%s」重叠：两边不能同时跑"+
				"（谁先起谁占住端口，后来那个会启动失败）", port, name)
		} else {
			first := holders[0]
			who := fmt.Sprintf("其它进程（pid=%v）", first["pid"])
			if truthy(first["registered"]) {
				who = fmt.Sprintf("项目「%v」", first["project"])
			}
			head = fmt.Sprintf("端口 %d 现在被%s占着", port, who)
		}
		out = append(out, map[string]any{"port": port, "kind": kind, "others": others,
			"holders": holders, "message": head})
	}
	return out
}

// ── 占用者与"不许静默 kill"（v0.56.47）──────────────────────────────────────

// ProcessCmdline 某个 pid 的命令行（拿不到就空串 —— 不猜）。
func ProcessCmdline(pid int) string {
	if pid == 0 {
		return ""
	}
	return winhost.ProcessCommand(winhost.System(), pid)
}

// RegisteredOwner 这个进程属于哪个**妙手已登记的项目**（查不到 → nil）。
//
// 三层判据（从强到弱）：① pid 直接命中 `procs.json`；② **顺父链上溯**（真机常见：监听端口的是
// `java -jar …` 子进程，而登记的是我们起的 `cmd /c run_backend.bat`）；③ 命令行里出现某个已登记
// 项目的工程目录。**最多上溯 6 层防环**。
func RegisteredOwner(deps Deps, pid int, cmdline string, parents map[int]int) map[string]any {
	byPID := map[int]string{}
	allProcs, _ := registry.Procs.Load(deps.Home)
	for _, proc := range allProcs {
		root := proc.Str("root")
		if root != "" {
			byPID[proc.Int("pid")] = root
		}
	}
	if root, ok := byPID[pid]; ok {
		return map[string]any{"name": NameForRoot(deps, root), "root": root}
	}
	chain := parents
	if chain == nil {
		chain = deps.Parents
	}
	if chain == nil {
		chain = procs.ParentMapInt(deps.ProcDeps)
	}
	walker := pid
	seen := map[int]bool{}
	for i := 0; i < 6; i++ {
		if seen[walker] {
			break
		}
		seen[walker] = true
		parent := chain[walker]
		if parent == 0 {
			break
		}
		if root, ok := byPID[parent]; ok {
			return map[string]any{"name": NameForRoot(deps, root), "root": root}
		}
		walker = parent
	}
	key := deps.norm(cmdline)
	if key != "" {
		rows, _ := registry.Deployed.Load(deps.Home)
		for _, row := range rows {
			root := row.Str("root")
			if root != "" && strings.Contains(key, deps.norm(root)) {
				return map[string]any{"name": row.Str("name"), "root": root}
			}
		}
	}
	return nil
}

// NameForRoot 用登记表里的名字称呼某个 root（没有就取目录名）。
func NameForRoot(deps Deps, root string) string {
	rows, _ := registry.Deployed.Load(deps.Home)
	for _, row := range rows {
		if deps.norm(row.Str("root")) == deps.norm(root) {
			if name := row.Str("name"); name != "" {
				return name
			}
			return filepath.Base(root)
		}
	}
	return filepath.Base(root)
}

// PortOwners 谁在监听这个端口：`[{pid, cmdline, registered, project, root, local}]`。
//
// `registered=true` = 占用者是**妙手已登记的项目** —— 这时**不许直接 kill**，要交给用户选
// （停旧项目 / 换端口 / 取消）。查不到 → 空（**看不到 ≠ 没占用**）。
func PortOwners(port int, deps Deps, listeners []Listener, parents map[int]int) []map[string]any {
	if port <= 0 {
		return []map[string]any{}
	}
	rows := listeners
	if rows == nil {
		rows = ListenersSnapshot(deps, 0)
	}
	cmdlineFn := deps.Cmdline
	if cmdlineFn == nil {
		cmdlineFn = ProcessCmdline
	}
	out := []map[string]any{}
	for _, row := range rows {
		if row.Port != port {
			continue
		}
		pid := row.PID
		cmdline := cmdlineFn(pid)
		owner := RegisteredOwner(deps, pid, cmdline, parents)
		item := map[string]any{
			"pid": pid, "cmdline": cmdline, "local": row.Local,
			"registered": owner != nil, "project": "", "root": "",
		}
		if owner != nil {
			item["project"] = owner["name"]
			item["root"] = owner["root"]
		}
		out = append(out, item)
	}
	return out
}

// PortConflictReport 端口占用的人话报告；占用者是**已登记项目**时给出三个选择（停 / 换 / 取消）。
//
// 空表 = 没探到占用者（**别当成"端口空着"** —— 权限/工具缺失都可能看不到）。
func PortConflictReport(port int, deps Deps, listeners []Listener, parents map[int]int) map[string]any {
	owners := PortOwners(port, deps, listeners, parents)
	if len(owners) == 0 {
		return map[string]any{}
	}
	first := owners[0]
	registered := truthy(first["registered"])
	cmdline := strOf(first["cmdline"])
	var head string
	if registered {
		head = fmt.Sprintf("端口 %d 被**已登记的项目**「%v」（%v）占用（pid=%v）",
			port, first["project"], first["root"], first["pid"])
	} else {
		shown := cmdline
		if shown == "" {
			shown = "命令行读不到"
		}
		if len(shown) > 120 {
			shown = shown[:120]
		}
		head = fmt.Sprintf("端口 %d 被其它进程占用（pid=%v：%s）", port, first["pid"], shown)
	}
	var advice string
	if registered {
		advice = fmt.Sprintf(" —— 两个项目不能同时用这个端口，请让用户选：① 停掉「%v」再继续"+
			"（会中断它正在跑的服务）；② 换一个端口；③ 取消。**不要直接 taskkill**："+
			"那是另一个已登记项目的服务。", first["project"])
	} else {
		advice = " —— 先确认它是什么进程，再决定停掉还是换端口（**不要直接杀**）。"
	}
	return map[string]any{"port": port, "owners": owners, "registered": registered,
		"project": first["project"], "root": first["root"], "pid": first["pid"],
		"message": head + advice}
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

func strOf(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}
