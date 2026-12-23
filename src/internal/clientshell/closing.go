package clientshell

// 关窗之后那一段（★ v0.56.64，用户第 4 条原话：
//
//	「客户端关闭时并没有和引擎联动，按照docker的设计是应该在用户选择彻底关闭时加载一个
//	 关闭引擎的动画然后等待引擎关闭后再退出客户端」）。
//
// # 为什么需要它（今天的形状是错的，而且是个真 bug）
//
// `--stop-on-exit` 原来只挂在 `Shell.Run` 的 `defer` 上，而窗口档**非阻塞返回**、真正的
// `window.Wait()` 在 `Shell.Run` **之外**（`internal/cli/run_client.go`）⇒ **引擎在用户
// 还没关窗时就被杀了**（参考实现是 `webview.start()` 阻塞返回之后才 `stop_engine()`）。
//
// # 现在的形状（⓪ 档能画动画的那一档）
//
//	装"关窗拦截"钩子（`Window.OnClose`）→ `Wait()`（用户点 X 被**拦下**，窗口留着）
//	  → 钩子里起一条 goroutine 做收尾：`SetHTML(关闭页)` → `StopEngine()` →
//	    轮询 `EngineHealthOK` 直到**真的不答**（或超时）→ `window.Close()` → `Wait()` 返回
//	  → 进程退出。
//
// ①/② 档（Edge / 浏览器）窗口不是我们的：`OnClose` 回 false（**拦不住**）、`SetHTML` 回 false
// ⇒ 那里**没有关闭动画**，只能"命令返回前把引擎停掉并等它真死"，而且**如实说一行**。

import (
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/tray"
)

// 关窗动作（配置 `[client].close_action`；v0.56.65，用户第 3 条）。
const (
	// CloseActionTray 收进托盘（**默认**，docker 同款）：关窗只是把窗口藏起来 + 托盘留一个图标，
	// 引擎继续在后台跑；托盘菜单里可以「打开界面」「导出诊断包」或「退出妙手」。
	CloseActionTray = "tray"
	// CloseActionExit 彻底退出：关闭动画 → 停引擎 → 等它真死 → 退客户端（v0.56.64 的 P3a 那条）。
	CloseActionExit = "exit"
)

// NormalizeCloseAction 把**用户写下的那个值**折成两个合法值之一
// （第二返回值 = 那个值**认不认得**；认不出 ⇒ 回默认 `tray` 但 `known=false`，
// 调用方据此**如实记一行**，绝不静默按自己的意思办）。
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

// CloseActionOf 从配置里取关窗动作（`[client] close_action`）。
//
// 取不到 / 空 ⇒ 默认 `tray`；认不出的值 ⇒ 也回 `tray` 但 `known=false`。
// **只读配置、不碰机器**：客户端本来就在读同一份 `config.toml`（`run_client.go` 的
// `deps.LoadConfig`），所以这里零新原语。
func CloseActionOf(config map[string]any) (action string, known bool) {
	client, _ := config["client"].(map[string]any)
	value := ""
	if client != nil {
		value, _ = client["close_action"].(string)
	}
	return NormalizeCloseAction(value)
}

// ClosingHTML 是"正在关闭引擎…"那一页（**自包含**：无 CDN / 无字体 / 无外链，纯 CSS 转圈）。
//
// 为什么带一个秒表：长操作"看起来卡住"是本项目的老教训（v0.56.58 整批都在治它）——
// 关引擎在个别机器上要十几秒，**让用户看见它在动**比什么文案都强。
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
	// StopEngine 为真 ⇒ 联动停引擎（"彻底退出"那一档）。
	//
	// ⚠ 它与被金标冻着的 `RunOptions.StopOnExit` **不是一回事**：后者挂在 `Shell.Run` 的
	// `defer` 上（在**用户关窗之前**就停引擎 —— 那正是用户报的"没联动"的另一半）；
	// 这一格是**关窗之后**那一段（`AwaitWindowClose`），两者各自可注入、互不影响。
	StopEngine bool
	// WaitTimeoutS 是"等引擎真的不答了"的上限（秒；<=0 ⇒ EngineStopWaitS）。
	WaitTimeoutS float64
	// Action 是**这一次**的关窗动作（`tray` / `exit`）；空 ⇒ 现场读
	// `ShellOptions.CloseActionReader`（再退到 `RunOptions.CloseAction`）。
	Action string
}

