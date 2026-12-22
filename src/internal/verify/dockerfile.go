package verify

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pytext"
)

// dockerfile 验证策略（无 compose 服务模型）：build → 短暂运行（10s 存活窗口）→
// （镜像声明 EXPOSE 时）端口 + HTTP 探测 → 清理。
//
// # 容器后端（P4′ · M1）
//
// 这条策略里的每一条容器命令都经 `containerBackend(deps)` 取 argv（`internal/containercli`）：
//
//	docker 后端（含缝为空）⇒ 与改造前写死的 `docker build / run / rm / image inspect / ps`
//	                        **逐字节相同**（金标 `dockerfile` 域 `calls` 是这条的判据）；
//	podman / nerdctl      ⇒ 换成同形状的 `podman …` / `nerdctl …`（不再只是"说明一句"）；
//	认不出来的后端名       ⇒ **如实降级**：不构建、不运行，直接说明「不知道该用哪条命令」。
//
// 后半段那条「认不出来就降级」是 M0 的延续：不知道后端时**不许**按 docker 静默跑，
// 因为那正是 P4 要治的病（"说的和做的不一样"）。

// ImageExposedTCPPorts 复刻 `_image_exposed_tcp_ports`：
// `<cli> image inspect -f '{{json .Config.ExposedPorts}}'` → 排序去重的 TCP 端口。
//
// Dockerfile 无 compose 服务模型，端口信息只能来自镜像 EXPOSE —— 有则做真实端口探测
// （深度验证），无则退回存活检查。
func ImageExposedTCPPorts(deps Deps, image string) ([]int, error) {
	backend, _ := containerBackend(deps)
	result, err := deps.Run(
		backend.ImageInspectFormat(image, "{{json .Config.ExposedPorts}}"), "", 30)
	if err != nil {
		if isGateClosed(err) {
			return nil, err
		}
		return []int{}, nil
	}
	if result.Code != 0 {
		return []int{}, nil
	}
	raw := orEmpty(result.Stdout, "{}")
	var data any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return []int{}, nil
	}
	table, ok := data.(map[string]any)
	if !ok {
		// `data or {}`：null → 空表；非表在参考实现里会 AttributeError（本层如实回空集）。
		return []int{}, nil
	}
	seen := map[int]bool{}
	for key := range table {
		if !strings.HasSuffix(key, "/tcp") {
			continue
		}
		head := strings.TrimSuffix(key, "/tcp")
		if !isASCIIDigits(head) {
			continue
		}
		value, err := strconv.Atoi(head)
		if err != nil {
			continue
		}
		seen[value] = true
	}
	ports := make([]int, 0, len(seen))
	for port := range seen {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	return ports, nil
}

