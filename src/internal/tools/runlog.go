package tools

import (
	"strings"
	"sync"
	"time"
)

// 本文件是**边跑边落盘**（v0.56.58，P2 的 RC3）。
//
// # 为什么
//
// 落盘原本只发生在 `deps.Runner` **返回之后**（`exec.go` 的 `writeRunLog`）⇒ 命令还在跑的
// 那段时间里，`GET /api/sessions/{id}/tool-output/{i}` **必然 404**：用户点"详情"看到的是
// 「（这类工具不落盘完整输出…）」—— 运行期这是**假结论**（其实会落，只是还没落）。
//
// # 三条口径（都是判据）
//
//  1. **收尾后的字节与以前逐字节相同**：`flush` 只是"运行期的近似内容"（按行拼），
//     收尾仍然走 `writeRunLog` 按**既有口径重写**（`.out` = `""`、`.err` = 全量合并文本）
//     ⇒ 前端、`acceptance`、`internal/deployed/lifecycle.go` 的 glob 全都不受影响。
//  2. **节流**：最多每 `liveFlushEvery`（2s）或每 `liveFlushLines`（64 行）才写一次盘 ——
//     长命令 4000+ 行逐行写会把盘和锁打满；而"详情"是人点出来的，2 秒的新鲜度足够。
//     节流还保证**短命令一次都不多写**（金标里假 Runner 是瞬时返回的十来行 ⇒ `calls`
//     与以前一致，不会让 `tools` 金标红）。
//  3. **失败不影响命令**：写盘出错只记一次、不中断（与 `writeRunLog` 同一条纪律）。
//
// # 第四件事（v0.56.164，CURRENT.md 下一轮候选 ⑪）：卡住的命令也得"看得见"
//
// 上面那套只在**有输出**时才落盘 ⇒ 一条一个字都不输出的命令（自旋、等锁、等 stdin）
// 在运行期仍然什么都看不到，跟"这一轮什么都没做"没法区分。
//
// 所以运行期文件的第一行固定是「已启动：<argv>（cwd=…）」：命令跑够 `liveAnnounceAfter`
// （默认就是 `liveFlushEvery`）就把文件建出来、把这一行写进去。**用定时器而不是启动即写**，
// 是为了让"短命令零副作用"这条不变量原样成立 —— 假 Runner 瞬时返回，定时器在 `close` 里
// 被 `Stop`，一次盘都不碰（`tools` 金标因此仍然逐字不变）。
const (
	liveFlushEvery = 2 * time.Second
	liveFlushLines = 64
)

// liveAnnounceAfter 是「已启动」那一行的宽限期。默认与 flush 节流同口径；测试里会调小。
var liveAnnounceAfter = liveFlushEvery

// launchLineChars 是命令行在日志里最多占多少字符（长了截断 —— 一行日志不该几千字）。
const launchLineChars = 160

// liveRunLog 是一次前台命令的"运行期日志"。
type liveRunLog struct {
	mu        sync.Mutex
	deps      Deps
	out       string
	errPath   string
	logsDir   string
	lines     []string
	startLine string
	timer     *time.Timer
	started   time.Time
	last      time.Time
	announced bool
	flushed   bool
	dirReady  bool
	warned    bool
	closed    bool
}

// startLiveRunLog 建一个运行期日志（没有落盘句柄时返回 nil —— 调用方照旧）。
//
// ⚠ **这里不碰文件系统**：建目录推迟到第一次 flush（见 `flushLocked`）。
// 原因有二：① 短命令（几秒内结束、十几行输出）根本来不及让人点开"详情"，为它多写一次盘
// 与一次 mkdir 是纯浪费；② `internal/tools` 的金标把**每一次 FS 调用**都记进 `calls`
// —— 让"运行期日志"对短命令**零副作用**，那条契约才不用为这个特性改口径
// （金标当场就抓到了这一点：第一版在 start 里 mkdir，`calls` 多出一条 `mkdir`）。
func startLiveRunLog(deps Deps, ctx *ToolContext, argv []string, cwd string) *liveRunLog {
	if ctx == nil || ctx.IO == nil {
		return nil
	}
	out, errPath := ctx.IO.Paths("run", argv)
	l := &liveRunLog{deps: deps, out: out, errPath: errPath, logsDir: dirOf(out),
		startLine: launchLine(argv, cwd), started: time.Now(), last: time.Now()}
	l.timer = time.AfterFunc(liveAnnounceAfter, l.announce)
	return l
}

