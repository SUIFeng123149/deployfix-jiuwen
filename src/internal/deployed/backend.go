package deployed

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// 只读三档的 form 取值（与 `web/backfill.go` 的 `registeredForms` 同源）。
const (
	BackendK8s     = "k8s"
	BackendHelm    = "helm"
	BackendSystemd = "systemd"
)

// 命令超时：只读命令要短（点一下状态不该等一分钟），日志/启停按既有 compose 档给足。
const (
	backendReadTimeout      = 30 * time.Second
	backendLogsTimeout      = 60 * time.Second
	backendLifecycleTimeout = 60 * time.Second
)

// backendMaxTargets 一次最多查几个工作负载 / 单元（状态是"看一眼"，不是巡检）。
const backendMaxTargets = 5

func BackendKind(form string) string {
	switch form {
	case BackendK8s, BackendHelm, BackendSystemd:
		return form
	}
	return ""
}

var (
	backendDepsOnce sync.Once
	backendDeps     intake.Deps
)

func backendIntake() intake.Deps {
	backendDepsOnce.Do(func() {
		backendDeps = intake.System(intake.SystemOptions{
			GateEnv: func(string) string { return "" },
		})
	})
	return backendDeps
}

// backendTarget 是一个静态发现出来的可查目标（k8s 工作负载 / systemd 单元）。
type backendTarget struct {
	Namespace string
	Name      string
	Kind      string
	Unit      string
}

func k8sTargets(root string) []backendTarget {
	if strings.TrimSpace(root) == "" || !isDir(root) {
		return nil
	}
	workloads, err := backendIntake().ParseWorkloads(
		backendIntake().FindK8sManifests(root), "default")
	if err != nil {
		return nil
	}
	out := []backendTarget{}
	for _, workload := range workloads {
		namespace := workload.Namespace
		if namespace == "" {
			namespace = "default"
		}
		out = append(out, backendTarget{
			Namespace: namespace, Name: workload.Name, Kind: workload.Kind})
		if len(out) >= backendMaxTargets {
			break
		}
	}
	return out
}

func systemdTargets(root string) []backendTarget {
	if strings.TrimSpace(root) == "" || !isDir(root) {
		return nil
	}
	units := backendIntake().FindSystemdUnits(root)
	out := []backendTarget{}
	for _, unit := range units {
		out = append(out, backendTarget{Unit: unit})
		if len(out) >= backendMaxTargets {
			break
		}
	}
	return out
}

// backendRootCwd 只读命令的工作目录：工程目录在就用它（kubeconfig 之类相对路径要能用），
// 不在就留空（不猜 --kubeconfig，也不假装能跑）。
func backendRootCwd(root string) string {
	if isDir(root) {
		return root
	}
	return ""
}

func (e Env) backendRun(argv []string, root string, timeout time.Duration) (int, string) {
	return e.runner()(argv, backendRootCwd(root), timeout)
}

func backendConfirmUnknown(form, why string, argv []string) map[string]any {
	hint := "请用 CLI：" + strings.Join(argv, " ")
	return map[string]any{
		"state":  "unknown",
		"detail": "确认不了「" + form + "」的状态：" + why + "；" + hint + "（妙手不替你猜）",
		"form":   form,
	}
}

func backendToolMissing(name, form string, argv []string) map[string]any {
	return map[string]any{
		"state": "unknown",
		"detail": "确认不了「" + form + "」的状态：本机找不到 " + name +
			"（不在 PATH 上，或远程目标上没装）；请用 CLI：" + strings.Join(argv, " ") +
			"（或者在装了 " + name + " 的目标机上执行 —— 看不见不等于有结论）",
		"form": form,
	}
}

// backendExitDetail 把非零退出码折成一句人话（超时 / 其它错误与"集群报的错"分开）。
func backendExitDetail(code int, out string) string {
	if code == -2 {
		return "命令超时"
	}
	if code == -3 {
		return "命令起不来（OSError）"
	}
	line := firstNonEmptyLine(out)
	if line == "" {
		return fmt.Sprintf("命令退出码 %d，没有输出", code)
	}
	return fmt.Sprintf("命令退出码 %d：%s", code, headChars(line, 160))
}

