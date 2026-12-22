// Package containercli 是**容器后端 API**（P4′ · M1）：把「怎么跟本机容器运行时说话」
// 收进一处 —— `verify` / dockerfile 验证 /（后续）selfcheck 拉镜像 / deps 都只认它。
//
// # 为什么要有这个包
//
// P4 审计（§7.4 / §6-E4）指出的病：`verify/compose.go` 里那条 `docker inspect`、
// `verify/dockerfile.go` 里的 `docker build / run / rm / image inspect` 全是**写死的
// docker CLI 字面量**。本机后端是 podman / nerdctl 时，它们要么不存在、要么语义不同 ——
// P4（M0）只做到「如实说明一句」，真正的「换命令」是这一包。
//
// # 两条铁律
//
//  1. **纯函数，不执行**：这一包只造 argv，**一个子进程都不起**。执行仍走各层的注入原语
//     （`verify.Deps.Run` 等）—— 子进程闸门（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）
//     继续挂在那上面。
//  2. **docker 后端逐字节等于今天写死的字面量**：`Backend{Name: "docker"}`（以及零值 /
//     调用方传 nil 缝）造出来的 argv 必须与改造前 `verify` 里那几行 `[]string{"docker", …}`
//     **一个字节都不差** —— 金标 `compose` / `dockerfile` 域的 `calls` 就是这条的判据。
//
// # 后端归一（唯一口径在 compose.BackendName，本包不另抄一张表）
//
//	docker compose / docker-compose → docker（standalone 仍是 docker 家族）
//	podman compose                  → podman
//	nerdctl compose                 → nerdctl
//	认不出来 / 空                   → docker（= 今天的行为，**不猜**）
//
// # nerdctl 的那条坑（卡里点名）
//
// `docker compose ps --format "{{.State}}"` 的模板字段 nerdctl 不认 ⇒
// `Backend.ComposePsFormat` 对 nerdctl **降级成 `nerdctl ps -a`**，并如实回一句说明
// （`ComposePs.Degraded` / `ComposePs.Note`）—— 调用方必须把这句话带给用户，不许静默把
// 降级查询当成「查过了、状态正常」。
package containercli

import "deployfix/src/internal/compose"

// 后端名（与 `compose.BackendName` 的归一结论逐字节一致；改这里前先改那一份）。
const (
	// Docker 是 docker 守护进程 + docker CLI（standalone `docker-compose` 也算这一档：
	// 它背后仍是 docker 守护进程与 docker CLI，容器命令前缀还是 `docker`）。
	Docker = "docker"
	// Podman 是 podman（`podman compose` / `podman build` …）。
	Podman = "podman"
	// Nerdctl 是 containerd + nerdctl（Rancher Desktop 那一档）。
	Nerdctl = "nerdctl"
)

// DefaultComposePsFormat 是 compose ps 的 `--format` 模板（与 `internal/checker` 的
// `ComposePSFormat`、`verify` 里的既有字面量逐字节一致）。
const DefaultComposePsFormat = "{{.Service}} {{.Status}}"

// Backend 是「这台机器上跟容器运行时说话」的**完整结论**：CLI 名 + compose 命令前缀。
//
// 零值 / `Name` 认不出来 ⇒ 按 docker 处理（= 改造前的行为，见 `CLI`）—— 这样
// `verify.Deps.Container` 为空时调用方可以零成本拿一个「docker 字面量」后端用。
type Backend struct {
	// Name 归一后的后端名：docker / podman / nerdctl（空 = 不知道，按 docker 走）。
	Name string
	// ComposeArgv compose 命令前缀（例如 ["docker","compose"] / ["podman","compose"] /
	// ["nerdctl","compose"] / ["docker-compose"]）。**只读**：调用方不要原地改它
	// （要拼命令请用 `append(append([]string{}, b.ComposeArgv...), …)`）。
	ComposeArgv []string
}

// Default 是「不知道本机后端」时的结论：docker CLI + `docker compose`
// = **改造前的行为**（不是新行为，是被取代的那条老路）。
func Default() Backend {
	return Backend{Name: Docker, ComposeArgv: append([]string{}, compose.DefaultCompose...)}
}

// Resolve 由 `internal/compose` 的**探测结论**折出后端（复用它的 TTL 缓存，
// **不自己再探一遍**：同一台机器两次探测可能给出两个后端）。
//
// `deps` 必须是装配过的（`compose.System(...)`）：探测原语缺项时 compose 那一层
// 自己会 panic 点名（§10.4 第 69 条），这里不兜。
//
// 探测自己报错的唯一一档（显式注入了会抛错的 `Runner`）⇒ 回落 `Default()`
// （= 今天的行为：干脆按 docker CLI 走）。
func Resolve(deps compose.Deps) Backend {
	probe, err := deps.ProbeCompose(compose.ProbeOptions{
		Timeout: compose.DefaultTimeout, UseCache: true})
	if err != nil {
		return Default()
	}
	return FromComposeCmd(probe.Cmd)
}

// BackendFromName 由**归一后的后端名**造 `Backend`（**纯函数**，不探测、不执行）。
//
// compose 命令前缀按各后端固定形状补上 `<cli> compose` —— 这一档给「只知道后端名、
// 不知道 compose 是插件还是 standalone」的调用方用（`verify.System()` 的惰性缝就是这一档）。
// 认不出来的名字 ⇒ `Default()`（= 今天的行为，**不猜**）。
func BackendFromName(name string) Backend {
	switch name {
	case Docker:
		return Backend{Name: Docker, ComposeArgv: []string{"docker", "compose"}}
	case Podman:
		return Backend{Name: Podman, ComposeArgv: []string{"podman", "compose"}}
	case Nerdctl:
		return Backend{Name: Nerdctl, ComposeArgv: []string{"nerdctl", "compose"}}
	}
	return Default()
}

