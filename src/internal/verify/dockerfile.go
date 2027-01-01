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

func VerifyDockerfile(deps Deps, root string, dockerfile *string, ensure bool) (bool, []string, error) {
	lines := []string{}
	if !ensure {
		return false, []string{"dockerfile 验证需构建并运行容器（写操作）——验证通道未获批准，" +
			"跳过验证；批准后可重新 verify_probe"}, nil
	}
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
		if strings.HasPrefix(probe, "失败") || strings.Contains(probe, "HTTP 5") {
			logs, _ := deps.Run(backend.Logs("deployfix-probe-run"), "", 30)
			lines = append(lines, pytext.TailRunes(orEmpty(logs.Stdout, logs.Stderr), 1200))
			return false, lines, nil
		}
	}
	return true, lines, nil
}
