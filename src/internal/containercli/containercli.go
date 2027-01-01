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

type Backend struct {
	// Name 归一后的后端名：docker / podman / nerdctl（空 = 不知道，按 docker 走）。
	Name        string
	ComposeArgv []string
}

func Default() Backend {
	return Backend{Name: Docker, ComposeArgv: append([]string{}, compose.DefaultCompose...)}
}

func Resolve(deps compose.Deps) Backend {
	probe, err := deps.ProbeCompose(compose.ProbeOptions{
		Timeout: compose.DefaultTimeout, UseCache: true})
	if err != nil {
		return Default()
	}
	return FromComposeCmd(probe.Cmd)
}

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

func FromComposeCmd(cmd []string) Backend {
	name := compose.BackendName(cmd)
	if name == "" {
		return Default()
	}
	return Backend{Name: name, ComposeArgv: append([]string{}, cmd...)}
}

func Known(name string) bool {
	switch name {
	case Docker, Podman, Nerdctl:
		return true
	}
	return false
}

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

func (b Backend) Command(parts ...string) []string { return b.argv(parts...) }

func (b Backend) InspectFormat(name string, format string) []string {
	return b.argv("inspect", "-f", format, name)
}

func (b Backend) InspectFormatMany(format string, names []string) []string {
	out := b.argv("inspect", "-f", format)
	return append(out, names...)
}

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

func (b Backend) ImageInspectFormat(ref string, format string) []string {
	return b.argv("image", "inspect", "-f", format, ref)
}