func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func backendConnectProblem(out string) bool {
	text := strings.ToLower(out)
	for _, fragment := range []string{
		"unable to connect", "connection refused", "no configuration",
		"the connection to the server", "missing current-context", "current-context",
		"kubernetes cluster unreachable", "could not find a ready tiller",
	} {
		if strings.Contains(text, fragment) {
			return true
		}
	}
	return false
}

// ── 状态 ─────────────────────────────────────────────────────────────────────

func (e Env) backendStatus(item *registry.Item) (map[string]any, bool) {
	if item == nil {
		return nil, false
	}
	switch BackendKind(item.Str("form")) {
	case BackendK8s:
		return e.k8sStatus(item), true
	case BackendHelm:
		return e.helmStatus(item), true
	case BackendSystemd:
		return e.systemdStatus(item), true
	}
	return nil, false
}

// k8sPodRow 是 `kubectl get pods --no-headers` 的一行（只取判状态要的两列）。
type k8sPodRow struct {
	Name  string
	Ready string
}

func parseKubectlPods(text string) []k8sPodRow {
	out := []k8sPodRow{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		out = append(out, k8sPodRow{Name: fields[0], Ready: fields[1]})
	}
	return out
}

func readyFraction(text string) (int, int, bool) {
	left, right, found := strings.Cut(text, "/")
	if !found {
		return 0, 0, false
	}
	var ready, total int
	if _, err := fmt.Sscanf(strings.TrimSpace(left), "%d", &ready); err != nil {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(right), "%d", &total); err != nil {
		return 0, 0, false
	}
	return ready, total, true
}

// matchesWorkload 判断一个 Pod 名是不是某个工作负载的（工作负载名 + "-" 前缀）。
func matchesWorkload(podName string, workloads []string) bool {
	for _, name := range workloads {
		if podName == name || strings.HasPrefix(podName, name+"-") {
			return true
		}
	}
	return false
}

// k8sStatus 状态 = 静态解析出的工作负载 + `kubectl get pods` 的 Ready 列。
func (e Env) k8sStatus(item *registry.Item) map[string]any {
	root := item.Str("root")
	targets := k8sTargets(root)
	if len(targets) == 0 {
		return backendConfirmUnknown(BackendK8s,
			"工程目录里没有可解析的 k8s 清单（或清单里没有 Deployment/StatefulSet 之类的工作负载）",
			[]string{"kubectl", "get", "pods", "-n", "<命名空间>"})
	}
	namespaces := []string{}
	namesByNS := map[string][]string{}
	order := []string{}
	for _, target := range targets {
		if _, seen := namesByNS[target.Namespace]; !seen {
			namespaces = append(namespaces, target.Namespace)
			order = append(order, target.Namespace)
		}
		namesByNS[target.Namespace] = append(namesByNS[target.Namespace], target.Name)
	}
	sort.Strings(namespaces)
	states := []string{}
	details := []string{}
	for _, namespace := range namespaces {
		state, detail := e.k8sNamespaceState(root, namespace, namesByNS[namespace])
		states = append(states, state)
		details = append(details, namespace+": "+detail)
	}
	return map[string]any{"state": mergeBackendStates(states), "detail": strings.Join(details, "；")}
}

// k8sNamespaceState 查一个命名空间的 Pod，并按工作负载前缀归属。
func (e Env) k8sNamespaceState(root, namespace string, workloads []string) (string, string) {
	argv := []string{"kubectl", "get", "pods", "-n", namespace, "--no-headers"}
	code, out := e.backendRun(argv, root, backendReadTimeout)
	switch {
	case code == -1:
		payload := backendToolMissing("kubectl", BackendK8s,
			[]string{"kubectl", "get", "pods", "-n", namespace})
		return "unknown", strOf(payload["detail"])
	case code != 0:
		if backendConnectProblem(out) {
			return "unknown", "确认不了：集群不可达 / kubeconfig 没配置（" +
				headChars(firstNonEmptyLine(out), 120) + "）"
		}
		return "unknown", "确认不了：" + backendExitDetail(code, out)
	}
	pods := parseKubectlPods(out)
	matched := []k8sPodRow{}
	for _, pod := range pods {
		if matchesWorkload(pod.Name, workloads) {
			matched = append(matched, pod)
		}
	}
	if len(matched) == 0 {
		return "stopped", fmt.Sprintf("集群上没有属于这些工作负载的 Pod（%s；"+
			"要么没部署，要么工作负载名与清单里的对不上，可以点「日志」核对）",
			strings.Join(workloads, "/"))
	}
	ready := 0
	for _, pod := range matched {
		if got, total, ok := readyFraction(pod.Ready); ok && total > 0 && got == total {
			ready++
		}
	}
	switch {
	case ready == len(matched):
		return "running", fmt.Sprintf("%d/%d 个 Pod 全部 Ready", ready, len(matched))
	case ready == 0:
		return "failed", fmt.Sprintf("0/%d 个 Pod Ready（CrashLoopBackOff / ImagePullBackOff 之类 —— 点「日志」看原因）",
			len(matched))
	default:
		return "partial", fmt.Sprintf("%d/%d 个 Pod Ready", ready, len(matched))
	}
}

