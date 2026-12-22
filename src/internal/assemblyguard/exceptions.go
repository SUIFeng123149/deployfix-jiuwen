package assemblyguard

// 本文件是两道结构面守卫（`assemblyguard_test.go` 的 R1 / R2）的**例外表**。
//
// # 为什么要有例外表
//
// R1 要求 `internal/**` 里每个**导出的装配构造函数**（= 导出、名含 `System`、返回一个声明了
// `Require()` 方法的类型）在**自己的函数体里真的调** `Require()`；
// R2 要求 `internal/**` 的测试里**不再出现** `x.value == nil` 这种恒假判据。
//
// 允许例外，但例外必须**登记 + 带理由**：这样"某一处没做"永远是一个**被写下来的决定**，
// 而不是一次疏忽（本轨的根因正是"判据看着在、其实从来没判过"）。
//
// # 例外表也判到落点（`go-lessons.md` 第 214 条）
//
// 对照"名字级白名单会被同名滥用绕过"那条教训，每一条都要被守卫**判到落点**：
//
//   - R1：`Package` + `Constructor` 必须能**解析到真实存在**的那个导出函数；该函数的返回类型
//     必须**确实声明了 `Require()`**（否则例外是假的 —— 它压根没得调）；并且该函数**必须确实
//     还没调** `Require()` —— 一旦有人补上了，守卫会红并要求删掉这一条；
//   - R2：条目说的那个文件里必须**真的还有**那行恒假判据 —— 修掉了/文件没了 ⇒ 条目过期 ⇒ 守卫红。
//
// **"过期即红"是这张表的全部价值**：没有它，例外表会腐坏成一张免责清单。
// 反证见 `_scratch/round_guardfix/probe_guardfix.sh`（把一条已不成立的例外加回去 ⇒ R1/R2 必红）。

// Exception 登记一条"这个装配构造函数**不**调 `Require()`，理由是…"（守卫 R1 的豁免）。
type Exception struct {
	// Package 是相对仓库根的包路径（例如 `internal/cli`）。
	Package string
	// Constructor 是那个导出的构造函数名（例如 `System`）。
	Constructor string
	// Reason 是"为什么它可以不调 `Require()`"——**必须写具体**，不许写"历史原因"。
	Reason string
}

// Exceptions 是"装配构造函数不调 `Require()`"的**全部**豁免。**当前为空。**
//
// # 清空记录（第八批阶段 A / F 轨收尾）
//
// 第八批阶段 A 的一次性盘点：`internal/**` 里 **33 个**生产装配构造函数，其中 **4 个**的构造
// 函数没调 `Require()`。这 4 个**全部**已闭合，所以本表清空：
//
//	internal/folderpick.System()        → folderpick.go         补 `}.Require()`    （本轨，真漏洞）
//	internal/deployed.RegisterSystem()  → deployed/register.go  补 `}.Require()`    （本轨）
//	internal/sandbox.AnalyzerSystem()   → sandbox/system.go     补 `deps.Require()` （本轨）
//	internal/cli.System()               → cli/system.go         补 `}.Require()`    （本轨收尾）
//
// 最后那一条原本登记成"跨轨边界 ⇒ 只报告不改"（`internal/cli/**` 当时归 E 轨独占）。
// **E 轨停笔后由 F 轨闭合**：`cli.System()` 与 `folderpick.System()` 是**同一类真漏洞**
// （类型有 `Require()`、构造函数不调 ⇒ 15 个注入点里"逐项非 nil"那圈判据此前恒假、
// 漏接要等用户敲到那条命令才炸）。证据见 `_scratch/round_guardfix/`。
//
// 往这里加条目之前先问自己：**"它真的不能调 `Require()`"** 吗？还是只是"还没接线"？
// 后者应该去接线，不是来登记。
var Exceptions = []Exception{}

// NilJudgeException 登记一条"这个文件**还**在用恒假判据，理由是…"（守卫 R2 的豁免）。
type NilJudgeException struct {
	// File 是相对仓库根的路径。
	File string
	// Reason 是"为什么它这一轮可以不改"——必须写具体。
	Reason string
}

// NilJudgeExceptions 是守卫 R2 的**全部**豁免。**当前为空。**
//
// # 清空记录（第八批阶段 A / F 轨收尾）
//
// 本轨把 16 个装配守卫文件 + `internal/web/ask_assembly_test.go` + `internal/llm/assembly_test.go`
// + `internal/packaging/build_assembly_test.go` 的 **22 处** `check.value == nil` 全部换成了真判据
// `assemblyguard.InjectionMissing`。唯一一处当时不改的是 `internal/web/backfill_test.go`
// （并行轨 backfill 那一批未提交的在飞件，登记成"移交"）—— **该轨停笔后由 F 轨闭合**，
// 于是本表清空。
var NilJudgeExceptions = []NilJudgeException{}