// trayTitle 是托盘图标的悬停提示（"这是谁"那一句话）。
const trayTitle = "妙手"

// EngineStopPollS 是"等引擎真死"的轮询间隔（秒）。
const EngineStopPollS = 0.5

// EngineStopWaitS 是"等引擎真死"的默认上限（秒）。
//
// 为什么不是"发完信号就算"：`engine.Stop` 内部是 taskkill → 等 → 强制，返回时进程可能
// 还在收尾；用户要的是"**引擎关掉了**再退客户端"，所以这里再盯一眼 health。
const EngineStopWaitS = 15.0

// AwaitWindowClose 是"窗口关掉之后那一段"的**唯一实现**（用户第 4 条 + 第 3 条）。
//
// 先定**动作**（`[client] close_action`，关窗那一刻重读一次）：
//
//	`tray`（默认）⇒ 收进托盘：藏窗口 + 挂图标，**引擎继续跑**；托盘里点「退出妙手」才走收尾；
//	`exit`       ⇒ 彻底退出：关窗 → 关闭动画 → 停引擎 → 等它真死 → 退客户端。
//
// 再按"有没有窗口 / 拦不拦得住关窗"分出口（**每一条都如实记一行**）：
//
//	① ⓪ 档（`window != nil` 且拦得住关窗）：拦截 → 关闭页 → 停引擎 → 等它真死 → 自己关窗；
//	② `window != nil` 但拦不住（拿不到子类化）：**没有动画**，关窗后停引擎 + 等它真死；
//	③ `window == nil`（①/② 档：窗口归 msedge/浏览器）：同上，且说清"这一档看不见关窗"、
//	  也**没有**托盘可收（窗口不是我们的 ⇒ 叫不回来）。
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
	// `exit` 这个动作**本身就是**"关掉客户端也关掉引擎"（用户选的就是这个）⇒ 它也算停引擎；
	// `--stop-on-exit` 仍然照旧能强制（两条取或）。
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
		// ③ 窗口不归我们：拦不了关窗，也没有能画动画的地方 ⇒ 如实说 + 现在就把引擎停干净。
		s.say("这一档的窗口是浏览器/系统的，客户端看不见你关窗：退出前先把引擎停掉并等它就绪关闭（没有关闭动画）")
		s.shutdownEngine(session, waitS)
		return
	}
	// ①/② 装钩子：**先拦住**这一次关窗，收尾做完再自己关。
	stopOnce := make(chan struct{})
	// ★ v0.56.64 补的那一格：**用户在加载页阶段就关窗**（引擎还没起来，窗口上装着
	// `openWindowRequest` 里那个"只记一笔"的早期钩子）⇒ 这里不能再 `Wait()` 等第二次关窗
	// ——窗口已经被拦下、没人会再点一次。直接走收尾。
	if s.consumeCloseRequest() {
		s.say("你在引擎就绪之前就关了窗：直接停引擎并退出（没有关闭动画可画）")
		s.shutdownEngine(session, waitS)
		window.Close()
		return
	}
	hooked := window.OnClose(func() bool {
		select {
		case <-stopOnce:
			return true // 收尾已经做完 ⇒ 放行（我们自己 Close 时不会再走 WM_CLOSE）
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
	window.Wait() // 用户关窗被拦下 ⇒ 一直等；直到我们收尾完自己 Close 才返回
	if !hooked {
		// 拦不住的那一档：上面那句已经说清，这里补做收尾（`Wait` 返回 = 窗口真关了）。
		s.shutdownEngine(session, waitS)
	}
}

// closeActionOf 定**这一次**的关窗动作（`given` 非空 ⇒ 就用它，测试/定制壳直给）。
//
// 优先级：`given` > `ShellOptions.CloseActionReader`（**现场重读配置**）> `RunOptions.CloseAction`
// > 默认 `tray`。`known=false` ⇒ 值认不出（调用方负责如实说一句）。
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

// closeToTray 是"关窗 = 收进托盘"那一档：挂上托盘图标，**进程与引擎都继续活着**。
//
// ⚠ **不许在这里 `Hide()`**（v0.56.65 真机探针抓到的产品 bug）：进入托盘模式**不等于**用户关过窗
// —— 用户可能正看着界面，窗口不该自己消失（docker 也不是一装好就把窗口收走）。收窗口这件事
// 由**那一枚早期钩子**在用户真点 X 时做（`clientshell.go` 的托盘分支：`Hide()` + 一句实话），
// 这里只负责"把图标挂上 + 等着"。
//
// 唯一出口：用户在托盘里点「退出妙手（同时关闭引擎）」⇒ 停引擎 → 等它真死 → 摘图标 → 关窗
// （调用方随后退进程）。托盘起不来时**如实记一行**并按"彻底退出"办（绝不静默留在后台）。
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
				// v0.56.136：引擎重启过就换个令牌 —— 页面留着旧 token 的话，每个 /api/v1 都 401
				// （真机症状：设置页整页「读取失败：缺少或错误的 X-DeployFix-Token」、保存回「没有改动」）。
				// 只在**真的换了**的时候重载；没换就只把窗口叫回来，不打断用户正在编辑的内容。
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
		// 托盘图标自己没了（消息循环结束：外部关掉了它的消息窗口、或这一档出了问题）。
		// ★ 必须收尾：不然这就是一个"看不见也退不出"的进程 —— 用户只能去任务管理器杀。
		s.say("托盘图标的消息循环结束了（图标已经没了）：按「彻底退出」办，" +
			"不能留一个看不见也退不出的客户端")
	}
	s.shutdownEngine(session, waitS)
	icon.Stop()
	window.Close()
}

