package tools

import (
	"strings"
	"sync"
	"time"
)

const (
	liveFlushEvery = 2 * time.Second
	liveFlushLines = 64
)

var liveAnnounceAfter = liveFlushEvery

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
	l.lines = append(l.lines, "[!] 运行期写日志失败（不影响命令本身）")
}