// helmRelease 是 `helm list -A --output json` 的一行（只取判状态要的三列）。
type helmRelease struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Status    string `json:"status"`
}

func helmCandidateNames(item *registry.Item) []string {
	out := []string{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		for _, existing := range out {
			if strings.EqualFold(existing, name) {
				return
			}
		}
		out = append(out, name)
	}
	add(item.Str("name"))
	add(slug(item.Str("name")))
	if chartDir := intake.FindChartDir(backendIntake(), item.Str("root")); chartDir != "" {
		if index := strings.LastIndexAny(chartDir, "/\\"); index >= 0 {
			add(chartDir[index+1:])
		} else {
			add(chartDir)
		}
	}
	return out
}

// matchHelmRelease 按候选名匹配 release（大小写不敏感）。
func matchHelmRelease(releases []helmRelease, candidates []string) (helmRelease, bool) {
	for _, release := range releases {
		for _, candidate := range candidates {
			if strings.EqualFold(release.Name, candidate) {
				return release, true
			}
		}
	}
	return helmRelease{}, false
}

// helmStatus 状态 = `helm list`（release 在不在、状态如何）+ `kubectl get pods`（真健康度）。
func (e Env) helmStatus(item *registry.Item) map[string]any {
	root := item.Str("root")
	if intake.FindChartDir(backendIntake(), root) == "" {
		return backendConfirmUnknown(BackendHelm,
			"工程目录里没有 chart（Chart.yaml / chart/Chart.yaml / charts/Chart.yaml 都没有），"+
				"认不出对应哪个 release",
			[]string{"helm", "list", "-A"})
	}
	argv := []string{"helm", "list", "-A", "--output", "json"}
	code, out := e.backendRun(argv, root, backendReadTimeout)
	switch {
	case code == -1:
		return backendToolMissing("helm", BackendHelm, argv)
	case code != 0:
		if backendConnectProblem(out) {
			return map[string]any{"state": "unknown", "detail": "确认不了「helm」的状态：" +
				"集群不可达 / kubeconfig 没配置（" + headChars(firstNonEmptyLine(out), 120) +
				"）；请用 CLI：helm list -A"}
		}
		return map[string]any{"state": "unknown", "detail": "确认不了「helm」的状态：" +
			backendExitDetail(code, out) + "；请用 CLI：helm list -A"}
	}
	releases := []helmRelease{}
	if trimmed := strings.TrimSpace(out); trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &releases); err != nil {
			return map[string]any{"state": "unknown", "detail": "确认不了「helm」的状态：" +
				"helm list 的输出解析不了（不是预期的 JSON）；请用 CLI：helm list -A"}
		}
	}
	if len(releases) == 0 {
		return map[string]any{"state": "stopped",
			"detail": "集群上没有已安装的 release（helm list -A 为空）"}
	}
	candidates := helmCandidateNames(item)
	release, matched := matchHelmRelease(releases, candidates)
	if !matched {
		return map[string]any{"state": "unknown", "detail": "确认不了「helm」的状态：" +
			"helm list -A 里有 " + fmt.Sprintf("%d", len(releases)) + " 个 release，但" +
			"没有与项目名（" + strings.Join(candidates, "/") + "）对得上的 —— " +
			"要么 release 名与项目名不同，要么这个项目不是用 helm 装的；" +
			"请用 CLI：helm list -A（核对 RELEASE 列）"}
	}
	status := strings.ToLower(strings.TrimSpace(release.Status))
	if status != "deployed" {
		state := "unknown"
		if status == "failed" {
			state = "failed"
		}
		return map[string]any{"state": state, "detail": fmt.Sprintf(
			"helm release %s（namespace=%s）状态是 %q —— %s", release.Name,
			orDefault(release.Namespace, "default"), release.Status,
			map[bool]string{true: "部署失败，点「日志」看 Pod 输出",
				false: "不是最终态，现在确认不了结局（pending-* 会自己走完）"}[status == "failed"])}
	}
	podArgv := []string{"kubectl", "get", "pods", "-n", orDefault(release.Namespace, "default"),
		"--no-headers"}
	podCode, podOut := e.backendRun(podArgv, root, backendReadTimeout)
	switch {
	case podCode == -1:
		payload := backendToolMissing("kubectl", BackendHelm, podArgv)
		return map[string]any{"state": "unknown", "detail": "release " + release.Name +
			" 是 deployed，但" + strOf(payload["detail"])}
	case podCode != 0:
		if backendConnectProblem(podOut) {
			return map[string]any{"state": "unknown", "detail": "确认不了「helm」的状态：" +
				"release " + release.Name + " 是 deployed，但 kubectl 连不上集群"}
		}
		return map[string]any{"state": "unknown", "detail": "确认不了「helm」的状态：" +
			"release " + release.Name + " 是 deployed，但 pod 查询失败：" +
			backendExitDetail(podCode, podOut)}
	}
	pods := parseKubectlPods(podOut)
	if len(pods) == 0 {
		return map[string]any{"state": "running", "detail": fmt.Sprintf(
			"helm release %s（namespace=%s）是 deployed；该命名空间没有 Pod（纯资源 chart）",
			release.Name, orDefault(release.Namespace, "default"))}
	}
	ready := 0
	for _, pod := range pods {
		if got, total, ok := readyFraction(pod.Ready); ok && total > 0 && got == total {
			ready++
		}
	}
	detail := fmt.Sprintf("helm release %s（namespace=%s）是 deployed；Pod %d/%d Ready",
		release.Name, orDefault(release.Namespace, "default"), ready, len(pods))
	switch {
	case ready == len(pods):
		return map[string]any{"state": "running", "detail": detail}
	case ready == 0:
		return map[string]any{"state": "failed", "detail": detail + "（点「日志」看原因）"}
	default:
		return map[string]any{"state": "partial", "detail": detail}
	}
}

