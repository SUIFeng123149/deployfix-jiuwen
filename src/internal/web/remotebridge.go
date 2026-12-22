package web

// 远端会话桥（参考实现 `web/app.py::_RemoteBridge` + `_REMOTE_BRIDGES` + `_prune_remote_bridges`）。
//
// 为什么单独一层而不是直接调 `connections.Deploy`：那个函数是"跟随到结束"的**阻塞**模型，
// 而 UI 需要"先返回一个 id、再流式看事件、随时点审批、随时停"。这一层把两件事对上：
//
//   - 后台 goroutine 跑编排线（`connections.Deploy`），`OnEvent` 把事件推进缓冲；
//   - `Decide` 回调**阻塞等本机 UI 的审批结果**（超时 / 停止跟随 → 拒绝）——与本地
//     `LiveSession.RequestApproval` 同语义：审批有超时/取消两条竞态路径，"请求已过期"是正常结果。
//     **T3/danger 不在这里判**：那由策略层保证（`connections.MakeApprovalPolicy`）；
//   - 事件缓冲复用 P3 第一块冻结的 `httpapi.RemoteStream`（`?after=` 补发 + `_remote_done` 收尾帧），
//     于是 SSE 的帧字节只有一个实现（第 198 条），本层不重造帧格式。
//
// ⚠ **这一层会真出网 / 真 ssh**（生产 `Wiring` 全零 = 真 `remote.OpenChannel`）。离线验收
// （`acceptance/51`）与单测注入**协议级假通道**；"必须真 ssh 才能验"的那一段如实标注。

import (
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 三个窗口（与参考实现一字不差）。
const (
	// RemoteBridgeApprovalTTL 无人应答的审批多久自动拒绝（与本地一致）。
	RemoteBridgeApprovalTTL = 300.0
	// RemoteBridgeBufferMax 事件环形缓冲上限（只保留尾部，避免长会话吃内存）。
	RemoteBridgeBufferMax = 2000
	// RemoteBridgeTTL 结束后保留多久（供 UI 拉最终结果）。
	RemoteBridgeTTL = 1800.0
	// RemoteBridgeMax 桥数量兜底上限（超过就回收**已完成**的最老的）。
	RemoteBridgeMax = 20
)

// RemoteDeployDeps 是远端编排链的注入面。
//
// **为什么必须能注入**：编排线在真机上要真 ssh（本机 Windows OpenSSH 在 DSH 沙箱的进程树里
// 被拦：`ssh -V` 返回 255 且零输出）。所以"三条端点 + 桥 + SSE + 审批回传"这一整段**离线可验**
// 的部分，只能靠**协议级假通道**跑；真通道那一段留给真机（`acceptance/36` 只打校验阶段，
// `acceptance/51` 用假通道跑全链）。
type RemoteDeployDeps struct {
	// Registry 取已登记目标（nil → 生产：`connections.Deps.GetRemote` + 数据目录）。
	Registry func(name string, config map[string]any) (connections.Entry, error)
	// Wiring 编排线的注入面（零值 = 真 ssh / 真时钟）。
	Wiring connections.DeployWiring
	// Deploy 覆盖整条编排线（nil → `Deps.DeployEntry(entry, options, wiring)`）。
	// 验收用它换成"确定性结果"，从而单独验桥的生命周期（事件缓冲 / 审批阻塞 / 停止 / 收尾帧）。
	Deploy func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult
}

// RemoteBridge 一条"远端会话"在本机侧的桥。
type RemoteBridge struct {
	// ID 桥 id（`r` + 10 位十六进制 —— 与参考实现的 `r{uuid4().hex[:10]}` 同形）。
	ID string
	// Connection 已登记目标的名字（**注册表归一化之后**的那个，与参考实现一致）。
	Connection string
	// Location 远端项目位置。
	Location string

	stream *httpapi.RemoteStream

	mu        sync.Mutex
	stopCh    chan struct{}
	approvals map[string]*remoteApproval
	order     []string
	result    *pyjson.Object
	errText   string
	done      bool
	stopped   bool
	startedAt float64
	finished  float64
	mission   string

	options connections.DeployOptions

	entry  connections.Entry
	wiring connections.DeployWiring
	deploy func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult
	now   func() float64
	newID func(int) string
}

// remoteApproval 一条待裁决的审批（参考实现 `_RemoteBridge.approvals[request_id]` 那个 dict）。
//
// `settled` = 这条询问**已经有结论**（UI 应答 / 超时 / 停止跟随）——参考实现在结论落定后
// 把 `record["resolved"]` 置真，于是**迟到的 `resolve` 返回 False**（"请求已过期"是正常结果）。
type remoteApproval struct {
	record   *pyjson.Object
	waiter   chan struct{}
	allow    bool
	answered bool
	settled  bool
}

// Stream 桥的事件缓冲（`GET …/{bridge_id}/events` 直接消费它）。
func (b *RemoteBridge) Stream() *httpapi.RemoteStream { return b.stream }

// Done 桥是否已收尾。
func (b *RemoteBridge) Done() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.done
}

