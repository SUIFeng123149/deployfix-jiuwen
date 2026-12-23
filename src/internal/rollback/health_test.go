package rollback_test

// 端口探测的四条判据（2026-10-24 · 回滚增强第 3 项）。
//
// 这里**故意**用真 listener 而不是 mock 网络栈：要验的那件事就是"本机有没有人在听"，
// 用假的 dial 只能证明代码调用了它，证明不了判据。真 listener 起在回环的临时端口上
// （`127.0.0.1:0`），关掉再问一次 —— 两种结局都是确定的。

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/rollback"
)

// ProbeStoppedTargets 把「端口能连上」再分一层（v0.56.134）。
//
// 难点在于**两种世界看起来一样**：端口有人应答，可能是这套服务没停掉，也可能是别人占了这个
// 端口。只有再发一次 HTTP 才分得开 —— 而且「连得上但 HTTP 不应答」是第三种情况（进程还在，
// 但没在服务，或它根本不是 HTTP）。这三条必须各自有名字，否则用户拿不到能照做的下一步。
func TestProbeStoppedTargetsSaysWhenTheServiceStillAnswers(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer func() { _ = listener.Close() }()
	targets := []rollback.Target{{Port: port, Path: "/healthz", Origin: "ports"}}
	dial := func(network string, address string, timeout time.Duration) (net.Conn, error) {
		return net.DialTimeout(network, address, timeout)
	}
	get := func(url string, timeout time.Duration) (int, error) {
		if !strings.Contains(url, strconv.Itoa(port)) {
			t.Fatalf("HTTP 探测应当打在同一个端口上，实际 %s", url)
		}
		return 200, nil
	}
	probe := rollback.ProbeStoppedTargets(targets, dial, get)
	if !probe.Ran || probe.OK {
		t.Fatalf("还有人应答 HTTP 时不能判成干净：%+v", probe)
	}
	if probe.Serving != 1 {
		t.Fatalf("serving 要记 1（这套服务确实还在跑），实际 %d", probe.Serving)
	}
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, "还在应答 HTTP 200") || !strings.Contains(joined, "/healthz") {
		t.Fatalf("要说清是这套服务在应答（含状态码与路径），实际 %v", probe.Lines)
	}
}

func TestProbeStoppedTargetsStaysAmbiguousWithoutAPath(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer func() { _ = listener.Close() }()
	targets := []rollback.Target{{Port: port, Origin: "ports"}}
	dial := func(network string, address string, timeout time.Duration) (net.Conn, error) {
		return net.DialTimeout(network, address, timeout)
	}
	get := func(string, time.Duration) (int, error) {
		t.Fatal("没有路径就不该发 HTTP —— 那会把「有人在听」说成「服务在跑」")
		return 0, nil
	}
	probe := rollback.ProbeStoppedTargets(targets, dial, get)
	if !probe.Ran || probe.OK || probe.Serving != 0 {
		t.Fatalf("这个结局必须是「不确定」，不能算干净：%+v", probe)
	}
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, "也可能是别的程序占了这个端口") {
		t.Fatalf("歧义要说成歧义，实际 %v", probe.Lines)
	}
	if strings.Contains(joined, "这套服务确实还在跑") {
		t.Fatalf("没发过 HTTP 就不许断言服务在跑，实际 %v", probe.Lines)
	}
}

func TestProbeStoppedTargetsSeparatesListenerFromHttp(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer func() { _ = listener.Close() }()
	targets := []rollback.Target{{Port: port, Path: "/", Origin: "ports"}}
	dial := func(network string, address string, timeout time.Duration) (net.Conn, error) {
		return net.DialTimeout(network, address, timeout)
	}
	get := func(string, time.Duration) (int, error) {
		return 0, errNoHTTP
	}
	probe := rollback.ProbeStoppedTargets(targets, dial, get)
	if !probe.Ran || probe.OK {
		t.Fatalf("端口还有人听就不能算干净：%+v", probe)
	}
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, "HTTP 没有应答") {
		t.Fatalf("要区分「进程在但不服务」，实际 %v", probe.Lines)
	}
}

// errNoHTTP 表示「端口有人在听，但 HTTP 没应答」。
var errNoHTTP = errors.New("connection reset")

// quietPort 返回一个**当前没人监听**的端口：起一个 listener 拿到端口再关掉。
// （比硬编码 1 号端口稳：那个可能被别的东西占着，也可能因权限直接失败。）
func quietPort(t *testing.T) int {
	t.Helper()
	listener, port := listenOnFreePort(t)
	_ = listener.Close()
	return port
}

func listenOnFreePort(t *testing.T) (net.Listener, int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起临时 listener 失败：%v", err)
	}
	return listener, listener.Addr().(*net.TCPAddr).Port
}