// systemdStatus 状态 = `systemctl --user is-active <单元>`（逐单元）。
func (e Env) systemdStatus(item *registry.Item) map[string]any {
	root := item.Str("root")
	targets := systemdTargets(root)
	if len(targets) == 0 {
		return backendConfirmUnknown(BackendSystemd,
			"工程目录里没有 *.service 单元文件（或单元在 systemd/ deploy/ 之外的目录）",
			[]string{"systemctl", "--user", "is-active", "<单元>"})
	}
	states := []string{}
	details := []string{}
	for _, target := range targets {
		state, detail := e.systemdUnitState(root, target.Unit)
		states = append(states, state)
		details = append(details, target.Unit+": "+detail)
	}
	return map[string]any{"state": mergeBackendStates(states), "detail": strings.Join(details, "；")}
}

// systemdUnitState 查一个用户级单元的状态。
func (e Env) systemdUnitState(root, unit string) (string, string) {
	argv := []string{"systemctl", "--user", "is-active", unit}
	code, out := e.backendRun(argv, root, backendReadTimeout)
	if code == -1 {
		payload := backendToolMissing("systemctl", BackendSystemd, argv)
		return "unknown", strOf(payload["detail"])
	}
	systemdState := strings.TrimSpace(firstNonEmptyLine(out))
	if systemdState == "" {
		systemdState = "unknown"
	}
	switch strings.ToLower(systemdState) {
	case "active", "reloading":
		return "running", systemdState
	case "inactive", "deactivating":
		return "stopped", systemdState
	case "failed":
		return "failed", systemdState
	case "activating":
		return "partial", systemdState
	}
	if code == 0 {
		return "unknown", "systemctl 回了一个认不出的状态 " + systemdState
	}
	return "unknown", "确认不了：" + backendExitDetail(code, out)
}

