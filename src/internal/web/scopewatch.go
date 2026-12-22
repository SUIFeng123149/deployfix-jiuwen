package web

// v0.56.79：**源码落地后主动探测、主动告诉模型、主动发卡**。
//
// # 要解决的问题（真实事故，2026-10-02 会话 `sd09304f845`，引擎 0.56.78）
//
// 用户只说了「部署这个项目」，结果**只部署了后端**（yudao-server 48080 + mysql + redis），
// 前端被静默丢掉。两条根因（都实测过 transcript）：
//
//	① 那条会话**根本没有 `submit_plan`**（`submit_plan` 0 次）—— 而 v0.56.77 的"勾选框"
//	   做在**计划审批卡**上 ⇒ **没交计划 = 没卡片 = 没人问用户**。
//	   "问用户"不能挂在计划卡上（计划是可选的）。
//	② 探测只发生在"会话起跑"与"计划审批那一刻"，而这两刻源码都还没到。该会话目录
//	   `D:\yudao` 起手是**空目录**，源码是 agent 在**会话中途** clone/铺开的；
//	   `SiblingRepos` 在起跑时探到 0 条 ⇒ 提示词那段纪律 gated 在 `sibling_repos` 非空上
//	   ⇒ **根本没进上下文**（`run.go` 的 `llm.BuildContextMessage` 只在 `Run` 进门时调一次）。
//	   于是 agent 按自己的判断把前端划掉，写进结论「…因此无法在本目录内启动 UI」。
//
// # 这一层做什么（三件事**同时**发生，第一次探到非空的那一刻）
//
//	① `session.PushUserMessage(<系统消息>)` —— 走既有的"中途插话"通道
//	   （`LiveSession.PushUserMessage` → `agent.Context.ExtraMessages`，每轮抽干）。
//	   消息**逐条点名**这些单元、写明"源码不在本目录、要 clone 才能部署"、
//	   并**明确禁止**在没经用户确认的情况下把它们排除。
//	② 触发一张 `kind == "scope"` 的**审批卡**（**不依赖模型交计划**）。
//	③ 探测到的这一批留在 `observed` 里（`mu` 保护），供**终局对账**（C）在 web 层使用。
//
// ⚠ **不再写 `agentCtx.SiblingRepos`**（v0.56.79 定稿后按 `-race` 的实测结论删掉了那个
// A′ 写回）：见 `scopeWatcher` 的注释 —— 那是"watcher 裸写 + agent 裸读"的真实竞态，
// 而 `internal/agent` 的读侧是硬边界。C 因此改在 web 层自己算。
//
// # 为什么是"后台 goroutine + 定时"而不是"挂在工具观察接缝上"
//
// 两条都评估过，选了 **goroutine + 定时（默认 15s，可用 `approval.scope_poll_s` 调）**：
//
//   - **工具观察接缝（`portObserverRegistry.Execute`）在"没有工具调用"时永远不会被触发**，
//     而这一层要等的恰恰是"源码出现"这个**与工具调用无关**的时刻：真实形状是 agent 正在
//     `git clone`（一次很长的工具调用）——那条路上"等下一次工具调用再说"就意味着
//     "clone 期间一个字都不说"，而 v0.56.77 的教训正是"等不到那个时刻"。
//   - 观察接缝仍然接上了，但它只做**加速**（`session.observeToolResult` 顺手叫醒 watcher），
//     **不承担判断**：探测节奏归 watcher，于是"只推一次"只有**一个**落点。
//
// # 三条硬要求（都落在这里）
//
//	① **随会话结束而停** —— `runSessionInner` 的 `defer watcher.Stop()`；`Stop()` 只关一次
//	   通道（`sync.Once`），重复调用安全。**本地策略形态（CLI / 远程宿主）根本不启动**
//	   （卡片是 Web UI 的东西，判据是 `session.usesLocalPolicy()`）。
//	② **最多推一次** —— `fired` 标志在锁里翻转；探到非空之后 watcher **立刻退出**
//	   （不再轮询、不再探、不再推）。
//	③ **金标看不见** —— 不碰 `ToolResult`、不新增 `Emit`：这条路径只调
//	   `PushUserMessage` / `RequestApproval`（后者是**用户交互**，不是 emit）。

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// scopePollInterval 是"等源码出现"的轮询间隔。
//
// 15 秒是**权衡**：源码 clone 通常几十秒到几分钟，探一次的成本是几次 `ListDir` / 读几个
// 顶层 `*.md`（`intake.SiblingRepos` 是只读探测，不落盘、不起子进程、不出网）；
// 再密就是白烧 IO，再疏就会让"用户已经能看见源码"与"引擎开口"之间隔太久。
const scopePollInterval = 15 * time.Second

