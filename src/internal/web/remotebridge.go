package web

import (
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	// RemoteBridgeApprovalTTL 无人应答的审批多久自动拒绝（与本地一致）。
	RemoteBridgeApprovalTTL = 300.0
	// RemoteBridgeBufferMax 事件环形缓冲上限（只保留尾部，避免长会话吃内存）。
	RemoteBridgeBufferMax = 2000
	// RemoteBridgeTTL 结束后保留多久（供 UI 拉最终结果）。
	RemoteBridgeTTL = 1800.0
	RemoteBridgeMax = 20
)

type RemoteDeployDeps struct {
	Registry func(name string, config map[string]any) (connections.Entry, error)
	// Wiring 编排线的注入面（零值 = 真 ssh / 真时钟）。
	Wiring connections.DeployWiring
	Deploy func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult
}

// RemoteBridge 一条"远端会话"在本机侧的桥。
type RemoteBridge struct {
	ID         string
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

func (b *RemoteBridge) Result() *pyjson.Object {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.result
}

func (b *RemoteBridge) Approvals() []any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.approvalListLocked()
}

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

func (b *RemoteBridge) approvalListLocked() []any {
	out := make([]any, 0, len(b.order))
	for _, requestID := range b.order {
		if entry, present := b.approvals[requestID]; present && entry != nil {
			out = append(out, entry.record)
		}
	}
	return out
}

func (b *RemoteBridge) pushEvent(event map[string]any) {
	b.stream.PushTrimmed(orderedEvent(event), RemoteBridgeBufferMax)
}

func (b *RemoteBridge) say(message string) {
	if strings.TrimSpace(message) == "" {
		return
	}
	b.pushEvent(map[string]any{"type": "step", "seq": 0,
		"payload": map[string]any{"text": message}})
}

// RemoteBridges 进程内的远端会话桥表。
type RemoteBridges struct {
	mu    sync.Mutex
	items map[string]*RemoteBridge
	order []string

	LoadConfig func() map[string]any
	Registry   func(name string, config map[string]any) (connections.Entry, error)
	// Deploy 编排线本体（生产 = `connections.Deps.DeployEntry`）。
	Deploy func(entry connections.Entry, options connections.DeployOptions,
		wiring connections.DeployWiring) connections.RemoteDeployResult
	// Wiring 编排线的注入面。
	Wiring connections.DeployWiring
	Now    func() float64
	NewID  func(count int) string
}

// NewRemoteBridges 造一张空桥表。
func NewRemoteBridges() *RemoteBridges {
	return &RemoteBridges{items: map[string]*RemoteBridge{}}
}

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
		Location:       location,
		Mission:        mission,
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

func pyjsonValue(body *pyjson.Object, key string) any {
	if body == nil {
		return nil
	}
	value, _ := body.Get(key)
	return value
}

func pyStrDefault(value any, fallback string) string {
	text := pyStrOr(value)
	if text == "" {
		return fallback
	}
	return text
}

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

func recoverText(value any) string {
	if err, ok := value.(error); ok {
		return err.Error()
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyjson.CanonicalString(value)
}