// Result 终局结果（未结束 → nil）。
func (b *RemoteBridge) Result() *pyjson.Object {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.result
}

// Approvals 当前审批记录（按插入序；`_remote_done` 帧里那一份的口径）。
func (b *RemoteBridge) Approvals() []any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.approvalListLocked()
}

// run 后台跑编排线（与 CLI 同一条代码路径：`connections.Deploy`）。
//
// 桥接层**不许崩引擎**：编排线自己不抛（失败折进 result），但装配/假件万一 panic 也要收尾 —
// 否则 SSE 永远不推 `_remote_done`，UI 会一直转圈（参考实现的 `except Exception` 同理）。
func (b *RemoteBridge) run() {
	result := func() (out connections.RemoteDeployResult) {
		defer func() {
			if recovered := recover(); recovered != nil {
				out = connections.RemoteDeployResult{EndReason: "error",
					Error: "桥接层异常：" + recoverText(recovered)}
			}
		}()
		return b.deploy(b.entry, b.options, b.wiring)
	}()
	payload := result.ToDict()
	b.mu.Lock()
	b.result = payload
	b.errText = result.Error
	b.done = true
	b.finished = b.now()
	approvals := b.approvalListLocked()
	b.mu.Unlock()
	b.stream.Close(payload, result.Error, approvals)
}

// stop 请求停止：置标志 + 唤醒等待中的审批（远端会话由编排线自己收尾；UI 侧立即停止跟随）。
func (b *RemoteBridge) stop() *pyjson.Object {
	b.mu.Lock()
	if !b.stopped {
		b.stopped = true
		close(b.stopCh)
	}
	b.mu.Unlock()
	return pyjson.NewObjectFrom(
		pyjson.F("stopping", true),
		pyjson.F("bridge_id", b.ID),
	)
}

// resolve 复刻 `resolve(request_id, allow)`：未知/已过期的 `request_id` → false（**不报错**）。
func (b *RemoteBridge) resolve(requestID string, allow bool) bool {
	b.mu.Lock()
	entry, present := b.approvals[requestID]
	if !present || entry == nil || entry.settled {
		b.mu.Unlock()
		return false
	}
	entry.allow = allow
	entry.answered = true
	entry.settled = true
	entry.record.Set("allow", allow)
	close(entry.waiter)
	b.mu.Unlock()
	return true
}

