package web

// v0.56.78：**「打开应用」指向前端**（用户原话见 `handoff/CURRENT.md`）：
// 点界面上的「打开应用」打开的是后端 API 48080，而不是前端 8080。
//
// # 成因（一手现场，`~/.deployfix/sessions/sf8f9a74d25/transcript.jsonl`）
//
// 界面那个按钮读的是 `endpoints`，而 `endpoints` 来自
// `intake.accessPoints(profile)` —— 它**只遍历 `profile.HealthTargets`**。
// 这一次会话里 agent 只调了 `wait_service_ready(port=48080)`，前端 8080 只出现在
// `http_probe http://127.0.0.1:8080/` 里 ⇒ `endpoints` 只有 48080 ⇒ 界面只出一个按钮。
//
// # 这一层做什么
//
// 把工具注册中心的 `Execute` 包一层**只读观察**（见 `portObserverRegistry`）：
// 「真跑通过」的端口（`wait_service_ready` 成功 / `http_probe` 成功且指向宿主可达地址）
// 进本会话的采集器；再并上 `profile.HealthTargets` 里**宿主可达**的那批（口径照
// `intake.accessPoints` 的 `hostSide` 那几行）。结果以**新顶层键** `access_points`
// 发布（`internal/web/run.go`），**绝不动 `project` / `facts` / `endpoints`**。
//
// ⚠ 三条硬边界（碰了就红，见 `docs/dev/go-architecture.md` §10.4）：
//  1. `accessPoints()`（intake）的 12 键口径与顺序**一个字节都不动** —— `detect` / `webapi`
//     金标逐字节冻着；
//  2. `Execute` 的**返回值原样透传**（`ToolResult` 的返回内容不许改、不许新增 `Emit`）——
//     这一层只看不改，`calls` 台账（`internal/tools` 域）逐笔比对不受影响；
//  3. **排序在前端做**（`index.html` 的 `orderAccessPoints`）—— Go 侧只填 `kind` 这个**粗分类**
//     （`frontend` / `api` / `infra`），它只出现在新键 `access_points` 里，不发射任何新输出。

