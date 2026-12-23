package verify

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 云原生验证面（V2.1）：k8s / helm + 事件语义化 + 两个轮询等待。

// PodState 是一个 Pod 的状态摘要（`_parse_pod_states` 的产物）。
type PodState struct {
	Pod           string
	Labels        map[string]string
	LabelOrder    []string
	Ready         bool
	Restarts      int
	WaitingReason string
	Phase         string
}

// ToDict 折成保序对象（键序 = 参考实现 dict 的插入序）。
func (p PodState) ToDict() *pyjson.Object {
	labels := pyjson.NewObjectFrom()
	for _, key := range p.LabelOrder {
		labels.Set(key, p.Labels[key])
	}
	return pyjson.NewObjectFrom(
		pyjson.F("pod", p.Pod),
		pyjson.F("labels", labels),
		pyjson.F("ready", p.Ready),
		pyjson.F("restarts", p.Restarts),
		pyjson.F("waiting_reason", p.WaitingReason),
		pyjson.F("phase", p.Phase),
	)
}

// ParsePodStates 复刻 `_parse_pod_states`：`kubectl get pods -o json` →
// `[{pod, ready, restarts, waiting_reason, phase}]`（解析失败 → 空集）。
func ParsePodStates(text string) []PodState {
	var data map[string]any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		return []PodState{}
	}
	items, _ := data["items"].([]any)
	if items == nil {
		return []PodState{}
	}
	out := []PodState{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		meta, _ := item["metadata"].(map[string]any)
		status, _ := item["status"].(map[string]any)
		containers, _ := status["containerStatuses"].([]any)
		ready := false
		waitingReason := ""
		restarts := 0
		for _, rawContainer := range containers {
			container, _ := rawContainer.(map[string]any)
			if truthy(container["ready"]) {
				ready = true
			}
			if waitingReason == "" {
				state, _ := container["state"].(map[string]any)
				waiting, _ := state["waiting"].(map[string]any)
				if reason, ok := waiting["reason"]; ok && truthy(reason) {
					waitingReason = pyStr(reason)
				}
			}
			restarts += asInt(container["restartCount"])
		}
		state := PodState{
			Pod:           pyStrOr(meta["name"], ""),
			Labels:        map[string]string{},
			Ready:         ready,
			Restarts:      restarts,
			WaitingReason: waitingReason,
			Phase:         pyStrOr(status["phase"], ""),
		}
		if labels, ok := meta["labels"].(map[string]any); ok {
			for key, value := range labels {
				state.Labels[key] = pyStr(value)
				state.LabelOrder = append(state.LabelOrder, key)
			}
		}
		out = append(out, state)
	}
	return out
}

// MatchPods 复刻 `_match_pods`：工作负载归属匹配
// （列表按 Pod 名精确/前缀、标签 `app` / `app.kubernetes.io/name`）。
//
// kube-prometheus 等使用 `app.kubernetes.io/name` 而非 `app` → 兼容两种标签规范。
func MatchPods(pods []PodState, app string) []PodState {
	out := []PodState{}
	for _, pod := range pods {
		if pod.Labels["app"] == app ||
			pod.Labels["app.kubernetes.io/name"] == app ||
			pod.Pod == app ||
			strings.HasPrefix(pod.Pod, app+"-") {
			out = append(out, pod)
		}
	}
	return out
}