// 基线（v0.56.135）：同样的「没有应答」，配上不同的**会话结束时**状态，说出来的话不一样。
//
// 这一条是「回滚的完整健康验证」真正的内容 —— 不是再探一次，而是把"这次不通"归因到
// 「回滚停掉的」（正常，可以收工）还是「它本来就没起来」（部署失败，该回去看日志）。
func TestProbeStoppedTargetsAttributesQuietPortsToTheBaseline(t *testing.T) {
	quiet := quietPort(t)
	cases := []struct {
		name     string
		baseline string
		want     []string
		reject   []string
	}{
		{
			name:     "部署时是通的 ⇒ 是回滚停的",
			baseline: rollback.BaselineUp,
			want:     []string{"部署结束时它是通的", "被回滚停掉"},
		},
		{
			name:     "部署时就不通 ⇒ 不是回滚造成的",
			baseline: rollback.BaselineDown,
			want:     []string{"部署结束时它就没通", "不是回滚造成的"},
			reject:   []string{"与「被回滚停掉」一致"},
		},
		{
			name:     "没有基线 ⇒ 不猜",
			baseline: "",
			want:     []string{"没有应答"},
			reject:   []string{"部署结束时"},
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			targets := []rollback.Target{{Port: quiet, Baseline: item.baseline}}
			probe := rollback.ProbeStoppedTargets(targets, net.DialTimeout, nil)
			if !probe.Ran || !probe.OK {
				t.Fatalf("安静端口应当 Ran && OK，得到 %+v", probe)
			}
			joined := strings.Join(probe.Lines, "\n")
			for _, want := range item.want {
				if !strings.Contains(joined, want) {
					t.Fatalf("结论里缺 %q：%s", want, joined)
				}
			}
			for _, reject := range item.reject {
				if strings.Contains(joined, reject) {
					t.Fatalf("结论里不该出现 %q：%s", reject, joined)
				}
			}
		})
	}
}

// 反过来那一半：端口还通着，而基线说「部署时它不通」⇒ 多半是别人占了，不该说成"没停干净"。
func TestProbeStoppedTargetsUsesTheBaselineWhenSomethingStillAnswers(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer func() { _ = listener.Close() }()
	targets := []rollback.Target{{Port: port, Baseline: rollback.BaselineDown}}
	probe := rollback.ProbeStoppedTargets(targets, net.DialTimeout, nil)
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, "多半是别的程序占了这个端口") {
		t.Fatalf("基线说部署时不通、现在能连上，应当指向「别人占」，得到：%s", joined)
	}
	if strings.Contains(joined, "停服务的命令没把它停掉") {
		t.Fatalf("不该把它说成这套服务没停干净：%s", joined)
	}
}

// Reachability 是基线的来源：同一个端口，通/不通要如实记成 up/down。
func TestReachabilityRecordsWhatItSaw(t *testing.T) {
	listener, up := listenOnFreePort(t)
	quiet := quietPort(t)
	got := rollback.Reachability([]rollback.Target{{Port: up}, {Port: quiet}}, net.DialTimeout)
	_ = listener.Close()
	if got[up] != rollback.BaselineUp {
		t.Fatalf("通着的端口该记 up，得到 %q", got[up])
	}
	if got[quiet] != rollback.BaselineDown {
		t.Fatalf("安静的端口该记 down，得到 %q", got[quiet])
	}
}

func TestProbeStoppedFindsSomethingStillListening(t *testing.T) {
	listener, port := listenOnFreePort(t)
	probe := rollback.ProbeStopped([]int{port}, net.DialTimeout)
	_ = listener.Close()

	if !probe.Ran {
		t.Fatalf("有人在听时必须真的问过（ran=true），实际 reason=%q", probe.Reason)
	}
	if probe.OK {
		t.Fatalf("端口还连得上时不许判 OK —— 那正是「没停干净」的样子")
	}
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, strconv.Itoa(port)) {
		t.Fatalf("结论里要点名是哪个端口，实际：%q", joined)
	}
	if !strings.Contains(joined, "还能连上") {
		t.Fatalf("结论要说清「还能连上」，实际：%q", joined)
	}
	if strings.Contains(joined, "没停干净。") {
		t.Fatalf("不许把「有人听」直接说成「没停干净」—— 也可能是别的程序占了这个端口：%q", joined)
	}
}

func TestProbeStoppedSeesThePortGoQuiet(t *testing.T) {
	listener, port := listenOnFreePort(t)
	_ = listener.Close() // 关掉之后这个端口就没人听了（回滚之后应有的样子）

	probe := rollback.ProbeStopped([]int{port}, net.DialTimeout)
	if !probe.Ran || !probe.OK {
		t.Fatalf("没人听时必须 ran=true 且 ok=true，实际 ran=%v ok=%v reason=%q lines=%v",
			probe.Ran, probe.OK, probe.Reason, probe.Lines)
	}
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, "没有应答") {
		t.Fatalf("结论要说明「没有应答（与被回滚停掉一致）」，实际：%q", joined)
	}
}

func TestProbeStoppedWithoutTargetsSaysItDidNotRun(t *testing.T) {
	probe := rollback.ProbeStopped(nil, net.DialTimeout)
	if probe.Ran {
		t.Fatalf("没有目标时 ran 必须是 false —— 「没问过」不许长得像「问过没事」")
	}
	if probe.Reason == "" {
		t.Fatalf("没跑要给出原因")
	}
}