// scopeWatcher 是"等源码落地 → 推一次通知 → 发 scope 卡"的后台观察者。
//
// **一条会话一个**；`StartScopeWatcher` 返回 nil 表示"这条路不适用"（调用方不必判）。
//
// # ⚠ 它**不写任何 agent 侧字段**（v0.56.79 定稿时的那个 A′ 写回已删）
//
// 早先的设计是"探到之后把这一批单元写回 `agentCtx.SiblingRepos`，让
// `internal/agent` 的终局对账（`undeliveredUnits`）自己看见它们"。**那个设计被删了**，
// 理由是 `go test -race` 抓到的**真实竞态**（12 连跑命中 2 次）：
//
//	Write at … by watcher goroutine:  web.publishScopeUnits()      scopewatch.go:373
//	Previous read at … by agent goroutine: agent.(*Agent).contextObject()  agent.go:570
//	                                  ← agent.New → Run 的**进门第一步**就读这个字段
//
// 也就是说：watcher 的第一拍是**立刻** check（源码本来就在手上的会话里，那一刻
// `agent.New` 可能还没跑完），而 `agent.go:570-571` 是**裸字段读**（`len` / `append`）
// —— 两者之间**没有任何 happens-before 边**。Go 的内存模型对"非原子的并发字段读"
// 不给形式化保证，`atomic.Value` 也不能把**另一条 goroutine 的裸读**变安全。
// 把它"挪到 `agent.New` 之后"只是把确定性失败换成偶发通过 = **假绿**，所以没做。
//
// 现在的形状：探测结果**只留在这把 `mu` 保护的 `observed` 里**（读侧 `ObservedUnits()`），
// 跨 goroutine 的裸字段写**彻底没有了** ⇒ `-race` 干净。终局对账（C）改由 **web 层**
// 自己算（`undeliveredUnitsOf` / `scopeGapNotice`，见本文件下半段）。
type scopeWatcher struct {
	session  *LiveSession
	probe    func() []*pyjson.Object
	interval time.Duration

	// ── v0.56.84：**实测现实**那本台账的原料（引擎侧自己持有）─────────────────
	//
	// 为什么放在 watcher 上而不是让模型报：这一版的教训就是"提示词纪律两次都不生效"，
	// 所以"用户期望 vs 实际部署"的比对**必须由引擎自己做**。这三格全是**观测**：
	//
	//	root     —— 项目根（`profile.Root`，与探针同一个）；
	//	detectFS —— 只读文件系统问法（`opts.Intake.DetectFS`）；**nil = 没挂**（单测 / CLI），
	//	            那时源码那条判据判不出来 ⇒ 如实走"无法判定"，绝不当成"已完成"。
	//	bgPids   —— 终局那一刻的后台进程（`run.go` 从 `ctx.BgPids` 快照进来）。
	root     string
	detectFS intake.DetectFS
	bgPids   []int

	// realityExtra 是**判据专用**的"运行时现场补种"（生产路径恒为零值）。
	//
	// 为什么留这一格：`scopeRealityNotice` 的现场是从**活会话**上取的（端口采集器 /
	// 组件清单），而表驱动判据造的是"一条没有真跑过工具的会话" —— 没有这一格，
	// 判据就只能验"源码那条"，验不到"端口 / 组件"这两条证据的**接线**。
	// **它不改生产语义**：`scopeRuntimeSnapshot` 只在这一格非零时覆盖，
	// 而生产路径没有任何地方写它（源码级接线守卫也不认它）。
	realityExtra *scopeRuntime

	mu       sync.Mutex
	observed []*pyjson.Object // 探到的那一份（给 scope 卡与终局对账用）
	fired    bool             // 探到过**非空**（"探索真的发生过"⇒ 推通知 + 发卡，只推一次）
	probed   bool             // 至少探过一拍（**含探到空**）；读侧 nil 与否看它，不看 fired

	// ── v0.56.103（P0-④）：**外部服务**那一路探针 ──────────────────────────────
	//
	// 与主探针（`probe`）分开的理由是**时机不同**：主探针找"另一个仓库的指针"（README 里
	// 就会写），而这一路要等**源码真的落地**才能扫出依赖清单（`package.json` / `pom.xml` /
	// `application.yml`）。真实事故里 agent 是**会话进行中**才 clone 的，起跑那一刻目录是空的。
	//
	// `requiredFired` 与 `fired` 一样只翻一次：探到非空 ⇒ 推一条消息（告诉模型它还需要哪些
	// 外部服务）然后**这一路收工**。**不写 agent 侧任何字段**（只推消息）——
	// 写字段会重演 v0.56.79 那次被 `-race` 抓到的真实竞态，见本文件头注。
	requiredProbe func() []*pyjson.Object
	requiredFired bool

	notify chan struct{} // 观察接缝的"叫醒"信号（缓冲 1，非阻塞）
	stop   chan struct{}
	once   sync.Once
	done   chan struct{} // 退出后关闭（单测据此等干净收尾，不泄漏 goroutine）
}

// ── 告警的篇幅预算（v0.56.99，P1-⑥）──────────────────────────────────────────
//
// 病灶：`deployed.json` 的 `last_message` 是 `summary[:` + `lastMessageRuneLimit` + `]`
// （`backfill.go`，金标钉着、改不得）。v0.56.79 起告警**顶格**加，解决的是"告警排在结论
// 后面、被那 400 个字截掉"；可**告警自己**一样会被截 —— 真实事故（会话 `se10b382021`）里
// `node_modules/*/README.md` 被判成交付单元（intake 侧已按 P1-④ 修），pending 上百条，
// 点名清单一口吃光 400 个字，用户看到的是半个名单 + 半句话：连收尾的
// 「—— 详见计划里的「本次交付范围」」都没了（`_scratch/df_db_out.txt:89` 的现场）。
//
// 口径：**计数与收尾提示一个字不少，点名清单有预算**，装不下就退化成「A、B…等 N 个」；
// 段与段之间再在唯一组装点（`scopeTerminalSummary`）做一次总预算。
//
// ⚠ 与 `internal/agent/delivery.go` 的 `gapNotice` 必须**逐字同形**：那边有一份
// **有意为之的第二实现**（理由见 scopewatch.go 的 C 段注释），预算常量也复制了一份。
const (
	// noticeBudget 是告警的上限 —— 既是**单段**的上限，也是**所有段合起来**的上限。
	//
	// 为什么不是 400：那 400 个字里还挤着两份东西 ——
	//   ① `internal/agent/delivery.go::gapNotice` 那份**逐字同形**的第二实现（≤ noticeAgentCeiling）；
	//   ② 结论正文自己的开头。
	// 所以 280 + 120 = 400 ≤ 400（`TestNoticeBudgetLeavesRoomForTheConclusion` 钉住这条算术）。
	noticeBudget = 280
	// noticeListBudget 是单段告警里"点名清单"的上限。取 60 是为了**不动既有行为**：
	// `TestScopeGapNoticeWordingMatchesTheAgent` 钉着"两个正常长度的单元名都要点出来"。
	noticeListBudget = 60
	// noticeReasonBudget 是单段告警里"逐条理由"的**条数**预算（甲/乙两档才有）：
	// 攒够这个字数就停止再列，剩下的折成「…另有 N 条理由从略」。
	// ⚠ 与 `noticeReasonWidth` 是两回事：这一格管**列几条**，那一格管**单条多长**
	// （正常理由比这一格的预算长 —— 所以实际总是"列一条 + 一句另有 N 条"）。
	noticeReasonBudget = 40
	// noticeReasonWidth 是**单条**理由的字数上限。
	//
	// 它是**防御性**的（一条 5000 字的理由不该把整段告警挤没），不是主要手段：
	// 正常的一条硬证据（"① 源码**没到**：…；② 没找到构建产物（dist / build / target / …）；③ 声明用端口 8080…"）
	// 约 170 个字，**必须整条留下** —— 切短了判据就读不到
	// （`TestRealityDeclaredPortNotObservedIsReported` 直接钉着 "8080"，而它在第 160 个字之后）。
	// 180 是"正常理由整条留下"的下界；极端多理由时总预算（`clipNotice`）兜底，
	// 那时收尾那句"另有 N 条"可能被收掉一截，但 `clipNotice` 自己的「…」仍在。
	noticeReasonWidth = 180
	// noticeNameRunes 是单个单元名的上限（防御退化输入：一条 500 字的"名字"）。
	noticeNameRunes = 40
	// noticeAgentCeiling 是 agent 侧那份同形告警的**上界**（固定话术 + 点名预算）。
	//
	// 它只是一个算术常量（两份实现各自编译单元，import 不了对方的常量）——
	// 数值由 `internal/agent/delivery.go` 的常量与话术长度决定，改动那边要同步这里。
	noticeAgentCeiling = 120
)

// clipNotice 是告警篇幅的**硬保证**：任何一段告警都不许比 `noticeBudget` 长。
//
// 上面两个清单预算（点名 / 理由）是"先算好再拼"的软保证 —— 固定话术有多长、清单实际
// 装进几条，都要手算；这一格是兜底：五花八门的输入（超长单元名、超多理由）堆到一处时，
// 它保证**永远不会**把 `last_message`（`summary[:400]`）撑爆。
//
// 收尾补一个换行对：「…\n\n」—— 省略号说明"这里少了东西"，空行保持段与段之间的分界
// （`enforceNoticeBudget` 按空行切段）。
func clipNotice(notice string, budget int) string {
	runes := []rune(notice)
	if len(runes) <= budget {
		return notice
	}
	const suffix = "…\n\n"
	room := budget - len([]rune(suffix))
	if room < 0 {
		room = 0
	}
	return string(runes[:room]) + suffix
}

