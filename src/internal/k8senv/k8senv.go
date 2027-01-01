package k8senv

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// DefaultMirrors 是缺省镜像加速源（`DEFAULT_MIRRORS`）。
var DefaultMirrors = []string{"docker.m.daocloud.io"}

// DefaultKindVersion 是缺省 kind 版本（`DEFAULT_KIND_VERSION`）。
const DefaultKindVersion = "v0.24.0"

var KindNodeTags = map[string]string{
	"v0.20.0": "v1.26.0", "v0.21.0": "v1.27.0",
	"v0.22.0": "v1.28.0", "v0.23.0": "v1.30.0",
	"v0.24.0": "v1.31.0", "v0.25.0": "v1.32.0",
	"v0.26.0": "v1.33.0",
}

var kindVersionRE = regexp.MustCompile(`v\d+\.\d+\.\d+`)

func NodeTagFor(kindVersion string) string {
	if tag, ok := KindNodeTags[kindVersion]; ok && kindVersion != "" {
		return tag
	}
	return KindNodeTags[DefaultKindVersion]
}

func KindConfigYAML(mirrors []string, nodeImage string) string {
	if mirrors == nil {
		mirrors = append([]string{}, DefaultMirrors...)
	}
	lines := []string{"kind: Cluster", "apiVersion: kind.x-k8s.io/v1alpha4"}
	if nodeImage != "" {
		lines = append(lines, "nodes:", "  - role: control-plane", "    image: "+nodeImage)
	}
	if len(mirrors) > 0 {
		lines = append(lines, "containerdConfigPatches:", "  - |",
			`    [plugins."io.containerd.grpc.v1.cri".registry.mirrors]`)
		for _, mirror := range mirrors {
			lines = append(lines, `      "https://`+mirror+`"`)
			lines = append(lines, `        = ["https://`+mirror+`"]`)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// RunResult 是一次子进程捕获的结局（`_capture` 只要 "合并后的输出" 与退出码）。
type RunResult struct {
	Code   int
	Output string
}

type RunFunc func(argv []string, timeoutSeconds int) (*RunResult, error)

// ErrSubprocessGateClosed 是闸门关着时交回的哨兵（点名环境变量）。
var ErrSubprocessGateClosed = errors.New("命令未执行（闸门未开：" + EnvAllowSubprocess + "=1）")

// Deps 是这一层的注入面。
type Deps struct {
	// Which `shutil.which`（只读 PATH，不危险）。
	Which   func(name string) string
	Run     RunFunc
	GateEnv func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Which == nil, "Which")
	add(d.Run == nil, "Run")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("k8senv: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Which 会把「装了 kind」判成没装、缺 Run 拿不到 kind 版本与现有集群、" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 3 }

// GateClosed 如实回答"子进程闸门是不是关着"。
func GateClosed(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch strings.ToLower(strings.TrimSpace(getenv(EnvAllowSubprocess))) {
	case "1", "true", "yes", "on":
		return false
	}
	return true
}

func capture(deps Deps, argv []string, timeoutSeconds int) (int, string, error) {
	result, err := deps.Run(argv, timeoutSeconds)
	if err != nil {
		if errors.Is(err, ErrSubprocessGateClosed) {
			return -1, "", err
		}
		return -1, "", nil
	}
	if result == nil {
		return -1, "", nil
	}
	return result.Code, result.Output, nil
}

func KindVersion(deps Deps, kindPath string) (string, error) {
	code, out, err := capture(deps, []string{kindPath, "version"}, 10)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", nil
	}
	found := kindVersionRE.FindString(out)
	return found, nil
}

type Plan struct {
	Kubectl     string
	Kind        string
	KindVersion string
	Helm        string
	Clusters    []string
	Mirrors     []string
	NodeImage   string
	KindConfig  string
	Commands    []string
}

func (p Plan) ToDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("kubectl", p.Kubectl),
		pyjson.F("kind", p.Kind),
		pyjson.F("kind_version", p.KindVersion),
		pyjson.F("helm", p.Helm),
		pyjson.F("clusters", pyjson.AsList(p.Clusters)),
		pyjson.F("mirrors", pyjson.AsList(p.Mirrors)),
		pyjson.F("node_image", p.NodeImage),
		pyjson.F("kind_config", p.KindConfig),
		pyjson.F("commands", pyjson.AsList(p.Commands)),
	)
}

