package remote_test

import (
	"bufio"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"sync"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
)

// fakeStream 协议通道的替身：按金标的 `frames` 脚本喂帧、记录写出去的帧。
//
// 与 regen 的 `FakeChannel` 一一对应：写端是 `stdin`（`protocol.WriteMessage` 往这里写），
// 读端是 `stdout`（`protocol.ReadMessage` 从这里按行读）。
type fakeStream struct {
	frames []map[string]any

	mu     sync.Mutex
	reader *bufio.Reader
	writer strings.Builder
	closed bool
	killed bool
	waited bool
	code   int
}

func newFakeStream(raw []any) *fakeStream {
	frames := []map[string]any{}
	for _, item := range raw {
		frames = append(frames, asMap(golden.Obj(item)))
	}
	return &fakeStream{frames: frames}
}

type fakeWriter struct{ stream *fakeStream }

func (w fakeWriter) Write(data []byte) (int, error) {
	w.stream.mu.Lock()
	defer w.stream.mu.Unlock()
	w.stream.writer.Write(data)
	return len(data), nil
}

func (s *fakeStream) Writer() io.Writer { return fakeWriter{stream: s} }

// Reader 读端：**只建一次**（通道每读一帧都会调它），脚本喂完之后给 EOF。
func (s *fakeStream) Reader() *bufio.Reader {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reader != nil {
		return s.reader
	}
	lines := []byte{}
	for _, frame := range s.frames {
		if golden.Bool(objOf(frame), "eof") {
			break
		}
		encoded, err := pyjson.Serialize(frame)
		if err != nil {
			continue
		}
		lines = append(lines, []byte(encoded+"\n")...)
	}
	s.reader = bufio.NewReader(strings.NewReader(string(lines)))
	return s.reader
}

func (s *fakeStream) CloseStdin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *fakeStream) Wait() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waited = true
	return s.code
}

func (s *fakeStream) Kill() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.killed = true
	return nil
}

// writes 已经写出去的帧文本（金标里记的就是它们）。
func (s *fakeStream) writesOut() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []any{}
	for _, line := range strings.Split(strings.TrimRight(s.writer.String(), "\n"), "\n") {
		if line != "" {
			out = append(out, line+"\n")
		}
	}
	return out
}

func (s *fakeStream) closedFlag() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed || s.waited || s.killed
}

// objOf 把 `map[string]any` 折成保序对象（金标读取用）。
func objOf(frame map[string]any) *pyjson.Object {
	fields := []pyjson.Field{}
	keys := make([]string, 0, len(frame))
	for key := range frame {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fields = append(fields, pyjson.F(key, frame[key]))
	}
	return pyjson.NewObjectFrom(fields...)
}

// asMap 把金标对象折成 `map[string]any`（nil → 空表）。
func asMap(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return map[string]any{}
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// orEmpty `golden.Str`/`golden.Bool` 不接受 nil 对象 → 这里给一个空对象顶上。
func orEmpty(obj *pyjson.Object) *pyjson.Object {
	if obj == nil {
		return pyjson.NewObject()
	}
	return obj
}

var _ = json.Marshal
var _ = remote.ClientVersion
