// Package assemblyguard 是"生产装配逐项非 nil"的**真判据**，以及钉住它的两道结构面守卫。
//
// # 它治的是什么病（本轨的根因）
//
// `internal/**` 下 16 个装配守卫文件曾经用这种写法判"生产装配逐项接上了"：
//
//	points := []struct{ name string; value any }{ {"X", system.X}, … }
//	if point.value == nil { … }
//
// **这圈判据恒假**。Go 的装箱规则：把一个**非接口类型**的值（`func`、命名 func 类型、`*T`、
// `map`、`slice`、`chan`、`string`…）赋给 `any` 之后，得到的接口**带上了类型信息**，于是
// `== nil` **永远为假**；只有"命名 interface 的 nil"才判得出来
// （`docs/dev/go-architecture.md` §10.4 第 69 条；`docs/dev/go-lessons.md` 第 69 / 80 / 182 条）。
//
// 第八批阶段 A 实测：16 个文件、**192 个注入点全部恒假**。之所以一直没炸，是因为多数装配
// 构造函数（`System()` 等）自己调 `.Require()`，而 `Require()` 会**点名 panic**；真正裸露的
// 是 `internal/folderpick.System()`（不调 `Require()`）—— 把 `LookPath` 丢掉之后 `go test` 全绿。
//
// # 真判据
//
// `InjectionMissing` 按 **Kind** 分档（第 69 条给的修法）：
//
//   - `chan` / `func` / `interface` / `map` / `ptr` / `slice` → `reflect.ValueOf(v).IsNil()`，
//     **判得动**（typed nil 也判得出来）；
//   - 其余 Kind（`string` / `bool` / 数值 / `struct` / `array`）→ **不可能为 nil**，一律回 false。
//
// 后面那一档有个**必须响亮**的后果：这类值不该待在"逐项非 nil"这张表里 —— 混进去只会得到
// 一条恒假的判据。所以配套的 `Nilable` 让守卫**拒绝**这种行（要么移出去并写明理由、要么改成
// 零值判据），这条拒绝也做成了结构面守卫。
//
// # 三道结构面守卫（`assemblyguard_test.go`）
//
//   - **R1**：`internal/**` 里每个导出的装配构造函数（产出带 `Require()` 方法的类型）
//     **函数体里必须真的调 `Require()`**，否则必须登记在下面的 `Exceptions` 里并写明理由。
//     判据落在 `CallExpr` 上（**不是**"名字在文件里出现过" —— `go-lessons.md` 第 214 条：
//     名字级白名单会被同名滥用绕过）；例外表也判到落点：只在该构造函数**确实还没调**、
//     且其返回类型**确实有 `Require()` 方法**时才成立（过期条目 ⇒ 守卫红）。
//   - **R2**：`internal/**` 的测试里**不许再出现** `x.value == nil` 这种装箱判据
//     （它要么恒假、要么是"清单本身写错了"的死保险）—— 直接掐死复发路径。
//   - **R3**：`RunText` 的接线**不许回头调 `winhost.RunWindows`**（那是自咬尾的互递归：
//     `RunWindows` 解析完 exe 会回调 `deps.RunText` ⇒ 栈溢出、**整个进程死**）。
//     第十六条轨道真机实测那一崩（2026-09-23）就是它；行为面另有"真跑一次生产装配"的
//     判据（`internal/envfingerprint/system_winhost_internal_test.go`）。
package assemblyguard

import "reflect"

// Nilable 报告这个值能不能被"nil 判据"判 —— 也就是它的**静态类型**是不是可 nil 的 Kind。
//
// 与 `InjectionMissing` 的分工：`Nilable` 回答"该不该用 nil 判据"（装配守卫用它拒绝不可 nil
// 的行），`InjectionMissing` 回答"到底缺没缺"。
//
// 注意 `value == nil` 这一支：`any` 本身是 nil（没装任何值）时它是可判的 —— 那正是
// "命名 interface 的 nil"那一档。
func Nilable(value any) bool {
	if value == nil {
		return true
	}
	switch reflect.ValueOf(value).Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return true
	}
	return false
}

// InjectionMissing 是"这个注入点没接上"的**真判据**。
//
// 用法：`if assemblyguard.InjectionMissing(check.value) { t.Errorf("生产装配漏了注入点：%s", check.name) }`
//
// 它替换掉的写法 `check.value == nil` 对**任何**非接口类型的值都是恒假的（见包注释）——
// 也就是说那一圈判据从来没有真判过。这里必须走 `reflect`：`any` 已经把静态类型擦掉了，
// 只有 `reflect.ValueOf(v).IsNil()` 才看得见"里面的那个 nil"。
//
// 不可 nil 的 Kind 一律回 false（它们"缺"的语义不是 nil —— 例如 `string` 的"缺"是空串）。
// 这类值**不该出现在"逐项非 nil"的表里**；`Nilable` 负责把这种行报出来。
func InjectionMissing(value any) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return rv.IsNil()
	}
	return false
}