func mergeBackendStates(states []string) string {
	if len(states) == 0 {
		return "unknown"
	}
	first := states[0]
	same := true
	hasRunning, hasOther, hasFailed, hasUnknown := false, false, false, false
	for _, state := range states {
		if state != first {
			same = false
		}
		switch state {
		case "running":
			hasRunning = true
		case "failed":
			hasFailed = true
		case "unknown":
			hasUnknown = true
		default:
			hasOther = true
		}
	}
	if same {
		return first
	}
	switch {
	case hasRunning && (hasOther || hasFailed || hasUnknown):
		return "partial"
	case hasFailed:
		return "failed"
	case hasUnknown:
		return "unknown"
	}
	return "stopped"
}

func orDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// ── 日志 ─────────────────────────────────────────────────────────────────────

func (e Env) backendLogs(item *registry.Item, tail int) (map[string]any, bool) {
	if item == nil {
		return nil, false
	}
	if tail <= 0 {
		tail = 80
	}
	switch BackendKind(item.Str("form")) {
	case BackendK8s:
		return e.k8sLogs(item, tail), true
	case BackendHelm:
		return e.helmLogs(item, tail), true
	case BackendSystemd:
		return e.systemdLogs(item, tail), true
	}
	return nil, false
}

func (e Env) podLogs(root, namespace string, prefixes []string, tail int) map[string]any {
	listArgv := []string{"kubectl", "get", "pods", "-n", namespace, "-o", "name"}
	code, out := e.backendRun(listArgv, root, backendReadTimeout)
	switch {
	case code == -1:
		return map[string]any{"ok": false, "message": "确认不了日志：本机找不到 kubectl" +
			"（不在 PATH 上）；请用 CLI：kubectl logs -n " + namespace + " <pod> --tail=" +
			fmt.Sprintf("%d", tail)}
	case code != 0:
		reason := backendExitDetail(code, out)
		if backendConnectProblem(out) {
			reason = "集群不可达 / kubeconfig 没配置"
		}
		return map[string]any{"ok": false, "message": "确认不了日志：" + reason +
			"；请用 CLI：kubectl logs -n " + namespace + " <pod>"}
	}
	pods := []string{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		name = strings.TrimPrefix(name, "pod/")
		if name == "" {
			continue
		}
		if len(prefixes) == 0 || matchesWorkload(name, prefixes) {
			pods = append(pods, name)
		}
	}
	if len(pods) == 0 {
		return map[string]any{"ok": false, "message": fmt.Sprintf(
			"没有匹配的 Pod，拉不到日志（命名空间 %s 里没有名字以 %s 开头或相等的 Pod）。"+
				"要么没部署，要么清单里的工作负载名与集群上的对不上 —— "+
				"可以先跑 kubectl get pods -n %s 核对",
			namespace, strings.Join(prefixes, "/"), namespace)}
	}
	pod := pods[0]
	logArgv := []string{"kubectl", "logs", "-n", namespace, pod, "--tail", fmt.Sprintf("%d", tail)}
	code, out = e.backendRun(logArgv, root, backendLogsTimeout)
	if code != 0 {
		reason := backendExitDetail(code, out)
		if code == -1 {
			reason = "本机找不到 kubectl"
		}
		return map[string]any{"ok": false, "message": "确认不了日志：" + reason +
			"；请用 CLI：" + strings.Join(logArgv, " ")}
	}
	head := fmt.Sprintf("k8s 日志（namespace=%s，pod=%s，最后 %d 行）\n", namespace, pod, tail)
	return map[string]any{"ok": true, "pod": pod, "namespace": namespace,
		"message": head + tailChars(out, 8000)}
}

func (e Env) k8sLogs(item *registry.Item, tail int) map[string]any {
	root := item.Str("root")
	targets := k8sTargets(root)
	if len(targets) == 0 {
		payload := backendConfirmUnknown(BackendK8s,
			"工程目录里没有可解析的 k8s 清单（或清单里没有工作负载）",
			[]string{"kubectl", "logs", "-n", "<命名空间>", "<pod>"})
		return map[string]any{"ok": false, "message": strOf(payload["detail"])}
	}
	namespaces := []string{}
	names := []string{}
	for _, target := range targets {
		if !containsString(namespaces, target.Namespace) {
			namespaces = append(namespaces, target.Namespace)
		}
		if !containsString(names, target.Name) {
			names = append(names, target.Name)
		}
	}
	sort.Strings(namespaces)
	return e.podLogs(root, namespaces[0], names, tail)
}

