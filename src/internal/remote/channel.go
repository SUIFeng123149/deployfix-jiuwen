package remote

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 本文件是**协议通道**：在 `ssh host '<root>/engine agent --stdio'` 的管道上跑冻死的 v1 协议。
//
// 与本地引擎**同一套协议**：`hello` → `capabilities` → `session.start` → `event*` →
// `approval.resolve`。客户端 UI 因此不需要为"远程"写分支，只多一个"连接"维度。
//
// 两条纪律（都是真机踩出来的）：
//   - **审批请求不在通道里自动应答**（v0.20.0 修的真实 bug）：原先 `read_event` 内部直接
//     `respond_approval(on_approval(params))` 然后 `continue` —— 后果有两个：① 流式循环
//     （`remote_deploy._pump`）**永远看不到审批**，本地策略（CLI 交互/Web 弹窗）形同虚设；
//     ② 决策之后继续读帧，而**没有处理"这一帧读到了 EOF"** → 会话结束后 `readline()` 永久阻塞。
//     现在把审批原样**返回**给调用方，由它裁决后再 `RespondApproval`；不裁决则维持默认拒绝。
//   - **握手失败要说"下一步"**：把"请先 probe / 或加 --bootstrap"直接拼进消息里，
//     别让用户拿到光秃秃的"通道已关闭"。

// Stream 是协议通道用的**双向管道**（生产 = `internal/proc.Pipe`）。
type Stream interface {
	// Reader 读端（协议帧按行读）。
	Reader() *bufio.Reader
	// Writer 写端。
	Writer() io.Writer
	// CloseStdin 关掉写端。
	CloseStdin() error
	// Wait 等子进程退出，返回退出码。
	Wait() int
	// Kill 硬杀子进程（关不掉时的兜底）。
	Kill() error
}

// Channel 一条远程协议通道。
type Channel struct {
	Target       Target
	Stream       Stream
	Timeout      float64
	Capabilities map[string]any
	// OnApproval 审批策略：默认**拒绝**（远程执行更保守）；客户端壳会覆盖它。
	OnApproval func(params map[string]any) bool

	nextID  int
	pending map[int]map[string]any
	// eof 读端是否已经读到 EOF（D6，v0.56.182）。
	//
	// 为什么要记：`pump` 拿到 EOF 之后，编排线还会在这条**已经死掉的通道**上发一次
	// `session.list` —— 那一发必然失败（写端没了），拿到的永远是空结论。
	// 记下来以后调用方可以先问 `AtEOF()`，别再去烧那次注定失败的往返。
	eof bool
}

// AtEOF 读端是否已经读到 EOF（"这条通道已经死了"）。
//
// 只是**观察**，不改变任何行为：`ReadFrame` 照旧返回 `ok=false`，
// 走老路的调用方（金标假件、既有单测）完全不受影响。
func (c *Channel) AtEOF() bool { return c.eof }

// ClientVersion 握手里报的客户端版本（引擎启动时注入；金标里也注入成固定值）。
//
// **不要**在握手里钉真版本号：金标会跟着版本 bump 一起红（http/cli 域吃过的亏）。
var ClientVersion = "0.0.0"

// NewChannel 造一条通道（不握手）。
func NewChannel(target Target, stream Stream, timeout float64) *Channel {
	return &Channel{Target: target, Stream: stream, Timeout: timeout, nextID: 1,
		Capabilities: map[string]any{}, pending: map[int]map[string]any{},
		OnApproval: func(map[string]any) bool { return false }}
}

