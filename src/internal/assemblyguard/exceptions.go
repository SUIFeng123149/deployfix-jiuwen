package assemblyguard

type Exception struct {
	// Package 是相对仓库根的包路径（例如 `internal/cli`）。
	Package string
	// Constructor 是那个导出的构造函数名（例如 `System`）。
	Constructor string
	Reason      string
}

var Exceptions = []Exception{}

type NilJudgeException struct {
	// File 是相对仓库根的路径。
	File   string
	Reason string
}

var NilJudgeExceptions = []NilJudgeException{}