// decide 复刻 `_decide`：**阻塞等本机 UI 的审批结果**（超时 / 停止跟随 → 拒绝）。
//
// 它在编排线的 goroutine 里被调用（`connections.DeployOptions.Decide`），所以这里阻塞
// **不会**卡住 HTTP 层：三条路由各打各的请求，审批回传走 `resolve`。
func (b *RemoteBridge) decide(params map[string]any) bool {
	requestID := pyStrOr(params["request_id"])
	if requestID == "" {
		requestID = b.newID(8)
	}
	record := pyjson.NewObjectFrom(
		pyjson.F("request_id", requestID),
		pyjson.F("tier", params["tier"]),
		pyjson.F("danger", pyTruthy(params["danger"])),
		pyjson.F("command", pytext.TruncateRunes(pyStrOr(params["command"]), 400)),
		pyjson.F("connection", b.Connection),
		pyjson.F("allow", nil),
		pyjson.F("resolved", false),
		pyjson.F("created_at", b.now()),
	)
	entry := &remoteApproval{record: record, waiter: make(chan struct{})}
	b.mu.Lock()
	b.approvals[requestID] = entry
	b.order = append(b.order, requestID)
	b.mu.Unlock()

	deadline := b.now() + RemoteBridgeApprovalTTL
	for {
		b.mu.Lock()
		settled := entry.settled
		stopped := b.stopped
		b.mu.Unlock()
		// **停止跟随也要跳出等待**（参考实现的循环条件是
		// `while record["allow"] is None and not self._stop_requested`）——
		// 少了这一条，`stopCh` 已关会让下面那个 select **立刻返回**、循环空转到超时
		// （300 秒；真机验收 `acceptance/51` ④.5 抓到的就是这个：桥永远不收尾）。
		if settled || stopped {
			break
		}
		remaining := deadline - b.now()
		if remaining <= 0 {
			break
		}
		slice := remaining
		if slice > 5 {
			slice = 5
		}
		timer := time.NewTimer(time.Duration(slice * float64(time.Second)))
		select {
		case <-entry.waiter:
		case <-b.stopCh:
		case <-timer.C:
		}
		timer.Stop()
	}

	b.mu.Lock()
	allow := false
	if entry.answered {
		allow = entry.allow
	}
	entry.settled = true
	record.Set("resolved", true)
	record.Set("allow", allow)
	b.mu.Unlock()
	return allow
}

// approvalListLocked 按**插入序**取全部审批记录（`_remote_done` 帧里的 `approvals`）。
func (b *RemoteBridge) approvalListLocked() []any {
	out := make([]any, 0, len(b.order))
	for _, requestID := range b.order {
		if entry, present := b.approvals[requestID]; present && entry != nil {
			out = append(out, entry.record)
		}
	}
	return out
}

// pushEvent 推一条事件进缓冲（**带环形上限**：只保留尾部 2000 条）。
func (b *RemoteBridge) pushEvent(event map[string]any) {
	b.stream.PushTrimmed(orderedEvent(event), RemoteBridgeBufferMax)
}

// say 复刻 `_say`：把编排线的进度句变成一条事件，界面才看得见。
//
// 为什么必须做：勾了「首次推送引擎」时要推 20MB 分发包 + 远端解压 + 远端自检，
// 这段时间如果一条日志都没有，用户看到的就是"点了没反应"。
func (b *RemoteBridge) say(message string) {
	if strings.TrimSpace(message) == "" {
		return
	}
	b.pushEvent(map[string]any{"type": "step", "seq": 0,
		"payload": map[string]any{"text": message}})
}

// ── 桥表（参考实现的 `_REMOTE_BRIDGES` / `_prune_remote_bridges`）──────────────────

// RemoteBridges 进程内的远端会话桥表。
type RemoteBridges struct {
	mu    sync.Mutex
	items map[string]*RemoteBridge
	order []string

	// LoadConfig `_load_cfg()`（每次新桥都重新读，与参考实现一致）。
	LoadConfig func() map[string]any
	// Registry 取已登记目标（生产 = `connections.Deps.GetRemote`）。
	Registry func(name string, config map[string]any) (connections.Entry, error)
	// Deploy 编排线本体（生产 = `connections.Deps.DeployEntry`）。
	Deploy func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult
	// Wiring 编排线的注入面。
	Wiring connections.DeployWiring
	// Now 时钟（秒）；nil → 真实时间。
	Now func() float64
	// NewID 桥 id 的随机源；nil → 真随机。
	NewID func(count int) string
}

// NewRemoteBridges 造一张空桥表。
func NewRemoteBridges() *RemoteBridges {
	return &RemoteBridges{items: map[string]*RemoteBridge{}}
}

