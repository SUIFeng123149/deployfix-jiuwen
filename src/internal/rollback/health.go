package rollback

// 回滚之后的**第二个**结论：这些端口还连得上吗（2026-10-24 · 回滚增强第 3 项）。
//
// 为什么这件事必须"反着问"：回滚就是要把服务停掉，所以**连不上才是对的**。
// 如果照"跑一次健康检查"的正向口径去问，回滚成功也会得到「连不上」⇒ 恒假失败，
// 而且用户会以为回滚把它弄坏了。这里把期望反过来：**连得上才是异常**
// —— 要么这套服务没停干净，要么那个端口被别的程序占着（两种都值得看一眼）。
//
// 为什么落到端口探测、而不是继续数容器：v0.56.129 的 `compose ps` 只覆盖 compose 一种形态；
// `local` / `dockerfile` / `systemd` / `k8s` 这些形态下"停没停干净"没有任何可数的对象。
// 健康目标里的**端口**是跨形态都能问的那一个问题。
//
// 边界（与 D79 一致）：这仍然**不是**健康检查 —— 它不回答"服务好不好用"，
// 只回答"该停的东西是不是真停了"。真要做健康验证得先把服务重新拉起来，那是另一个动作。

import (
	"net"
	"strconv"
	"time"
)

// DialFunc 建立一条 TCP 连接（生产 = `net.DialTimeout`）。
//
// 做成注入点是为了让"连得上 / 连不上"两种结局都能在单测里确定地出现：
// 真起一个 listener 验"连得上"，关掉 listener 验"连不上"（不用 mock 网络栈）。
type DialFunc func(network string, address string, timeout time.Duration) (net.Conn, error)

// StoppedProbe 是"该停的东西停了吗"的结论（只读，不改任何东西）。
//
// `Ran=false` 表示这一次没问成（没有可探测的目标），**它不是"没问题"** ——
// 与 `Check.Ran` 同一条纪律：没问过与问过没事，必须长得不一样。
type StoppedProbe struct {
	Ran    bool
	OK     bool
	Lines  []string
	Reason string
	Ports  []int
	// Serving 是「还在应答 HTTP」的端口数（v0.56.134）。它与 Ports 的区别就是
	// 「有人在听」与「这套服务确实还在跑」：后者才能断言「没停干净」，前者只能说「我猜不着是谁」。
	Serving int
}

// Target 是一条「部署时声称活着」的健康目标（v0.56.134）。
//
// 为什么把端口、HTTP 路径、来源一起带上：v0.56.132 只记了端口，于是「能连上」只能说明
// 有人在听 —— 分不清是这套服务、还是别人占了这个端口。带上 Path 之后，能连上时**再问一句**
// 「你这儿是不是这套服务」，把"有人在听"抬成"这套还在跑"。
//
// Origin 保留原始出处（ports / expose / healthcheck …），只用来写人话，不参与判定 ——
// 判定只有一条：**它现在还答不答应**。
type Target struct {
	Port   int
	Path   string
	Origin string
	// Baseline 是「**这次会话结束时**这个端口通不通」（v0.56.135）：
	// BaselineUp / BaselineDown / ""（空 = 那时没记，别猜）。
	//
	// 为什么需要它：只看「回滚后通不通」答不完用户真正在问的那句 ——
	// 端口不通，可能是**回滚把它停掉了**（正常），也可能是**它压根就没起来过**
	// （部署失败，回滚只是把一份没跑起来的东西又收了一遍）。两种结局的下一步完全不同：
	// 前者该收工，后者该回去看部署日志。
	Baseline string
}

// Baseline 的两种取值（第三个状态是空字符串 = 不知道）。
const (
	BaselineUp   = "up"
	BaselineDown = "down"
)

// HTTPFunc 发一个 GET 并回状态码（生产 = 带超时的 http.Client，只连回环）。
//
// 与 DialFunc 一样做成注入点：单测要能确定地造出「200 / 404 / 连不上」三种结局。
type HTTPFunc func(url string, timeout time.Duration) (int, error)

const (
	// probeTimeout 单端口等待上限。回滚收尾是同步动作，用户就等在界面上，
	// 400ms 足够判"本机有没有人在听"，12 个端口最坏 4.8 秒。
	probeTimeout = 400 * time.Millisecond
	// probeMaxPorts 一次最多探这么多（去重之后的顺序前 N 个）。
	probeMaxPorts = 12
)