// VerifyDockerfile 复刻 `verify_dockerfile`。
//
// `ensure=false`：验证审批未获批准 —— 构建/运行均为写操作，无法降级为只读，明确告知需批准后重试。
func VerifyDockerfile(deps Deps, root string, dockerfile *string, ensure bool) (bool, []string, error) {
	lines := []string{}
	if !ensure {
		return false, []string{"dockerfile 验证需构建并运行容器（写操作）——验证通道未获批准，" +
			"跳过验证；批准后可重新 verify_probe"}, nil
	}
	// P4′（M1）：整条策略经「容器后端 API」取 argv。
	//
	//   - 认得出的后端（docker / podman / nerdctl，含缝为空时的 docker）⇒ 真按它执行；
	//   - 认不出来的后端名 ⇒ **如实降级**（M0 的延续）：不构建、不运行，直接说明。
	//     静默按 docker 跑 = 「说的和做的不一样」，正是 P4 要治的病。
	backend, known := containerBackend(deps)
	if !known {
		return false, []string{"dockerfile 验证：本机后端是 " + backend.Name +
			"，本层认不出该后端的容器命令写法（只适配 docker / podman / nerdctl）——" +
			"未执行构建/运行；请手动按该后端验证，或把后端改成 docker 兼容的 CLI"}, nil
	}
	context := root
	if dockerfile != nil {
		context = hostpath.Parent(*dockerfile)
	}
	fileName := ""
	if dockerfile != nil {
		fileName = hostpath.Name(*dockerfile)
	}
	build, err := deps.Run(backend.Build("deployfix-probe:latest", fileName, "."), context, 600)
	if err != nil {
		if isGateClosed(err) {
			return false, lines, err
		}
		if !errors.Is(err, ErrRunTimeout) {
			return false, lines, err
		}
		return false, []string{backend.CLI() + " build 超时（600s）——慢网络/超大上下文常见，" +
			"请分步构建排查"}, nil
	}
	lines = append(lines, backend.CLI()+" build: exit="+strconv.Itoa(build.Code))
	if build.Code != 0 {
		lines = append(lines, pytext.TailRunes(orEmpty(build.Stderr, build.Stdout), 2000))
		return false, lines, nil
	}

	// 深度验证：镜像声明 EXPOSE 时映射到空闲宿主端口 → 10s 存活后做端口/HTTP 探测。
	// 原实现只管"容器 10s 没崩"—— web 应用绑定端口但 500/连不上仍会被判成功（太浅）。
	exposed, err := ImageExposedTCPPorts(deps, "deployfix-probe:latest")
	if err != nil {
		return false, lines, err
	}
	runArgs := []string{"-d", "--name", "deployfix-probe-run"}
	mappedPort := 0
	exposedPort := 0
	if len(exposed) > 0 {
		exposedPort = exposed[0]
		mappedPort, err = FreeHostPort(deps)
		if err != nil {
			return false, lines, err
		}
		runArgs = []string{"-d", "--name", "deployfix-probe-run",
			"-p", "127.0.0.1:" + strconv.Itoa(mappedPort) + ":" + strconv.Itoa(exposedPort)}
	}
	runCmd := backend.Run(append(runArgs, "deployfix-probe:latest")...)
	// **`finally` 的落点**：无论成功失败都要清理（顺序也是契约：calls 里它永远在最后）。
	defer func() {
		_, _ = deps.Run(backend.Rm("deployfix-probe-run"), "", 60)
	}()

	run, err := deps.Run(runCmd, "", 60)
	if err != nil {
		if isGateClosed(err) {
			return false, lines, err
		}
		if !errors.Is(err, ErrRunTimeout) {
			return false, lines, err
		}
		return false, []string{backend.CLI() + " run 超时（60s）"}, nil
	}
	if run.Code != 0 {
		lines = append(lines, pytext.TruncateRunes(run.Stderr, 800))
		return false, lines, nil
	}
	deps.Sleep(10)
	alive, err := deps.Run(backend.PsWith("--filter", "name=deployfix-probe-run",
		"--format", "{{.Status}}"), "", 30)
	if err != nil {
		if isGateClosed(err) {
			return false, lines, err
		}
		if !errors.Is(err, ErrRunTimeout) {
			return false, lines, err
		}
		return false, []string{backend.CLI() + " ps 查询超时"}, nil
	}
	status := strings.TrimSpace(alive.Stdout)
	if !strings.HasPrefix(strings.ToLower(status), "up") {
		logs, _ := deps.Run(backend.Logs("deployfix-probe-run"), "", 30)
		lines = append(lines, "容器未存活: "+orEmpty(status, "已退出"))
		lines = append(lines, pytext.TailRunes(orEmpty(logs.Stdout, logs.Stderr), 1200))
		return false, lines, nil
	}
	lines = append(lines, "容器存活 10s: "+status)
	if mappedPort != 0 {
		reachable, err := PortReachable(deps, mappedPort, "127.0.0.1", 3.0)
		if err != nil {
			return false, lines, err
		}
		lines = append(lines, "端口 "+strconv.Itoa(mappedPort)+"（EXPOSE "+
			strconv.Itoa(exposedPort)+"）: "+openClosed(reachable))
		if !reachable {
			logs, _ := deps.Run(backend.Logs("deployfix-probe-run"), "", 30)
			lines = append(lines, pytext.TailRunes(orEmpty(logs.Stdout, logs.Stderr), 1200))
			return false, lines, nil
		}
		probe, err := HTTPStatus(deps, mappedPort, "/", 5.0)
		if err != nil {
			return false, lines, err
		}
		lines = append(lines, "HTTP http://127.0.0.1:"+strconv.Itoa(mappedPort)+"/ -> "+probe)
		// 应用层判定：5xx/不可达 = 服务坏了（`HTTP 5` 那一档在本层是死分支 —— >=300 一律
		// 被 urllib 折成 `失败: …:HTTPError`，见 `_http_status` 的注入面注释）。
		if strings.HasPrefix(probe, "失败") || strings.Contains(probe, "HTTP 5") {
			logs, _ := deps.Run(backend.Logs("deployfix-probe-run"), "", 30)
			lines = append(lines, pytext.TailRunes(orEmpty(logs.Stdout, logs.Stderr), 1200))
			return false, lines, nil
		}
	}
	return true, lines, nil
}
