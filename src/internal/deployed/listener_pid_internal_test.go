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

	env.Parents = nil
	got = nil
	if _, _, _ = env.SpawnBackground(
		[]string{"cmd", "/c", "npm", "run", "dev"}, "/tmp/df/LabSystem", item); len(got) != 1 {
		t.Fatalf("拿不到父子表时只许登记壳那一行：%v", got)
	}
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
