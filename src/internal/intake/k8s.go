package intake

import (
	"slices"
	"strings"
)

// 本文件是 `intake/k8s_parse.py`（81 行）：k8s/helm 清单的**静态解析**
// （提取工作负载名与命名空间）。
//
// 参考实现的三条"照抄"：
//
//   - **helm 模板花括号跳过**：正文里含 `{{` 的文档**不喂给 YAML 解析**（无法静态求值，
//     渲染值属于 `helm template` 的能力）；
//   - **解析失败静默跳过**（`except yaml.YAMLError: continue`）；
//   - **多文档 + 去重保序**：去重键是 `(name, namespace, kind)`，**保留第一次出现的顺序**。
//
// YAML 装载点从 P2 第十八块起是**真实现**（`internal/pyyaml`，不读机器、不挂闸门），
// 于是这里只剩参考实现那一条"这一份不算数"的既有分支。

// WorkloadKinds 算"工作负载"的 kind（**声明序也是契约**）。
var WorkloadKinds = []string{"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Pod"}

// Workload 是一个工作负载（`{"name","kind","namespace"}`，键序进契约）。
type Workload struct {
	Name      string
	Kind      string
	Namespace string
}

// SplitDocs 复刻 `_split_docs(path)`：多文档 YAML（`\n---\n` 分隔）切成单文档文本。
//
// 模板/解析失败的片段**保留原文**交给 YAML 层容错；空片段（`strip()` 后为空）丢掉。
// 读不到 → 空切片（参考实现 `except OSError: return []`）。
func (d Deps) SplitDocs(path string) []string {
	text, err := d.DetectFS.ReadText(path)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, doc := range strings.Split(text, "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		out = append(out, doc)
	}
	return out
}

// ParseWorkloads 复刻 `parse_workloads(files, default_ns="default")` → `[{name, kind, namespace}]`。
//
// 解析失败的文档按参考实现的既有分支跳过（`except yaml.YAMLError: continue`）。
func (d Deps) ParseWorkloads(files []string, defaultNS string) ([]Workload, error) {
	out := []Workload{}
	for _, file := range files {
		for _, text := range d.SplitDocs(file) {
			if strings.Contains(text, "{{") { // helm 模板：跳过（无法静态求值）
				continue
			}
			data, err := d.YAML(text)
			if err != nil {
				continue
			}
			if _, ok := dictOf(data); !ok {
				continue
			}
			kind := pyOrStr(getField(data, "kind"), "")
			if !slices.Contains(WorkloadKinds, kind) {
				continue
			}
			meta := getField(data, "metadata")
			rawName := getField(meta, "name")
			if !truthyOf(rawName) {
				continue
			}
			out = append(out, Workload{
				Name:      pyStr(rawName),
				Kind:      kind,
				Namespace: pyOrStr(getField(meta, "namespace"), defaultNS),
			})
		}
	}
	seen := map[[3]string]bool{}
	dedup := []Workload{}
	for _, item := range out {
		key := [3]string{item.Name, item.Namespace, item.Kind}
		if seen[key] {
			continue
		}
		seen[key] = true
		dedup = append(dedup, item)
	}
	return dedup, nil
}

// ReadNSOverride 复刻 `read_ns_override(root)`：读 kustomization 文件里的 `namespace:` 覆盖。
//
// 四个候选路径的**顺序是契约**（根 kustomization.yaml → .yml → manifests/ → k8s/）；
// 只认**非空字符串**（数字/空串跳过，继续看下一个候选）；解析失败/读不到也继续。
func (d Deps) ReadNSOverride(root string) (*string, error) {
	for _, candidate := range []string{
		hostJoin(root, "kustomization.yaml"),
		hostJoin(root, "kustomization.yml"),
		hostJoin(hostJoin(root, "manifests"), "kustomization.yaml"),
		hostJoin(hostJoin(root, "k8s"), "kustomization.yaml"),
	} {
		if !d.DetectFS.IsFile(candidate) {
			continue
		}
		text, err := d.DetectFS.ReadText(candidate)
		if err != nil {
			continue
		}
		data, err := d.YAML(text)
		if err != nil {
			continue
		}
		if _, ok := dictOf(data); !ok {
			// **登记在案**：参考实现是 `(data or {}).get("namespace")` —— 顶层不是表
			// （列表/字符串）时会抛 `AttributeError` 并**冒泡**（`except` 只收 YAMLError/OSError）。
			// Go 侧按"没有 namespace"跳过这一个候选（真 kustomization 的顶层永远是表）。
			continue
		}
		namespace, isText := getField(data, "namespace").(string)
		if !isText {
			continue
		}
		if trimmed := strings.TrimSpace(namespace); trimmed != "" {
			return &trimmed, nil
		}
	}
	return nil, nil
}
