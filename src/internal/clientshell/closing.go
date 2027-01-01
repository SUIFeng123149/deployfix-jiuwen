package clientshell

import (
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/tray"
)

const (
	CloseActionTray = "tray"
	CloseActionExit = "exit"
)

func NormalizeCloseAction(value string) (action string, known bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return CloseActionTray, true
	case CloseActionTray:
		return CloseActionTray, true
	case CloseActionExit:
		return CloseActionExit, true
	}
	return CloseActionTray, false
}

func CloseActionOf(config map[string]any) (action string, known bool) {
	client, _ := config["client"].(map[string]any)
	value := ""
	if client != nil {
		value, _ = client["close_action"].(string)
	}
	return NormalizeCloseAction(value)
}

const ClosingHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>妙手 · 正在关闭引擎</title>
<style>
  :root { --bg:#0a0a0b; --panel:#131316; --text:#eeeeef; --dim:#a4a4a8; --accent:#e8e8ea; }
  html, body { margin:0; height:100%; background:var(--bg); color:var(--text);
    font:15px/1.6 "Segoe UI","Microsoft YaHei",system-ui,sans-serif; }
  .box { height:100%; display:flex; flex-direction:column; align-items:center;
    justify-content:center; gap:14px; }
  .ring { width:46px; height:46px; border-radius:50%;
    border:4px solid var(--panel); border-top-color:var(--accent);
    animation:spin 0.9s linear infinite; }
  @keyframes spin { to { transform:rotate(360deg); } }
  h1 { margin:0; font-size:19px; font-weight:600; }
  p { margin:0; color:var(--dim); font-size:13px; }
</style>
</head>
<body>
  <div class="box">
    <div class="ring"></div>
    <h1>正在关闭引擎…</h1>
    <p id="hint">请稍候：引擎完全停下来之后，客户端会自动退出。</p>
  </div>
  <script>
    // 极简秒表（纯内联脚本，不引任何外链）：让"它还在动"这件事看得见。
    var waited = 0;
    setInterval(function () {
      waited += 1;
      document.getElementById("hint").textContent =
        "请稍候：引擎完全停下来之后，客户端会自动退出（已等待 " + waited + " 秒）";
    }, 1000);
  </script>
</body>
</html>`

// CloseOptions 是"窗口关掉之后那一段"的输入。
type CloseOptions struct {
	StopEngine   bool
	WaitTimeoutS float64
	Action       string
}

// trayTitle 是托盘图标的悬停提示（"这是谁"那一句话）。
const trayTitle = "妙手"

// EngineStopPollS 是"等引擎真死"的轮询间隔（秒）。
const EngineStopPollS = 0.5

const EngineStopWaitS = 15.0

func (s *Shell) AwaitWindowClose(session *Session, window nativewindow.Window,
	opts CloseOptions) {
	action, known := s.closeActionOf(opts.Action)
	if !known {
		s.say("配置里的关窗动作认不出（`[client] close_action`）：按默认「收进托盘」办")
	}
	if action == CloseActionTray {
		switch {
		case window == nil:
			s.say("这一档的窗口归 Edge/浏览器（不是我们的）：收进托盘叫不回来" +
				"⇒ 关窗就是关客户端，**引擎继续在后台跑**（这正是「收进托盘」要的那一半）")
		case s.opts.TrayIcon == nil:
			s.say("这一档没有托盘（`TrayIcon` 没接线）⇒ 关窗就是关客户端，" +
				"**引擎继续在后台跑**（这正是「收进托盘」要的那一半）")
		default:
			s.closeToTray(session, window, opts)
			return
		}
	}
	stopEngine := opts.StopEngine || action == CloseActionExit
	if !stopEngine || session == nil {
		// 不停引擎：老形状一个字不改（窗口在那就把它留住，等用户关）。
		if window != nil {
			window.Wait()
		}
		return
	}
	waitS := opts.WaitTimeoutS
	if waitS <= 0 {
		waitS = EngineStopWaitS
	}
	if window == nil {
		s.say("这一档的窗口是浏览器/系统的，客户端看不见你关窗：退出前先把引擎停掉并等它就绪关闭（没有关闭动画）")
		s.shutdownEngine(session, waitS)
		return
	}
	stopOnce := make(chan struct{})
	if s.consumeCloseRequest() {
		s.say("你在引擎就绪之前就关了窗：直接停引擎并退出（没有关闭动画可画）")
		s.shutdownEngine(session, waitS)
		window.Close()
		return
	}
	hooked := window.OnClose(func() bool {
		select {
		case <-stopOnce:
			return true
		default:
		}
		close(stopOnce)
		if window.SetHTML(ClosingHTML) {
			s.say("正在关闭引擎…（这一步的动画画在客户端窗口里）")
		} else {
			s.say("这一档画不了关闭动画（窗口内容不归我们），直接停引擎")
		}
		go func() {
			s.shutdownEngine(session, waitS)
			window.Close()
		}()
		return false // 拦下这次关窗：窗口留着让用户看见"正在关闭引擎…"
	})
	if !hooked {
		s.say("这一档拦不住关窗（窗口过程拿不到）：关窗后直接停引擎再退出，没有关闭动画")
	}
	window.Wait()
	if !hooked {
		// 拦不住的那一档：上面那句已经说清，这里补做收尾（`Wait` 返回 = 窗口真关了）。
		s.shutdownEngine(session, waitS)
	}
}

func (s *Shell) closeActionOf(given string) (action string, known bool) {
	if strings.TrimSpace(given) != "" {
		return NormalizeCloseAction(given)
	}
	if s.opts.CloseActionReader != nil {
		raw, ok := s.opts.CloseActionReader()
		action, _ := NormalizeCloseAction(raw)
		return action, ok
	}
	return NormalizeCloseAction(s.closeActionValue)
}

func (s *Shell) closeToTray(session *Session, window nativewindow.Window, opts CloseOptions) {
	waitS := opts.WaitTimeoutS
	if waitS <= 0 {
		waitS = EngineStopWaitS
	}
	quit := make(chan struct{})
	var once sync.Once
	icon, err := s.opts.TrayIcon(tray.Options{
		Title: trayTitle,
		Actions: tray.Actions{
			Open: func() {
				if fresh, stale := s.uiTokenStale(); stale {
					window.Navigate(UIURL(session.BaseURL, fresh))
					s.rememberUIToken(fresh)
					if !window.Show() {
						s.say("托盘：窗口没叫回来（这一档拿不到窗口句柄）")
						return
					}
					s.say("托盘：界面已叫回来（引擎重启过、令牌换新了，页面已经重新载入一次）")
					return
				}
				if !window.Show() {
					s.say("托盘：窗口没叫回来（这一档拿不到窗口句柄）")
					return
				}
				s.say("托盘：界面已叫回来")
			},
			Quit: func() { once.Do(func() { close(quit) }) },
			Diag: func() { s.exportDiag() },
		},
	})
	if err != nil {
		s.say("托盘起不来（" + err.Error() + "）⇒ 按「彻底退出」办")
		s.shutdownEngine(session, waitS)
		window.Close()
		return
	}
	s.say("托盘已就绪：以后关窗只把窗口收进通知区（引擎继续在后台跑）；" +
		"托盘图标里可以「打开界面」「导出诊断包」或「退出妙手」")
	select {
	case <-quit:
		s.say("你在托盘里选了「退出妙手」：现在停引擎并等它就绪关闭，然后退出客户端")
	case <-icon.Done():
		s.say("托盘图标的消息循环结束了（图标已经没了）：按「彻底退出」办，" +
			"不能留一个看不见也退不出的客户端")
	}
	s.shutdownEngine(session, waitS)
	icon.Stop()
	window.Close()
}

func (s *Shell) exportDiag() {
	if s.opts.DiagExport == nil {
		s.say("导出诊断包：这一档没有接线（`ShellOptions.DiagExport` 是空的）⇒ 用 `deployfix diag` 也能出包")
		return
	}
	path, summary, err := s.opts.DiagExport(s.config)
	if err != nil {
		s.say("导出诊断包失败：" + err.Error() + "（可以用 `deployfix diag` 再试一次）")
		return
	}
	if summary != "" {
		s.say("诊断包：" + path + "（" + summary + "）")
		return
	}
	s.say("诊断包：" + path)
}

func (s *Shell) markCloseRequest() bool {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closeRequested {
		return false
	}
	s.closeRequested = true
	return true
}

// consumeCloseRequest 读走"用户点过 X"这一笔（读过即清）。
func (s *Shell) consumeCloseRequest() bool {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	requested := s.closeRequested
	s.closeRequested = false
	return requested
}

func (s *Shell) noteSplashHost(host SplashHost) {
	s.closeMu.Lock()
	s.splashHost = host
	s.closeMu.Unlock()
}

func (s *Shell) abortSplash() {
	s.closeMu.Lock()
	host := s.splashHost
	s.splashHost = nil
	s.closeMu.Unlock()
	if host != nil {
		host.Close()
	}
}

func (s *Shell) shutdownEngine(session *Session, waitS float64) {
	if ok, err := s.StopEngine(); err != nil {
		s.say("停引擎没做成（" + err.Error() + "）")
	} else if !ok {
		s.say("停引擎没做成（引擎回 false）")
	}
	deadline := time.Now().Add(time.Duration(waitS * float64(time.Second)))
	for time.Now().Before(deadline) {
		if !s.deps.EngineHealthOK(session.BaseURL, ReadyTimeoutS) {
			s.say("引擎已停止：" + session.BaseURL)
			return
		}
		time.Sleep(time.Duration(EngineStopPollS * float64(time.Second)))
	}
	s.say("等引擎停止超时（" + humanSeconds(waitS) + "）：端口可能还在，可用 `deployfix engine stop` 复核")
}

func humanSeconds(value float64) string {
	text := time.Duration(value * float64(time.Second)).String()
	return text
}