// FromComposeCmd 把「compose 命令前缀」折成 `Backend`（**纯函数**，不探测、不执行）。
//
// 归一的口径只在 `compose.BackendName` 那一份 —— 这一层不另抄一张表。
// 认不出来（空 argv / 未知 CLI）⇒ `Default()`（docker 字面量 = 今天的行为，**不猜**）。
func FromComposeCmd(cmd []string) Backend {
	name := compose.BackendName(cmd)
	if name == "" {
		return Default()
	}
	return Backend{Name: name, ComposeArgv: append([]string{}, cmd...)}
}

// Known 报告这个名字是不是**认得出的容器后端**（docker / podman / nerdctl）。
//
// 归一表只此一份：`compose.BackendName` 给出名字，这里给出「这个名字能不能真拿去执行」。
// 认不出 ⇒ false —— 调用方应当**如实降级**（说明「不知道该用哪条命令」），不许当 docker 静默跑。
func Known(name string) bool {
	switch name {
	case Docker, Podman, Nerdctl:
		return true
	}
	return false
}

// CLI 是容器 CLI 可执行名：docker / podman / nerdctl。
// 认不出来（零值 / 未知）⇒ docker —— 这是「不知道就保持今天的行为」，不是猜。
func (b Backend) CLI() string {
	switch b.Name {
	case Docker, Podman, Nerdctl:
		return b.Name
	}
	return Docker
}

// IsDocker 是「这条 argv 会不会与改造前逐字节相同」的判据（`CLI() == "docker"`）。
func (b Backend) IsDocker() bool { return b.CLI() == Docker }

// composeArgv 是 compose 命令前缀的安全副本（ComposeArgv 为空时回落默认命令）。
func (b Backend) composeArgv() []string {
	if len(b.ComposeArgv) > 0 {
		return append([]string{}, b.ComposeArgv...)
	}
	return append([]string{}, compose.DefaultCompose...)
}

// argv 拼「CLI + 子命令」。
func (b Backend) argv(parts ...string) []string {
	out := make([]string, 0, 1+len(parts))
	out = append(out, b.CLI())
	return append(out, parts...)
}

// Command 造 `<cli> <parts…>`（任意子命令的通用口；**不**读 compose 前缀）。
//
// 用途：像 `docker info --format …` 这种「不属于上面任何一个语义组」的调用。
// docker 后端下与写死的 `[]string{"docker", …}` 逐字节相同。
func (b Backend) Command(parts ...string) []string { return b.argv(parts...) }

// InspectFormat 造 `<cli> inspect -f <format> <name>`
// （docker ⇒ 与 `verify` 里写死的 `docker inspect -f …` 逐字节相同）。
func (b Backend) InspectFormat(name string, format string) []string {
	return b.argv("inspect", "-f", format, name)
}

// InspectFormatMany 造 `<cli> inspect -f <format> <names…>`（一次问多个容器）。
//
// 为什么要有它：重启计数那条命令一次 inspect 多个容器 id（金标 `calls` 里就是
// 一条 `docker inspect -f … abc123 def456`），拼成多条会改变调用序列。
func (b Backend) InspectFormatMany(format string, names []string) []string {
	out := b.argv("inspect", "-f", format)
	return append(out, names...)
}

// Build 造 `<cli> build -t <tag> [-f <dockerfile>] <context>`。
//
// dockerfile 为空 ⇒ 不带 `-f`（与改造前的两条分支逐字节相同）。
func (b Backend) Build(tag string, dockerfile string, context string) []string {
	out := b.argv("build", "-t", tag)
	if dockerfile != "" {
		out = append(out, "-f", dockerfile)
	}
	return append(out, context)
}

// Run 造 `<cli> run <args…>`（`-d` / `--name` / `-p` 这些由调用方给）。
func (b Backend) Run(args ...string) []string {
	out := b.argv("run")
	return append(out, args...)
}

// Rm 造 `<cli> rm -f <name>`（与改造前那条清理命令逐字节相同）。
func (b Backend) Rm(name string) []string { return b.argv("rm", "-f", name) }

// Images 造 `<cli> images [ref]`（ref 为空 = 列全部；非空 = 按引用过滤）。
func (b Backend) Images(ref string) []string {
	if ref == "" {
		return b.argv("images")
	}
	return b.argv("images", ref)
}

// Ps 造 `<cli> ps`（不带任何 flag；带 flag 的用 `PsWith`）。
func (b Backend) Ps() []string { return b.argv("ps") }

// PsWith 造 `<cli> ps <args…>`（`--filter` / `--format` 等由调用方给）。
func (b Backend) PsWith(args ...string) []string {
	out := b.argv("ps")
	return append(out, args...)
}

// Logs 造 `<cli> logs <name>`。
func (b Backend) Logs(name string) []string { return b.argv("logs", name) }

// PullImage 造 `<cli> pull <ref>`。
func (b Backend) PullImage(ref string) []string { return b.argv("pull", ref) }

// Tag 造 `<cli> tag <src> <dst>`。
func (b Backend) Tag(src string, dst string) []string { return b.argv("tag", src, dst) }

// ImageInspect 造 `<cli> image inspect <ref>`（不带 `-f`）。
func (b Backend) ImageInspect(ref string) []string {
	return b.argv("image", "inspect", ref)
}

// ImageInspectFormat 造 `<cli> image inspect -f <format> <ref>`
// （docker ⇒ 与 `ImageExposedTCPPorts` 里写死的字面量逐字节相同）。
func (b Backend) ImageInspectFormat(ref string, format string) []string {
	return b.argv("image", "inspect", "-f", format, ref)
}
