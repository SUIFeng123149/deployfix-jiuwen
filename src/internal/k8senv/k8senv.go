// Package k8senv 是 **k8s 环境原语**（参考实现 `k8s_env.py`，135 行）：
// kind 集群引导规划 + 镜像加速配置。
//
// # 这一层冻的是什么
//
// `env_plan` 工具在 k8s/helm 形态下给用户的**完整建议命令序列**（kind 二进制安装 /
// 写 kind 配置 / `kind create cluster` / 等待节点 Ready）以及 `kind_config_yaml` 的
// **逐字节文本**（containerd registry mirrors 的缩进与引号写法）—— 用户会把它复制出去
// 执行，所以差一个空格都算契约（`testdata/golden/k8s_env`）。
//
// # 闸门（默认关着）
//
// 生产 `Run` 挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（常量名与 intake / compose / reuse /
// envfingerprint / sandbox / tools / verify **逐字节相同**，装配守卫里有相等断言）。
// 关着时**一个进程都不起**，并把闸门状态**上抛**（`ErrSubprocessGateClosed`）——
// `cluster_plan` 不返回参考实现里"命令跑了但失败"那个形状（`kind_version` 会写成空串
// 让人以为"这台机器上的 kind 有问题"，那是假结论；§10.4 第 55 条）。
//
// 落痕哨兵 `ExternalCalls()` 只在真起进程时 +1，是"闸门被绕开"的唯一观测点。
package k8senv

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// EnvAllowSubprocess 是子进程闸门的环境变量名（**全仓库逐字节相同**）。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// DefaultMirrors 是缺省镜像加速源（`DEFAULT_MIRRORS`）。
var DefaultMirrors = []string{"docker.m.daocloud.io"}

// DefaultKindVersion 是缺省 kind 版本（`DEFAULT_KIND_VERSION`）。
const DefaultKindVersion = "v0.24.0"

// KindNodeTags 是 kind 版本 → 配套节点镜像 tag（`KIND_NODE_TAGS`，官方 kindest/node 映射）。
var KindNodeTags = map[string]string{
	"v0.20.0": "v1.26.0", "v0.21.0": "v1.27.0",
	"v0.22.0": "v1.28.0", "v0.23.0": "v1.30.0",
	"v0.24.0": "v1.31.0", "v0.25.0": "v1.32.0",
	"v0.26.0": "v1.33.0",
}

// kindVersionRE 复刻 `re.search(r"v\d+\.\d+\.\d+", out)`。
//
// **登记在案**：`\d` 只认 ASCII（Python 是 Unicode 语义，同 intake / sandbox / tools 那几批）。
var kindVersionRE = regexp.MustCompile(`v\d+\.\d+\.\d+`)

// NodeTagFor 复刻 `node_tag_for`：未知版本 / 空串 / None 都回退最近映射。
func NodeTagFor(kindVersion string) string {
	if tag, ok := KindNodeTags[kindVersion]; ok && kindVersion != "" {
		return tag
	}
	return KindNodeTags[DefaultKindVersion]
}

// KindConfigYAML 复刻 `kind_config_yaml(mirrors, node_image)`。
//
// **mirrors == nil 表示"没给"**（→ 缺省加速源）；空切片表示"显式不给镜像"（→ 不做镜像重写）。
// 这个区分是契约的一部分：`kind_config_yaml([])` 与 `kind_config_yaml(None)` 的产物不同。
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

// RunFunc 是"跑一条命令、一次性拿合并输出"的原语（`subprocess.run(...)` + stdout/stderr 拼接）。
// **生产实现挂闸门**。
type RunFunc func(argv []string, timeoutSeconds int) (*RunResult, error)

// ErrSubprocessGateClosed 是闸门关着时交回的哨兵（点名环境变量）。
var ErrSubprocessGateClosed = errors.New("命令未执行（闸门未开：" + EnvAllowSubprocess + "=1）")

// Deps 是这一层的注入面。
type Deps struct {
	// Which `shutil.which`（只读 PATH，不危险）。
	Which func(name string) string
	// Run 子进程原语（**生产实现挂闸门**）。
	Run RunFunc
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 条）。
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

// capture 复刻 `_capture(args, timeout)`：`(returncode, (stdout or "") + (stderr or ""))`，
// 异常一律折成 `(-1, "")` —— **但闸门关着时把闸门错误上抛**（那是"没执行"，不是"执行失败"）。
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

// KindVersion 复刻 `_kind_version(kind_path)`。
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

// Plan 是 `cluster_plan` 的返回值（字段名/顺序 = 参考实现那个 dict）。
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

// ToDict 折成**保序对象**（键序 = 参考实现 dict 的插入序，用户可见文本的一部分）。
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

// KindConfigPath 是参考实现里写死的 kind 配置落点（`/tmp/deployfix-kind-config.yaml`）。
const KindConfigPath = "/tmp/deployfix-kind-config.yaml"

// ClusterPlan 复刻 `cluster_plan(config)`：只读环境规划 + 完整建议命令序列。
//
// 返回的 error **只**用于"闸门关着"这一档（其余失败按参考实现折进产物：命令失败 → 空串）。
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
		// 集群存在 ≠ 可用（kubeconfig 失效/过期）—— 自检建议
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
