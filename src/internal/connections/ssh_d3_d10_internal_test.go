package connections

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// interruptibleChannel 模拟"连上了但远端不说话"：ReadEvent 一直阻塞，
// 直到有人调 InterruptReader（= D3 那条墙钟兜底该做的事）。
type interruptibleChannel struct {
	mu          sync.Mutex
	interrupt   chan struct{}
	once        sync.Once
	interrupted bool
}

func (c *interruptibleChannel) Call(string, *pyjson.Object) (map[string]any, error) {
	return map[string]any{}, nil
}
func (c *interruptibleChannel) CapabilitiesMap() map[string]any         { return map[string]any{} }
func (c *interruptibleChannel) SetOnApproval(func(map[string]any) bool) {}
func (c *interruptibleChannel) Close() int                              { return 0 }
func (c *interruptibleChannel) RespondApproval(map[string]any, bool) error {
	return nil
}

func (c *interruptibleChannel) ReadEvent() (map[string]any, bool, error) {
	<-c.interrupt
	return nil, false, nil
}

// InterruptReader 是 *remote.Channel 上那个方法的对位（结构体方法，鸭子类型认它）。
func (c *interruptibleChannel) InterruptReader() error {
	c.mu.Lock()
	c.interrupted = true
	c.mu.Unlock()
	c.once.Do(func() { close(c.interrupt) })
	return nil
}

func (c *interruptibleChannel) wasInterrupted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.interrupted
}

func TestPumpIdleTimeoutInterruptsBlockingRead(t *testing.T) {
	channel := &interruptibleChannel{interrupt: make(chan struct{})}
	result := &RemoteDeployResult{SessionID: "s1"}
	done := make(chan string, 1)
	go func() {
		done <- pump(channel, result, nil,
			DeployOptions{ReadTimeoutS: 0.05}, func(float64) {},
			func() float64 { return 0 }, func(string) {})
	}()
	select {
	case outcome := <-done:
		if outcome != "timeout" {
			t.Fatalf("结局 %q，期望 timeout（被我们打断的读不许报成 EOF）", outcome)
		}
		if !channel.wasInterrupted() {
			t.Fatal("看门狗没有真的去打断阻塞读")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("空闲超时打不断阻塞读：pump 挂住了（D3 又回来了）")
	}
}

// TestPumpWithoutIdleTimeoutKeepsWaiting 反向：`--idle-timeout 0` 就该一直等。
func TestPumpWithoutIdleTimeoutKeepsWaiting(t *testing.T) {
	channel := &interruptibleChannel{interrupt: make(chan struct{})}
	done := make(chan string, 1)
	go func() {
		done <- pump(channel, &RemoteDeployResult{SessionID: "s1"}, nil,
			DeployOptions{}, func(float64) {}, func() float64 { return 0 }, func(string) {})
	}()
	select {
	case outcome := <-done:
		t.Fatalf("没有超时设置却返回了（%q）", outcome)
	case <-time.After(300 * time.Millisecond):
	}
	_ = channel.InterruptReader()
	if outcome := <-done; outcome != outcomeEOF {
		t.Fatalf("被打断后结局 %q，期望 %q", outcome, outcomeEOF)
	}
}

func TestSaveRegistryDirectoryIsNotWorldReadable(t *testing.T) {
	home := filepath.Join(t.TempDir(), "nested", "home")
	deps := System()
	if _, err := deps.SaveRegistry(map[string]Entry{}, Options{
		Config: map[string]any{"home": home}}); err != nil {
		t.Fatalf("写注册表失败：%v", err)
	}
	info, err := os.Stat(home)
	if err != nil {
		t.Fatalf("目录不在：%v", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("注册表目录对同机其它用户可读写：%#o（应当是 0700）", info.Mode().Perm())
	}
}

func TestSaveRegistryReportsUnverifiedPermissions(t *testing.T) {
	home := t.TempDir()
	deps := System()
	warned := ""
	deps.RegistryWarn = func(message string) { warned = message }
	deps.HardenEnv = func() secrets.Env {
		env := secrets.Env{Windows: true, Goos: "windows"}
		env.Getenv = func(string) string { return "" }
		env.Run = func([]string, time.Duration) (int, string, error) {
			return -1, "", os.ErrPermission
		}
		return env
	}
	entry := NewEntry()
	entry.Name, entry.Host = "prod", "example.com"
	path, err := deps.SaveRegistry(map[string]Entry{"prod": entry}, Options{
		Config: map[string]any{"home": home}})
	if err != nil {
		t.Fatalf("核验失败不该让保存失败（用户会以为没存上）：%v", err)
	}
	if info, statErr := os.Stat(path); statErr != nil || !info.Mode().IsRegular() {
		t.Fatalf("条目没有落盘：%v %v", info, statErr)
	}
	if warned == "" || !strings.Contains(warned, "没能确认") {
		t.Fatalf("核验不过却没说话：%q", warned)
	}
	if !strings.Contains(warned, "icacls") {
		t.Fatalf("提示里要给可执行的手工命令：%q", warned)
	}
}

func TestSecretStatusHidesPrivateKeyDirectory(t *testing.T) {
	entry := NewEntry()
	entry.Name, entry.Host = "prod", "example.com"
	entry.Credential.Identity = "/home/someone/.ssh/id_ed25519"
	status := entry.SecretStatus(System().KeychainImpl())
	got, _ := status["identity"].(string)
	if got != "…/id_ed25519" {
		t.Fatalf("identity 应当是末段，实际 %q", got)
	}
	if strings.Contains(got, "someone") || strings.Contains(got, ".ssh") {
		t.Fatalf("主目录布局泄漏：%q", got)
	}
	empty := NewEntry()
	empty.Credential.Identity = ""
	if got, _ := empty.SecretStatus(System().KeychainImpl())["identity"].(string); got != "" {
		t.Fatalf("没登记时应当是空串：%q", got)
	}
}