// clipList 在**字数预算**内保留清单的前若干条（**至少留一条**），并回被省下的条数。
//
// 至少留一条：一条都不点名的告警等于没有信息量；单条超预算时照留（所以在 `enumerated`
// 里还会对每一条做 `clipText` —— 那才是硬保证）。
func clipList(items []string, budget int) ([]string, int) {
	used := 0
	for index, item := range items {
		cost := utf8.RuneCountInString(item)
		if index > 0 {
			cost++ // 一个分隔符
		}
		if used+cost > budget && index > 0 {
			return items[:index], len(items) - index
		}
		used += cost
	}
	return items, 0
}

// clipText 把一段文本按 rune 截到 n（带省略号，免得看起来像一个正常结束的句子）。
func clipText(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n || n <= 0 {
		return text
	}
	if n == 1 {
		return "…"
	}
	return string(runes[:n-1]) + "…"
}

// enumerated 点名列清单（预算内），被省下的折成「…等 N 个」。
func enumerated(names []string) string {
	return enumeratedWith(names, noticeListBudget)
}

// enumeratedWith 是 `enumerated` 的**可调预算**版本（`enumerated` 走默认预算；
// `clipNotice` 的收尾段要另一档时用它）。
func enumeratedWith(names []string, budget int) string {
	kept, dropped := clipList(names, budget)
	clipped := make([]string, 0, len(kept))
	for _, name := range kept {
		clipped = append(clipped, clipText(name, noticeNameRunes))
	}
	out := strings.Join(clipped, "、")
	if dropped > 0 {
		out += "…等 " + itoa(dropped) + " 个"
	}
	return out
}

// enumeratedReasons 逐条列理由（预算内），被省下的折成一行显式说明。
func enumeratedReasons(reasons []string) string {
	kept, dropped := clipList(reasons, noticeReasonBudget)
	clipped := make([]string, 0, len(kept))
	for _, reason := range kept {
		clipped = append(clipped, clipText(reason, noticeReasonWidth))
	}
	out := strings.Join(clipped, "\n  ")
	if dropped > 0 {
		out += "\n  …另有 " + itoa(dropped) + " 条理由从略"
	}
	return out
}

// StartScopeWatcher 起一个交付面观察者（**两条探针各自探到非空就收工**）。
//
// `required` 是**可选**的第二条探针（v0.56.103，P0-④）：探"源码落地之后这个工程还需要哪些
// 外部服务"，探到非空就推一条用户消息给模型。**不传 / 传 nil ⇒ 这一路一次都不跑**
// （单测、CLI、金标走这条）⇒ 既有行为零变化。
//
// ⚠ 为什么它在**构造参数**里而不是一个 `Set…` 方法：`go watcher.run()` 立刻跑第一拍，
// 而那两条探针的收工条件要一起满足才退出 —— 用方法晚装的话，第一拍会看到 `requiredProbe
// == nil` 并据此判"这一路收工"，一旦主探针同一拍也探到非空，`run()` 当场退出、
// **第二条探针永远等不到那一拍**（第一版就是这么写的，判据当场抓住）。
//
// 返回 nil 的三种情况（都是"这条路不适用"，不是错误）：
//   - 没会话 / 没探针（单测、金标、CLI 的某些装配）；
//   - 会话装了**本地策略**（CLI / 远程宿主）：卡片是 Web UI 的东西，本地形态不问 Web UI；
//   - 会话已经结束（没什么可等的）。
func StartScopeWatcher(session *LiveSession,
	probe func() []*pyjson.Object,
	required ...func() []*pyjson.Object) *scopeWatcher {
	if session == nil || probe == nil || session.usesLocalPolicy() || session.Done() {
		return nil
	}
	watcher := &scopeWatcher{
		session:  session,
		probe:    probe,
		interval: scopePollIntervalFor(session),
		notify:   make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	if len(required) > 0 && required[0] != nil {
		watcher.requiredProbe = required[0]
	}
	go watcher.run()
	return watcher
}

// scopePollIntervalFor 取本会话的轮询间隔（配置 `approval.scope_poll_s`，缺省 15s）。
//
// 配置读法与 `NewLiveSession` 读 `approval.timeout_s` **同一处、同一形状**——
// 不另造第二份配置口径。下限 5ms 只为单测能用毫秒级节奏（生产不会配这么小）。
func scopePollIntervalFor(session *LiveSession) time.Duration {
	interval := scopePollInterval
	if section, ok := session.AppConfig["approval"].(map[string]any); ok {
		if value, present := section["scope_poll_s"]; present {
			seconds := pyFloatOrZero(value)
			if seconds > 0 {
				interval = time.Duration(seconds * float64(time.Second))
			}
		}
	}
	if interval < 5*time.Millisecond {
		interval = 5 * time.Millisecond
	}
	return interval
}

// Stop 让观察者收工（**幂等**：只有第一次关通道）。
func (w *scopeWatcher) Stop() {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.stop) })
}

// Wait 等观察者真的退出（单测用；生产不需要 —— `defer Stop()` 之后 goroutine 自己收尾）。
func (w *scopeWatcher) Wait() {
	if w == nil {
		return
	}
	<-w.done
}

// nudge 是观察接缝的"叫醒"：**非阻塞**（缓冲 1 ⇒ 连着叫醒很多次也只探一次）。
// 没在跑（nil）⇒ 什么都不做。
func (w *scopeWatcher) nudge() {
	if w == nil {
		return
	}
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

// run 是观察者主循环。
//
// 第一拍**立刻**探一次（源码可能早就铺好了，只是起跑那一刻还没到）；之后每 `interval`
// 探一次，直到两条探针**各自**收工（见 `check` / `checkRequired`）或 `Stop()`。
//
// 为什么是两条而不是一条：`check` 找"另一个仓库的指针"（README 里就写着，通常第一拍就有），
// `checkRequired`（v0.56.103，P0-④）要等**源码落地**才能扫依赖清单 —— 两条的时机不同，
// 绑成一条会让"源码落地那一刻再探一次"永远等不到。
func (w *scopeWatcher) run() {
	defer close(w.done)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		scopeDone := w.check()
		requiredDone := w.checkRequired()
		if scopeDone && requiredDone {
			return
		}
		select {
		case <-w.stop:
			return
		case <-ticker.C:
		case <-w.notify:
		}
	}
}

// check 探一次；探到非空就 fire 并回 true（**回 true 之后不再探**）。
func (w *scopeWatcher) check() bool {
	units := w.probe()
	w.mu.Lock()
	if w.fired { // 兜底：并发/重复进入时也只推一次
		w.mu.Unlock()
		return true
	}
	// 每一拍都记读数（**含探到空**）：`ObservedUnits()` 的 nil 与否看 `probed`，不看 `fired`
	//（理由见 `RefreshObserved`）。⚠ 赋值必须在上面那道 `fired` 兜底**之后** ——
	// 否则 fire 之后来的 nudge（`live.go` 的观察接缝）会拿一拍空读数把那一份抹掉。
	w.observed = units
	w.probed = true
	if len(units) == 0 {
		w.mu.Unlock()
		return false
	}
	w.fired = true
	w.mu.Unlock()
	w.fire(units)
	return true
}