func TestProbeStoppedFiltersAndKeepsOrder(t *testing.T) {
	var asked []string
	fake := func(network string, address string, timeout time.Duration) (net.Conn, error) {
		asked = append(asked, address)
		return nil, &net.OpError{Op: "dial", Net: network, Err: errNoRoute{}}
	}
	probe := rollback.ProbeStopped([]int{19188, -1, 19188, 0, 70000, 19189}, fake)

	if len(asked) != 2 {
		t.Fatalf("去重 + 过滤非法端口之后应当只问 2 个，实际问了 %d 个：%v", len(asked), asked)
	}
	if asked[0] != "127.0.0.1:19188" || asked[1] != "127.0.0.1:19189" {
		t.Fatalf("只探回环地址、且保持原顺序，实际：%v", asked)
	}
	if len(probe.Ports) != 2 || probe.Ports[0] != 19188 || probe.Ports[1] != 19189 {
		t.Fatalf("结论里回填的端口表要与问过的一致，实际：%v", probe.Ports)
	}
	if !probe.Ran || !probe.OK {
		t.Fatalf("全部连不上时应当 ok=true，实际 ran=%v ok=%v", probe.Ran, probe.OK)
	}
}

// errNoRoute 是最小错误类型（只为让 fake dial 返回一个 err）。
type errNoRoute struct{}

func (errNoRoute) Error() string   { return "no route to host" }
func (errNoRoute) Timeout() bool   { return false }
func (errNoRoute) Temporary() bool { return false }

// 回滚**之前**那张相（v0.56.140 · 回滚增强第 5 项）。
//
// 与上面「回滚之后」的判据刚好相反：回滚之后「没人应答」是好事，回滚之前「有人应答」才是好事。
// 要回答的问题是「我回滚掉的这套东西，当时到底能不能用」—— 好让用户知道该收工，还是该回去看部署日志。
func TestProbeServingTargetsSaysWhenTheServiceWasAnswering(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer func() { _ = listener.Close() }()
	targets := []rollback.Target{{Port: port, Path: "/healthz", Origin: "ports"}}
	get := func(url string, timeout time.Duration) (int, error) {
		if !strings.Contains(url, strconv.Itoa(port)) || !strings.HasSuffix(url, "/healthz") {
			t.Fatalf("HTTP 探测要打在同一个端口与路径上，实际 %s", url)
		}
		return 200, nil
	}
	probe := rollback.ProbeServingTargets(targets, net.DialTimeout, get)
	if !probe.Ran || !probe.OK || probe.Serving != 1 || probe.Listening != 1 {
		t.Fatalf("回滚前它能应答，就该记成「当时是通的」：%+v", probe)
	}
	joined := strings.Join(probe.Lines, "\n")
	for _, want := range []string{"应答 HTTP 200", "/healthz", "当时还能应答的部署", "回滚干了它该干的事"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("结论里缺 %q：%s", want, joined)
		}
	}
}

func TestProbeServingTargetsSaysWhenNothingWasListening(t *testing.T) {
	quiet := quietPort(t)
	probe := rollback.ProbeServingTargets([]rollback.Target{{Port: quiet}}, net.DialTimeout, nil)
	if !probe.Ran || probe.OK || probe.Serving != 0 || probe.Listening != 0 {
		t.Fatalf("回滚前就没人听，不许说成「当时是好的」：%+v", probe)
	}
	joined := strings.Join(probe.Lines, "\n")
	for _, want := range []string{"回滚之前它就不通", "真正的故障多半在部署那边"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("结论里缺 %q：%s", want, joined)
		}
	}
}

// 有人在听 ≠ 这套服务在跑（D84 那条纪律在「回滚前」这一侧同样成立）。
func TestProbeServingTargetsSeparatesListenerFromServing(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer func() { _ = listener.Close() }()
	get := func(string, time.Duration) (int, error) {
		t.Fatal("没有路径就不该发 HTTP —— 那会把「有人在听」说成「服务在跑」")
		return 0, nil
	}
	probe := rollback.ProbeServingTargets([]rollback.Target{{Port: port}}, net.DialTimeout, get)
	if !probe.Ran || probe.OK || probe.Serving != 0 || probe.Listening != 1 {
		t.Fatalf("只有人听、没验过 HTTP，只能算「确认不了」：%+v", probe)
	}
	joined := strings.Join(probe.Lines, "\n")
	if !strings.Contains(joined, "不能确认是这套服务") || !strings.Contains(joined, "别据此断定") {
		t.Fatalf("歧义要说成歧义，实际 %v", probe.Lines)
	}
}

// 「没问过」不许长得像「问过，是坏的」。
func TestProbeServingTargetsWithoutTargetsSaysItDidNotRun(t *testing.T) {
	probe := rollback.ProbeServingTargets(nil, net.DialTimeout, nil)
	if probe.Ran {
		t.Fatalf("没有目标时 ran 必须是 false，实际 %+v", probe)
	}
	if probe.Reason == "" {
		t.Fatalf("没跑要给出原因")
	}
}
