package deployed

// M3 · D1：「我的项目」把 k8s / helm / systemd 三档从「明说不支持」升级成「**只读可看**」。
//
// # 边界（施工卡 docs/dev/deploy-coverage-plan.md §4.4 D1，逐条钉住）
//
//   - **只读三件**：状态 / 日志（+ 详情本来就走登记行本身）。
//     k8s   → `kubectl get pods`（状态） / `kubectl logs`（日志）
//     helm  → `helm list` + `kubectl get pods`（状态） / `kubectl logs`（日志）
//     systemd → `systemctl --user is-active`（状态） / `journalctl --user -u`（日志）
//   - **启停边界**：k8s / helm 的「停止」= **只给命令**（`kubectl delete` / `helm uninstall`
//     属破坏性，必须 T3 + 显式确认，**默认不代跑**）；systemd **用户级**单元可直接
//     `systemctl --user stop`（与既有 `service uninstall` 的免提权边界一致）。
//   - **不加登记字段**：`registry.DeployedFields` 22 格冻结，形态仍然只从既有的 `form`
//     这一格取（M0 · P3 已经把六种容器形态写成真实取值）。
//   - **不新开远程路径**：所有命令都走 `internal/proc`（也就是本包既有的 `Env.Runner`
//     注入点）—— 远程目标的这些命令仍由既有的 remote 通道在目标机执行。
//   - **三态纪律（D93）**：工具不在 PATH（runner 返回 -1）/ 集群不可达 / 静态发现不到目标
//     ⇒ 一律回「**确认不了**」并给出 CLI 出路，**绝不**回「已停止」「没有在跑」。
//
// # 为什么不改 ManageFaces
//
// `ManageFaces(k8s|helm|systemd) == FaceNone` 是 M0 · P3 的契约，`web` 的
// `backfill_form_internal_test.go` 冻着它（写入侧与读取侧要对得上）。这一轮**不动它**：
// 新的分流放在 `unsupportedFace` **之前**（见 Status / Start / Stop / Logs / Down 的开头），
// 于是「form → 界面面」的映射语义一个字没变，而这三档在动作面上真的有了只读/启停结论。
//
// # 判据
//
// `backend_internal_test.go`：每个形态的状态 / 日志 / 启停各一条表驱动用例，用**注入的
// 假 runner** 断言「真的调了哪条命令（argv 逐字）」；另有两条边界反证：
//   - 工具不在 PATH ⇒ 回「确认不了」且**不含**「已停止」；
//   - 把 k8s 的 Stop 改成「代跑 kubectl delete」⇒ 该用例必红（默认不代跑是硬边界）。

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

// BackendKind 回答「这条登记属于哪一档只读后端」（k8s / helm / systemd；别的形态回 ""）。
//
// 这是本卡的**唯一入口判据**：四个动作面（状态 / 日志 / 启动 / 停止）都先问它，
// 认出来就走只读/启停边界，认不出来原路走 M0 的 `unsupportedFace`（dockerfile 等）。
func BackendKind(form string) string {
	switch form {
	case BackendK8s, BackendHelm, BackendSystemd:
		return form
	}
	return ""
}

// backendIntake 是静态发现（清单 / chart / 单元）用的只读 intake 面。
//
// 只读、零子进程：`intake.System` 的构造不碰网络也不起进程（它的 Runner 只在
// `helm template` 预检里被调，而本卡一条都不走那条路）；这里把 `GateEnv` 传成"全空"，
// 于是即便将来有人顺手接了会在闸门下起进程的原语，也只会**如实回闸门关着**。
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

// k8sTargets 从工程目录里的清单静态解析工作负载（**不连集群**）。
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

// systemdTargets 从工程目录里静态扫 `*.service` 单元名（**不连宿主 systemd**）。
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

// backendRun 是这一层**唯一**的起子进程出口：复用本包既有的 `Env.Runner` 注入点
// （生产 = `defaultRunner` → `internal/proc`；判据 = 假 runner，argv 逐字进 calls）。
//
// 退出码语义照旧（`Runner` 的契约）：-1 找不到命令 / -2 超时 / -3 其它 OSError。
func (e Env) backendRun(argv []string, root string, timeout time.Duration) (int, string) {
	return e.runner()(argv, backendRootCwd(root), timeout)
}

// backendConfirmUnknown 是「确认不了」的统一话术（D93：不许折成通过或失败）。
//
// 每一句都必须同时含 `确认不了` 与一条 **CLI 出路** —— 前者是判据串，后者是用户真正
// 需要的下一步（M0 的 `unsupportedManageMessage` 同一条纪律）。
func backendConfirmUnknown(form, why string, argv []string) map[string]any {
	hint := "请用 CLI：" + strings.Join(argv, " ")
	return map[string]any{
		"state":  "unknown",
		"detail": "确认不了「" + form + "」的状态：" + why + "；" + hint + "（妙手不替你猜）",
		"form":   form,
	}
}

// backendToolMissing 是「工具不在 PATH」的如实结论（runner 返回 -1）。
//
// ⚠ 这一条是卡里的风险点：工具缺失时**绝不**能回「已停止 / 没在跑」。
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

