package protocol_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
)

// 本测试是**阶段二契约冻结**的第一块：同一批用例分别喂 Python（生成 expected.json）
// 与 Go（本文件），逐条对账。判定口径（见 docs/dev/go-architecture.md §10）：
//
//   - 构造方向：帧文本**逐字节**一致（含字段顺序、`", "` / `": "` 分隔符、非 ASCII 不转义）；
//   - 解析方向：用**规范化文本**比较（键序无关、数字按值 —— pyjson.CanonicalString）；
//   - 错误方向：只要求"是否报错"一致 + 语义错误类型一致（`*UnsupportedProtocol`）；
//     报错**文案**允许不同（Python ValueError vs Go error）——所以不登记在"允许差异"里，
//     而是判定口径本身就不含文案；
//   - 清单外的任何差异 = 失败；清单里过期/无理由的条目也算失败。
func TestGoldenProtocol(t *testing.T) {
	cases, expected, err := golden.Load("protocol")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("protocol")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	seen := map[string]bool{}

	t.Run("decode", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "decode_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			seen[id] = true
			want := mustLookup(t, expected, "decode", id)

			// 被批准的差异：只要求 Go 的结果等于"批准的结果"，不再比规范化文本。
			expect, overridden := allowedResult(allowed, id, golden.Str(want, "result"))

			msg, err := protocol.Loads([]byte(golden.Str(c, "input")))
			if expect == "error" {
				if err == nil {
					t.Errorf("[%s] 期望报错，Go 却解析成功：%v", id, msg)
				}
				continue
			}
			if err != nil {
				t.Fatalf("[%s] Go 报错 %v，参考实现成功", id, err)
			}
			if overridden {
				t.Logf("[%s] 已批准差异（%s）—— 跳过规范化比对", id, allowed[id].Reason[:min(40, len(allowed[id].Reason))])
				continue
			}
			if got := pyjson.CanonicalString(msg); got != golden.Str(want, "canon") {
				t.Errorf("[%s] 规范化不一致\n  参考: %s\n  Go  : %s", id, golden.Str(want, "canon"), got)
			}
		}
	})

	t.Run("construct", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "construct_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			seen[id] = true
			want := mustLookup(t, expected, "construct", id)

			frame, err := buildFrame(c)
			if golden.Str(want, "result") == "error" {
				if err == nil {
					t.Errorf("[%s] 期望报错，Go 却成功：%q", id, frame)
				}
				continue
			}
			if err != nil {
				t.Fatalf("[%s] Go 报错 %v，参考实现成功", id, err)
			}
			if frame != golden.Str(want, "frame") {
				t.Errorf("[%s] 帧不是逐字节一致\n  参考: %q\n  Go  : %q", id, golden.Str(want, "frame"), frame)
			}
			if body := strings.TrimSuffix(frame, "\n"); strings.ContainsAny(body, "\n\r") {
				t.Errorf("[%s] 帧不是单行：%q", id, frame)
			}
		}
	})

	t.Run("check_protocol", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "check_protocol_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			seen[id] = true
			want := mustLookup(t, expected, "check_protocol", id)

			err := protocol.CheckProtocol(golden.Value(c, "value"))
			if golden.Str(want, "result") != "error" {
				if err != nil {
					t.Errorf("[%s] 期望兼容，Go 报错 %v", id, err)
				}
				continue
			}
			var unsupported *protocol.UnsupportedProtocol
			if !errors.As(err, &unsupported) {
				t.Fatalf("[%s] 期望 *UnsupportedProtocol，拿到 %T（%v）", id, err, err)
			}
			if got, _ := asInt64(golden.Value(want, "code")); unsupported.Code != int(got) {
				t.Errorf("[%s] code=%d，期望 %v", id, unsupported.Code, golden.Value(want, "code"))
			}
			if got, _ := asInt64(golden.Value(want, "supported")); unsupported.Supported != int(got) {
				t.Errorf("[%s] supported=%d，期望 %v", id, unsupported.Supported, golden.Value(want, "supported"))
			}
			if got := pyjson.CanonicalString(unsupported.Required); got != golden.Str(want, "required_canon") {
				t.Errorf("[%s] required 规范化 %s，期望 %s", id, got, golden.Str(want, "required_canon"))
			}
		}
	})

	t.Run("kind_of", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "kind_of_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			seen[id] = true
			want := mustLookup(t, expected, "kind_of", id)
			wantKinds := golden.Obj(golden.Value(want, "kinds"))
			codes, _ := golden.Value(c, "codes").([]any)
			if len(codes) != wantKinds.Len() {
				t.Fatalf("[%s] 参考 %d 个码，用例 %d 个", id, wantKinds.Len(), len(codes))
			}
			for _, codeVal := range codes {
				code, ok := asInt64(codeVal)
				if !ok {
					t.Fatalf("[%s] 码不是整数：%v", id, codeVal)
				}
				key := strconv.FormatInt(code, 10)
				wantKind, found := wantKinds.Get(key)
				if !found {
					t.Fatalf("[%s] 参考实现没给码 %s 的分类", id, key)
				}
				if got := protocol.KindOf(int(code)); got != wantKind {
					t.Errorf("[%s] KindOf(%s)=%s，期望 %v", id, key, got, wantKind)
				}
			}
		}
	})

	t.Run("read_message", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "read_message_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			seen[id] = true
			want := mustLookup(t, expected, "read_message", id)
			reader := bufio.NewReader(strings.NewReader(golden.Str(c, "input")))

			msg, err := protocol.ReadMessage(reader)
			switch golden.Str(want, "result") {
			case "eof":
				if !errors.Is(err, io.EOF) {
					t.Errorf("[%s] 期望 EOF，拿到 %v", id, err)
				}
			case "error":
				if err == nil {
					t.Errorf("[%s] 期望报错，Go 拿到 %v", id, msg)
				}
			default:
				if err != nil {
					t.Fatalf("[%s] Go 报错 %v，参考实现成功", id, err)
				}
				if got := pyjson.CanonicalString(msg); got != golden.Str(want, "canon") {
					t.Errorf("[%s] 规范化不一致\n  参考: %s\n  Go  : %s", id, golden.Str(want, "canon"), got)
				}
			}
		}
	})

	for id, diff := range allowed {
		if !seen[id] {
			t.Errorf("allowed_differences.json 里的 %q 不在任何用例里（清单过期）", id)
		}
		if strings.TrimSpace(diff.Reason) == "" {
			t.Errorf("allowed_differences.json 的 %q 没写理由", id)
		}
	}
}