// checkRequired 探一次"还需要哪些外部服务"；探到非空就推一条消息并回 true。
//
// 回 true 的含义是"**这一路收工了**"（探到过了，或压根没装探针）；回 false = 还没到火候
// （源码没落地 / 清单里一条证据都没有），下一拍再试。
//
// ⚠ 与 `check` 一样，**只推消息、不写 agent 侧任何字段** —— 本函数跑在观察者 goroutine 上，
// 写 `agentCtx` 会重演 v0.56.79 那次被 `-race` 抓到的真实竞态（见文件头注）。
func (w *scopeWatcher) checkRequired() bool {
	w.mu.Lock()
	probe := w.requiredProbe
	already := w.requiredFired
	w.mu.Unlock()
	if probe == nil || already {
		return true
	}
	units := probe()
	if len(units) == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.requiredFired { // 兜底：并发/重复进入时也只推一次
		return true
	}
	// ⚠ 推消息与 `requiredFired = true` 必须在**同一把锁内**、且推消息在前。
	//
	// v0.56.107：原先先翻旗再解锁、然后才推，中间那段窗口里 `requiredFired` 已经可见
	// 而消息**还没进队列** ⇒ 任何"看见 true 就去数消息"的读者（`run()` 那一圈与直接调
	// `checkRequired()` 的单测并发时就是这种读者）会数到 0 条。
	// 判据 `TestCheckRequiredPushesOnlyOnce` 因此**间歇性**红（HEAD 上实测 300 次红 8 次，
	// 与那一轮改动无关，是既有窗口）。修法是把不变量做成"**持锁可见**"：
	// 谁看得见 `requiredFired == true`，谁就一定看得见那条消息。
	//
	// 锁序：`w.mu` → `LiveSession.attachMu`（`PushUserMessage`）。反方向不存在 ——
	// `attachMu` 的持有者（`SetProjectRoot` / `Components` / `AddComponent` / `TakeUserMessages`）
	// 一律不回调 `scopeWatcher`，故无环。
	w.session.PushUserMessage(requiredServicesMessage(units))
	w.requiredFired = true
	return true
}

// RefreshObserved v0.56.99（P1-⑤）：**在终局那一刻再探一次**，把 `observed` 换成现场的那一份。
//
// 为什么非有不可：`check()` 只在**第一拍非空**时 fire 一次就退出（"探针只跑一次"是被
// `TestScopeWatcherFiresExactlyOnceWithOneNotification` 钉住的既有契约），于是 `observed`
// 冻结在**首拍**。可交付面是**会变的**：agent 可能真把前端 clone 进来（候选举手消失）、
// 也可能在首拍之后才把 `yudao-ui/*/README.md` 铺好（候选变多）。结果是同一份终局现场
// 报出来的「本次探测到 N 个交付单元」取决于**轮询与 agent 谁先跑**——**计数不可复现**，
// 而那个 N 是要写进用户结论与 `last_message` 的。
//
// 为什么不让 `run()` 一直轮询（更"自然"的改法）：那会改掉"探针只跑一次"这条被钉住的契约，
// 并且 `Wait()` 会等到 `Stop()` 才返回 ⇒ 现有那批判据全部挂死（判据强度只许升不许降，
// 所以这里**不动生命周期**，只在消费点补一次现场读数）。
//
// 探到**空**同样覆盖：全部到齐（或候选消失）**就是**"没有缺口"这个结论本身 ——
// 保留首拍那份反而会把已经交付完的单元继续报成"从未进入部署范围"。所以这一格**照实覆盖**，
// 不看新旧两份谁长。
//
// `fired` / `probed` 两格是分开的（**这就是本条修复的另一半**）：
//
//	`fired`   —— 表达"探索真的发生过"（推通知 + 发卡只许一次，`check()` 的幂等闸）；
//	`probed`  —— 表达"至少探过一拍（含探到空）"，`ObservedUnits()` 的 nil 与否看**它**。
//
// 为什么必须分开：v0.56.79 的真实场景是「`D:\yudao` 起手是空目录」⇒ 首拍探到 0 条、
// 从来没 `fired`。若读侧仍看 `fired`，那么终局刷新**探到了**三个没进过部署范围的单元
// 也会被 `ObservedUnits() == nil` 静默丢掉 —— 缺口照样看不见，等于没修。
func (w *scopeWatcher) RefreshObserved() {
	if w == nil {
		return
	}
	units := w.probe()
	w.mu.Lock()
	w.observed = units
	w.probed = true
	w.mu.Unlock()
}

// ObservedUnits **这一份就是终局报文要用的那一份**（首拍 fire 的那份，或 `RefreshObserved`
// 之后现场的那份）。**一份读数都没有 ⇒ nil**。
//
// nil 与否看两格**任一**成立：`fired`（探到过非空 ⇒ 也推过通知/发过卡）或 `probed`
// （探过一拍，含探到空）。为什么要带上 `probed`，见 `RefreshObserved` 的注释
// （起手空目录 + 终局才铺开的现场）。为什么不是只看 `probed`：手工造的 watcher
// （`scopereality_internal_test.go::realitySeededWatcher` 那样只写 `observed` + `fired`）
// 也必须读得出来 —— 判据强度只许升不许降。
// v0.56.77 的 `scopeUnitsOrNil`（计划卡那条）走的是 `fire()` 自己带出去的那一批，不动。
func (w *scopeWatcher) ObservedUnits() []*pyjson.Object {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.fired && !w.probed {
		return nil
	}
	return w.observed
}

// SetRealitySources 记下"实测现实"那本台账的原料（**引擎侧**；`run.go` 起跑时调一次）。
//
// v0.56.84：`root` 与 `detectFS` 都是引擎的观测（**不是模型的话**）。重复调用安全
// （后一次只覆盖同一批原料）。**不挂 ⇒ 源码那条判不出来** ⇒ 走"无法判定"如实说。
func (w *scopeWatcher) SetRealitySources(root string, detectFS intake.DetectFS) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.root, w.detectFS = root, detectFS
	w.mu.Unlock()
}

// SetBackgroundPids 记下终局那一刻的后台进程（`run.go` 在终局那一步快照进来）。
func (w *scopeWatcher) SetBackgroundPids(pids []int) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.bgPids = append([]int(nil), pids...)
	w.mu.Unlock()
}

