package ui

import "io"

type safeWriter struct {
	deps Deps
	out  io.Writer
}

func (w safeWriter) Write(p []byte) (int, error) {
	text := SafeText(w.deps, string(p), "")
	if _, err := io.WriteString(w.out, text); err != nil {
		return 0, err
	}
	return len(p), nil
}

func SafeWriter(deps Deps, writer io.Writer) io.Writer {
	if writer == nil {
		writer = deps.Stdout()
	}
	return safeWriter{deps: deps, out: writer}
}
