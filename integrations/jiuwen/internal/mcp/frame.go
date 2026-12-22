// Package mcp 是**只读工具面**的 MCP Server 骨架（JSON-RPC over stdio）。
//
// # 为什么这一层是新增的，而不是改 internal/httpapi
//
// 妙手自己的 HTTP 面有 59 条路由、每条都钉在文档守卫上（`docs/dev/web-api.md` 与
// `internal/httpapi/docs_routes_test.go` 双向对账）。把 MCP 塞进去会让那条守卫每天红一次，
// 而 MCP 的消费者是 openJiuwen 侧的 Agent，不是界面。所以它是**独立二进制 + 独立 mux**。
//
// # 单行不变量（与引擎协议同口径）
//
// 一帧一行、\n 结尾、UTF-8、不转义非 ASCII；帧内不许出现裸 \n / \r / U+2028 / U+2029 / NUL
// —— 违者**报错而不是写半帧**（截断片段可能仍是合法 JSON，会被对端当成完整请求）。
package mcp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

// MaxFrameBytes 是单帧上限，与引擎协议一致（8 MiB）。
const MaxFrameBytes = 8 << 20

// ErrHalfFrame 是「一行没写完就 EOF」与「单帧超限」的统一错误。
var ErrHalfFrame = errors.New("mcp: 半帧（一行未以换行结束，或单帧超过 8 MiB）")

// ReadFrame 读一帧（不含行尾 \n）。空行是合法填充，跳过；EOF 是流的正常结束。
func ReadFrame(r io.Reader) ([]byte, error) {
	reader, ok := r.(*bufio.Reader)
	if !ok {
		reader = bufio.NewReader(r)
	}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(bytes.TrimSpace(line)) == 0 {
					return nil, io.EOF
				}
				// 有内容但没有换行 —— 半帧。静默接受会把「对端写一半就断」当成完整请求。
				return nil, ErrHalfFrame
			}
			return nil, err
		}
		if len(line) > MaxFrameBytes {
			return nil, ErrHalfFrame
		}
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(bytes.TrimSpace(trimmed)) == 0 {
			continue // 空行是合法填充
		}
		return trimmed, nil
	}
}

// WriteFrame 写一帧：紧凑 JSON + 单个 \n。
//
// payload 直接由调用方给出已经序列化好的字节（本包**不做**序列化决策 ——
// 键序是契约，序列化必须走 `pyjson`，那是仓库既有的唯一实现）。
func WriteFrame(w io.Writer, payload []byte) error {
	if err := CheckSingleLine(payload); err != nil {
		return err
	}
	if _, err := w.Write(append(payload, '\n')); err != nil {
		return err
	}
	return nil
}

// CheckSingleLine 校验帧内没有裸换行类字符。
func CheckSingleLine(payload []byte) error {
	if len(payload) > MaxFrameBytes {
		return ErrHalfFrame
	}
	if bytes.ContainsAny(payload, "\n\r") || bytes.Contains(payload, []byte{0}) ||
		bytes.Contains(payload, []byte("\u2028")) || bytes.Contains(payload, []byte("\u2029")) {
		return errors.New("mcp: 帧内含裸换行类字符（单行不变量）")
	}
	return nil
}

// IsBlank 判断一帧是否只有空白（空行填充）。
func IsBlank(payload []byte) bool { return strings.TrimSpace(string(payload)) == "" }