// helmLogs 日志 = 先 `helm list` 定位 release 的命名空间，再拉该命名空间 Pod 的日志。
func (e Env) helmLogs(item *registry.Item, tail int) map[string]any {
	root := item.Str("root")
	if intake.FindChartDir(backendIntake(), root) == "" {
		payload := backendConfirmUnknown(BackendHelm,
			"工程目录里没有 chart，认不出对应哪个 release 的命名空间",
			[]string{"helm", "list", "-A"})
		return map[string]any{"ok": false, "message": strOf(payload["detail"])}
	}
	listArgv := []string{"helm", "list", "-A", "--output", "json"}
	code, out := e.backendRun(listArgv, root, backendReadTimeout)
	if code == -1 {
		return map[string]any{"ok": false, "message": "确认不了日志：本机找不到 helm" +
			"（不在 PATH 上）；请用 CLI：helm list -A 先定位 release 的命名空间"}
	}
	if code != 0 {
		reason := backendExitDetail(code, out)
		if backendConnectProblem(out) {
			reason = "集群不可达 / kubeconfig 没配置"
		}
		return map[string]any{"ok": false, "message": "确认不了日志：" + reason +
			"；请用 CLI：helm list -A"}
	}
	releases := []helmRelease{}
	if trimmed := strings.TrimSpace(out); trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &releases); err != nil {
			return map[string]any{"ok": false, "message": "确认不了日志：helm list 的输出解析不了" +
				"（不是预期的 JSON）；请用 CLI：helm list -A"}
		}
	}
	candidates := helmCandidateNames(item)
	release, matched := matchHelmRelease(releases, candidates)
	if !matched {
		return map[string]any{"ok": false, "message": "确认不了日志：helm list -A 里没有与项目名（" +
			strings.Join(candidates, "/") + "）对得上的 release；请用 CLI：helm list -A 核对 RELEASE 列"}
	}
	namespace := orDefault(release.Namespace, "default")
	payload := e.podLogs(root, namespace, nil, tail)
	if message, ok := payload["message"]; ok {
		payload["message"] = "helm release " + release.Name + "（namespace=" + namespace + "）：" +
			strOf(message)
	}
	return payload
}

func (e Env) systemdLogs(item *registry.Item, tail int) map[string]any {
	root := item.Str("root")
	targets := systemdTargets(root)
	if len(targets) == 0 {
		payload := backendConfirmUnknown(BackendSystemd,
			"工程目录里没有 *.service 单元文件",
			[]string{"journalctl", "--user", "-u", "<单元>", "-n", fmt.Sprintf("%d", tail)})
		return map[string]any{"ok": false, "message": strOf(payload["detail"])}
	}
	unit := targets[0].Unit
	argv := []string{"journalctl", "--user", "-u", unit, "-n", fmt.Sprintf("%d", tail), "--no-pager"}
	code, out := e.backendRun(argv, root, backendLogsTimeout)
	if code != 0 {
		reason := backendExitDetail(code, out)
		if code == -1 {
			reason = "本机找不到 journalctl（不在 PATH 上）"
		}
		return map[string]any{"ok": false, "message": "确认不了日志：" + reason +
			"；请用 CLI：" + strings.Join(argv, " ")}
	}
	head := fmt.Sprintf("systemd 日志（--user -u %s，最后 %d 行）\n", unit, tail)
	return map[string]any{"ok": true, "unit": unit, "message": head + tailChars(out, 8000)}
}

// ── 启停边界（本卡最硬的一条）────────────────────────────────────────────────

func backendCommandOnly(form, action string, argv []string, destructive bool) map[string]any {
	command := strings.Join(argv, " ")
	why := "妙手默认不代跑"
	if destructive {
		why = "这是破坏性操作（删资源不可逆），必须 T3 审批 + 显式确认之后**由你**执行；妙手默认不代跑"
	}
	return map[string]any{
		"ok":                    false,
		"default_run":           false,
		"destructive":           destructive,
		"requires_confirmation": true,
		"commands":              []any{pyjson.AsList(argv)},
		"message": "这一档（form=" + form + "）不支持在界面里" + action + "；请用 CLI：" +
			command + "。" + why + "。",
	}
}

func backendConfirmUnavailable(form, action, why, hint string) map[string]any {
	return map[string]any{
		"ok": false,
		"message": "这一档（form=" + form + "）不支持在界面里" + action + "：" + why +
			"；请用 CLI：" + hint + "（妙手不猜单元名）。",
	}
}

