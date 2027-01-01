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

func TestListeningDescendantsResolvesTheProductionParentMap(t *testing.T) {
	env := Env{Deps: Deps{
		Home: t.TempDir(),
		Listeners: func() []Listener {
			return []Listener{{Proto: "tcp", Local: "0.0.0.0:80", Port: 80, PID: 35488}}
		},
		ProcDeps: procs.Deps{RunCIM: cimProcessList([2]int{35488, 27204}, [2]int{27204, 35440},
			[2]int{35440, 3992}, [2]int{3992, 22384})},
	}}
	got := env.listeningDescendants(3992)
	if len(got) != 1 || got[0].pid != 35488 || got[0].port != 80 {
		t.Fatalf("生产形状（Parents 恒为 nil）下必须顺着父链认出真正在监听的曾孙：%v", got)
	}

	env.Parents = map[int]int{35488: 3992}
	env.ProcDeps = procs.Deps{} // 本机读不到
	if got := env.listeningDescendants(3992); len(got) != 1 || got[0].pid != 35488 {
		t.Fatalf("注入了父表就按注入的来（不去查本机）：%v", got)
	}

	env.Parents = nil
	if got := env.listeningDescendants(3992); got != nil {
		t.Fatalf("读不到父表时必须回 nil：%v", got)
	}
}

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

	old := PortAttribution(item, deps, []Listener{{Proto: "tcp", Port: 8083, PID: 32624}}, nil, tracked)
	if slices.Contains(old.Mine, 8083) {
		t.Fatalf("不解析父表时不该认出子孙的端口：%v", old.Mine)
	}
}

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