// exportDiag 是托盘菜单那一项「导出诊断包」（v0.56.86 补齐）。
//
// 参考实现 `client._run_tray.on_diag`（`python-reference/src/deployfix/client.py:530-536`）：
//
//	with contextlib.suppress(Exception):
//	    bundle = collect(shell.config); path = write_bundle(bundle, Path.cwd())
//	    say(f"诊断包：{path}（{summary(bundle)}）")
//
// **一处有意差异**：参考实现把异常**静默吞掉**（`contextlib.suppress(Exception)`）；
// 这里**不吞** —— 点了没反应比报错更坏（同一份口径见 `internal/tray.Actions.Diag` 的注释）。
// 落点仍是**当下工作目录**（与参考实现一致），由生产装配决定，见 `internal/cli` 的 `systemClient`。
//
// 配置用**这一份壳正在用的那一份**（`s.config`，不重新读盘）：界面里看到的就是包里带走的。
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

// markCloseRequest 记下"用户点过 X 了"（第一次回 true）。
//
// 谁调它：`openWindowRequest` 给窗口装的那个**早期钩子** —— 窗口一出来就装上，
// 于是"加载页那几秒里关窗"也能被记住（那时 `AwaitWindowClose` 还没轮到）。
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

// noteSplashHost 记下当前那个加载页宿主（`runSplashWindowed` 用），
// 好让"加载页阶段关窗"能**立刻**把它收掉（不然那一圈要白等到 splash 超时）。
func (s *Shell) noteSplashHost(host SplashHost) {
	s.closeMu.Lock()
	s.splashHost = host
	s.closeMu.Unlock()
}

// abortSplash 关掉加载页宿主（`nil` ⇒ 什么都不做）。加载页那一圈的 `host.Wait` 会因此**立刻**
// 返回 false（页面确实没跳过去），整条流程随即走到 `AwaitWindowClose`。
func (s *Shell) abortSplash() {
	s.closeMu.Lock()
	host := s.splashHost
	s.splashHost = nil
	s.closeMu.Unlock()
	if host != nil {
		host.Close()
	}
}

// shutdownEngine 停引擎并**等它真的不答**（每一档共用这一份，不写第二遍）。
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
	// 超时也要如实说（绝不假装"已停止"）—— 用户至少知道该去看什么。
	s.say("等引擎停止超时（" + humanSeconds(waitS) + "）：端口可能还在，可用 `deployfix engine stop` 复核")
}

// humanSeconds 把秒数说成人话（`15.0` → `15s`）。
func humanSeconds(value float64) string {
	text := time.Duration(value * float64(time.Second)).String()
	return text
}
