package ui

import "io"

// safeWriter 把 `SafeText` 那一层降级套在**任意** `io.Writer` 上。
//
// 为什么需要它：`SafePrint` 只能包住"由本层拼行"的打印；而 `internal/release` /
// `internal/install` / `internal/install/linux` 三处的命令体（`release.RunMain` /
// `install.RunEngineMain` / `linux.RunMain`）是**自己拼好整行再 `Fprintln(out, text)`**的
// ——它们只收一个 `io.Writer`。要让那些行也过符号降级链（中文 Windows 的 GBK 控制台：
// `✓` / `✗` / `｜` / `·` 这些字符打不出来时换成已知符号而不是崩），就把本包装器当
// `out` 传进去：每次 `Write` 都先过 `SafeText`。
//
// **写几段仍然是几段**：包装器不合并也不拆分调用（`SafePrint` 的"逐参数各写一次"
// 那条契约照旧），只是把每段的字节换成了目标编码打得出来的形状。
type safeWriter struct {
	deps Deps
	out  io.Writer
}

// Write 对应 `harden_streams()` 那一半里"每个字符串过 safe_text"的语义。
//
// 注意：本层**不重配** `os.Stdout` 的编码（Go 直接写字节，没有"可重配的错误策略"
// 这个对象 —— 见 `NotNeededSteps`），所以降级发生在**字节出门之前**。
func (w safeWriter) Write(p []byte) (int, error) {
	text := SafeText(w.deps, string(p), "")
	if _, err := io.WriteString(w.out, text); err != nil {
		return 0, err
	}
	// 返回值按**输入**长度算：调用方（`fmt` / `io.WriteString`）拿它判"是否写全"，
	// 而这里已经把整段处理完了 ⇒ 回 len(p)，`io.ErrShortWrite` 不会被误触发。
	return len(p), nil
}

// SafeWriter 给"自己拼整行的入口"提供安全输出面（`writer` 为 nil ⇒ 走 `deps.Stdout()`）。
func SafeWriter(deps Deps, writer io.Writer) io.Writer {
	if writer == nil {
		writer = deps.Stdout()
	}
	return safeWriter{deps: deps, out: writer}
}
