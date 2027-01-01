package verify

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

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
