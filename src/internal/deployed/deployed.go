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
	ProcDeps  procs.Deps
	Listeners func() []Listener
	Parents   map[int]int
	Cmdline   func(pid int) string
	PortOpen  func(port int) bool
	URLProbe  func(url string) bool
	// Norm 路径归一（默认与 `procs.Norm` 一致）。
	Norm           func(path string) string
	MiddlewareScan func(root, name, project string) ([]MiddlewareContainer, error)
	CommandCwds    func(sessionID string) map[string]string
}

func System(home string) Deps {
	deps := Deps{Home: home, Win: winhost.System(), ProcDeps: procs.System()}
	deps.Listeners = func() []Listener { return ListenRows(deps) }
	deps.Cmdline = func(pid int) string { return ProcessCmdline(pid) }
	deps.PortOpen = PortOpen
	deps.URLProbe = sandboxPreviewReachable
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

func InvalidateListenerCache() {
	listenMu.Lock()
	defer listenMu.Unlock()
	listenCached, listenAt = nil, time.Time{}
}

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

func TrackedPorts(deps Deps, ttl time.Duration) map[string][]int {
	return TrackedProcesses(deps, ttl, true).Ports
}

// Attribution 是"本项目声明的端口现在归谁"的结论。
type Attribution struct {
	Mine      []int            `json:"mine"`
	Others    []map[string]any `json:"others"`
	Unknown   []int            `json:"unknown"`
	Listening map[int][]int    `json:"listening"`
	Parents   map[int]int      `json:"parents"`
}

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
	sort.Ints(observed)
	result.Mine = append(result.Mine, observed...)
	return result
}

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

func ProcessCmdline(pid int) string {
	if pid == 0 {
		return ""
	}
	return winhost.ProcessCommand(winhost.System(), pid)
}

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
