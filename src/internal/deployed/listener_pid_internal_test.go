package deployed

import (
	"io"
	"testing"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/registry"
)

type fakeListenerChild struct{ pid int }

func (c fakeListenerChild) PID() int          { return c.pid }
func (c fakeListenerChild) Poll() (int, bool) { return 0, false }

// ⑨「记的 pid 是 cmd 层不是 node.exe」（v0.56.99，真机 se10b382021 / LabSystem）：
// `cmd /c npm run dev` 登记的是**壳**（cmd.exe，PID 29512），真正监听 8083 的是它的子进程
// node.exe（PID 32624）—— 只登记壳，则「看谁占着端口」和「这个项目还在跑吗」问的都是壳。
// 这一行必须也被登记，而且记的是**观测到的真实端口**（8083），不是登记表里声明的 80。
func TestSpawnAlsoRecordsTheProcessThatActuallyListens(t *testing.T) {
	home := t.TempDir()
	env := Env{Deps: Deps{
		Home: home,
		Listeners: func() []Listener {
			return []Listener{{Proto: "tcp", Local: "0.0.0.0:8083", Port: 8083, PID: 32624}}
		},
		Parents: map[int]int{32624: 29512},
	}}
	env.AppDir = home
	probe := 0.0
	env.ProbeSeconds = &probe
	env.Monotonic = func() float64 { return 1.0 }
	env.Sleep = func(float64) {}
	env.Stamp = func() float64 { return 1111111111.0 }
	env.Suffix = func() string { return "deadbe" }
	env.PIDAlive = func(int) bool { return true }
	env.StartFn = func(argv []string, opts proc.Options, out io.Writer) (Child, error) {
		return fakeListenerChild{pid: 29512}, nil
	}
	type recorded struct {
		pid  int
		port int
	}
	got := []recorded{}
	env.RecordFn = func(pid int, root, cwd string, argv []string, sessionID, sessionDir string,
		port int, label, logPath string) *registry.Item {
		got = append(got, recorded{pid: pid, port: port})
		return nil
	}
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "db2a181066c")
	item.Set("name", "LabSystem")
	item.Set("root", "/tmp/df/LabSystem")
	item.Set("port", 80)

	ok, message, pid := env.SpawnBackground(
		[]string{"cmd", "/c", "npm", "run", "dev"}, "/tmp/df/LabSystem", item)
	if !ok || pid != 29512 {
		t.Fatalf("启动应当成功、且返回值仍是壳的 pid：%v %s %d", ok, message, pid)
	}
	if len(got) != 2 {
		t.Fatalf("壳与真正监听的那一层都要登记：%v", got)
	}
	if got[0].pid != 29512 || got[0].port != 80 {
		t.Fatalf("第一行是壳（pid 29512、登记表声明的端口 80）：%v", got[0])
	}
	if got[1].pid != 32624 || got[1].port != 8083 {
		t.Fatalf("第二行必须是真正监听的那一层（pid 32624、真实端口 8083）：%v", got[1])
	}

	// 反证：本机也拿不到父子表（`ProcDeps.RunCIM` 是 nil）⇒ **一步都不多做**，只有壳那一行
	// （老行为逐字节不变）。⚠ 这**不是**"没注入父表就不认"：生产装配（`System()`）本来就不注入，
	// 那条路走 `Deps.parentsOf()` 现读本机 —— 见 `parents_wiring_internal_test.go`（v0.56.99 真机缺口）。
	env.Parents = nil
	got = nil
	if _, _, _ = env.SpawnBackground(
		[]string{"cmd", "/c", "npm", "run", "dev"}, "/tmp/df/LabSystem", item); len(got) != 1 {
		t.Fatalf("拿不到父子表时只许登记壳那一行：%v", got)
	}
	// 反证：监听表里没有我们的子孙 ⇒ 同样一行都不多登
	env.Parents = map[int]int{32624: 29512}
	env.Listeners = func() []Listener {
		return []Listener{{Proto: "tcp", Port: 8083, PID: 9999}}
	}
	got = nil
	if _, _, _ = env.SpawnBackground(
		[]string{"cmd", "/c", "npm", "run", "dev"}, "/tmp/df/LabSystem", item); len(got) != 1 {
		t.Fatalf("监听者不是本项目的子孙时不许认领：%v", got)
	}
}