const KindConfigPath = "/tmp/deployfix-kind-config.yaml"

func ClusterPlan(deps Deps, config map[string]any) (Plan, error) {
	mirrorCfg := sectionOf(config, "mirror")
	mirrors := []string{}
	for _, item := range anyList(mirrorCfg["container_registries"]) {
		if text, ok := item.(string); ok && text != "" {
			mirrors = append(mirrors, text)
		}
	}
	if len(mirrors) == 0 {
		mirrors = append([]string{}, DefaultMirrors...)
	}
	binaryPrefix := "https://ghfast.top/"
	if value, ok := mirrorCfg["binary_prefix"]; ok && value != nil {
		binaryPrefix = pyStr(value)
	}

	kubectl := deps.Which("kubectl")
	kind := deps.Which("kind")
	helm := deps.Which("helm")
	kindVersion := ""
	if kind != "" {
		found, err := KindVersion(deps, kind)
		if err != nil {
			return Plan{}, err
		}
		kindVersion = found
	}
	clusters := []string{}
	if kind != "" {
		code, out, err := capture(deps, []string{kind, "get", "clusters"}, 10)
		if err != nil {
			return Plan{}, err
		}
		if code == 0 {
			for _, line := range strings.Split(out, "\n") {
				if text := strings.TrimSpace(line); text != "" {
					clusters = append(clusters, text)
				}
			}
		}
	}

	nodeTag := NodeTagFor(kindVersion)
	nodeImage := "kindest/node:" + nodeTag
	if len(mirrors) > 0 {
		nodeImage = mirrors[0] + "/kindest/node:" + nodeTag
	}
	kindConfig := ""
	if len(clusters) == 0 {
		kindConfig = KindConfigYAML(mirrors, nodeImage)
	}

	commands := []string{}
	if kind == "" {
		commands = append(commands,
			"# 二进制加速源不可用则退回官方源: "+
				"https://kind.sigs.k8s.io/dl/"+DefaultKindVersion+"/kind-linux-amd64")
		commands = append(commands,
			"curl -Lo ~/bin/kind "+binaryPrefix+"https://github.com/kubernetes-sigs/kind/"+
				"releases/download/"+DefaultKindVersion+"/kind-linux-amd64")
		commands = append(commands, "chmod +x ~/bin/kind && sudo mv ~/bin/kind /usr/local/bin/kind")
		commands = append(commands, "kind version --expect "+DefaultKindVersion) // 安装校验
	}
	if len(clusters) == 0 {
		commands = append(commands, "cat > "+KindConfigPath+" <<'EOC'\n"+
			strings.TrimSpace(kindConfig)+"\nEOC")
		commands = append(commands, "kind create cluster --config "+KindConfigPath)
		commands = append(commands, "kubectl cluster-info >/dev/null 2>&1 "+
			"|| kubectl get nodes | head -3")
		commands = append(commands, "kubectl wait --for=condition=Ready node --all --timeout=300s")
	} else {
		commands = append(commands, "kubectl cluster-info 2>&1 | head -3   "+
			"# 连通性自检（失败先修 kubeconfig）")
	}

	return Plan{
		Kubectl: kubectl, Kind: kind, KindVersion: kindVersion, Helm: helm,
		Clusters: clusters, Mirrors: mirrors, NodeImage: nodeImage,
		KindConfig: kindConfig, Commands: commands,
	}, nil
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func sectionOf(config map[string]any, key string) map[string]any {
	if config == nil {
		return map[string]any{}
	}
	value, ok := config[key]
	if !ok || value == nil {
		return map[string]any{}
	}
	if table, ok := value.(map[string]any); ok {
		return table
	}
	if table, ok := value.(*pyjson.Object); ok {
		out := map[string]any{}
		for _, field := range table.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

func anyList(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case float64:
		return pyjson.FormatFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}
