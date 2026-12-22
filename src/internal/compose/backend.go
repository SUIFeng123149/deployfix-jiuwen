package compose

import "strings"

// BackendName 从 compose 命令前缀（`resolve_compose()` 的结论）里读出**本机容器后端名**。
//
// P4（M0）用：verify 里那句 `docker inspect` 是 **docker CLI** 的写法，本机后端是
// podman / nerdctl 时它要么不存在、要么语义不同 —— 调用方据此决定「如实降级」还是走老路。
//
// 返回**归一后的后端名**：`docker` / `podman` / `nerdctl`；认不出来回空串。
// 归一的口径只有这一份（standalone `docker-compose` 也算 docker 家族 —— 它背后仍是
// docker 守护进程与 docker CLI），所以不要在调用方另抄一张表。
//
// **只读推导，不探测**：结论就是传进来的那条命令本身，因此后端与实际执行的命令不可能漂。
// 空 argv / 不认识的 CLI ⇒ 空串，**不猜**（调用方应当保持既有行为）。
func BackendName(composeCmd []string) string {
	if len(composeCmd) == 0 {
		return ""
	}
	switch strings.TrimSpace(composeCmd[0]) {
	case "docker", "docker-compose":
		return "docker"
	case "podman":
		return "podman"
	case "nerdctl":
		return "nerdctl"
	}
	return ""
}
