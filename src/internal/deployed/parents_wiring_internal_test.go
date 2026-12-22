package deployed

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
)

// ⑧⑨ 的**接线判据**（v0.56.99 的 Windows 真机验收抓到的那一条）。
//
// 现场（`_scratch/round_p3/accept_win_89.py`，装好的 v0.56.99、临时 HOME、真起 vite）：
// 登记的是壳 `cmd /c npm run dev`（pid 3992），真正监听 80 的是它的**曾孙** `node.exe`（pid 35488，
// 链 `node.exe(35488) <- cmd.exe(27204) <- node.exe(35440) <- cmd.exe(3992)`）——
// 而 `procs.json` 里**只有壳那一行**。根因：`Deps.Parents` 的注释写着"nil → ParentMapInt"，
// 但生产装配 `System()` **从来没接它** ⇒ 恒为 nil；⑧ 的 `ownTree` 与 ⑨ 的 `listeningDescendants`
// 都拿它当门 ⇒ 两条修法在生产上一句都不跑。单测全绿，因为它们**自己注入了父表**
// （go-lessons 第 218 条：判据自己喂假件 ⇒ 证明不了接线）。
//
// 这里造的就是**生产形状**：`Deps.Parents == nil`，父表只能从 `ProcDeps` 读出来。

// cimProcessList 造一份 `procs.ForeignProcesses` 认的进程清单（ProcessId / ParentProcessId）。
func cimProcessList(pairs ...[2]int) func() (int, string) {
	rows := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		rows = append(rows, `{"ProcessId":`+strconv.Itoa(pair[0])+
			`,"ParentProcessId":`+strconv.Itoa(pair[1])+
			`,"Name":"x.exe","CommandLine":"x"}`)
	}
	text := "[" + strings.Join(rows, ",") + "]"
	return func() (int, string) { return 0, text }
}

// ⑨：登记壳之后，**真正守着端口的那一层**要能被认出来（生产形状：没人注入父表）。
func TestListeningDescendantsResolvesTheProductionParentMap(t *testing.T) {
	env := Env{Deps: Deps{
		Home: t.TempDir(),
		Listeners: func() []Listener {
			return []Listener{{Proto: "tcp", Local: "0.0.0.0:80", Port: 80, PID: 35488}}
		},
		// ⚠ 这一行就是生产装配的形状：`System()` 只接 Listeners，`Parents` 恒为 nil。
		ProcDeps: procs.Deps{RunCIM: cimProcessList([2]int{35488, 27204}, [2]int{27204, 35440},
			[2]int{35440, 3992}, [2]int{3992, 22384})},
	}}
	got := env.listeningDescendants(3992)
	if len(got) != 1 || got[0].pid != 35488 || got[0].port != 80 {
		t.Fatalf("生产形状（Parents 恒为 nil）下必须顺着父链认出真正在监听的曾孙：%v", got)
	}

	// 判据：显式注入优先（判据/金标喂假件时**不许**去读本机进程表）
	env.Parents = map[int]int{35488: 3992}
	env.ProcDeps = procs.Deps{} // 本机读不到
	if got := env.listeningDescendants(3992); len(got) != 1 || got[0].pid != 35488 {
		t.Fatalf("注入了父表就按注入的来（不去查本机）：%v", got)
	}

	// 反证：本机也读不到进程清单 ⇒ **一步都不多做**（老行为逐字节不变）
	env.Parents = nil
	if got := env.listeningDescendants(3992); got != nil {
		t.Fatalf("读不到父表时必须回 nil：%v", got)
	}
}

// ⑧：父表解析出来之后，"本项目进程的子孙"占着的**非声明端口**才算本项目的（否则退化成只认自己）。
func TestAttributionOwnsTheGrandchildPortOnceTheParentMapIsResolved(t *testing.T) {
	root := "/tmp/df/LabSystem"
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "db2a181066c")
	item.Set("name", "LabSystem")
	item.Set("root", root)
	item.Set("port", 80)
	item.Set("ports", []any{80})

	deps := Deps{
		Home:     t.TempDir(),
		Norm:     func(path string) string { return path },
		PortOpen: func(port int) bool { return port == 80 || port == 8083 },
		Listeners: func() []Listener {
			return []Listener{{Proto: "tcp", Local: "0.0.0.0:8083", Port: 8083, PID: 32624}}
		},
		ProcDeps: procs.Deps{RunCIM: cimProcessList([2]int{32624, 29512}, [2]int{29512, 1})},
	}
	tracked := &TrackedInfo{
		Ports: map[string][]int{root: {80}},
		PIDs:  map[int]string{29512: root},
	}

	// 生产路径（`Start` 就是这么调的）：解析一次父表再进闸门
	att := PortAttribution(item, deps, []Listener{{Proto: "tcp", Port: 8083, PID: 32624}},
		deps.parentsOf(), tracked)
	if !slices.Contains(att.Mine, 80) {
		t.Fatalf("声明端口 80（登记进程真的有它）必须在 mine 里：%v", att.Mine)
	}
	if !slices.Contains(att.Mine, 8083) {
		t.Fatalf("子孙真正守着的 8083 必须在 mine 里（v0.56.99 第⑧条）：%v", att.Mine)
	}

	// 反证：不解析父表（老写法 `nil`）⇒ 退化成"只认自己"，8083 认不出来 ——
	// 这就是修之前生产上的实际行为，钉住它，免得有人把解析又删掉。
	old := PortAttribution(item, deps, []Listener{{Proto: "tcp", Port: 8083, PID: 32624}}, nil, tracked)
	if slices.Contains(old.Mine, 8083) {
		t.Fatalf("不解析父表时不该认出子孙的端口：%v", old.Mine)
	}
}

// 源码级接线判据：`Start` 必须在**进闸门之前**把父表解析出来并传进去。
//
// 为什么要有这一条：这条缺口两次都出在"接线"上（v0.56.98 的 `Env.CommandsFn`、v0.56.99 的 `Deps.Parents`），
// 而两条修法的单测都是自己喂假件 ⇒ 全绿也证明不了生产接了线。这里读源码钉死这一行。
func TestStartResolvesTheParentMapBeforeThePortGate(t *testing.T) {
	raw, err := os.ReadFile("lifecycle.go")
	if err != nil {
		t.Fatalf("读不到 lifecycle.go：%v", err)
	}
	text := string(raw)
	gate := strings.Index(text, "att := PortAttribution(item, e.Deps, snapshot, parents, nil)")
	if gate < 0 {
		t.Fatal("Start 的端口闸门没有把解析好的父表传进去（应为 `att := PortAttribution(item, e.Deps, snapshot, parents, nil)`）")
	}
	resolved := strings.Index(text, "parents := e.Deps.parentsOf()")
	if resolved < 0 || resolved > gate {
		t.Fatal("Start 必须在闸门**之前**解析一次父表（`parents := e.Deps.parentsOf()`）——否则 ownTree 在生产上退化成只认自己")
	}
	if !strings.Contains(text, "PortOwners(port, e.Deps, snapshot, parents)") {
		t.Fatal("端口冲突的措辞那一路也要用同一份父表（`PortOwners(port, e.Deps, snapshot, parents)`）")
	}
}