// ChannelOptions 开通道的选项。**零值 = 老行为**（命令行一个字节都不变，金标不动）。
type ChannelOptions struct {
	// OpenAgentGates 让远端 agent 以「这次部署已被用户同意」的闸门启动。
	//
	// 为什么需要它：远端那份引擎是 `agent --stdio` 起的，**不经过产品入口**，所以产品入口
	// 补的那套闸门（`cmd/deployfix-client` 的 `productGateNames`）一道都不会生效 ——
	// 真机实测（v0.56.151 回环 sshd）第一阶段会话就回「Agent 会话未执行（闸门未开：
	// DEPLOYFIX_LLM_ALLOW_NETWORK=1、DEPLOYFIX_AGENT_ALLOW_WRITE=1）」。
	//
	// 口径（`DECISIONS` D104）：**用户敲了 `remote deploy` 这条命令 = 对这次部署的同意**，
	// 所以由发起端显式要求、只作用于**这一条通道**；不写进 remotes.json、不给
	// `probe` / `capabilities` 这类只读动作开闸门（它们走零值选项）。
	OpenAgentGates bool
}

// agentGateAssignments 是远端 agent 真跑一次部署所必需的闸门（赋值形态，直接拼进命令行）。
//
// **名字必须与 `internal/agent` / `internal/llm` / `internal/intake` 逐字节相同**：
// 本包不 import 它们（绕开包环），由 `gates_internal_test.go` 对账钉住。
//
// 第三道（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）是 v0.56.153 用真机回环照出来的：
// 会话起来了、模型也回话了，可它连 `sh start.sh` 都起不来，只能回一句「需要人工介入：
// 放行子进程执行」——因为远端引擎不经过产品入口，子进程闸门默认关着。
// **一道一道按证据开**：没撞上的（clone / 容器探测 / 网络探测）此刻仍然关着。
func agentGateAssignments() []string {
	return []string{
		"DEPLOYFIX_AGENT_ALLOW_WRITE=1",
		"DEPLOYFIX_LLM_ALLOW_NETWORK=1",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1",
		// 第五、六道来自同一次真机回环：脚本起来了、端口也有进程在听，但验收本身探不出去
		// （`verify_probe` 报「闸门未开：DEPLOYFIX_VERIFY_ALLOW_NETWORK / DEPLOYFIX_TOOLS_ALLOW_NETWORK」）。
		// 部署完要能验收，这两道就必须和前面几道一起开；否则「部署成功」只能靠人跑 curl。
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK=1",
		"DEPLOYFIX_TOOLS_ALLOW_NETWORK=1",
	}
}

// OpenCommand 是**要发给 ssh 的那条远端命令**（纯函数：给同样的输入出同样的字节）。
func OpenCommand(target Target, opts ChannelOptions) string {
	// `DEPLOYFIX_AGENT_PY=<python or target.python>`：注意**不**回落到 "python3" ——
	// 参考实现只回落到目标自己的 `python`（金标用例 `python_empty_falls_back` 钉住 `''`）。
	python := target.Python
	// 引擎入口名**二选一**：Go 单文件包装的是 `DeployFix`，Python 包装的是 `engine`。
	// 写死 `engine` 时 Go 形态装完就打不开通道（v0.56.150 用真 sshd 抓到的）。
	command := "DEPLOYFIX_AGENT_PY=" + quoteShell(python) + " " +
		"sh -c " + quoteShell(shellFallbackScript) + " sh " + remoteWord(target.Root)
	if opts.OpenAgentGates {
		command = strings.Join(agentGateAssignments(), " ") + " " + command
	}
	return command
}

// OpenChannel 拉起远端 agent 并握手（默认 `ssh … engine agent --stdio`）。
//
// 握手失败多半是 ssh 没连上（DNS/认证/端口）或远端还没装引擎 —— 把"下一步"直接写进消息里。
func OpenChannel(target Target, env Env) (*Channel, error) {
	return OpenChannelOpts(target, env, ChannelOptions{})
}

