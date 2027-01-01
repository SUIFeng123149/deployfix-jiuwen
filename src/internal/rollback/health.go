package rollback

import (
	"net"
	"strconv"
	"time"
)

type DialFunc func(network string, address string, timeout time.Duration) (net.Conn, error)

type StoppedProbe struct {
	Ran     bool
	OK      bool
	Lines   []string
	Reason  string
	Ports   []int
	Serving int
}

type Target struct {
	Port     int
	Path     string
	Origin   string
	Baseline string
}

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

type ServingProbe struct {
	Ran bool
	OK  bool
	// Lines 逐目标一句人话（成功也要说，否则用户不知道问了什么）。
	Lines []string
	// Reason 没问成的原因（Ran=false 时才有意义）。
	Reason string
	// Ports 实际探测的端口（去重、截断之后）。
	Ports     []int
	Serving   int
	Listening int
}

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