func (e Env) backendStart(item *registry.Item) (map[string]any, bool) {
	if item == nil {
		return nil, false
	}
	switch BackendKind(item.Str("form")) {
	case BackendK8s:
		return e.k8sCommandOnly(item, "启动", false), true
	case BackendHelm:
		return e.helmCommandOnly(item, "启动", false), true
	case BackendSystemd:
		return e.systemdLifecycle(item, "start"), true
	}
	return nil, false
}

func (e Env) backendStop(item *registry.Item) (map[string]any, bool) {
	if item == nil {
		return nil, false
	}
	switch BackendKind(item.Str("form")) {
	case BackendK8s:
		return e.k8sCommandOnly(item, "停止", true), true
	case BackendHelm:
		return e.helmCommandOnly(item, "停止", true), true
	case BackendSystemd:
		return e.systemdLifecycle(item, "stop"), true
	}
	return nil, false
}

func (e Env) k8sCommandOnly(item *registry.Item, action string, destructive bool) map[string]any {
	root := item.Str("root")
	if strings.TrimSpace(root) == "" || !isDir(root) {
		// 工程目录都不在了：没有清单可 apply/delete，给的是"按你部署时用的清单"的指路。
		return backendCommandOnly(BackendK8s, action,
			[]string{"kubectl", "apply", "-f", "<部署时用的清单目录>"}, destructive)
	}
	verb := "apply"
	if destructive {
		verb = "delete"
	}
	return backendCommandOnly(BackendK8s, action, []string{"kubectl", verb, "-f", root}, destructive)
}

func (e Env) helmCommandOnly(item *registry.Item, action string, destructive bool) map[string]any {
	name := orDefault(item.Str("name"), "<release>")
	root := item.Str("root")
	if destructive {
		return backendCommandOnly(BackendHelm, action,
			[]string{"helm", "uninstall", name, "-n", "<命名空间>"}, true)
	}
	chartDir := intake.FindChartDir(backendIntake(), root)
	if chartDir == "" {
		chartDir = orDefault(root, "<chart 目录>")
	}
	return backendCommandOnly(BackendHelm, action,
		[]string{"helm", "upgrade", "--install", name, chartDir, "-n", "<命名空间>"}, false)
}

func (e Env) systemdLifecycle(item *registry.Item, verb string) map[string]any {
	root := item.Str("root")
	targets := systemdTargets(root)
	if len(targets) == 0 {
		action := "启动"
		if verb == "stop" {
			action = "停止"
		}
		return backendConfirmUnavailable(BackendSystemd, action,
			"工程目录里没有 *.service 单元文件，认不出要"+action+"哪个单元",
			"systemctl --user "+verb+" <单元>")
	}
	ran := []any{}
	failed := []any{}
	for _, target := range targets {
		argv := []string{"systemctl", "--user", verb, target.Unit}
		code, out := e.backendRun(argv, root, backendLifecycleTimeout)
		entry := map[string]any{"argv": pyjson.AsList(argv), "code": code,
			"output": headChars(strings.TrimSpace(out), 200)}
		if code == 0 {
			ran = append(ran, entry)
			continue
		}
		if code == -1 {
			entry["output"] = "本机找不到 systemctl（不在 PATH 上）"
		}
		failed = append(failed, entry)
	}
	lines := []string{fmt.Sprintf("systemd 用户级单元 %s（%d 个成功 / %d 个失败）：",
		verb, len(ran), len(failed))}
	for _, raw := range append(append([]any{}, ran...), failed...) {
		entry := raw.(map[string]any)
		flag := "✓"
		if intOfAny(entry["code"]) != 0 {
			flag = "✗"
		}
		lines = append(lines, "  "+flag+" "+strings.Join(argvStrings(entry["argv"]), " "))
	}
	if len(failed) > 0 {
		lines = append(lines, "有失败项：命令没跑通就没发生 —— 别把它当成已完成；"+
			"请按上面的 CLI 手工执行一次并核对 systemctl --user is-active <单元>")
	}
	return map[string]any{"ok": len(failed) == 0, "ran": ran, "failed": failed,
		"message": strings.Join(lines, "\n")}
}

// containsString 线性查重（表都很小，不值得上 map）。
func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
