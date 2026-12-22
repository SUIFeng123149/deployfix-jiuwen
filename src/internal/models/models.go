// Package models 是核心数据模型（行为等价迁移自 src/deployfix/models.py，pydantic v2）。
//
// **字段名就是合同**：`ProjectProfile`/`HealthTarget`/`EnvFingerprint` 会被写进
// `sessions.payload`（SQLite）与界面卡片，键名一改，老会话与前端读到的就是空值。
// 所以本包按"字段名 + 默认值 + JSON 往返"三条与 Python 逐条对账（见 golden_test.go）。
//
// 与 Python 的两处**有意差异**：
//
//  1. 校验强度：pydantic 要求 `root` **这个键存在**（键在但值空串也合法）；Go 的 `Validate()`
//     要求 `root` **非空**。对"缺 root"这个可观测结果两者一致（都报错），空串是极边缘情形；
//  2. 报错文案：pydantic 的 `int_parsing`/`list_type` 这类**错误码**不进契约（Go 返回自己的
//     JSON 解析错误），只保证"该报错时报错"。
package models

import (
	"encoding/json"
	"errors"
	"fmt"
)

// 枚举常量（M1 用 str 常量，避免枚举带来的序列化摩擦）——顺序也是契约（`StackPriority` 决定主栈）。
var (
	// DeployMethods 是全部部署方式。
	DeployMethods = []string{"compose", "dockerfile", "script", "local", "systemd",
		"helm", "k8s", "unknown"}
	// StackPriority 是栈优先级（主栈取第一个命中的）。
	StackPriority = []string{"node", "python", "go", "java", "rust", "dotnet", "ruby", "php"}
	// LocalKinds 是 local 模式（"构建并启动"型部署）的子类。
	LocalKinds = []string{"maven", "gradle", "node", "python", "go", "rust", "dotnet", "php",
		"make", "unknown"}
)

// HealthTarget 是由部署文件/技术栈推导出的健康检查目标（验证引擎消费）。
type HealthTarget struct {
	ComposeService *string `json:"compose_service"`
	Port           *int    `json:"port"`
	HTTPPath       *string `json:"http_path"`
	UseHealthcheck bool    `json:"use_healthcheck"`
	ServiceUnit    *string `json:"service_unit"`
	K8sApp         *string `json:"k8s_app"`       // 工作负载名（Deployment/StatefulSet）
	K8sNamespace   *string `json:"k8s_namespace"` // 命名空间（缺省 default）
	Origin         string  `json:"origin"`        // 端口来源：ports=宿主映射（必探）| expose=仅容器内（不探）
}

// ProjectProfile 是项目接入结果：根路径 + 技术栈 + 部署方式 + 推导出的健康目标。
type ProjectProfile struct {
	Root          string         `json:"root"`
	GitURL        *string        `json:"git_url"`
	HeadCommit    *string        `json:"head_commit"`
	Stack         string         `json:"stack"`  // 主技术栈
	Stacks        []string       `json:"stacks"` // 全部检测到的栈
	DeployMethod  string         `json:"deploy_method"`
	ComposeFile   *string        `json:"compose_file"`
	Dockerfile    *string        `json:"dockerfile"`
	LocalHint     string         `json:"local_hint"` // local 子类：maven | node | python | go
	LocalSteps    []string       `json:"local_steps"`
	HealthTargets []HealthTarget `json:"health_targets"`
	Warnings      []string       `json:"warnings"`
}

// EnvFingerprint 是宿主机环境指纹（Agent 诊断的 context）。
type EnvFingerprint struct {
	System         *string            `json:"system"`
	Machine        *string            `json:"machine"` // CPU 架构
	Platform       *string            `json:"platform"`
	Kernel         *string            `json:"kernel"`
	DockerVersion  *string            `json:"docker_version"`
	ComposeVersion *string            `json:"compose_version"`
	KubectlVersion *string            `json:"kubectl_version"` // V2.1：kubectl 可用性（nil=未安装）
	HelmVersion    *string            `json:"helm_version"`
	Runtimes       map[string]*string `json:"runtimes"`     // {"node": "v20.11.0"}，nil=未安装
	RuntimeExec    map[string]string  `json:"runtime_exec"` // 解释器真实路径（跨环境判定）
	Tools          map[string]*string `json:"tools"`        // 工具链版本（npm/mvn/...）
	EnvKind        string             `json:"env_kind"`     // 运行环境形态：wsl / container / bare
	DiskFreeGB     *float64           `json:"disk_free_gb"`
	ProxyEnv       string             `json:"proxy_env"`
	PortsInUse     []int              `json:"ports_in_use"`
	FreeMemMB      *int               `json:"free_mem_mb"`
	CPUCount       *int               `json:"cpu_count"`
}

// NewHealthTarget 返回与 Python `HealthTarget()` 同默认值的实例。
func NewHealthTarget() HealthTarget {
	return HealthTarget{Origin: ""}
}

// NewProjectProfile 返回与 Python `ProjectProfile(root=…)` 同默认值的实例。
func NewProjectProfile(root string) ProjectProfile {
	return ProjectProfile{
		Root:          root,
		Stack:         "unknown",
		Stacks:        []string{},
		DeployMethod:  "unknown",
		LocalHint:     "",
		LocalSteps:    []string{},
		HealthTargets: []HealthTarget{},
		Warnings:      []string{},
	}
}

// NewEnvFingerprint 返回与 Python `EnvFingerprint()` 同默认值的实例
// （三个 dict / 一个 list 的 default_factory 在 Go 里就是空容器）。
func NewEnvFingerprint() EnvFingerprint {
	return EnvFingerprint{
		Runtimes:    map[string]*string{},
		RuntimeExec: map[string]string{},
		Tools:       map[string]*string{},
		EnvKind:     "bare",
		ProxyEnv:    "",
		PortsInUse:  []int{},
	}
}

// Validate 校验必填项（对应 pydantic 的必填字段）。
func (p ProjectProfile) Validate() error {
	if p.Root == "" {
		return errors.New("ProjectProfile.root 必填（pydantic 要求该键存在）")
	}
	return nil
}

// Validate 校验必填项（HealthTarget 目前没有必填字段）。
func (h HealthTarget) Validate() error { return nil }

// Validate 校验必填项（EnvFingerprint 目前没有必填字段）。
func (e EnvFingerprint) Validate() error { return nil }

// ParseHealthTarget 解析 JSON（等价 pydantic `model_validate`，未知键忽略）。
func ParseHealthTarget(data []byte) (HealthTarget, error) {
	target := NewHealthTarget()
	if len(data) > 0 {
		if err := json.Unmarshal(data, &target); err != nil {
			return target, fmt.Errorf("HealthTarget 解析失败: %w", err)
		}
	}
	return target, target.Validate()
}

// ParseProjectProfile 解析 JSON。
func ParseProjectProfile(data []byte) (ProjectProfile, error) {
	profile := NewProjectProfile("")
	if len(data) > 0 {
		if err := json.Unmarshal(data, &profile); err != nil {
			return profile, fmt.Errorf("ProjectProfile 解析失败: %w", err)
		}
	}
	return profile, profile.Validate()
}

// ParseEnvFingerprint 解析 JSON。
func ParseEnvFingerprint(data []byte) (EnvFingerprint, error) {
	fingerprint := NewEnvFingerprint()
	if len(data) > 0 {
		if err := json.Unmarshal(data, &fingerprint); err != nil {
			return fingerprint, fmt.Errorf("EnvFingerprint 解析失败: %w", err)
		}
	}
	return fingerprint, fingerprint.Validate()
}