// OpenChannelOpts 同 `OpenChannel`，但可以要求给这条通道打开远端 agent 的闸门。
func OpenChannelOpts(target Target, env Env, opts ChannelOptions) (*Channel, error) {
	if env.which("ssh") == "" {
		return nil, errorf("本机没有 ssh 命令：无法建立远程通道")
	}
	argv := target.SSHArgvWithConnectTimeout(OpenCommand(target, opts), env.connectTimeout())
	helper, closeScope, err := target.AskpassScope(env)
	if err != nil {
		return nil, err
	}
	defer closeScope()
	stream, err := env.spawn()(argv, target.SSHEnv(helper, nil, env))
	if err != nil {
		return nil, err
	}
	channel := NewChannel(target, stream, 30)
	if _, err := channel.Handshake(); err != nil {
		channel.Close()
		return nil, errorf("%s；请先 `deployfix remote probe %s` 看连接是否可达，"+
			"或加 --bootstrap 让远端先装上引擎", err.Error(), target.Label())
	}
	return channel, nil
}

// Handshake `hello` 握手：拿远端能力表（协议版本不兼容会直接抛可读错误）。
func (c *Channel) Handshake() (map[string]any, error) {
	result, err := c.Call("hello", pyjson.NewObjectFrom(
		pyjson.F("protocol", protocol.ProtocolVersion),
		pyjson.F("client", "deployfix-client/"+ClientVersion),
	))
	if err != nil {
		return nil, err
	}
	c.Capabilities = asObjectMap(result["capabilities"])
	return c.Capabilities, nil
}

// CapabilitiesMap 握手拿到的远端能力表（连接层只读它）。
func (c *Channel) CapabilitiesMap() map[string]any { return c.Capabilities }

// SetOnApproval 换掉审批策略（客户端壳/跨连接审批桥的注入点）。
func (c *Channel) SetOnApproval(policy func(params map[string]any) bool) {
	if policy != nil {
		c.OnApproval = policy
	}
}

// InterruptReader 打断**正在阻塞的那一次读**（D3，v0.56.180）。
//
// 为什么要单独一个方法：`Close()` 会顺手 `Wait()` 等子进程退出，而调用它的地方恰恰
// 是"读卡住了"的那条路 —— 在同一个 goroutine 里等它，等于把挂起搬到了另一个调用上。
// 这里只做两件**不阻塞**的事：关写端（协议上等于"我说完了"）+ 硬杀子进程，
// 于是阻塞在 `read(2)` 上的 `ReadFrame` 会以 EOF/错误返回，调用方据此收手。
func (c *Channel) InterruptReader() error {
	if c.Stream == nil {
		return nil
	}
	_ = c.Stream.CloseStdin()
	return c.Stream.Kill()
}

// Close 关通道（**关不掉就硬杀**，别卡住 UI）。
func (c *Channel) Close() int {
	if c.Stream == nil {
		return -1
	}
	_ = c.Stream.CloseStdin()
	return c.Stream.Wait()
}

// Send 发一个请求（`params` 用**保序对象**：帧的字节形状是契约），返回它的 id。
func (c *Channel) Send(method string, params *pyjson.Object) (int, error) {
	id := c.nextID
	c.nextID++
	if err := writeFrame(c.Stream.Writer(), id, method, params); err != nil {
		return 0, err
	}
	return id, nil
}

// Call 发一个请求并读回它的响应（跳过期间到达的通知）。
func (c *Channel) Call(method string, params *pyjson.Object) (map[string]any, error) {
	id, err := c.Send(method, params)
	if err != nil {
		return nil, err
	}
	for {
		frame, ok, err := c.ReadFrame()
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errorf("远端通道已关闭（等待 %s 的响应时）", method)
		}
		if !sameID(frame["id"], id) {
			continue
		}
		if failure, has := frame["error"]; has && failure != nil {
			detail := asObjectMap(failure)
			return nil, errorf("%s 失败：%v（code %v）", method, detail["message"], detail["code"])
		}
		return asObjectMap(frame["result"]), nil
	}
}

// Notify 发通知（无需响应，如 `approval.resolve` 之后的 fire-and-forget）。
func (c *Channel) Notify(method string, params *pyjson.Object) (int, error) {
	return c.Send(method, params)
}