import (
	"net/url"
	"os"
	"strings"
	"sync"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// AccessPointsFile 会话目录里的访问点 sidecar（`<sessionDir>/access_points.json`）。
//
// 与 `attachments.json`（`attach.go`）同一份写盘风格：`pyjson.Indent` 整份重写、
// 2 空格缩进、`0o644`。**这是新文件**，不在任何金标里。
const AccessPointsFile = "access_points.json"

// frontendPorts 是"这一类端口**在没有更强证据时**大概是给人看的前端"的粗判据（端口号启发式）。
//
// ⚠ **只在没有更强证据时用**（v0.56.105 改）：判据顺序现在是
// 「前端配置点名的后端地址（role）→ 基础设施服务名 → 这张端口表」。
// 之前这张表**排在最前面**，于是 `ruoyi` 那种"后端就在 8080"的项目被整条判成 frontend ——
// 用户卡片上「打开」指向的是后端（用户报的第 2 条），而 8080 恰恰是这张表里的第一个值。
//
// 这张表**只喂 `kind` 这个粗分类**（前端拿到它把前端类端口排到最前）；
// 真正的排序权重在前端（`FRONTEND_PORTS` / `orderAccessPoints`）。
var frontendPorts = map[int]bool{80: true, 8080: true, 8000: true, 3000: true, 4173: true, 5173: true, 8081: true}

// accessRoleBackend 标"这个端口是**前端配置里点名的后端地址**"（`vite proxy target` / `*_BASE_API`）。
//
// 这是判 `kind` 最硬的一条证据：端口号会骗人（8080 既可能是前端也可能是 Spring），
// 而"前端把 `/dev-api` 代理到这个端口"是项目自己写下的、明确的角色声明。
const accessRoleBackend = "backend"

// hostReachableURL 只收**宿主可达**的地址：本机回环 / 本机通配 / localhost 名字。
//
// 为什么必须筛（用户报的正是"点不开"）：`http_probe` 完全可能探的是 compose 网络里的
// 服务名（`http://server:48080`）或 k8s 集群内地址 —— 那种地址在**用户的浏览器里打不开**，
// 收进来就是把一个点不开的链接摆到第一眼（`accessPoints` 的注释里那句"拿不准就不给"）。
func hostReachableURL(rawURL string) (int, bool) {
	text := strings.TrimSpace(rawURL)
	if text == "" {
		return 0, false
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Host == "" {
		return 0, false
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "127.0.0.1", "localhost", "0.0.0.0", "::1", "[::1]":
	default:
		return 0, false
	}
	port := 0
	if text := parsed.Port(); text != "" {
		port = pyIntOrZero(text)
	}
	if port == 0 {
		// 没写端口 = scheme 的默认端口（`http://127.0.0.1/` ⇒ 80）。
		if parsed.Scheme == "https" {
			port = 443
		} else {
			port = 80
		}
	}
	if port <= 0 {
		return 0, false
	}
	return port, true
}

// portCollector 是**会话级**的端口采集器（`LiveSession` 上那一格）。
//
// 同一时刻只有一条会话用它（`LiveSession.portMu`）；跨会话不会串 —— 采集器是**每会话一份**。
type portCollector struct {
	mu      sync.Mutex
	ports   []int          // 保序去重（首次成功出现的顺序）
	labels  map[int]string // 端口 → 服务标签（`HealthTargets.ComposeService`，没有则空）
	schemes map[int]string // 端口 → 协议（种子给的；没有则按端口兜底）
	roles   map[int]string // 端口 → 角色（`backend` = 前端配置里点名的那个后端地址）
	method  string         // 部署形态（`kind` 的兜底值）
}

// portsSnapshot 是本会话采集器里的**端口快照**（保序；没启用 / 空 ⇒ nil）。
//
// v0.56.84：终局对账（「它真的在跑吗」）要读这一格 —— 那批端口是
// `wait_service_ready` / `http_probe` **真跑通过**才进集合的（`observe` 只收 `result.OK`），
// 所以"端口在快照里"就是"这个端口真的应过"的硬证据。**只读一个投影，不改采集口径。**
func (c *portCollector) portsSnapshot() []int {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.ports) == 0 {
		return nil
	}
	out := make([]int, len(c.ports))
	copy(out, c.ports)
	return out
}

// PortSnapshot 取本会话**真跑通过**的端口快照（没启用 ⇒ nil）。
func (s *LiveSession) PortSnapshot() []int { return s.portCollector().portsSnapshot() }

// validPort 过滤掉不可能真打开的端口（`accessPoints` 里同样的 `port <= 0` 口径）。
func validPort(port int) bool { return port > 0 && port <= 65535 }

// seedWith 把一批候选并进采集器（**保序、去重、先到先得**；已见过的端口补标签）。
func (c *portCollector) seedWith(points []accessPointCandidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.labels == nil {
		c.labels = map[int]string{}
	}
	if c.schemes == nil {
		c.schemes = map[int]string{}
	}
	if c.roles == nil {
		c.roles = map[int]string{}
	}
	for _, point := range points {
		if !validPort(point.port) {
			continue
		}
		if point.label != "" {
			if _, seen := c.labels[point.port]; !seen {
				c.labels[point.port] = point.label
			}
		}
		if point.scheme != "" {
			if _, seen := c.schemes[point.port]; !seen {
				c.schemes[point.port] = point.scheme
			}
		}
		if point.role != "" {
			if _, seen := c.roles[point.port]; !seen {
				c.roles[point.port] = point.role
			}
		}
		if c.seen(point.port) {
			continue
		}
		c.ports = append(c.ports, point.port)
	}
}

// seen 端口是不是已经在集合里（调用方持锁）。
func (c *portCollector) seen(port int) bool {
	for _, item := range c.ports {
		if item == port {
			return true
		}
	}
	return false
}

// accessPointCandidate 是采集器里的一条候选（`access_points` 元素的原料）。
type accessPointCandidate struct {
	label string
	port  int
	// scheme 是**种子带进来的**协议（`intake.accessPoints` 给 443/8443 发 `https://`）。
	// 观察来的端口没有这一格 ⇒ 空串，由 `schemeForPort` 兜底。
	scheme string
	// role 是**角色声明**（目前只有 `accessRoleBackend`）：这个端口是前端配置里
	// 点名的后端地址。观察来的端口没有这一格（空串）。
	role string
}

// observe 从一次**成功**的工具调用里取端口（失败调用**一条都不收**）。
//
// `wait_service_ready` 成功 ⇒ `args["port"]`；`http_probe` 成功 ⇒ `args["url"]` 的 host+port
// （只收宿主可达的，其余跳过）。其它工具 / 参数缺 / 结果 `OK=false` ⇒ 什么都不做。
func (c *portCollector) observe(name string, args *pyjson.Object, result tools.ToolResult) {
	if c == nil || !result.OK || args == nil {
		return
	}
	switch name {
	case "wait_service_ready":
		port, _ := args.Get("port")
		c.seedWith([]accessPointCandidate{{port: pyIntOrZero(port)}})
	case "http_probe":
		raw, _ := args.Get("url")
		if port, ok := hostReachableURL(pyStrOr(raw)); ok {
			c.seedWith([]accessPointCandidate{{port: port}})
		}
	}
}

// portsOf 是 `accessPoints(profile)` 的输出端口序列（宿主可达的那些）。
//
// **协议从种子那条 url 上读**（`intake.accessPoints` 给 443/8443 发 `https://`）——
// 本层**不另抄一份 https 端口表**：抄了就是两处判据（第 198 条），而且后端那份哪天改了
// 这里会静默走偏。
func portsOf(points []any) []accessPointCandidate {
	out := make([]accessPointCandidate, 0, len(points))
	for _, entry := range points {
		object, ok := entry.(*pyjson.Object)
		if !ok {
			continue
		}
		raw, _ := object.Get("port")
		port := pyIntOrZero(raw)
		if port <= 0 {
			continue
		}
		scheme := ""
		if parsed, err := url.Parse(pyStrOr(objectField(object, "url"))); err == nil {
			scheme = parsed.Scheme
		}
		out = append(out, accessPointCandidate{
			label: pyStrOr(objectField(object, "label")), port: port, scheme: scheme})
	}
	return out
}

// schemeForPort 取一个端口的协议：**种子给的优先**，否则按端口兜底。
//
// 兜底表只有 443/8443 —— 与 `intake` 的 `_HTTPS_PORTS` 同值（观察来的端口绝大多数是
// `http_probe` 真探过的 `http://`，那一路本来就该是 http；443 是个例外）。
func (c *portCollector) schemeForPort(port int) string {
	if scheme := c.schemes[port]; scheme != "" {
		return scheme
	}
	if port == 443 || port == 8443 {
		return "https"
	}
	return "http"
}

// kindForAccessPoint 给一条访问点填**粗分类**（`frontend` / `api` / `infra`）。
//
// 判据是**三级、由硬到软**（v0.56.105 改成这个顺序）：
//  1. `role == accessRoleBackend` —— 前端配置里点名的后端地址，项目自己写下的角色声明，
//     比端口号硬（`ruoyi` 的后端就在 8080，而 8080 在 `frontendPorts` 里）；
//  2. 服务标签是基础设施（`intake.IsInfraService`：mysql / redis / nginx …）；
//  3. 端口号在 `frontendPorts` 里。
//
// 认不出 = `api`（既不冒充前端，也不冒充基础设施）。
func kindForAccessPoint(port int, label string, role string) string {
	if role == accessRoleBackend {
		return "api"
	}
	if IsInfraServiceName(label) {
		return "infra"
	}
	if frontendPorts[port] {
		return "frontend"
	}
	return "api"
}

// kindFromSidecar 取 sidecar 里那条 `kind`：**合法就照用**，否则按端口/标签重算。
//
// 为什么不能重算：`endpointsFromAccessPoints` 只剩端口号与标签，而把 `ruoyi` 的 8080
// 判对靠的是 `role`（只有采集那一刻知道）—— 重算会把写对的 `api` 又算回 `frontend`，
// 于是列表接口上「打开」继续指后端（用户报的第 2 条正是这一环丢的）。
func kindFromSidecar(raw string, port int, label string) string {
	switch raw {
	case "frontend", "api", "infra":
		return raw
	}
	return kindForAccessPoint(port, label, "")
}

// IsInfraServiceName 是"这个服务标签是不是基础设施"的**只读**判定（薄转发 `intake`）。
//
// 为什么转发而不是自己再抄一张表：那张表在 `internal/intake/entryport.go`，界面那份 JS 表
// 与它由 `tests/test_ui_views.py::test_entry_port_table_matches_backend` **两侧对账** ——
// 抄第二份就是等着漂移（§10.4 第 198 条）。
func IsInfraServiceName(label string) bool { return intake.IsInfraService(label) }

// accessPointsFor 把采集器里的端口算成 `access_points`（**保序**；排序交给前端）。
//
// 元素与 `endpoints` **同形**（`{label, port, url, kind}`），外加 `kind` 这个粗分类。
// 一个端口都没有 ⇒ 回 nil（调用方据此**根本不放这一格**）。
func (s *LiveSession) accessPointsFor() []any {
	collector := s.portCollector()
	if collector == nil {
		return nil
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	out := make([]any, 0, len(collector.ports))
	for _, port := range collector.ports {
		label := collector.labels[port]
		scheme := collector.schemeForPort(port)
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("label", label),
			pyjson.F("port", port),
			pyjson.F("url", scheme+"://localhost:"+itoa(port)),
			pyjson.F("kind", kindForAccessPoint(port, label, collector.roles[port])),
		))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// accessPointsOrNil 取"要发布的那一份 `access_points`"（**空 ⇒ nil**）。
//
// 「空 ⇒ nil」是"既有路径零行为变化"的落点：一个端口都没有的会话（k8s / systemd 形态、
// 或还没跑过任何成功工具）产出的 payload **连这个键都不出现**，与 v0.56.77 逐字节相同。
func (s *LiveSession) accessPointsOrNil() []any {
	if points := s.accessPointsFor(); len(points) > 0 {
		return points
	}
	return nil
}

// seedAccessPoints 是**采集的初始种子**（`runSessionInner` 在 `PrepareProject` 之后调一次）。
//
// 为什么必须种：`endpoints` 那条链只遍历 `profile.HealthTargets`，而采集器如果只靠
// "工具真的跑成功过"来填，那么**一个 `http_probe` 都没跑过的会话**集合是空的 ⇒
// 界面会退回只有主端口那一个按钮（正是用户报的现象）。种子 + 观察，两条路都要有。
// ⚠ **v0.56.82 起这里不再落盘**（`writeFile` 参数保留只为不惊动接线守卫
// `TestAccessPointsWiringIsInProductionPaths` 与既有调用点）。为什么必须移到收尾写：
// 起跑这一刻"真跑通过的端口"一个都还没有（那次会话起手 `D:\yudao` 是空目录
// ⇒ 种子必然为空）—— 只在起跑写 = `access_points.json` 在真机上**从来没落过盘**
// （实测 12 条会话、0 个 sidecar）。落盘改到 `publishAccessPointsSidecar`（会话收尾）。
func (s *LiveSession) seedAccessPoints(profile *models.ProjectProfile, sessionDir string,
	writeFile func(path string, text string) error) {
	_ = writeFile // v0.56.82：落盘移到收尾（见上）—— 参数保留是为了不惊动接线守卫。
	if profile == nil {
		return
	}
	// 口径照 `intake.accessPoints` 的 `hostSide` 那几行：`local` / `script` / `deps` 全部，
	// `compose` / `dockerfile` 只收 `Origin == "ports"`（宿主端口映射；`expose:` 是镜像内部端口）。
	// 直接复用 `intake.AccessPoints` 而不是再抄一遍判据（第 198 条），并顺手把 `label`
	// （`ComposeService`）与 `https` 端口那套口径一起继承过来。
	points := portsOf(intake.AccessPoints(profile))
	s.ensurePortCollector(profile.DeployMethod, points)
}

// seedBackendTargets 把**前端配置里点名的后端地址**（`vite proxy target` / `*_BASE_API`）
// 也种进采集器，并标成 `accessRoleBackend`。
//
// 为什么必须种（用户报的第 2 条）：`ruoyi` 的后端就监听 8080，而 8080 恰好在那张
// `frontendPorts` 启发式表里 —— 只看端口号会把**后端**认成前端，卡片上「打开」于是
// 指向后端（打开是登录页，不是应用）。项目自己在前端配置里写下的
// `target: 'http://localhost:8080'` 是一句明确的角色声明，比端口号硬。
// （`CollectRequiredServices` 的 `backendHintOf` 用的是同一份 `intake.ProxyTargets`。）
//
// 幂等、只补不覆盖（`seedWith` 保序去重）；`Port == 0` 的（URL 里没写端口）**跳过** ——
// 不拿协议默认值补，那会凭空造出一个"后端在 80"。
func (s *LiveSession) seedBackendTargets(root string, intakeOps intake.Deps) {
	if s == nil || root == "" {
		return
	}
	points := []accessPointCandidate{}
	for _, target := range intakeOps.ProxyTargets(root) {
		if target.Port <= 0 {
			continue
		}
		// ⚠ v0.56.105：**基础设施端口有意不进 `access_points`**（中间件 3307/6379 那些）。
		//
		// 客户端的链接不该出现在"打开应用"的候选里 —— 进候选就等于把 mysql 的地址
		// 摆在用户面前点。这里只种**前端配置点名的后端端口**（role=backend，界面上归
		// "API" 那一档、排在前端后面）；中间件那一路走 `middlewaresOf` 自己的面，
		// 与这一格无关。**以后别"顺手补上"**：那样卡片上会多出几个点不开的入口。
		points = append(points, accessPointCandidate{port: target.Port, role: accessRoleBackend})
	}
	if len(points) == 0 {
		return
	}
	s.ensurePortCollector("", points)
}

// publishAccessPointsSidecar 是会话收尾那一笔：把采集到的访问点落成 sidecar
// （`<sessionDir>/access_points.json`）。
//
// 与 `RunSession` 写 `bg_pids.json` 同一条回落链；**空集合 ⇒ 一个文件都不写**
// （与"空集合时 `access_points` 这个键根本不出现"同一口径）。
//
// v0.56.82 修的正是这里：v0.56.78 只在起跑时写过一次，
// 而"真跑通过的端口"要到会话中后段才进集合 ⇒ 真机上 sidecar 从来没落过盘
// （实测 `~/.deployfix/sessions/*/access_points.json` = 0 个，12 条会话全无）。
func (s *LiveSession) publishAccessPointsSidecar(sessionDir string,
	writeFile func(path string, text string) error) {
	if sessionDir == "" {
		return
	}
	if writeFile == nil {
		writeFile = osWriteFile
	}
	published := s.accessPointsOrNil()
	if published == nil {
		return
	}
	if text := sidecarText(published); text != "" {
		_ = writeFile(hostpath.Concat(sessionDir, AccessPointsFile), text)
	}
}

// endpointOf 把一条候选折成 `{label,port,url,kind}`（`access_points` 元素形状）。
func endpointOf(candidate accessPointCandidate, kind string) any {
	return pyjson.NewObjectFrom(
		pyjson.F("label", candidate.label),
		pyjson.F("port", candidate.port),
		pyjson.F("url", candidate.scheme+"://localhost:"+itoa(candidate.port)),
		pyjson.F("kind", kind),
	)
}

// endpointsFromAccessPoints 把一份 `access_points` sidecar 折成 `[{label,port,url,kind}]`。
//
// 用途（v0.56.82 第 ③ 件）：`GET /api/v1/deployed` 的响应上**非空才加**那个顶层键 ——
// 于是「我的项目」列表行也能显示前端入口（用户报的「打开应用」指向后端 48080 那一类）。
//
// 三条判据（与 `observe` 那条链**同一口径**，不是另抄一份）：
//  1. 端口合法（`validPort`）；
//  2. **宿主可达**（`hostReachableURL`）—— sidecar 是磁盘上的文件，可能被手改/被旧版本写坏；
//     读回来时不筛，就会把一个点不开的链接摆到"打开应用"上；
//  3. 协议照 sidecar 里那条 url 的 scheme 还原（443/8443 的 `https://` 不许退化成 http）；
//  4. `kind` 照 sidecar 里那一格还原（**合法的就照用，不重算** —— 采集那一刻知道 `role`，
//     这里只剩端口号与标签，重算会把 `ruoyi` 的 8080 后端又算回 `frontend`）；
//  5. `backend`（前端配置点名的后端端口）里的端口**一律纠成 `api`** —— 老 sidecar 里
//     写错的 `kind` 就地在读的时候纠正，于是**不用重新部署**，那张卡片的「打开」也能指回前端。
//
// 一条都没有 ⇒ nil（调用方据此**根本不放这一格**）。
func endpointsFromAccessPoints(points []any, backend map[int]bool) []any {
	out := []any{}
	for _, entry := range points {
		object, ok := entry.(*pyjson.Object)
		if !ok {
			continue
		}
		port := pyIntOrZero(objectField(object, "port"))
		if !validPort(port) {
			continue
		}
		parsed, err := url.Parse(pyStrOr(objectField(object, "url")))
		if err != nil || parsed.Host == "" {
			continue
		}
		if _, reachable := hostReachableURL(parsed.String()); !reachable {
			continue
		}
		label := pyStrOr(objectField(object, "label"))
		kind := kindFromSidecar(pyStrOr(objectField(object, "kind")), port, label)
		if backend[port] {
			// v0.56.105：前端配置里点名的后端端口 ⇒ `api`（**压过 sidecar 里写错的 kind**）。
			kind = "api"
		}
		out = append(out, endpointOf(accessPointCandidate{
			label: label, port: port, scheme: parsed.Scheme}, kind))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// deployedRowEndpoints 读**这一行对应那条会话**的 `access_points` sidecar，折成
// `[{label,port,url,kind}]`（读不到 / 空 ⇒ nil ⇒ 调用方根本不放那个键）。
//
// 会话怎么定位：`row.session_id`（辅助 `row.log_hint` —— 老登记可能只有后者）。
// 两者都没有 ⇒ nil（不猜、不扫别的会话）。
//
// 为什么读 sidecar 而不是读终局 payload：`GET /api/v1/deployed` 是**独立于会话**的一条列表
// 请求，它手上只有 `deployed.json` 那一行；sidecar 正是"那次部署真探通过哪些端口"的落点。
//
// 这个两参版本不带"后端端口纠正表"（老调用点 / 单测用它）。生产走
// `deployedRowEndpointsWith`，把 `row.root` 上前端点名的后端端口传进去。
func deployedRowEndpoints(home string, row map[string]any) []any {
	return deployedRowEndpointsWith(home, row, nil)
}

// deployedRowEndpointsWith 是带"后端端口纠正表"的那一版（`backend` 可为 nil）。
func deployedRowEndpointsWith(home string, row map[string]any, backend map[int]bool) []any {
	sessionDir := deployedSessionDir(home, row)
	if sessionDir == "" {
		return nil
	}
	raw, err := os.ReadFile(hostpath.Concat(sessionDir, AccessPointsFile))
	if err != nil {
		return nil
	}
	parsed, err := pyjson.Decode(raw)
	if err != nil {
		return nil
	}
	items, ok := parsed.([]any)
	if !ok {
		return nil
	}
	return endpointsFromAccessPoints(items, backend)
}

// backendPortsOf 算"前端配置里点名的后端端口"（`vite proxy target` / `*_BASE_API`）。
//
// 用途有两个：① 会话起跑时种进采集器（`seedBackendTargets`）；② 列表行读**老 sidecar**
// 时就地纠正写错的 `kind`（v0.56.105 之前把 `ruoyi` 的 8080 后端标成了 `frontend`）——
// 有了 ② 那一条，**不用重新部署**那张卡片的「打开」也能指回前端。
//
// 读盘失败 / 没装探测器 / 没有配置 ⇒ nil（`backend[port]` 对 nil 安全）。
func backendPortsOf(intakeOps intake.Deps, root string) map[int]bool {
	if root == "" || intakeOps.DetectFS == nil {
		return nil
	}
	out := map[int]bool{}
	for _, target := range intakeOps.ProxyTargets(root) {
		if target.Port > 0 {
			out[target.Port] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// deployedSessionDir 从登记行里解析会话目录（`<datahome>/sessions/<id>`）。
//
// 优先 `session_id`；没有就回落 `log_hint`（形如 `~/.deployfix/sessions/<id>/logs`）——
// 两条路的**产出形状一致**（都是会话目录），任一条能认出来即可。
func deployedSessionDir(home string, row map[string]any) string {
	if row == nil {
		return ""
	}
	if id := pyStrOr(row["session_id"]); id != "" {
		return hostpath.Concat(hostpath.Concat(home, "sessions"), id)
	}
	return sessionDirFromLogHint(home, pyStrOr(row["log_hint"]))
}

// sessionDirFromLogHint 把一条 `log_hint` 折成会话目录（**纯字符串运算**，不碰磁盘）。
//
// 认两种形态：
//   - `~/.deployfix/sessions/<id>/logs`（真机登记就是它）—— `~/.deployfix` 是**数据目录的
//     固定默认位置**，按注入进来的 `home` 重写（不能靠 `os.UserHomeDir` 猜：那读的是进程
//     当前用户，与本次调用的 `home` 可能不是一个）；
//   - 已经是绝对路径（例如 Windows 上回填写成 `C:\Users\x\.deployfix\sessions\<id>\logs`）
//     —— **原样用**（只把分隔符统一），不去重写前缀。
//
// 认不出（没有 `/logs` 尾巴 / 空串）⇒ 空串（不猜、不扫别的会话）。
func sessionDirFromLogHint(home, hint string) string {
	if strings.TrimSpace(hint) == "" {
		return ""
	}
	cleaned := strings.TrimRight(strings.ReplaceAll(hint, "\\", "/"), "/")
	if !strings.HasSuffix(cleaned, "/logs") {
		return ""
	}
	sessionDir := strings.TrimSuffix(cleaned, "/logs")
	const defaultHome = "~/.deployfix"
	if sessionDir == defaultHome {
		return ""
	}
	if strings.HasPrefix(sessionDir, defaultHome+"/") {
		rest := strings.TrimPrefix(sessionDir, defaultHome+"/")
		if isAbsolutePath(rest) {
			return rest
		}
		return hostpath.Concat(home, rest)
	}
	return sessionDir
}

// isAbsolutePath 判一条**已统一成 `/` 分隔**的路径是不是绝对路径。
//
// 两种形态都认：POSIX 的 `/x`，与 Windows 的 `C:/x` / `C:x`（盘符）。
func isAbsolutePath(path string) bool {
	if strings.HasPrefix(path, "/") {
		return true
	}
	if len(path) >= 2 && path[1] == ':' {
		letter := path[0]
		return (letter >= 'a' && letter <= 'z') || (letter >= 'A' && letter <= 'Z')
	}
	return false
}

// sidecarText 把一份 JSON 折成落盘文本（与 `attach.go::saveComponents` 同一形状：
// `pyjson.Indent` + 2 空格）。折不出来 ⇒ 空串（调用方写一个空文件也不算错，但宁可别写）。
func sidecarText(value any) string {
	text, err := pyjson.Indent(value, "  ")
	if err != nil {
		return ""
	}
	return text
}