// ProbeStopped 逐个端口问一句"还有人在听吗"。
//
// 期望：**全都没人听**（`OK=true`）。有人在听 ⇒ `OK=false` 并点名是哪个端口；
// 但措辞**不下结论**（"可能是这套服务没停干净，也可能是别的程序占了这个端口"）——
// 光凭一个 TCP 连接判断不了是谁在听，说成"没停干净"就是把观察当结论了。
func ProbeStopped(ports []int, dial DialFunc) StoppedProbe {
	unique := make([]int, 0, len(ports))
	seen := make(map[int]bool, len(ports))
	for _, port := range ports {
		if port <= 0 || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		unique = append(unique, port)
	}
	if len(unique) > probeMaxPorts {
		unique = unique[:probeMaxPorts]
	}
	if len(unique) == 0 {
		return StoppedProbe{Reason: "这次会话没有留下可探测的健康目标（旧版本会话，或这个项目没暴露宿主端口）"}
	}
	if dial == nil {
		dial = net.DialTimeout
	}
	lines := make([]string, 0, len(unique)+1)
	leftover := 0
	for _, port := range unique {
		text := strconv.Itoa(port)
		conn, err := dial("tcp", "127.0.0.1:"+text, probeTimeout)
		if err != nil {
			lines = append(lines, "✓ 端口 "+text+" 没有应答（与「被回滚停掉」一致）")
			continue
		}
		_ = conn.Close()
		leftover++
		lines = append(lines, "⚠ 端口 "+text+" 还能连上 —— 可能是这套服务没停干净，也可能是别的程序占了这个端口")
	}
	if leftover > 0 {
		lines = append(lines,
			"⇒ 先确认是不是自己人：`docker compose ps`，或 Windows 上 `netstat -ano | findstr :"+strconv.Itoa(unique[0])+"`；"+
				"确认是这套服务就再停一次，是别人的就换个端口。")
	}
	return StoppedProbe{Ran: true, OK: leftover == 0, Lines: lines, Ports: unique}
}

// stoppedLine 写「这个端口没有应答」那一句，按**会话结束时**的基线分三种说法（v0.56.135）。
//
// 「部署结束时就不通」这一种尤其重要：它把责任从"回滚"身上摘掉 ——
// 用户看到「与『被回滚停掉』一致」会以为一切正常，可实际情况是这套服务从头就没起来，
// 该回去看部署日志而不是收工。
func stoppedLine(port string, baseline string) string {
	switch baseline {
	case BaselineUp:
		return "✓ 端口 " + port + " 没有应答 —— 部署结束时它是通的，现在不通，与「被回滚停掉」一致"
	case BaselineDown:
		return "· 端口 " + port + " 没有应答 —— 部署结束时它就没通，这次不是回滚造成的（回滚只是把一份没起来的东西又收了一遍）"
	default:
		return "✓ 端口 " + port + " 没有应答（与「被回滚停掉」一致）"
	}
}

// answeringLine 写「这个端口还连得上」那一句，同样按基线分三种说法（v0.56.135）。
func answeringLine(port string, baseline string) string {
	switch baseline {
	case BaselineUp:
		return "⚠ 端口 " + port + " 还能连上 —— 部署时它是通的，现在也通：停服务的命令没把它停掉"
	case BaselineDown:
		return "⚠ 端口 " + port + " 现在能连上，但部署结束时它是不通的 —— 多半是别的程序占了这个端口（不是这套服务）"
	default:
		return "⚠ 端口 " + port + " 还能连上 —— 可能是这套服务没停干净，也可能是别的程序占了这个端口"
	}
}

// Reachability 记下「现在这些端口通不通」，用作以后回滚时的**基线**（v0.56.135）。
//
// 调用点是会话收尾（`web/run.go::recordHealthBaseline`）：那一刻部署已经跑完，
// 「部署结束时服务是通的还是没起来」正是以后要用来区分「被回滚停掉」与「部署失败」的证据。
// 只做 TCP 连接（不带 HTTP）：基线只回答"有人在听吗"，多问一句只会让收尾更慢、结论更绕。
func Reachability(targets []Target, dial DialFunc) map[int]string {
	if dial == nil {
		dial = net.DialTimeout
	}
	out := make(map[int]string, len(targets))
	seen := make(map[int]bool, len(targets))
	count := 0
	for _, target := range targets {
		if target.Port <= 0 || target.Port > 65535 || seen[target.Port] {
			continue
		}
		if count >= probeMaxPorts {
			break
		}
		seen[target.Port] = true
		count++
		conn, err := dial("tcp", "127.0.0.1:"+strconv.Itoa(target.Port), probeTimeout)
		if err != nil {
			out[target.Port] = BaselineDown
			continue
		}
		_ = conn.Close()
		out[target.Port] = BaselineUp
	}
	return out
}