// backendConnectProblem 判断一段 stderr 是不是「集群不可达 / 没配置 kubeconfig」。
//
// 与 `internal/verify` 的 `KubectlConnectErrors` / `HelmConnectErrors` **同一套片段**
// （那一层是这三个工具的唯一事实来源；本卡不另抄一张表 —— 只取并集做包含判断）。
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

// backendStatus 是三个只读后端的**状态**面；`handled=false` = 不是这三档。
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

// parseKubectlPods 解析 `kubectl get pods`（无表头）的输出：
// `web-1  1/1  Running  0  5m` → `{Name:"web-1", Ready:"1/1"}`。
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

// readyFraction 解析 `1/2` → `(1, 2, true)`；不是这个形状 ⇒ `ok=false`。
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

// helmCandidateNames 是本项目可能用的 release 名（**只用作"对得上就查"的线索**）：
// 登记名、登记名的 slug 形态、chart 目录名。对不上就如实说「确认不了」，绝不硬套。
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
	// **先有本地证据再问集群**：没有 Chart.yaml 就无从判断"哪个 release 是这个项目的"
	// （凭项目名去套 release 名是猜，猜错就是把别人的 release 当成自己的）。
	// 这一档与 k8s / systemd **同一形状**：静态发现不到目标 ⇒ 确认不了、一条命令都不跑。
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
	// release deployed ≠ 应用健康：去查该命名空间的 Pod 就绪度（与 verify 的深检同一口径）。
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
	// `is-active` 的退出码：0=active，3=inactive 一类的"没在跑"。**输出才是判据**，
	// 退出码只用来区分"命令跑通了但单元不活"与"命令本身出错"。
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

// mergeBackendStates 把多个目标的结论并成一个（只读面用的保守合成）。
//
// 规则刻意简单：全部一样 ⇒ 那一个；有 running 有别的 ⇒ partial；有 failed 且没有 running
// ⇒ failed；其余 ⇒ unknown。**绝不**把「有的查不到」折成 running。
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

// backendLogs 是三个只读后端的**日志**面；`handled=false` = 不是这三档。
func (e Env) backendLogs(item *registry.Item, tail int) (map[string]any, bool) {
	if item == nil {
		return nil, false
	}
	if tail <= 0 {
		tail = 80 // 与 `Action("logs")` 的既有默认值同口径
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

// podLogs 拉某个命名空间里第一条匹配 Pod 的日志（k8s / helm 共用）。
//
// 两步（都可注入假 runner）：
//  1. `kubectl get pods -n <ns> -o name` —— 拿 Pod 名（没有标签选择器可用：登记表里没有
//     标签这一格，22 格冻结；工作负载名前缀是能静态拿到的最硬证据）；
//  2. `kubectl logs -n <ns> <pod> --tail=<n>`。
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

// k8sLogs 日志 = 工作负载命名空间里第一条匹配 Pod 的 `kubectl logs`。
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

// systemdLogs 日志 = `journalctl --user -u <单元> -n <tail> --no-pager`（取第一个单元）。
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

// backendCommandOnly 是 k8s / helm 的启停结论：**只给命令，默不代跑**。
//
// 卡里原话：「k8s/helm 的停止 = 只给命令（kubectl delete / helm uninstall 属破坏性，
// 必须 T3 + 显式确认，默认不代跑）」。所以这里**一个子进程都不起**，
// 返回里带 `default_run=false` / `destructive` / `requires_confirmation` 三个机器可读位，
// 让上层（界面 / 模型）不必靠解析文案才知道"这条命令没跑"。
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

// backendConfirmUnavailable 是「界面里确实做不了这一步」的如实结论（systemd 找不到单元等）。
//
// 文案里同时保留 M0 的两个判据串（「不支持在界面」与「请用 CLI」）—— 那两条是
// `manage_internal_test.go` 对这三档的既有断言，而这里说的也确实是实话：没有单元名，
// 界面里就不该盲跑。
func backendConfirmUnavailable(form, action, why, hint string) map[string]any {
	return map[string]any{
		"ok": false,
		"message": "这一档（form=" + form + "）不支持在界面里" + action + "：" + why +
			"；请用 CLI：" + hint + "（妙手不猜单元名）。",
	}
}

// backendStart 是三个后端的**启动**面；`handled=false` = 不是这三档。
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

// backendStop 是三个后端的**停止**面；`handled=false` = 不是这三档。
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

// k8sCommandOnly k8s 的启停：只给改动集群的命令（**不跑**）。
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

// helmCommandOnly helm 的启停：只给 helm 命令（**不跑**）。
//
// release / namespace 只能从登记名与静态 chart 目录推断 —— 推断不出就写占位，
// 并明确要求先 `helm list -A` 核对（不猜 namespace，猜错就是删别人的 release）。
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

// systemdLifecycle systemd 用户级单元的启停（**真的跑**：免提权，与既有
// `service uninstall` 的边界一致）。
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
		// 三态：起不来就如实说，**不**回「已停止」。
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
