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

var kinds = map[string]int{
	"auth":      CodeAuth,
	"not_found": CodeNotFound,
	"state":     CodeState,
	"internal":  CodeInternal,
	"protocol":  CodeUnsupportedProto,
}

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
