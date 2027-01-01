package intake

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/shellenv"
)

// META_NAME 生成工程随附的元数据文件名（`preflight/selfcheck` 与验证引擎都读它）。
const META_NAME = ".deployfix-scaffold.json"

// DefaultWorkspace 默认工程目录（`[scaffold].workspace` 未配时用它，`~` 由注入点展开）。
const DefaultWorkspace = "~/deployfix-workspace"

// DefaultSecretSaveHint 密值参数的默认提醒（用户可见文案，逐字进契约）。
const DefaultSecretSaveHint = "这份值请自行妥善保存：只写到本机敏感目录，不写进项目、日志与会话记录"

const DefaultCompose = "docker compose"

// ── 安全闸门 ────────────────────────────────────────────────────────────────

// EnvAllowLLM 闸门：真调用大模型生成 compose（`generate_with_llm`）。
const EnvAllowLLM = "DEPLOYFIX_INTAKE_ALLOW_LLM"

var ErrLLMGateClosed = errors.New(
	"LLM 兜底生成未进行（闸门未开：" + EnvAllowLLM + "=1 —— 真调用大模型会出网，" +
		"见 docs/dev/go-architecture.md §10.4 第 55 条）")

// ErrTemplateNotFound 模板 key 不存在（`/api/templates/{key}/preview` 的 404 用它）。
type ErrTemplateNotFound struct{ Key string }

func (e *ErrTemplateNotFound) Error() string { return "模板不存在：" + e.Key }

type TemplateError struct{ Message string }

func (e *TemplateError) Error() string { return e.Message }

var externalCalls atomic.Int64

// ExternalCalls 返回生产原语被调用的累计次数（落痕哨兵）。
func ExternalCalls() int64 { return externalCalls.Load() }

func ResetExternalCalls() { externalCalls.Store(0) }

// ── 注入点 ──────────────────────────────────────────────────────────────────

type FS interface {
	Exists(path string) bool
	IsDir(path string) bool
	ListDir(path string) ([]string, error)
	MkdirAll(path string) error
	WriteText(path, content string) error
	ReadText(path string) (string, error)
	RemoveAll(path string) error
}

type ExpandUser func(path string) string

type Secrets interface {
	Load(slug string) map[string]string
	Save(slug string, values map[string]string) (string, error)
}

type ComposeCmd func() ([]string, error)

// ChatMessage 是一轮对话消息（`{"role": …, "content": …}`）。
type ChatMessage struct {
	// Role 角色（`user` / `system` / …）。
	Role string
	// Content 正文（`generate_with_llm` 把 600 字之后的输入截掉）。
	Content string
}

// Gateway 是 LLM 网关的注入点（`LLMGateway.chat(messages, temperature=0)`）。
type Gateway interface {
	Chat(messages []ChatMessage, temperature float64) (string, error)
}

type ClassifyGateway func(config map[string]any) (Gateway, error)

type PortProbe func(port int) bool

// YAMLLoader 是 `yaml.safe_load` 的注入点（把 compose 文本解析成 dict）。
type YAMLLoader func(text string) (any, error)

type Reuse interface {
	RemoteOf(root string) string
	SameOrigin(root string, url *string) bool
}

type Deps struct {
	// FS 工程落盘 + `read_meta` 的文件系统面。
	FS       FS
	DetectFS DetectFS
	// Which `shutil.which`（`shellenv.script_argv` 挑 shell/解释器时问它）。
	Which shellenv.Which
	// ExpandUser `~` 展开（`default_workspace` / `out_dir`）。
	ExpandUser ExpandUser
	// Secrets 敏感数据仓（只存密值；工程里只留 `${ENV}`）。
	Secrets         Secrets
	ComposeCmd      ComposeCmd
	Gateway         Gateway
	YAML            YAMLLoader
	Templates       *Registry
	GateEnv         func(string) string
	ClassifyGateway ClassifyGateway
	PortProbe       PortProbe
	Runner          Runner
	HelmRender      bool
	IISNotes        bool
	CloneRepo       CloneRepo
	AppDir          AppDir
	// Reuse `intake/reuse.py` 那一层（`prepare_project(dest_dir=…)` 判"是不是同一个仓库"）。
	Reuse Reuse
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.DetectFS == nil, "DetectFS")
	add(d.Which == nil, "Which")
	add(d.ExpandUser == nil, "ExpandUser")
	add(d.Secrets == nil, "Secrets")
	add(d.ComposeCmd == nil, "ComposeCmd")
	add(d.Gateway == nil, "Gateway")
	add(d.YAML == nil, "YAML")
	add(d.Templates == nil, "Templates")
	add(d.GateEnv == nil, "GateEnv")
	add(d.Runner == nil, "Runner")
	add(d.CloneRepo == nil, "CloneRepo")
	add(d.AppDir == nil, "AppDir")
	add(d.Reuse == nil, "Reuse")
	add(d.ClassifyGateway == nil, "ClassifyGateway")
	add(d.PortProbe == nil, "PortProbe")
	if len(missing) > 0 {
		panic("intake: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（这一层没有安全兜底：缺 FS 静默不落盘、缺 DetectFS 形态一律 unknown、" +
			"缺 Which 会把 .ps1/.sh 判成「本机没有」、缺 Secrets 会把密码写进工程目录、" +
			"缺 Templates 整张注册表为空 = 一切结论都塌、缺 GateEnv 闸门判定失效；" +
			"缺 Runner 画像里的 head_commit 永远是空的、缺 CloneRepo 克隆一个字节都拉不到、" +
			"缺 AppDir 克隆会落到当前工作目录、缺 Reuse 同源克隆会被当成「别的仓库」拦下来、" +
			"缺 ClassifyGateway 自然语言入口只能走关键词兜底（模型判定永远不可用）、" +
			"缺 PortProbe 确认卡永远报「端口没被占用」（真被占用时部署才炸）；" +
			"全是假结论）")
	}
	return d
}

func GateClosedLLM(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowLLM)
}

func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}