// launchLine 拼运行期日志的第一行：在跑什么、在哪个目录跑。
//
// 没有 pid：`RunFunc` 的签名里没有它，而"进程句柄"只活在 `internal/proc`（`treePrepare`）——
// 为了一个 pid 去改 `RunFunc` 会波及 `gatedRunner`、金标假件与验收桩，不值（见 `DECISIONS` D116）。
func launchLine(argv []string, cwd string) string {
	text := strings.Join(argv, " ")
	if runes := []rune(text); len(runes) > launchLineChars {
		text = string(runes[:launchLineChars]) + "…"
	}
	if cwd == "" {
		return "已启动：" + text
	}
	return "已启动：" + text + "（cwd=" + cwd + "）"
}

// announce 是宽限期到点后那一次：把文件建出来、写上「已启动」。
func (l *liveRunLog) announce() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.announced {
		return
	}
	l.announced = true
	l.flushLocked(true)
}

// dirOf 取一个文件路径的目录部分（`internal/proc` 之外的包不许裸用 `path/filepath` 的场合
// 就在这里手切：`SessionDir` 只可能是本机绝对路径，两种分隔符都认）。
func dirOf(path string) string {
	if idx := strings.LastIndexAny(path, "/\\"); idx > 0 {
		return path[:idx]
	}
	return path
}

// add 收一行（节流后写盘）。
func (l *liveRunLog) add(line string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.lines = append(l.lines, line)
	if len(l.lines) < liveFlushLines && time.Since(l.last) < liveFlushEvery {
		return
	}
	l.flushLocked(false)
}

// flushLocked 把已收到的行写进 `.err`（`.out` 保持空串，与收尾口径一致），并更新时间戳。
//
// `force` = 这次是宽限期到点（哪怕一行输出都还没有，也要把「已启动」写出去）。
func (l *liveRunLog) flushLocked(force bool) {
	if l == nil {
		return
	}
	if len(l.lines) == 0 && !force {
		return
	}
	if !l.dirReady {
		if err := l.deps.FS.MkdirAll(l.logsDir); err != nil {
			l.warnOnce()
			return
		}
		l.dirReady = true
	}
	if err := l.deps.FS.WriteText(l.out, ""); err != nil {
		l.warnOnce()
		return
	}
	text := l.startLine + "\n"
	if len(l.lines) > 0 {
		text += strings.Join(l.lines, "\n") + "\n"
	}
	if err := l.deps.FS.WriteText(l.errPath, text); err != nil {
		l.warnOnce()
		return
	}
	l.lines = l.lines[:0]
	l.last = time.Now()
	l.flushed = true
}

// close 收尾：**只有真的在运行期落过盘**（= 这条命令跑得够久，或宽限期已过）才补最后一次 flush。
//
// 这样"短命令零副作用"是一条**可断言的不变量**：跑完即结束的命令不会多写一个字节，
// 收尾的字节仍由 `writeRunLog` 按既有口径一次性写定。
func (l *liveRunLog) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.timer != nil {
		l.timer.Stop()
	}
	if !l.announced && !l.flushed {
		return
	}
	l.flushLocked(false)
}

func (l *liveRunLog) warnOnce() {
	if l.warned {
		return
	}
	l.warned = true
	// 记一行就够：写盘失败绝不影响命令本身（与 writeRunLog 的纪律一致）。
	l.lines = append(l.lines, "[!] 运行期写日志失败（不影响命令本身）")
}
