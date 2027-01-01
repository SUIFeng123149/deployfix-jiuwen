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

func orEmpty(obj *pyjson.Object) *pyjson.Object {
	if obj == nil {
		return pyjson.NewObject()
	}
	return obj
}

var _ = json.Marshal
var _ = remote.ClientVersion