// VerifyK8s 复刻 `verify_k8s`：按工作负载查 Pod 状态（`kubectl get pods -o json`，
// 按标签/名前缀过滤）。
//
// 无 kubectl / 集群不可达 → 降级为提示（环境限制不算部署失败）；
// 集群可达但 Pod 未就绪（CrashLoopBackOff/ImagePullBackOff/Pending…）→ 判失败。
func VerifyK8s(deps Deps, targets []models.HealthTarget) (bool, []string, error) {
	lines := []string{"k8s 部署：工作负载 Pod 状态（kubectl get pods）"}
	if deps.Which("kubectl") == "" {
		lines = append(lines, "环境未安装 kubectl：仅检测，不执行排障。")
		lines = append(lines, "提示：请在配置了 kubeconfig 的机器上运行 `kubectl get pods` 检查。")
		return true, lines, nil
	}

	workloads := []models.HealthTarget{}
	for _, target := range targets {
		if target.K8sApp != nil && *target.K8sApp != "" {
			workloads = append(workloads, target)
		}
	}
	if len(workloads) == 0 {
		lines = append(lines, "未解析到工作负载目标（k8s:app health_targets 为空），跳过。")
		return true, lines, nil
	}

	ok := true
	for _, target := range workloads {
		app := *target.K8sApp
		namespace := "default"
		if target.K8sNamespace != nil && *target.K8sNamespace != "" {
			namespace = *target.K8sNamespace
		}
		result, err := deps.Run([]string{"kubectl", "get", "pods", "-n", namespace, "-o", "json"},
			"", 30)
		if err != nil {
			if isGateClosed(err) {
				return false, lines, err
			}
			lines = append(lines, app+"@"+namespace+": kubectl 执行失败（超时/不可用）")
			ok = false
			continue
		}
		if result.Code != 0 {
			stderr := strings.ToLower(result.Stderr)
			if anyContains(stderr, KubectlConnectErrors) {
				lines = append(lines, app+"@"+namespace+": 集群不可达/未配置——以目标集群为准（本地降级）")
				continue
			}
			lines = append(lines, app+"@"+namespace+": 查询失败: "+pytext.TruncateRunes(result.Stderr, 180))
			ok = false
			continue
		}
		pods := MatchPods(ParsePodStates(result.Stdout), app)
		if len(pods) == 0 {
			lines = append(lines, app+"@"+namespace+": 无匹配 Pod（标签/名称前缀未命中）")
			ok = false
			continue
		}
		allReady := true
		for _, pod := range pods {
			if pod.Ready {
				lines = append(lines, "  Pod "+pod.Pod+": Ready（重启 "+
					strconv.Itoa(pod.Restarts)+"）✓")
			} else {
				lines = append(lines, "  Pod "+pod.Pod+": 未就绪 ✗（"+podReason(pod)+
					"，重启 "+strconv.Itoa(pod.Restarts)+"）")
				ok = false
				allReady = false
			}
		}
		// 深检（P1）：Pod 全就绪也未必打得开 —— Service 端点 / Ingress 后端 / TLS 证书。
		// 只在生产装配（`Deps.DeepCluster`）跑；金标假件不设它 ⇒ 调用序列不变。
		if allReady && deps.DeepCluster {
			deepOK, deepLines := deepExposure(deps, app, namespace)
			lines = append(lines, deepLines...)
			if !deepOK {
				ok = false
			}
		}
	}
	return ok, lines, nil
}

func podReason(pod PodState) string {
	if pod.WaitingReason != "" {
		return pod.WaitingReason
	}
	if pod.Phase != "" {
		return pod.Phase
	}
	return "未就绪"
}

// EventsSemantic 复刻 `events_semantic`：`kubectl get events` 文本 → 归类行
// （事件原因 + 可行动建议），最多 30 条。
//
// 输入示例行：
//
//	`0s    Warning   FailedScheduling  pod/web-1  0/1 nodes are available: 1 Insufficient cpu.`
func EventsSemantic(text string) []string {
	actions := map[string]string{}
	for _, row := range EventActions {
		actions[row.Reason] = row.Action
	}
	out := []string{}
	for _, line := range splitLines(text) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		reason := ""
		if len(fields) > 2 {
			reason = fields[2]
		}
		// 兼容 kubectl 与 client-go 两种列序（REASON 在第 3/4 列）
		if _, known := actions[reason]; !known && len(fields) > 3 {
			if _, known := actions[fields[3]]; known {
				reason = fields[3]
			}
		}
		if action, known := actions[reason]; known {
			out = append(out, "["+reason+"] "+action)
		} else if reason != "" && fields[1] == "Warning" {
			out = append(out, "["+reason+"] "+pytext.TruncateRunes(strings.Join(fields[3:], " "), 140))
		}
	}
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