// scopeRuntimeSnapshot 取一次对账用的运行时现场（**全是引擎的观测**）。
func (w *scopeWatcher) scopeRuntimeSnapshot() scopeRuntime {
	if w == nil {
		return scopeRuntime{}
	}
	w.mu.Lock()
	root, detectFS := w.root, w.detectFS
	bgPids := append([]int(nil), w.bgPids...)
	extra := w.realityExtra
	w.mu.Unlock()
	snapshot := scopeRuntime{
		root:           root,
		fs:             detectFS,
		observedPorts:  w.session.PortSnapshot(),
		componentNames: lowerComponentNames(w.session.Components()),
		approvedPlan:   w.session.ApprovedPlan(),
		bgPids:         bgPids,
	}
	// 判据可以补种现场（**生产路径不写这一格**，见 `realityExtra` 的注释）。
	if extra != nil {
		if extra.observedPorts != nil {
			snapshot.observedPorts = extra.observedPorts
		}
		if extra.componentNames != nil {
			snapshot.componentNames = extra.componentNames
		}
	}
	return snapshot
}

// fire 是"第一次探到非空"的那一次（**只此一次**）：通知模型 → 发卡 → 报结果。
func (w *scopeWatcher) fire(units []*pyjson.Object) {
	// ⓪ v0.56.104（用户第 1 条）：「向用户提问的卡」必须**真的挡住 agent**。
	//
	// 这一段以前只是"在 watcher 自己的 goroutine 上等用户"（见 `requestScopeApproval` 的
	// 注释原话「**不在 agent 的线程上**」）⇒ agent 主循环照跑，于是这张卡还没人答，
	// 下一个工具（常常正是要审批的 T2/T3）又弹出一张权限卡 —— 用户面前两叠卡同时开着。
	// 闸门放在 `LiveSession`（`BeginUserQuestion` / `AwaitUserQuestion`），被 agent 的
	// 两处必经接缝读取：主循环每轮的 `TakeUserMessages`、每次工具调用的 `Execute`。
	// 卡片有了结局（勾选 / 拒绝 / 超时）就 `EndUserQuestion` 放行。
	if w.session.BeginUserQuestion() {
		defer w.session.EndUserQuestion()
	}
	// ① **先让模型知道**（走既有的"中途插话"通道，agent 每轮抽干一次）。
	//
	// 顺序有意为之：通知里要写"我同时发了一张确认卡"，所以通知必须在发卡**之前**落地；
	// 而发卡那一句（`RequestApproval`）是**阻塞等用户**的，压在它后面会把通知一起压住。
	w.session.PushUserMessage(scopeDiscoveredMessage(units))
	// ② 发卡并**报结果**（获批 / 被拒 / 超时三条路都要有话说，见 `scopeDecisionMessage`）。
	//    探测到的那一批已经在 `w.observed` 里（`mu` 保护）—— 终局对账（C）从那里读，
	//    **不往 agent 侧写任何字段**（见 `scopeWatcher` 的注释）。
	outcome, selected := w.requestScopeApproval(units)
	// v0.56.193：**勾了就真的接进来**（用户 m04088 的方案 B）。
	//
	// 改前这里只推一条「本次部署范围」的消息 —— 根目录没加进 cwd 白名单、组件清单没落、
	// `deployed.json` 没有行。模型照着消息去 clone，下一条命令就被「cwd 越界」挡住，
	// 用户看到的是「勾了也白勾」。现在勾选集合同时走一遍接入口（`Workers.AttachScopeUnits`）。
	//
	// 顺序有意为之：**先接、后说话** —— 后面那条消息要么报范围、要么报「接进来了」；
	// 反过来的话模型可能在根还没加进去时就开工了。
	attached := w.session.attachScopeUnits(selected, units)
	w.session.PushUserMessage(scopeDecisionMessage(outcome, selected, units))
	if text := scopeAttachMessage(attached); text != "" {
		w.session.PushUserMessage(text)
	}
}

// requestScopeApproval 推一张 `kind == "scope"` 的确认卡并等用户（**不在 agent 的线程上**）。
//
// 两件事都必须对：
//
//   - `scopeUnits` 回调给的正是"探索到的这一份" ⇒ 卡片带勾选框（**非空才带**，
//     空集合那一格根本不出现 ⇒ 既有 `webapi` 金标 8 键逐字节不变）；
//   - 参数是 `scopeUnits != nil` ⇒ `RequestApprovalChecked` **不发**它那条计划卡专用的
//     `approvalSelectionMessage`（那一批勾选由 `scopeDecisionMessage` 报，见那里的注释）。
//
// 返回的结局是"**有人应答且勾了**吗"的三态原料：`approved` + `answered` + 勾选集。
func (w *scopeWatcher) requestScopeApproval(units []*pyjson.Object) (string, []string) {
	items := units
	approved, outcome, selected := w.session.RequestApprovalChecked(tools.ApprovalRequest{
		Kind:        "scope",
		Description: scopeCardDescription(units),
		PlanSteps:   scopeCardSteps(units),
	}, func() []*pyjson.Object { return items })
	if !approved {
		return "unconfirmed", selected
	}
	if len(selected) == 0 {
		// 点了允许却一个都没勾 ⇒ 这是**用户的选择**（不是"未经确认"），措辞要分开。
		if outcome != nil && !outcome.answered {
			return "unconfirmed", selected
		}
		return "empty-pick", selected
	}
	return "selected", selected
}

// ── 三条消息（用户可见 / 模型可见的措辞都在这一个文件里）────────────────────────

// scopeDiscoveredMessage 是"源码落地了"那条系统消息（**逐条点名**）。
//
// 措辞的三条硬要求来自 v0.56.76 那条纪律（原来只在提示词里、而且 gated 在
// `sibling_repos` 非空上 ⇒ 会话起跑时目录是空的时**根本没进上下文**）：
//   - **逐条点名**这些单元（模型不能只看见一个数字）；
//   - 写明**源码不在本目录、要 clone 才能部署**（这正是事故里那句
//     「无 package.json，前端源码为独立仓库，因此无法在本目录内启动 UI」的反面）；
//   - **明确禁止**在没经用户确认的情况下把它们排除。
func scopeDiscoveredMessage(units []*pyjson.Object) string {
	lines := []string{"（系统）**探测到本工程的交付面不止当前目录**：会话进行中读到了 " +
		itoa(len(units)) + " 个后端之外/独立的交付单元 ——"}
	for _, unit := range units {
		lines = append(lines, "  "+scopeUnitLine(unit))
	}
	lines = append(lines,
		"这些单元的源码**不在当前目录里**（要 clone 才能部署），所以"+
			"「本目录里没有 package.json / 没有前端源码」**不构成「无法部署它」的理由**。",
		"⚠ **禁止**在未经用户确认的情况下把它们排除出本次部署范围。"+
			"我同时发了一张「本次要部署哪些？」的确认卡，**以用户的勾选为准**。")
	return strings.Join(lines, "\n")
}

