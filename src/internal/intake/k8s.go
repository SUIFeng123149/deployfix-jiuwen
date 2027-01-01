package intake

import (
	"slices"
	"strings"
)

var WorkloadKinds = []string{"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Pod"}

// Workload 是一个工作负载（`{"name","kind","namespace"}`，键序进契约）。
type Workload struct {
	Name      string
	Kind      string
	Namespace string
}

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