// ProbeStoppedTargets 是带 HTTP 复核的版本（v0.56.134）：端口能连上时**再问一句**。
//
// 三种结局分开写，因为它们对用户意味着完全不同的下一步：
//
//	· 连不上             ⇒ 与「被回滚停掉」一致（这是期望）
//	· 连得上且带 HTTP 路径 ⇒ 再 GET 一次：应答了就说明**这套服务还在跑**（不是"别人占了端口"）
//	· 连得上但没有路径    ⇒ 只能说"有人在听"，不冒充知道是谁（与 v0.56.132 同一条纪律）
func ProbeStoppedTargets(targets []Target, dial DialFunc, get HTTPFunc) StoppedProbe {
	unique := make([]Target, 0, len(targets))
	seen := make(map[int]bool, len(targets))
	for _, target := range targets {
		if target.Port <= 0 || target.Port > 65535 || seen[target.Port] {
			continue
		}
		seen[target.Port] = true
		unique = append(unique, target)
	}
	if len(unique) > probeMaxPorts {
		unique = unique[:probeMaxPorts]
	}
	if len(unique) == 0 {
		return StoppedProbe{Reason: "这次会话没有留下可探测的健康目标（旧版本会话，或这个项目没暴露宿主端口）"}
	}
	if dial == nil {
		dial = net.DialTimeout
	}
	lines := make([]string, 0, len(unique)+1)
	ports := make([]int, 0, len(unique))
	leftover := 0
	serving := 0
	for _, target := range unique {
		text := strconv.Itoa(target.Port)
		ports = append(ports, target.Port)
		conn, err := dial("tcp", "127.0.0.1:"+text, probeTimeout)
		if err != nil {
			lines = append(lines, stoppedLine(text, target.Baseline))
			continue
		}
		_ = conn.Close()
		leftover++
		if target.Path == "" || get == nil {
			lines = append(lines, answeringLine(text, target.Baseline))
			continue
		}
		code, httpErr := get("http://127.0.0.1:"+text+target.Path, probeTimeout)
		if httpErr != nil || code <= 0 {
			lines = append(lines, "⚠ 端口 "+text+" 能连上，但 HTTP 没有应答 —— 进程还在，只是没在服务（或它不是 HTTP）")
			continue
		}
		serving++
		lines = append(lines, "⚠ 端口 "+text+" 还在应答 HTTP "+strconv.Itoa(code)+"（"+target.Path+"）—— 这套服务确实还在跑，停服务的命令没把它停掉")
	}
	if leftover > 0 {
		lines = append(lines,
			"⇒ 先确认是不是自己人：docker compose ps，或 Windows 上 netstat -ano | findstr :"+strconv.Itoa(ports[0])+"；"+
				"确认是这套服务就再停一次，是别人的就换个端口。")
	}
	return StoppedProbe{Ran: true, OK: leftover == 0, Lines: lines, Ports: ports, Serving: serving}
}

