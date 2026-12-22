package llm

import (
	"errors"
	"net"
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
)

// 取消响应性（v0.56.109，架构审查 P0-①）。
//
// 这一组判据钉的是**用户点「停止」之后多久能停**：
//   - 进门时已经取消 ⇒ 一次 HTTP 都不发（不白花一次出网）；
//   - 重试之间取消 ⇒ 不再开下一个请求；
//   - 在途请求取消 ⇒ `systemHTTP.Do` 的 context 被掐掉（不是等满 240s 超时）。
//
// 第三条必须用**真** `systemHTTP`（真 `http.Client`）验：假件永远立刻返回，
// "240 秒卡死"这件事在假件眼里完全看不见。

// cancelFakeHTTP 是"记下请求、按剧本失败/成功"的假出网原语（零网络）。
type cancelFakeHTTP struct {
	response Response
	err      error
	requests []Exchange
}

func (f *cancelFakeHTTP) Do(request Exchange) (Response, error) {
	f.requests = append(f.requests, request)
	if f.err != nil {
		return Response{}, f.err
	}
	return f.response, nil
}

// cancelTestDeps 造一份"闸门开着、HTTP 是注入的假件"的依赖面。
func cancelTestDeps(fake HTTP, sleep func(float64)) Deps {
	return System(SystemOptions{
		GateEnv: func(name string) string {
			if name == EnvAllowNetwork {
				return "1"
			}
			return ""
		},
		Environ: func(string) string { return "" },
		Sleep:   sleep,
		HTTP:    fake,
	})
}

func cancelTestProviders() []ProviderConfig {
	return []ProviderConfig{{Name: "api", BaseURL: "https://api.example.com/v1",
		Model: "fast-1", APIKey: "sk-x"}}
}

// TestChatReturnsCancelledBeforeTouchingHTTP 进门就查一次取消。
func TestChatReturnsCancelledBeforeTouchingHTTP(t *testing.T) {
	fake := &cancelFakeHTTP{response: Response{StatusCode: 200}}
	gateway := NewGateway(cancelTestDeps(fake, func(float64) {}), cancelTestProviders(),
		DefaultTimeout, 1)
	cancelled := make(chan struct{})
	close(cancelled)
	gateway.Cancel = cancelled
	ResetExternalCalls()
	_, err := gateway.Chat([]any{}, ChatOptions{})
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("已经取消时应当回 ErrCancelled，实际 %v", err)
	}
	if len(fake.requests) != 0 {
		t.Errorf("已经取消时不该发任何请求，实际发了 %d 次", len(fake.requests))
	}
	if calls := ExternalCalls(); calls != 0 {
		t.Errorf("已经取消时不该落痕，实际 %d", calls)
	}
}

// TestChatStopsRetryingAfterCancel 重试之间取消 ⇒ 不再开下一个请求。
//
// 判据落在"发了几个请求"上：第一次失败（可重试）、退避期间取消 ⇒ 第二个请求不许发生。
func TestChatStopsRetryingAfterCancel(t *testing.T) {
	fake := &cancelFakeHTTP{err: errors.New("boom")}
	cancelled := make(chan struct{})
	sleep := func(float64) {
		// 模拟"用户在退避期间点了停止"。
		select {
		case <-cancelled:
		default:
			close(cancelled)
		}
	}
	gateway := NewGateway(cancelTestDeps(fake, sleep), cancelTestProviders(), DefaultTimeout, 3)
	gateway.Cancel = cancelled
	ResetExternalCalls()
	_, err := gateway.Chat([]any{}, ChatOptions{})
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("退避期间取消应当回 ErrCancelled，实际 %v", err)
	}
	if len(fake.requests) != 1 {
		t.Errorf("取消之后不该再发请求，实际发了 %d 次", len(fake.requests))
	}
}

// silentListener 是一个"接受连接但永不回应"的本地监听口（在途请求的靶子）。
type silentListener struct {
	listener net.Listener
	closed   chan struct{}
}

func newSilentListener() (*silentListener, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	holder := &silentListener{listener: listener, closed: make(chan struct{})}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			// 挂住这条连接：不读、不写、不关 —— 直到本用例结束。
			go func() {
				<-holder.closed
				_ = conn.Close()
			}()
		}
	}()
	return holder, nil
}

func (s *silentListener) URL() string {
	return "http://" + s.listener.Addr().String() + "/chat/completions"
}

func (s *silentListener) Close() {
	close(s.closed)
	_ = s.listener.Close()
}

// TestSystemHTTPAbortsInFlightRequest 在途请求被取消通道掐掉。
func TestSystemHTTPAbortsInFlightRequest(t *testing.T) {
	holder, err := newSilentListener()
	if err != nil {
		t.Skipf("本机起不了监听口（%v）——跳过在途取消判据", err)
	}
	defer holder.Close()

	client := GatedHTTP(func(name string) string {
		if name == EnvAllowNetwork {
			return "1"
		}
		return ""
	}, func(string) string { return "" })
	cancelled := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(cancelled)
	}()
	started := time.Now()
	_, err = client.Do(Exchange{Method: "POST", URL: holder.URL(),
		Body:    pyjson.NewObjectFrom(pyjson.F("model", "m")),
		Timeout: DefaultTimeout, ConnectTimeout: DefaultConnectTimeout,
		TrustEnv: false, Cancel: cancelled})
	elapsed := time.Since(started)
	if err == nil {
		t.Fatalf("被取消的请求不该成功返回")
	}
	// 判据：远小于 DefaultTimeout（240s）。给 10s 的宽限，避免慢机器假红。
	if elapsed > 10*time.Second {
		t.Errorf("取消没有掐掉在途请求：用了 %v（应当远小于 %v 秒）", elapsed, DefaultTimeout)
	}
}

// TestSystemHTTPWithoutCancelWaitsForTimeout 反证：**不给**取消通道时不该提前返回。
//
// 这一条防的是"把 context 建错成已经取消的" —— 那样上面那条判据会假绿。
func TestSystemHTTPWithoutCancelKeepsWaiting(t *testing.T) {
	holder, err := newSilentListener()
	if err != nil {
		t.Skipf("本机起不了监听口（%v）——跳过反证判据", err)
	}
	defer holder.Close()

	client := GatedHTTP(func(name string) string {
		if name == EnvAllowNetwork {
			return "1"
		}
		return ""
	}, func(string) string { return "" })
	started := time.Now()
	_, err = client.Do(Exchange{Method: "POST", URL: holder.URL(),
		Body:    pyjson.NewObjectFrom(pyjson.F("model", "m")),
		Timeout: 0.5, ConnectTimeout: DefaultConnectTimeout, TrustEnv: false})
	elapsed := time.Since(started)
	if err == nil {
		t.Fatalf("对端永不回应时不该成功返回")
	}
	if elapsed < 400*time.Millisecond {
		t.Errorf("没有取消通道时应当等到超时（0.5s），实际 %v 就返回了", elapsed)
	}
}
