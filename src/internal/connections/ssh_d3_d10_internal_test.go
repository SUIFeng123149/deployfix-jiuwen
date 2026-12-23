package connections

// ssh_d3_d10_internal_test.go —— v0.56.180 修掉的三条 SSH 审计账（D3 / D10 / D16）。
//
// 三条都是"判据在、分支没被走到"的同族（go-lessons 第 208 条）：文档里写着修了，
// 却没有任何一条测试能证明"换个平台/换个时延，行为真的变"。所以每条都造出**那一档**：
//
//   D3  空闲超时必须在**阻塞读**上生效（原先只在 ReadEvent 返回之后比时间）；
//   D10 注册表目录 0700、文件以 0600 直接创建，且"核验不过"要**说出来**；
//   D16 私钥路径不再整条回显；askpass 失败时只删自己建的目录。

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

// TestPumpIdleTimeoutInterruptsBlockingRead D3：`--idle-timeout` 必须能打断**阻塞的读**。
//
// 反证：把 startIdleWatch 摘掉（或让它对这类通道失效），这条会挂到测试超时 ——
// 正是用户报的那句"部署完了，命令却停在那儿"。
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

// TestSaveRegistryDirectoryIsNotWorldReadable D10 第一条：目录不许是 0777。
//
// 回归形状：目录里躺着的是"有哪些目标机"（主机名/用户名）——
// 同机别的用户能列目录就等于把这份清单送出去。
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

// TestSaveRegistryReportsUnverifiedPermissions D10 第三条：核验不过要**说出来**。
//
// 造法：把 HardenEnv 换成"永远给不出证据"的那一份（Windows 分支 + icacls 起不来）。
// 期望：① 条目照样落盘（用户的登记不能丢）；② 返回的 error 为 nil（"没锁住" ≠ "没存上"）；
// ③ RegistryWarn 收到那句话，且里面有可执行的手工命令。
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

// TestSecretStatusHidesPrivateKeyDirectory D16：私钥**路径**不再整条回显。
//
// 与 ListRemotes 的 v0.21.0 同一条纪律（不暴露用户主目录布局）——
// 同一份数据，两个接口不能一个遮一个不遮。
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
	// 没登记私钥时仍然是空串（"没有"要说得出，不能变成"…/"）。
	empty := NewEntry()
	empty.Credential.Identity = ""
	if got, _ := empty.SecretStatus(System().KeychainImpl())["identity"].(string); got != "" {
		t.Fatalf("没登记时应当是空串：%q", got)
	}
}
