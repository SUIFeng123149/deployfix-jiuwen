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
	OnApproval   func(params map[string]any) bool

	nextID  int
	pending map[int]map[string]any
	eof     bool
}

func (c *Channel) AtEOF() bool { return c.eof }

var ClientVersion = "0.0.0"

// NewChannel 造一条通道（不握手）。
func NewChannel(target Target, stream Stream, timeout float64) *Channel {
	return &Channel{Target: target, Stream: stream, Timeout: timeout, nextID: 1,
		Capabilities: map[string]any{}, pending: map[int]map[string]any{},
		OnApproval: func(map[string]any) bool { return false }}
}

type ChannelOptions struct {
	OpenAgentGates bool
}

func agentGateAssignments() []string {
	return []string{
		"DEPLOYFIX_AGENT_ALLOW_WRITE=1",
		"DEPLOYFIX_LLM_ALLOW_NETWORK=1",
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1",
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK=1",
		"DEPLOYFIX_TOOLS_ALLOW_NETWORK=1",
	}
}

func OpenCommand(target Target, opts ChannelOptions) string {
	python := target.Python
	command := "DEPLOYFIX_AGENT_PY=" + quoteShell(python) + " " +
		"sh -c " + quoteShell(shellFallbackScript) + " sh " + remoteWord(target.Root)
	if opts.OpenAgentGates {
		command = strings.Join(agentGateAssignments(), " ") + " " + command
	}
	return command
}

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

func (c *Channel) InterruptReader() error {
	if c.Stream == nil {
		return nil
	}
	_ = c.Stream.CloseStdin()
	return c.Stream.Kill()
}

func (c *Channel) Close() int {
	if c.Stream == nil {
		return -1
	}
	_ = c.Stream.CloseStdin()
	return c.Stream.Wait()
}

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

func quoteShell(text string) string { return pytext.Quote(text) }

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
