// Package protocol 是引擎协议 v1 的 Go 实现（**行为等价**迁移自 src/deployfix/protocol.py）。
//
// 职责边界与 Python 侧一致：纯消息层 —— 帧的编解码（NDJSON，单行一帧，UTF-8，不转义非 ASCII）、
// 请求/响应/通知构造、错误码与版本协商。不碰会话、不碰 IO 策略、不依赖其它内部包。
//
// 三条**契约级**纪律（都是 Python 侧注释里写明的设计约束，Go 侧照搬）：
//
//  1. 单行不变量：`Dumps` 的结果不得含裸换行/回车/U+2028/U+2029/NUL。注意 U+2028/U+2029 ——
//     Python 的 `json.dumps(ensure_ascii=False)` **不转义**它们（会原样落在帧里），所以必须在
//     写出前拒掉；Go 的 `encoding/json` 反而会转义成 `\u2028`（于是"看起来没事"），
//     为保持逐字节等价，本包自己实现字符串转义（见 serializer.go / golden.QuotePython）。
//  2. 宽容解析、严格校验：语法错误、非对象顶层 → 返回 error（调用方转 `-32700`）。
//  3. 版本协商只拦"高"也拦"怪"：非整数（含 bool）或 > ProtocolVersion → `*UnsupportedProtocol`。
package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// ProtocolVersion 是 v1 冻结值。
	ProtocolVersion = 1
	// JSONRPC 是帧里的协议标记。
	JSONRPC = "2.0"
	// MaxLineBytes 是单帧硬上限（Python 侧同名常量）：agent 是长驻进程，
	// 一条畸形输入不能把它拖死。
	MaxLineBytes = 8 * 1024 * 1024
)

// 错误码（JSON-RPC 标准 + DeployFix 执行类，v1 冻结）。
const (
	CodeParse            = -32700
	CodeInvalidRequest   = -32600
	CodeMethodNotFound   = -32601
	CodeInvalidParams    = -32602
	CodeInternal         = -32603
	CodeAuth             = -32000
	CodeNotFound         = -32001
	CodeState            = -32002
	CodeUnsupportedProto = -32003
)

// kinds 只登记 roadmap §2.3 明列的语义种类（与 Python 侧 ErrorCode.KINDS 同表）。
var kinds = map[string]int{
	"auth":      CodeAuth,
	"not_found": CodeNotFound,
	"state":     CodeState,
	"internal":  CodeInternal,
	"protocol":  CodeUnsupportedProto,
}

// KindOf 把错误码归到 `data.kind` 语义字符串：查表优先；表外按区段归类
// （-32700..-32600 属协议层，其余未知码归 internal）。与 Python 的 `ErrorCode.kind_of` 等价。
func KindOf(code int) string {
	for kind, value := range kinds {
		if value == code {
			return kind
		}
	}
	if code >= CodeParse && code <= CodeInvalidRequest {
		return "protocol"
	}
	return "internal"
}

// UnsupportedProtocol 表示协议版本不兼容。带 Required（对端要求的版本）与 Supported（本机支持），
// 客户端据此提示"升级/降级"，而不是甩一句无从下手的报错。
type UnsupportedProtocol struct {
	Required  any
	Supported int
	Code      int
}

func (e *UnsupportedProtocol) Error() string {
	return fmt.Sprintf("协议版本不兼容：对端 protocol=%v，本机支持 %d（请升级或降级到 protocol %d）",
		e.Required, e.Supported, e.Supported)
}

// CheckProtocol 校验对端版本；不兼容返回 *UnsupportedProtocol，兼容返回 nil。
//
// 规则（v1 冻结，与 Python 的 check_protocol 等价）：
//   - bool（Go 里不是 int，但显式拒绝更清楚）与非整数（含带小数点/指数的 json.Number、
//     字符串、null、数组、对象）→ 不兼容；
//   - < 1 或 > ProtocolVersion → 不兼容；
//   - 1..ProtocolVersion → 兼容（低版本由调用方按能力表降级）。
func CheckProtocol(client any) error {
	value, ok := asInt(client)
	if !ok {
		return &UnsupportedProtocol{Required: client, Supported: ProtocolVersion, Code: CodeUnsupportedProto}
	}
	if value < 1 || value > ProtocolVersion {
		return &UnsupportedProtocol{Required: client, Supported: ProtocolVersion, Code: CodeUnsupportedProto}
	}
	return nil
}

// asInt 尽力把解码后的值当"整数"看：json.Number 只有不含 `.`/`e`/`E` 时才算整数
// （Python 里 `1.0` 是 float，会被 check_protocol 拒掉 —— 这里必须一致）。
func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case json.Number:
		lit := x.String()
		if strings.ContainsAny(lit, ".eE") {
			return 0, false
		}
		var n int64
		if _, err := fmt.Sscanf(lit, "%d", &n); err != nil {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

// ErrOversize 表示"帧超长或未以换行结尾"（read_message 的 ValueError 对位）。
var ErrOversize = errors.New("帧超长或未以换行结尾")

// Loads 把单行文本/字节解析成消息对象。
// 语法错误、顶层非对象、尾随垃圾 → error（调用方转 -32700）。
// 与 Python 的 loads 一致：bytes 按 UTF-8 解码且**替换**非法字节（errors="replace"）。
func Loads(line []byte) (map[string]any, error) {
	text := strings.ToValidUTF8(string(line), "\uFFFD")
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("JSON 解析失败: 空输入")
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("JSON 解析失败: %w", err)
	}
	// Python 的 json.loads 不接受尾随垃圾（`{"a":1} x` → error），Go 的 Decoder 会忽略 → 显式检查。
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("JSON 解析失败: 尾随内容不是合法 JSON")
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("帧必须是 JSON 对象，收到 %s", jsonTypeName(value))
	}
	return obj, nil
}

func jsonTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case string:
		return "str"
	case json.Number:
		return "int"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// ReadMessage 从流里读一帧：跳过空行（含纯空白行），EOF → (nil, io.EOF)，
// 非法/超长 → error。每帧**必须**以 `\n` 结束（"半帧"是错误而不是 EOF）。
func ReadMessage(r *bufio.Reader) (map[string]any, error) {
	for {
		chunk, err := readLine(r, MaxLineBytes+1)
		if err != nil {
			if errors.Is(err, io.EOF) && len(chunk) == 0 {
				return nil, io.EOF
			}
			return nil, err
		}
		if !bytes.HasSuffix(chunk, []byte("\n")) {
			return nil, fmt.Errorf("%w（读到 %d 字节，上限 %d）：NDJSON 要求每帧单行且以 \\n 结束，已拒绝",
				ErrOversize, len(chunk), MaxLineBytes)
		}
		text := strings.TrimSpace(string(chunk))
		if text == "" {
			continue
		}
		return Loads([]byte(text))
	}
}

// readLine 读一行（含换行符）；超过 limit 未遇到换行 → ErrOversize。
func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		part, err := r.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > limit {
			return buf, ErrOversize
		}
		if err == nil {
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

// WriteMessage 写一帧并 flush。写出字节就是 UTF-8，不受进程 locale 影响。
func WriteMessage(w io.Writer, f *Frame) error {
	text, err := Dumps(f)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, text); err != nil {
		return err
	}
	if flusher, ok := w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}