// scopeDecisionMessage 把 scope 卡的**结果**写成一条喂给模型的消息。
//
// ⚠ 这里是"**诚实**"的落点（v0.56.76 的教训：没人问过用户却写「用户未选择」是假话）。
// 三种结果三种措辞，**绝不含糊**：
//
//	"selected"    用户明确勾了 → 按勾选集执行，未勾选的不要克隆 / 构建 / 启动；
//	"empty-pick"  用户批准了但一个都没勾 → 本次不纳入，原因写「用户没有勾选」；
//	其余（rejected / unanswered）→ 本次**不要** clone / 构建 / 启动，终局报告如实列出
//	              （未纳入 + 原因：**未经用户确认**）。
func scopeDecisionMessage(outcome string, selected []string, units []*pyjson.Object) string {
	switch outcome {
	case "selected":
		return approvalSelectionMessage(selected, units)
	case "empty-pick":
		return "（系统）用户在「本次要部署哪些？」的确认卡上点了允许，但**没有勾选任何交付单元** ⇒ " +
			"本次部署范围就只含当前目录这一个单元；上面点名的单元**不要**克隆 / 构建 / 启动，" +
			"终局报告里如实列出（未纳入 + 原因：用户没有勾选）。"
	default:
		return scopeUnconfirmedMessage(units)
	}
}

// scopeUnconfirmedMessage 是"没人确认"那条消息（超时按拒绝 / 用户点了拒绝）。
//
// **为什么不能写「用户未选择」**：那句话只在"用户真的有过选择动作"时才是真的。
// 卡片发出去没人答（超时）也写"用户未选择"，就是 v0.56.76 那个自证的假话。
func scopeUnconfirmedMessage(units []*pyjson.Object) string {
	names := scopeUnitNames(units)
	listed := "这些单元"
	if len(names) > 0 {
		listed = strings.Join(names, "、")
	}
	return "（系统）用户**没有确认**要部署 " + listed + " ⇒ " +
		"本次**不要**克隆 / 构建 / 启动它们，也不要因为它们「部署不了」就改口说前端不存在；" +
		"终局报告里必须**如实列出**（未纳入 + 原因：**未经用户确认**）。"
}

// approvalSelectionMessage 在 `live.go`（v0.56.77 的原文，措辞一个字都没动）。

// ── C：终局对账（**在 web 层自己算**，不写 agent 侧任何字段）────────────────────
//
// # 为什么这里有一份**有意为之的第二实现**
//
// `internal/agent/delivery.go` 的 `undeliveredUnits()` 已经有一份同口径的判据
// （应交付 = `ctx.SiblingRepos` − 已交代 = 计划原文/已接入组件）。这里**重复了一次**，
// 理由是**硬边界 + 内存模型**，不是"没想到复用"：
//
//   - 要让 agent 那份判据看见探测结果，就得**并发写 `agentCtx.SiblingRepos`**，
//     而 agent 侧读它是**裸字段读**（`agent.go:570-571` 的 `len` / `append`）——
//     `go test -race` 实测抓到那一格（watcher 写 vs `agent.New` 进门读，12 连跑中 2 次），
//     且两者之间**没有 happens-before 边**。给读侧加同步 = 改 `internal/agent` = **硬边界**。
//   - 而"裸字段并发读"在本仓库不可接受（Go 内存模型不给形式化保证，`atomic.Value`
//     也救不了**另一条 goroutine 的裸读**）。
//
// ⇒ 取舍：**宁可小而显式地重复一次判据，也不要 UB。** 代价是这两份口径将来可能漂移 ——
// 所以口径与措辞都逐字对齐 `delivery.go`（`gapNotice` 的文案一字不改），并有判据钉住
// （`scopewatch_internal_test.go` 的 C 那几条）。
//
// # 口径（与 `delivery.go` 逐条对齐）
//
//	应交付 = watcher 探到的那一批（`ObservedUnits()`）
//	已交代 = 该单元的 label / source / missing_path 出现在**用户批准过的那份计划原文**里
//	未交付 = 应交付 − 已交代
//
// ⚠ 与 agent 那份的一处**有意差异**：agent 拿 `a.approvedPlan`（从未获批时为空 ⇒ 全部算未交付）；
// 这里用 `session.hasApprovedPlan()` 显式区分"本会话压根没批过计划"——那时**没有任何单元进过
// 用户眼前** ⇒ 全部算未交付（正是这次事故的形状：会话里一条 `submit_plan` 都没有）。