// ServingProbe 是**回滚之前**照的那张相：这套部署当时到底能不能用（v0.56.140，回滚增强第 5 项）。
//
// 为什么要在回滚**之前**问一次正向的问题：回滚之后我们只能回答「该停的停了没」（D79/D84），
// 而用户还关心另一句 —— 我刚刚回滚掉的，是一套当时还能用的部署，还是一套本来就坏的？
// 这两句话的下一步完全不同：前者说明回滚干了它该干的事（收工），后者说明真正的故障在部署
// 那边（回去看部署日志），回滚只是把一份没跑起来的东西又收了一遍。
//
// 它同样**不是**健康检查：只连回环、只问「答不答应」，不重试、不压测、不看业务语义。
// 与 `StoppedProbe` 的差别只有一条：期望是**正的** —— 回滚前服务本来就该是通的。
type ServingProbe struct {
	// Ran 这次到底问没问（没记健康目标 ⇒ false，此时 Reason 说明为什么）。
	Ran bool
	// OK 至少有一个目标**确认在应答 HTTP**。false 只表示「没能确认」，
	// 不等于「当时一定是坏的」（可能只是旧会话没记路径）。
	OK bool
	// Lines 逐目标一句人话（成功也要说，否则用户不知道问了什么）。
	Lines []string
	// Reason 没问成的原因（Ran=false 时才有意义）。
	Reason string
	// Ports 实际探测的端口（去重、截断之后）。
	Ports []int
	// Serving 应答了 HTTP 的目标数 —— 只有它才能说「这套服务当时是通的」。
	Serving int
	// Listening TCP 连得上的目标数（含 Serving）。两者不等 ⇒ 有人在听但没在服务。
	Listening int
}

// ProbeServingTargets 在回滚**之前**问一句「这些目标现在答不答应」（v0.56.140）。
//
// 三种结局分开写，因为对用户意味着不同的下一步：
//
//	· 连不上              ⇒ 回滚前它就不通：真正的故障在部署那边，回滚只是收尾
//	· 连得上且带 HTTP 路径 ⇒ 再 GET 一次：应答了就是「当时这套服务是通的」（回滚掉了能用的东西）
//	· 连得上但没有路径     ⇒ 只能说「当时有人占着」，不冒充知道是这套服务（与 D84 同一条纪律）
func ProbeServingTargets(targets []Target, dial DialFunc, get HTTPFunc) ServingProbe {
	unique := make([]Target, 0, len(targets))
	seen := make(map[int]bool, len(targets))
	for _, target := range targets {
		if target.Port <= 0 || target.Port > 65535 || seen[target.Port] {
			continue
		}
		seen[target.Port] = true
		unique = append(unique, target)
	}
	if len(unique) > probeMaxPorts {
		unique = unique[:probeMaxPorts]
	}
	if len(unique) == 0 {
		return ServingProbe{Reason: "这次会话没留下可探测的健康目标（准备阶段没认出端口/路径）—— 回滚前通不通说不清"}
	}
	if dial == nil {
		dial = net.DialTimeout
	}
	lines := make([]string, 0, len(unique)+1)
	ports := make([]int, 0, len(unique))
	listening := 0
	serving := 0
	for _, target := range unique {
		text := strconv.Itoa(target.Port)
		ports = append(ports, target.Port)
		conn, err := dial("tcp", "127.0.0.1:"+text, probeTimeout)
		if err != nil {
			lines = append(lines, "⚠ 端口 "+text+" 连不上 —— 回滚之前它就不通（这套部署当时没在服务）")
			continue
		}
		_ = conn.Close()
		listening++
		if target.Path == "" || get == nil {
			lines = append(lines, "· 端口 "+text+" 有人在听，但这次会话没记 HTTP 路径 —— 只能说当时有人占着，不能确认是这套服务")
			continue
		}
		code, httpErr := get("http://127.0.0.1:"+text+target.Path, probeTimeout)
		if httpErr != nil || code <= 0 {
			lines = append(lines, "⚠ 端口 "+text+" 能连上，但 HTTP 没有应答 —— 进程在，只是当时没在服务（或它不是 HTTP）")
			continue
		}
		serving++
		lines = append(lines, "✓ 端口 "+text+" 应答 HTTP "+strconv.Itoa(code)+"（"+target.Path+"）—— 回滚之前这套服务是通的")
	}
	switch {
	case serving > 0:
		lines = append(lines, "⇒ 这次回滚收掉的是一套当时还能应答的部署 —— 回滚干了它该干的事；要再把它拉起来就重新部署一次。")
	case listening > 0:
		lines = append(lines, "⇒ 当时有人在听，但确认不了是不是这套服务 —— 别据此断定「回滚前它坏了」，也别据此断定它是好的。")
	default:
		lines = append(lines, "⇒ 回滚之前这些端口就没人应答 —— 真正的故障多半在部署那边（回去看部署日志），回滚只是把一份没跑起来的东西又收了一遍。")
	}
	return ServingProbe{Ran: true, OK: serving > 0, Lines: lines, Ports: ports, Serving: serving, Listening: listening}
}
