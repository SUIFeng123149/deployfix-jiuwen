// Package agentstdio 是 stdio agent 的 Go 实现（**行为等价**迁移自 src/deployfix/agent_stdio.py，
// 662 行）：JSON-RPC 2.0 over stdin/stdout，NDJSON 单行帧，SSH 传输就绪。
//
// 用途：客户端壳（Windows 安装包 / CLI）用管道驱动引擎；P2 的远程通道就是
// `ssh host 'deployfix agent --stdio'` —— 因此这一层**只依赖标准输入输出**，不监听端口、
// 不往 stdout 写任何非帧内容（stdout 是协议通道，一句杂音就撕碎 NDJSON 流；诊断一律走 stderr）。
//
// 复用而非重造（roadmap §2.3）：帧编解码 / 单行不变量 / 错误码表**全部复用 `internal/protocol`**。
// 本包**不重写**编解码；它只拥有三件协议包不该管的事：
//
//  1. **流的主循环**（读一行 → 分发 → 写一帧；EOF / 半帧 / 超长的处置）；
//  2. **会话生命周期**（事件序号 `seq`、回放缓冲、审批的请求/响应语义）；
//  3. **两个上游缝**（会话执行器与部署前自检报告）—— 参考实现里它们在 `web.app`，
//     与另一条轨道（`internal/web` / `internal/httpapi`）重叠，本包**如实登记未迁移**，
//     绝不静默返回成功值。
//
// **为什么不直接用 `protocol.ReadMessage`**（有意差异，登记在 §13.9 ④，并由
// `TestStreamLoopAgreesWithProtocolReadMessage` 逐条对账）：参考实现的 `read_message`
// 把"读到半帧就断了"（没有 `\n` 结尾）判成 `ValueError` → 回一帧 `-32700` 并继续服务；
// 而 `protocol.ReadMessage` 把同一个输入折成 `io.EOF`（= 正常收尾）⇒ agent 会**少回一帧**
// 然后退出。协议包那一层没错（它的契约就是"读到 EOF 返回 EOF"），错的是"把半帧当 EOF"——
// 所以本包自己拥有行读取（`readLine`），并把超长/半帧的报错文案与协议包**逐字节对齐**
// （由上面那条测试钉住；口径来自 `protocol.ErrOversize` 与 `protocol.MaxLineBytes`）。
package agentstdio

import (
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
)

// 参考实现里的模块级常量（`agent_stdio.py` 第 57–74 行，**逐字对齐**）。
const (
	// ReplayBuffer 事件缓冲上限（供 `session.replay` 补发）：只保留尾部 N 条 ——
	// agent 是长驻进程，会话可能跑出几万条事件，缓冲必须封顶。
	ReplayBuffer = 2000
	// MaxSessions 一个 agent 进程同时挂多少个会话（超出 → STATE 语义的参数错误）。
	MaxSessions = 32
	// KeepFinished 结束后仍留在内存的会话数（事件泵退出、worker 已 done）。
	//
	// agent 是长驻进程：不设上限的话，跑几百个会话就会把每个 worker 的队列 + 事件缓冲
	// 全攒在内存里。保留少量是为了让"刚断线的客户端"还能 `session.replay` 补最后几条事件。
	KeepFinished = 8
)

// KnownMethods 未知方法提示里列出的可调用方法（客户端拼错时能自救，不用翻文档）。
//
// **顺序是契约**：它逐字进 `-32601` 的 message。`_KNOWN_METHODS` 是一个 tuple。
var KnownMethods = []string{
	"hello", "capabilities", "ping",
	"session.start", "session.stop", "session.list", "session.replay",
	"approval.resolve", "selfcheck",
}

// readChunk 是本包行读取的**单次窥视上限**（等于 `bufio.NewReader` 的默认缓冲 4096）。
//
// 它只影响"一次读多少"，不影响任何用户可见结论：`readLine` 按 `protocol.MaxLineBytes+1`
// 封顶，读满上限仍未遇 `\n` 就报"超长/半帧"（与参考实现的 `readline(limit)` 同口径）。
const readChunk = 4096

// Constants 是这一层的常量表（金标 `constants` 用例与真机验收 `acceptance/35` 共用**同一份**）。
//
// 为什么要有它：这些常量全是**用户可见的口径**（会话上限、回放窗口、未知方法提示里那一串
// 方法名）。散落在代码里没人对账，钉在一张显式的表里，改一个就走金标。
func Constants() *pyjson.Object {
	methods := make([]any, 0, len(KnownMethods))
	for _, name := range KnownMethods {
		methods = append(methods, name)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("protocol_version", protocol.ProtocolVersion),
		pyjson.F("max_line_bytes", protocol.MaxLineBytes),
		pyjson.F("replay_buffer", ReplayBuffer),
		pyjson.F("max_sessions", MaxSessions),
		pyjson.F("keep_finished", KeepFinished),
		pyjson.F("known_methods", methods),
	)
}