// undeliveredUnitsOf 返回"探到了、却从未出现在用户批准过的计划里"的交付单元（保序去重）。
func undeliveredUnitsOf(observed []*pyjson.Object, approvedPlan []string) []string {
	if len(observed) == 0 {
		return nil
	}
	planText := strings.Join(approvedPlan, "\n")
	out := []string{}
	seen := map[string]bool{}
	for _, unit := range observed {
		label := pyStrOr(objectField(unit, "label"))
		source := pyStrOr(objectField(unit, "source"))
		missing := pyStrOr(objectField(unit, "missing_path"))
		key := label
		if key == "" {
			key = source
		}
		if key == "" {
			key = missing
		}
		if key == "" || seen[key] {
			continue
		}
		if mentionedInText(planText, label, source, missing) {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// mentionedInText 判这几个标识里有没有哪个出现在 haystack（空串不算命中 —— 空标识不是证据）。
func mentionedInText(haystack string, needles ...string) bool {
	if haystack == "" {
		return false
	}
	for _, needle := range needles {
		if needle != "" && strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

// scopeGapNotice 拼终局对账的**顶格提示**（文案与 `internal/agent/delivery.go::gapNotice` 一字不差）。
//
// ⚠ 它是**兜底也带闸门**的：空清单回**空串**（"非空才加"这条纪律的落点 ——
// `run.go` 那边只判 `notice != ""`，既有路径因此逐字节不变）。
// agent 那份 `gapNotice` 没有这道闸（它的调用方自己判 `len(pending) > 0`）；
// 这里加上是因为本层的调用点更远，"回空串"比"记得先判空"更难写错。
//
// 为什么必须放开头：`deployed.json` 的 `last_message` 是 `report.summary[:400]`（参考实现的
// 行为，被金标钉着，`src/**` 按 D52 不能动）—— 真实事故里被截掉的恰好是**结论结尾**那段
// "未完成项"。加在开头是**绕开**截断，而不是去改截断。
//
// v0.56.99（P1-⑥）：点名清单有篇幅预算（见文件里"告警的篇幅预算"那一段）——
// **顶格只是保证它在头 400 里，装得下才保证它不被切成断句**。
// v0.56.106：`hasPlan` 决定收尾那句指向哪里 —— 见 `scopeGapNoticeTail`。
func scopeGapNotice(pending []string, hasPlan bool) string {
	if len(pending) == 0 {
		return ""
	}
	return clipNotice("⚠ 未完成：本次探测到 "+itoa(len(pending))+" 个交付单元从未进入部署范围（"+
		enumerated(pending)+"）"+scopeGapNoticeTail(hasPlan)+"\n\n", noticeBudget)
}

// scopeGapNoticeTail 是缺口提示的收尾指向（与 `internal/agent/delivery.go::gapNoticeTail`
// **逐字同形**）—— **文案不许断言没发生过的事**。
//
// 真实事故（会话 `s492ac7e53a`）：终局摘要写着「—— 详见计划里的「本次交付范围」」，而那一场
// 会话**一条 `submit_plan` 都没有**（transcript 49 条事件零命中）⇒ 用户点过去什么都没有。
// 同族教训见本文件的 `scopeUnconfirmedMessage`（不许写「用户未选择」，因为用户压根没被问过）。
func scopeGapNoticeTail(hasPlan bool) string {
	if hasPlan {
		return "—— 详见计划里的「本次交付范围」。"
	}
	return "—— 还没有批准过计划，这些交付单元都没进过你的确认。"
}

// scopeTerminalSummary 是终局那一格的**唯一组装点**：把缺口提示顶格加到摘要前面。
//
// **为什么单独抽一格**：`run.go` 那边如果写成 `summary := report.Summary` 而忘了加提示，
// "终局对账总是在跑"（C）就静默失效了 —— 判据再也拦不住。抽出来之后判据可以直接喂它
// `watcher.ObservedUnits()` 与一份摘要，把**组装**这一步也钉住（放水反证就是这么抓的）。
//
// v0.56.84：这一格现在是**两本台账合并顶格**（都由引擎算，都不看模型怎么写）：
//
//	① `scopeGapNotice` —— v0.56.79 的口径：**没进过用户眼前**的单元（"从未进入部署范围"）；
//	② `scopeRealityNotice` —— 本轮口径：**实测现实**（源码 / 构建 / 在跑三条硬证据）。
//
// 两本都要：①管"没人问过用户"，②管"问了、答应了、但什么都没做"。真实事故里**两份都欠**。
//
// `observed` 为空 / 都交代过**且**都真做到了 ⇒ 原样回 `reportSummary`（**一个字都不加**）。
func scopeTerminalSummary(session *LiveSession, watcher *scopeWatcher,
	reportSummary string) string {
	hasPlan := session.planApproved()
	notice := scopeTerminalNotice(session, watcher, watcher.ObservedUnits(), hasPlan)
	if notice == "" {
		return reportSummary
	}
	return enforceNoticeBudget(notice, hasPlan) + reportSummary
}

// enforceNoticeBudget 是告警篇幅的**硬保证**（v0.56.99，P1-⑥）：所有段合起来必须
// 装进 `noticeBudget`，否则 `last_message` 那一刀（`summary[:400]`）就会切在告警身上。
//
// 逐段收（每段都以空行收尾）：装得下就整段留，装不下的**整段丢**，末尾一句显式的省略
// 提示顶上 —— **绝不把某一段截成断句**（那正是 P1-⑥ 原来那个形状：半个名单 + 半句话，
// 连收尾提示都没了）。第一段无论如何都留（它是优先级最高的那本台账：v0.56.79 的
// "从未进入部署范围"）；单段自身的长度已由点名/理由的预算与 `clipText` 兜住。
// noticeOmittedReserve 是"丢了几段"那句说明的**预留篇幅**：选段时先扣掉它，
// 这样"丢段"这条信息本身也不会因为装不下而被吞掉。
const noticeOmittedReserve = 60

// noticeOmittedNote 是"还有几段没显出来"的显式说明（**不许悄悄吞掉**）。
//
// v0.56.106：收尾指向随"批没批过计划"变（同 `scopeGapNoticeTail`）—— 没批过计划的会话里
// 指向"计划里的本次交付范围"同样是空指向。
func noticeOmittedNote(dropped int, hasPlan bool) string {
	where := "逐条证据在会话终局记录里"
	if hasPlan {
		where = "逐条证据在会话终局记录与计划里的「本次交付范围」里"
	}
	return "（另有 " + itoa(dropped) + " 段告警因篇幅从略 —— " + where + "）\n\n"
}

func enforceNoticeBudget(notice string, hasPlan bool) string {
	if len([]rune(notice)) <= noticeBudget {
		return notice
	}
	segments := []string{}
	for _, segment := range strings.SplitAfter(notice, "\n\n") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	// 先扣掉"丢段说明"的篇幅再选段；第一段无论如何都留（它是优先级最高的那本台账）。
	budget := noticeBudget - noticeOmittedReserve
	kept := []string{}
	used := 0
	for index, segment := range segments {
		cost := len([]rune(segment))
		if index > 0 && used+cost > budget {
			break
		}
		kept = append(kept, segment)
		used += cost
	}
	out := strings.Join(kept, "")
	if dropped := len(segments) - len(kept); dropped > 0 {
		// 硬保证优先：说明装不下时宁可不说（第一段整段的完整性比这句重要）。
		if note := noticeOmittedNote(dropped, hasPlan); len([]rune(out))+len([]rune(note)) <= noticeBudget {
			out += note
		}
	}
	return out
}

// scopeGapNoticeFor 是①那本台账（v0.56.79 的口径）的单跑入口 —— **判据用**。
//
// 生产路径走 `scopeTerminalSummary`（它把两本台账合并）。这一格留着是因为 v0.56.79 的
// 判据直接钉它（口径与 `internal/agent/delivery.go` 的对照），改动它就会让那份对照失效。
func scopeGapNoticeFor(session *LiveSession, observed []*pyjson.Object) string {
	pending := undeliveredUnitsOf(observed, session.ApprovedPlan())
	if len(pending) == 0 {
		return ""
	}
	return scopeGapNotice(pending, session.planApproved())
}

// scopeTerminalNotice 拼终局要顶格加的那一段（**引擎自己算，模型绕不过**）。
//
// `watcher` 为 nil（CLI / 单测 / 没起观察者）⇒ 只剩①那本台账。
func scopeTerminalNotice(session *LiveSession, watcher *scopeWatcher,
	observed []*pyjson.Object, hasPlan bool) string {
	parts := []string{}
	// ① 没进过用户眼前（v0.56.79 原有口径，一个字不动）。
	if pending := undeliveredUnitsOf(observed, session.ApprovedPlan()); len(pending) > 0 {
		parts = append(parts, scopeGapNotice(pending, hasPlan))
	}
	// ② **实测现实**（v0.56.84）：源码 / 构建 / 在跑三条硬证据。
	if notice := scopeRealityNotice(watcher, observed); notice != "" {
		parts = append(parts, notice)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "")
}

// scopeRealityNotice 是"实测现实"那本台账的**顶格提示**（v0.56.84 的靶心落点）。
//
// 两类分开说：
//
//	**甲** 一处都没落地（源码没到 / 没构建 / 没在跑，含"它声明了端口却没应"）
//	     ⇒ 顶格「⚠ 未完成：…实际什么都没做」（靶心）；
//	**乙** 判不出来 ⇒ 顶格「⚠ 无法判定：…」（**不许**当已完成放行、**也不许**误报成未完成）。
//
// 两类一条都没有 ⇒ 空串（**一个字都不加**）。
func scopeRealityNotice(watcher *scopeWatcher, observed []*pyjson.Object) string {
	if len(observed) == 0 {
		return ""
	}
	verdicts := scopeRealityVerdicts(observed, watcher.scopeRuntimeSnapshot())
	nothing, undetermined := splitScopeVerdicts(verdicts)
	out := ""
	if names, why := namesAndReasons(nothing); len(names) > 0 {
		out += scopeNothingNotice(names, why, len(observed))
	}
	if names, why := namesAndReasons(undetermined); len(names) > 0 {
		out += scopeUndeterminedNotice(names, why, len(observed))
	}
	return out
}

// splitScopeVerdicts 把判决按状态分两堆（保序）。
func splitScopeVerdicts(verdicts []ScopeUnitVerdict) (nothing, undetermined []ScopeUnitVerdict) {
	for _, verdict := range verdicts {
		switch verdict.Status {
		case ScopeStatusNothing:
			nothing = append(nothing, verdict)
		case ScopeStatusUndeterminable:
			undetermined = append(undetermined, verdict)
		}
	}
	return nothing, undetermined
}

// namesAndReasons 取一批判决的单元名与**逐条的理由**（理由跟着名字走，不混在一起）。
func namesAndReasons(verdicts []ScopeUnitVerdict) ([]string, []string) {
	names := make([]string, 0, len(verdicts))
	reasons := make([]string, 0, len(verdicts))
	for _, verdict := range verdicts {
		names = append(names, verdict.Name)
		reasons = append(reasons, verdict.Name+" —— "+strings.Join(verdict.Reasons, "；"))
	}
	return names, reasons
}

// scopeNothingNotice 是**甲**那一档：一处都没落地（源码 / 构建 / 在跑三条全挂）。
//
// ⚠ 这一句是本轮的核心：v0.56.79 的对账只要"计划文本里提过"就放行 ⇒ 计划里写一句
// 「【前端】clone …」就成了一张免罪符。这一档**不看计划里写没写**，只看三条硬证据。
//
// v0.56.99（P1-⑥）**为什么把结论句提到前面、把逐条证据放在最后**：篇幅不够时
// `clipNotice` 从**尾巴**上收，所以"计数 + 结论 + 单元名"必须落在前面 ——
// 逐条证据可以被省略（它紧接着还写着"另有 N 条理由从略"），**结论被省略就等于没告警**。
// 单元名靠理由自带（`namesAndReasons` 每条理由都以「名字 —— 」开头），不另起一份名单。
func scopeNothingNotice(names []string, reasons []string, total int) string {
	return clipNotice("⚠ 未完成：获批范围里 "+itoa(len(names))+
		" 个交付单元**实际什么都没做**（源码没到 / 没有构建产物 / 没有在跑的证据）—— "+
		"**计划里写过它不等于做了它**。逐条判据（共探测到 "+itoa(total)+" 个单元）：\n  "+
		enumeratedReasons(reasons)+"\n\n", noticeBudget)
}

// scopeUndeterminedNotice 是**乙**那一档：**如实说"无法判定"**。
//
// 措辞有意与甲那一档分开：这一档说的不是"没做"，而是"我没看完"。
// 既不许拿它当"已完成"放行（所以要说出来），也不许把它写成"未完成"（那是假警报）。
//
// 篇幅顺序同 `scopeNothingNotice`：结论在前（`clipNotice` 从尾巴上收），
// 逐条证据在后（可省，单元名由每条理由自带）。
func scopeUndeterminedNotice(names []string, reasons []string, total int) string {
	return clipNotice("⚠ 无法判定：本次探测到 "+itoa(total)+" 个交付单元，其中 "+itoa(len(names))+
		" 个**证据不足、判不出来**（既不能确认已部署，也不能断定没做 —— 请自己核对）。"+
		"缺什么证据（每条以单元名开头）：\n  "+
		enumeratedReasons(reasons)+"\n\n", noticeBudget)
}

// lowerComponentNames 把已接入组件折成**小写名字**（`label` / `name` / `path` 三格任一）。
//
// 只取一个投影（本层不解释组件对象 —— 那是 `internal/deployed` 与界面的事）。
func lowerComponentNames(components []*pyjson.Object) []string {
	out := []string{}
	for _, component := range components {
		for _, key := range []string{"label", "name", "path"} {
			text := strings.ToLower(strings.TrimSpace(pyStrOr(objectField(component, key))))
			if text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

// ── 卡片文案 ───────────────────────────────────────────────────────────────

// scopeCardDescription 拼 scope 卡的说明（**逐个点名**，界面第一眼就能看见是哪些单元）。
func scopeCardDescription(units []*pyjson.Object) string {
	lines := []string{"本工程还有 " + itoa(len(units)) +
		" 个交付单元，它们的**源码不在当前目录**（要 clone 才能部署）："}
	for _, unit := range units {
		lines = append(lines, "  • "+scopeUnitTitle(unit))
	}
	lines = append(lines, "要不要一起 clone + 部署？下面逐条勾选（不勾的本次不做）。")
	return strings.Join(lines, "\n")
}

// scopeCardSteps 是卡片的 `plan_steps`（**只放提示**，单元列表在说明里 ——
// 同一份清单在卡上出现两次只会让人以为有两份清单）。
//
// ⚠ 文案里的引号一律用**中文引号**：这一份是 Go 字面量（直引号会截断字面量），
// 界面 `index.html` 里还有一份对应的说明（直引号会把 HTML 属性截断）。
func scopeCardSteps(units []*pyjson.Object) []string {
	return []string{
		"本卡与「计划」无关：**没交计划也会有这张卡**（这次事故里就是一条 `submit_plan` 都没有）。",
		"不勾选的单元本次**不克隆 / 不构建 / 不启动**；终局报告里会按你的勾选如实列出。",
		"一个都不勾也请点「允许」——那等于告诉它「本次只做当前目录」。",
	}
}

// scopeUnitTitle 取一个单元给人看的名字（`label` → `source` → `missing_path`）。
func scopeUnitTitle(unit *pyjson.Object) string {
	for _, key := range []string{"label", "source", "missing_path"} {
		if text := pyStrOr(objectField(unit, key)); text != "" {
			return text
		}
	}
	return "（未命名单元）"
}

// scopeUnitNames 取一串单元的名字（保序去重；给消息里的"点名"用）。
func scopeUnitNames(units []*pyjson.Object) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, unit := range units {
		title := scopeUnitTitle(unit)
		if title == "" || title == "（未命名单元）" || seen[title] {
			continue
		}
		seen[title] = true
		out = append(out, title)
	}
	return out
}

// scopeUnitLine 是消息里逐条点名的那一行：名字 + 类型 + 源码地址 + 证据。
//
// 证据（`evidence`）必须带上：用户与模型都能自己复核"凭什么说这是另一个单元"——
// 这正是 `intake.SiblingRepos` 那三条判据的纪律（只认显式证据，认不出就不猜）。
func scopeUnitLine(unit *pyjson.Object) string {
	parts := []string{"• " + scopeUnitTitle(unit)}
	if kind := pyStrOr(objectField(unit, "kind")); kind != "" {
		parts = append(parts, "类型 "+kind)
	}
	if source := pyStrOr(objectField(unit, "source")); source != "" {
		parts = append(parts, "源码 "+source+"（要 clone）")
	}
	if missing := pyStrOr(objectField(unit, "missing_path")); missing != "" {
		parts = append(parts, "编排里指向 "+missing+"（本地不存在）")
	}
	if evidence := pyStrOr(objectField(unit, "evidence")); evidence != "" {
		parts = append(parts, "证据 "+evidence)
	}
	return strings.Join(parts, " · ")
}
