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