// Start 复刻 `_RemoteBridge.start`：查目标 → 回收 → 建桥 → 起 goroutine → 回 id。
//
// 目标不在注册表里 → 交回 `*httpapi.RemoteRouteError{Status: 404}`（参考实现的
// `_RemoteStartError(str(exc), code=-32602, status=404)`）。
func (b *RemoteBridges) Start(name string, location string,
	body *pyjson.Object) (*pyjson.Object, error) {
	config := map[string]any{}
	if b.LoadConfig != nil {
		config = b.LoadConfig()
	}
	if b.Registry == nil || b.Deploy == nil {
		return nil, &httpapi.RemoteRouteError{Status: 500, Code: httpapi.InternalErrorCode,
			Message: "远端桥装配不全（Registry/Deploy 没接上）"}
	}
	entry, err := b.Registry(name, config)
	if err != nil {
		return nil, &httpapi.RemoteRouteError{Status: 404,
			Code: httpapi.InvalidParamsCode, Message: err.Error()}
	}
	b.prune()

	mission := pyStrDefault(pyjsonValue(body, "mission"), "bringup")
	// 界面把“首次部署 / 重新部署”分成两个选项；agent 协议只有 bringup 这一个部署托底。
	// 在这一层归一，既保留 UI 语义，也不扩大 stdio 协议面。
	if mission == "deploy" {
		mission = "bringup"
	}
	autoDeploy := true
	if value, present := body.Get("auto_deploy"); present {
		autoDeploy = pyTruthy(value)
	}
	bridge := &RemoteBridge{
		ID:         "r" + b.newID(10),
		Connection: entry.Name,
		Location:   location,
		stream:     httpapi.NewRemoteStream(),
		stopCh:     make(chan struct{}),
		approvals:  map[string]*remoteApproval{},
		startedAt:  b.now(),
		mission:    mission,
		entry:      entry,
		wiring:     b.Wiring,
		deploy:     b.Deploy,
		now:        b.now,
		newID:      b.newID,
	}
	bridge.options = connections.DeployOptions{
		Location: location,
		Mission:  mission,
		// `auto_deploy` 的默认是**真**（参考实现的 `bool(body.get("auto_deploy", True))`）。
		AutoDeploy:     &autoDeploy,
		OnEvent:        bridge.pushEvent,
		Decide:         bridge.decide,
		AutoAllowTier0: pyTruthy(pyjsonValue(body, "auto_allow_tier0")),
		Bootstrap:      pyTruthy(pyjsonValue(body, "bootstrap")),
		Bundle:         pyStrDefault(pyjsonValue(body, "bundle"), ""),
		Say:            bridge.say,
	}
	b.mu.Lock()
	b.items[bridge.ID] = bridge
	b.order = append(b.order, bridge.ID)
	b.mu.Unlock()

	go bridge.run()
	return pyjson.NewObjectFrom(
		pyjson.F("bridge_id", bridge.ID),
		pyjson.F("connection", entry.Name),
		pyjson.F("location", location),
		pyjson.F("mission", mission),
	), nil
}

// Get 取一条桥（`_REMOTE_BRIDGES.get(id)`）。
func (b *RemoteBridges) Get(bridgeID string) (*RemoteBridge, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	bridge, present := b.items[bridgeID]
	return bridge, present
}

// Events 是 `httpapi.Deps.RemoteEvents` 的生产实现（桥存在 → 交出它的缓冲）。
func (b *RemoteBridges) Events(bridgeID string) (*httpapi.RemoteStream, bool) {
	bridge, present := b.Get(bridgeID)
	if !present || bridge == nil {
		return nil, false
	}
	return bridge.Stream(), true
}

// Approve 是 `httpapi.Deps.RemoteSessionApprove` 的生产实现。
func (b *RemoteBridges) Approve(bridgeID string, requestID string, allow bool) (any, error) {
	bridge, present := b.Get(bridgeID)
	if !present || bridge == nil {
		return nil, &httpapi.RemoteRouteError{Status: 404,
			Code: httpapi.InvalidParamsCode, Message: "没有这个远端会话：" + bridgeID}
	}
	return pyjson.NewObjectFrom(pyjson.F("resolved", bridge.resolve(requestID, allow))), nil
}

// Stop 是 `httpapi.Deps.RemoteSessionStop` 的生产实现。
func (b *RemoteBridges) Stop(bridgeID string) (any, error) {
	bridge, present := b.Get(bridgeID)
	if !present || bridge == nil {
		return nil, &httpapi.RemoteRouteError{Status: 404,
			Code: httpapi.InvalidParamsCode, Message: "没有这个远端会话：" + bridgeID}
	}
	return bridge.stop(), nil
}