// buildFrame 按用例的 fn/args/kwargs 调对应构造器并序列化。
func buildFrame(c *pyjson.Object) (string, error) {
	fn := golden.Str(c, "fn")
	args, _ := golden.Value(c, "args").([]any)
	kwargsObj := golden.Obj(golden.Value(c, "kwargs"))

	fields := func() []protocol.Field {
		var out []protocol.Field
		if kwargsObj != nil {
			for _, f := range kwargsObj.Fields() {
				out = append(out, protocol.F(f.Key, f.Value))
			}
		}
		return out
	}
	arg := func(i int) any {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	intArg := func(i int) int {
		v, _ := asInt64(arg(i))
		return int(v)
	}
	strArg := func(i int) string {
		s, _ := arg(i).(string)
		return s
	}

	var frame *protocol.Frame
	var err error
	switch fn {
	case "ok":
		frame, err = protocol.Ok(arg(0), arg(1))
	case "fail":
		frame = protocol.Fail(arg(0), intArg(1), strArg(2), fields()...)
	case "event":
		frame, err = protocol.Event(strArg(0), intArg(1), strArg(2), arg(3))
	case "approval_request":
		frame = protocol.ApprovalRequest(strArg(0), arg(1), fields()...)
	case "env_report":
		frame = protocol.EnvReport(arg(0), arg(1))
	case "dumps_error":
		return protocol.Dumps(arg(0))
	default:
		return "", errors.New("未知构造器：" + fn)
	}
	if err != nil {
		return "", err
	}
	return protocol.Dumps(frame)
}

// allowedResult 解析"这个用例期望 Go 给出什么结果"：
// 默认 = 参考实现的结果；若登记在允许差异清单里，则用清单里的 go_result（并标记 overridden）。
func allowedResult(allowed golden.AllowedDifferences, id, reference string) (string, bool) {
	if diff, ok := allowed[id]; ok && diff.GoResult != "" {
		return diff.GoResult, true
	}
	return reference, false
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func mustLookup(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}

// asInt64 把金标里的数字（json.Number / float64 / int）取成 int64。
func asInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case float64:
		return int64(x), true
	case int:
		return int64(x), true
	case int64:
		return x, true
	default:
		return 0, false
	}
}