// K8sEvents 复刻 `k8s_events`：查询命名空间事件并做语义化
// （只读；kubectl 缺失/集群不可达降级）。
func K8sEvents(deps Deps, namespace string) (bool, []string, error) {
	lines := []string{"k8s 事件语义化（" + namespace + "）"}
	if deps.Which("kubectl") == "" {
		lines = append(lines, "环境未安装 kubectl：仅检测，不执行事件分析。")
		return true, lines, nil
	}
	result, err := deps.Run([]string{"kubectl", "get", "events", "-n", namespace,
		"--sort-by=.lastTimestamp"}, "", 30)
	if err != nil {
		if isGateClosed(err) {
			return false, lines, err
		}
		lines = append(lines, "kubectl 事件查询失败（超时/不可用）")
		return false, lines, nil
	}
	if result.Code != 0 {
		stderr := strings.ToLower(result.Stderr)
		if anyContains(stderr, KubectlConnectErrors) {
			lines = append(lines, "集群不可达/未配置——以目标集群为准（本地降级）")
			return true, lines, nil
		}
		lines = append(lines, "查询失败: "+pytext.TruncateRunes(result.Stderr, 160))
		return false, lines, nil
	}
	semantic := EventsSemantic(result.Stdout)
	if len(semantic) == 0 {
		lines = append(lines, "无相关事件（集群事件为空或全部为 Normal：服务健康）")
		return true, lines, nil
	}
	lines = append(lines, semantic...)
	return true, lines, nil
}

// WaitK8sPods 复刻 `wait_k8s_pods`：等待工作负载全部 Pod Ready
// （轮询 `kubectl get pods`，超时给状态摘要）。
//
// 大项目部署专用：把 Agent 的逐轮轮询压成一次调用（`wait_service_ready` 工具）。
func WaitK8sPods(deps Deps, app string, namespace *string, timeoutS float64,
	pollS float64) (bool, []string, error) {
	namespaceValue := "default"
	if namespace != nil && *namespace != "" {
		namespaceValue = *namespace
	}
	lines := []string{"等待 " + app + "@" + namespaceValue + " Pod Ready（timeout " +
		strconv.Itoa(int(timeoutS)) + "s）"}
	deadline := deps.Monotonic() + timeoutS
	for {
		result, err := deps.Run([]string{"kubectl", "get", "pods", "-n", namespaceValue,
			"-o", "json"}, "", 30)
		if err != nil {
			if isGateClosed(err) {
				return false, lines, err
			}
			lines = append(lines, "kubectl 查询失败（超时/不可用）")
			return false, lines, nil
		}
		if result.Code != 0 {
			stderr := strings.ToLower(result.Stderr)
			degrade := anyContains(stderr, KubectlConnectErrors)
			suffix := ""
			if degrade {
				suffix = "（集群不可达——以目标集群为准）"
			}
			lines = append(lines, "查询失败: "+pytext.TruncateRunes(result.Stderr, 150)+suffix)
			return degrade, lines, nil
		}
		pods := MatchPods(ParsePodStates(result.Stdout), app)
		allReady := len(pods) > 0
		for _, pod := range pods {
			if !pod.Ready {
				allReady = false
				break
			}
		}
		if allReady {
			lines = append(lines, app+"@"+namespaceValue+": 全部 "+
				strconv.Itoa(len(pods))+" Pod Ready ✓")
			return true, lines, nil
		}
		if deps.Monotonic() >= deadline {
			for _, pod := range pods {
				lines = append(lines, "  Pod "+pod.Pod+": "+pod.Phase+"（"+podReason(pod)+
					"，重启 "+strconv.Itoa(pod.Restarts)+"）")
			}
			lines = append(lines, app+"@"+namespaceValue+": 超时未就绪（"+
				strconv.Itoa(len(pods))+" Pod）")
			return false, lines, nil
		}
		deps.Sleep(pollS)
	}
}

// WaitPortReady 复刻 `wait_port_ready`：等待端口可连接
// （服务型部署的通用就绪等待；`wait_service_ready` 原语用）。
func WaitPortReady(deps Deps, port int, host string, timeoutS float64,
	pollS float64) (bool, []string, error) {
	lines := []string{"等待端口 " + host + ":" + strconv.Itoa(port) + " 可连接（timeout " +
		strconv.Itoa(int(timeoutS)) + "s）"}
	deadline := deps.Monotonic() + timeoutS
	for deps.Monotonic() < deadline {
		reachable, err := PortReachable(deps, port, host, 2.0)
		if err != nil {
			return false, lines, err
		}
		if reachable {
			lines = append(lines, "端口 "+host+":"+strconv.Itoa(port)+" OPEN ✓")
			return true, lines, nil
		}
		deps.Sleep(pollS)
	}
	lines = append(lines, "端口 "+host+":"+strconv.Itoa(port)+" 超时未监听")
	return false, lines, nil
}