// StartRoute 是 `httpapi.Deps.RemoteSessionStart` 的生产实现。
func (b *RemoteBridges) StartRoute(name string, location string,
	body *pyjson.Object) (any, error) {
	return b.Start(name, location, body)
}

// prune 复刻 `_prune_remote_bridges`：TTL 过期 + 数量兜底（**只回收已结束的**）。
func (b *RemoteBridges) prune() {
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range append([]string{}, b.order...) {
		bridge := b.items[id]
		if bridge == nil {
			continue
		}
		bridge.mu.Lock()
		done, finished := bridge.done, bridge.finished
		bridge.mu.Unlock()
		if done && now-finished > RemoteBridgeTTL {
			delete(b.items, id)
			b.order = removeString(b.order, id)
		}
	}
	if len(b.items) <= RemoteBridgeMax {
		return
	}
	// 兜底：完成的最先回收（按 started_at 从早到晚）。
	ids := append([]string{}, b.order...)
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && b.startedAtOf(ids[j]) < b.startedAtOf(ids[j-1]); j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
	for _, id := range ids {
		if len(b.items) <= RemoteBridgeMax {
			break
		}
		bridge := b.items[id]
		if bridge == nil {
			continue
		}
		bridge.mu.Lock()
		done := bridge.done
		bridge.mu.Unlock()
		if done {
			delete(b.items, id)
			b.order = removeString(b.order, id)
		}
	}
}

// startedAtOf 取桥的开工时刻（已回收 → 0）。
func (b *RemoteBridges) startedAtOf(bridgeID string) float64 {
	bridge := b.items[bridgeID]
	if bridge == nil {
		return 0
	}
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	return bridge.startedAt
}

// now 取当前时刻（秒）。
func (b *RemoteBridges) now() float64 {
	if b.Now != nil {
		return b.Now()
	}
	return float64(time.Now().UnixNano()) / float64(time.Second)
}

// newID 取 n 位十六进制（桥 id / 审批兜底 request_id）。
func (b *RemoteBridges) newID(count int) string {
	if b.NewID != nil {
		return b.NewID(count)
	}
	return randomHex(count)
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// pyjsonValue 取一个字段（缺失 → nil）。
func pyjsonValue(body *pyjson.Object, key string) any {
	if body == nil {
		return nil
	}
	value, _ := body.Get(key)
	return value
}

// pyStrDefault 复刻 `str(body.get("x") or <default>)`（假值 → 默认值）。
//
// 值 → 文本的口径**收敛到本包已有的 `pyStrOr`**（`helpers.go`，= Python 的 `str(x or "")`）——
// 不在这一层重造第二份（§10.4 第 173 / 178 条）。
func pyStrDefault(value any, fallback string) string {
	text := pyStrOr(value)
	if text == "" {
		return fallback
	}
	return text
}

// orderedEvent 把来自协议层的事件（`map[string]any`）折成保序对象。
//
// ⚠ **一处如实登记的差异**：参考实现的事件是 `json.loads` 出来的 dict（**插入序 = 线上帧的键序**），
// 而 Go 的协议层（`protocol.Loads`）折成 `map[string]any` ⇒ 键序在那一层就丢了。这里按键**排序**
// 给一个确定性形状（§10.4 第 49 条的同族：帧的键序是契约 —— 但它丢在**协议层**，不在本层；
// 修复要动 `internal/protocol`，属另一条轨道的账，已登记进 docs）。
func orderedEvent(event map[string]any) *pyjson.Object {
	return asOrderedObject(event)
}

// asOrderedObject 按键排序折成保序对象（递归）。
func asOrderedObject(source map[string]any) *pyjson.Object {
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sortStrings(keys)
	out := pyjson.NewObject()
	for _, key := range keys {
		out.Set(key, orderNested(source[key]))
	}
	return out
}

// orderNested 递归排序嵌套的 map（数组原样）。
func orderNested(value any) any {
	switch item := value.(type) {
	case map[string]any:
		return asOrderedObject(item)
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, orderNested(entry))
		}
		return out
	}
	return value
}

// recoverText 把 panic 值折成一句人话（`f"{type(exc).__name__}: {exc}"` 的等价物）。
func recoverText(value any) string {
	if err, ok := value.(error); ok {
		return err.Error()
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyjson.CanonicalString(value)
}
