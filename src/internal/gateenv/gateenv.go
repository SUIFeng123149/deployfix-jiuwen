// Package gateenv 是**闸门开关解析**的唯一实现（`DEPLOYFIX_*_ALLOW_*` 的取值口径）。
//
// # 为什么要有这个包
//
// 2026-11-03 的收敛审计：全树曾有 **25 份** `gateOn`，逐字节比下来只有 4 种函数体，
// 但 `getenv == nil` 那一档被写成了 **4 种不同行为** ——
//
//   - 返回 false（15 份，默认关着）；
//   - 兜成 `os.Getenv`（3 份：selfcheck / tools / verify）；
//   - 兜成 `defaultGetenv`（1 份：httpapi）；
//   - **直接 panic**（6 份：capabilities / compose / intake / llm / reuse / toolchain）。
//
// 生产装配目前都会在构造函数里把 nil 兜成 `os.Getenv`，所以那 6 份暂时走不到 ——
// 但那是「靠装配纪律活着」，不是靠类型。`go-lessons.md` 第 198 条说的正是这件事：
// 同一个判据有多份实现时，修好其中一份，其余几份立刻变成新的不一致源。
//
// # 边界：这里只放纯函数
//
// **每包仍保留自己的 `gateOn` 名字与自己的闸门常量** —— 那两样是有意义的：
// 常量名逐字节相等由各包的装配守卫断言（§10.4 第 119 条），`getenv` 注入面也仍然由
// 各包的 `Deps` 持有。这个包只收「给定 (getenv, name) 怎么判」这一件事，
// 它没有 IO、没有平台判定，也不持有任何状态。
package gateenv

import (
	"os"
	"strings"
)

// On 读闸门：只有 `1` / `true` / `yes` / `on`（大小写不敏感、去空白）算开；**默认关着**。
//
// `getenv == nil` 一律当**关着**。这是唯一一处口径，理由：
// 读不到环境却把闸门打开，等于「不知道用户同不同意，就当同意了」——
// 反过来（读不到 ⇒ 关着）最坏也只是如实回一句「未执行（闸门未开：…=1）」，
// 用户看得见、也补得上。
//
// 注意：**生产构造函数的 nil 兜底不在这里**（各包的 `System(opts)` 自己把 nil 兜成
// `os.Getenv`）。两者不冲突：那一层决定「用谁去读」，这一层决定「读到的值算不算开」。
func On(getenv func(string) string, name string) bool {
	if getenv == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// Resolve 返回**真正用来读环境**的那个函数：nil → `os.Getenv`。
//
// 给构造函数用（`getenv := gateenv.Resolve(opts.GateEnv)`），把「nil 兜成 os.Getenv」
// 这一行也收成一处 —— 它原先在 6 个 `System()` 里各写了一遍。
func Resolve(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}