// VerifyHelm 复刻 `verify_helm`：已安装 release 状态（`helm list -A --output json`）。
func VerifyHelm(deps Deps, targets []models.HealthTarget) (bool, []string, error) {
	_ = targets
	lines := []string{"helm 部署：release 状态（helm list -A）"}
	if deps.Which("helm") == "" {
		lines = append(lines, "环境未安装 helm：仅检测，不执行排障。")
		lines = append(lines, "提示：请在安装了 helm 且可访问集群的机器上运行 `helm list -A`。")
		return true, lines, nil
	}
	result, err := deps.Run([]string{"helm", "list", "-A", "--output", "json"}, "", 30)
	if err != nil {
		if isGateClosed(err) {
			return false, lines, err
		}
		lines = append(lines, "helm list 执行失败（超时/不可用）")
		return false, lines, nil
	}
	if result.Code != 0 {
		stderr := strings.ToLower(result.Stderr)
		if anyContains(stderr, HelmConnectErrors) {
			lines = append(lines, "集群不可达/未配置——以目标集群为准（本地降级）")
			return true, lines, nil
		}
		lines = append(lines, "helm list 失败: "+pytext.TruncateRunes(result.Stderr, 180))
		return false, lines, nil
	}
	var releases []map[string]any
	raw := orEmpty(result.Stdout, "[]")
	if err := json.Unmarshal([]byte(raw), &releases); err != nil {
		lines = append(lines, "helm list 输出不可解析")
		return false, lines, nil
	}
	if len(releases) == 0 {
		lines = append(lines, "未发现已安装 release（helm list 为空）")
		return false, lines, nil
	}
	ok := true
	for _, release := range releases {
		status := orEmpty(pyStrOr(release["status"], ""), "?")
		healthy := status == "deployed"
		mark := "✗"
		if healthy {
			mark = "✓"
		}
		lines = append(lines, "release "+pyStrOr(release["name"], "None")+" ("+
			orEmpty(pyStrOr(release["namespace"], ""), "default")+"): "+status+" "+mark)
		ok = ok && healthy
	}
	// 深度验证（v0.8.9）：release=deployed 只说明 chart 装上，不代表应用健康 ——
	// 各 release 命名空间内去查 Pod 就绪度（CrashLoopBackOff 等照样会 "deployed"）。
	// 集群不可达 → 降级提示（环境限制不算部署失败）；无 Pod 工作负载（纯资源 chart）→ 维持 release 判定。
	if ok && deps.Which("kubectl") != "" {
		for _, release := range releases {
			namespace := orEmpty(pyStrOr(release["namespace"], ""), "default")
			result, err := deps.Run([]string{"kubectl", "get", "pods", "-n", namespace,
				"-o", "json"}, "", 30)
			if err != nil {
				if isGateClosed(err) {
					return false, lines, err
				}
				lines = append(lines, namespace+": kubectl Pod 查询失败（超时/不可用），跳过深度验证")
				continue
			}
			if result.Code != 0 {
				stderr := strings.ToLower(result.Stderr)
				if anyContains(stderr, KubectlConnectErrors) {
					lines = append(lines, namespace+": 集群不可达——以目标集群为准（本地降级）")
					continue
				}
				lines = append(lines, namespace+": Pod 查询失败: "+
					pytext.TruncateRunes(result.Stderr, 150))
				continue
			}
			pods := ParsePodStates(result.Stdout)
			if len(pods) == 0 {
				continue
			}
			bad := []PodState{}
			for _, pod := range pods {
				if !pod.Ready && pod.Phase != "Succeeded" {
					bad = append(bad, pod)
				}
			}
			for _, pod := range bad {
				lines = append(lines, "  Pod "+pod.Pod+"@"+namespace+": 未就绪 ✗（"+
					podReason(pod)+"，重启 "+strconv.Itoa(pod.Restarts)+"）")
			}
			if len(bad) > 0 {
				ok = false
			}
		}
	}
	return ok, lines, nil
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		return true
	}
}

func pyStrOr(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	return pyStr(value)
}