// ReadFrame 读一帧（EOF → `ok=false`）。通知（无 `id`）也照原样返回，由调用方分派。
func (c *Channel) ReadFrame() (map[string]any, bool, error) {
	frame, err := protocol.ReadMessage(c.Stream.Reader())
	if err != nil {
		if err == io.EOF {
			c.eof = true // D6：记下来，别让调用方再往这条死通道上发请求
			return nil, false, nil
		}
		return nil, false, err
	}
	if frame == nil {
		c.eof = true
		return nil, false, nil
	}
	return frame, true, nil
}

// ReadEvent 读到下一个**事件**帧并返回其 `params`；EOF → `ok=false`。
//
// 审批请求**原样返回**（`{"approval": true, ...}`），由调用方裁决后再 `RespondApproval` ——
// 见本文件顶部那段"审批不在通道里自动应答"的说明。
func (c *Channel) ReadEvent() (map[string]any, bool, error) {
	for {
		frame, ok, err := c.ReadFrame()
		if err != nil || !ok {
			return nil, false, err
		}
		params := asObjectMap(frame["params"])
		switch frame["method"] {
		case "event":
			return params, true, nil
		case "approval.request":
			out := map[string]any{"approval": true}
			for key, value := range params {
				out[key] = value
			}
			return out, true, nil
		}
	}
}

// ReadApproval 专读审批请求（无则一直读到出现一个，或 EOF）——给"只处理审批"的调用方用。
func (c *Channel) ReadApproval() (map[string]any, bool, error) {
	for {
		item, ok, err := c.ReadEvent()
		if err != nil || !ok {
			return nil, false, err
		}
		if truthyValue(item["approval"]) {
			return item, true, nil
		}
	}
}

// RespondApproval 把裁决送回远端（`approval.resolve` 通知）。
func (c *Channel) RespondApproval(params map[string]any, allow bool) error {
	_, err := c.Notify("approval.resolve", pyjson.NewObjectFrom(
		pyjson.F("session_id", params["session_id"]),
		pyjson.F("request_id", params["request_id"]),
		pyjson.F("allow", allow),
	))
	return err
}

// writeFrame 写一帧请求（`{"jsonrpc", "id", "method", "params"}` —— 键序即帧的字节形状）。
func writeFrame(writer io.Writer, id int, method string, params *pyjson.Object) error {
	if params == nil {
		params = pyjson.NewObject()
	}
	frame := pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", protocol.JSONRPC),
		pyjson.F("id", id),
		pyjson.F("method", method),
		pyjson.F("params", params),
	)
	return protocol.WriteMessage(writer, frame)
}

// asObjectMap 把帧里的字段折成 `map[string]any`（保序对象也认；别的类型 → 空表）。
func asObjectMap(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

// sameID 比较帧 id 与请求 id（JSON 数字在 Go 里是 `json.Number`）。
func sameID(value any, want int) bool {
	parsed, err := asIntValue(value)
	if err != nil {
		return false
	}
	return parsed == want
}

// quoteShell 等价 Python 的 `shlex.quote`（远端命令里的解释器与引擎路径要能带空格）。
func quoteShell(text string) string { return pytext.Quote(text) }

// asIntValue 把 JSON 数字/字符串折成 int（不是数字 → 报错）。
func asIntValue(value any) (int, error) {
	switch item := value.(type) {
	case int:
		return item, nil
	case int64:
		return int(item), nil
	case float64:
		return int(item), nil
	case json.Number:
		parsed, err := item.Int64()
		if err != nil {
			return 0, err
		}
		return int(parsed), nil
	}
	return 0, errNotNumber
}

// truthyValue 等价 Python 的 `bool(x)`（`None`/空串/0/空容器都是假值）。
func truthyValue(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		return item.String() != "" && item.String() != "0"
	case float64:
		return item != 0
	case int:
		return item != 0
	default:
		return true
	}
}

var errNotNumber = errorf("不是数字")
