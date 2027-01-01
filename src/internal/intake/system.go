package intake

import (
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/config"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/shellenv"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Registry   *Registry
	FS         FS
	ExpandUser ExpandUser
	Secrets    Secrets
	// Config 引擎配置（`[scaffold].workspace` / `[secrets].dir` 都从这里取）。
	Config          map[string]any
	GateEnv         func(string) string
	Gateway         Gateway
	YAML            YAMLLoader
	ComposeCmd      ComposeCmd
	Reuse           Reuse
	Runner          Runner
	CloneRepo       CloneRepo
	AppDir          AppDir
	ClassifyGateway ClassifyGateway
	PortProbe       PortProbe
}

var systemRegistry = func() *Registry {
	registry, err := LoadTemplates(EmbeddedTemplateFS(), TemplateDirName)
	if err != nil {
		panic("intake: 内置模板表加载失败（embed 副本坏了）：" + err.Error())
	}
	if err := registry.Validate(); err != nil {
		panic("intake: 内置模板表自检失败（别名冲突/过短/子串包含）：" + err.Error())
	}
	return registry
}()

func SystemRegistry() *Registry { return systemRegistry }

func System(opts SystemOptions) Deps {
	registry := opts.Registry
	if registry == nil {
		registry = systemRegistry
	}
	filesystem := opts.FS
	if filesystem == nil {
		filesystem = systemFS{}
	}
	expand := opts.ExpandUser
	if expand == nil {
		expand = config.ExpandUser
	}
	store := opts.Secrets
	if store == nil {
		store = secretStore{store: secrets.Store{
			Env:    secrets.System(),
			Config: opts.Config,
			AppDir: config.AppDirOf(nil),
		}}
	}
	compose := opts.ComposeCmd
	if compose == nil {
		compose = systemCompose(gateEnvOf(opts.GateEnv))
	}
	gateway := opts.Gateway
	if gateway == nil {
		gateway = llmGateway{deps: llm.System(llm.SystemOptions{GateEnv: opts.GateEnv})}
	}
	loader := opts.YAML
	if loader == nil {
		loader = pyyaml.SafeLoad
	}
	runner := opts.Runner
	if runner == nil {
		runner = systemRunner(gateEnvOf(opts.GateEnv))
	}
	clone := opts.CloneRepo
	if clone == nil {
		clone = systemClone(gateEnvOf(opts.GateEnv), opts.Config)
	}
	appDir := opts.AppDir
	if appDir == nil {
		appDir = func() string { return config.AppDirOf(nil) }
	}
	reuser := opts.Reuse
	if reuser == nil {
		reuser = reuseAdapter{deps: reuse.System(reuse.SystemOptions{
			GateEnv: opts.GateEnv,
		})}
	}
	classifyBuilder := opts.ClassifyGateway
	if classifyBuilder == nil {
		classifyBuilder = systemClassifyGateway(gateEnvOf(opts.GateEnv))
	}
	probe := opts.PortProbe
	if probe == nil {
		probe = systemPortProbe
	}
	return Deps{
		FS:              filesystem,
		DetectFS:        systemDetectFS{},
		Which:           shellenv.LookPath,
		ExpandUser:      expand,
		Secrets:         store,
		ComposeCmd:      compose,
		Gateway:         gateway,
		YAML:            loader,
		Templates:       registry,
		GateEnv:         envOrOS(opts.GateEnv),
		Runner:          runner,
		HelmRender:      true,
		IISNotes:        true,
		CloneRepo:       clone,
		AppDir:          appDir,
		Reuse:           reuser,
		ClassifyGateway: classifyBuilder,
		PortProbe:       probe,
	}.Require()
}

func gateEnvOf(getenv func(string) string) func(string) string { return envOrOS(getenv) }

// secretStore 是 `Secrets` 的生产实现（`deployfix.secrets_store` 已迁的那半）。
type secretStore struct{ store secrets.Store }

// Load = `secrets_store.load(slug, config=…)`。
func (s secretStore) Load(slug string) map[string]string { return s.store.Load(slug) }

// Save = `secrets_store.save(slug, values, config=…, merge=True)`（返回落点路径）。
func (s secretStore) Save(slug string, values map[string]string) (string, error) {
	return s.store.Save(slug, values, true)
}

// systemFS 是"读/写这台机器"的真实现。
type systemFS struct{}

// Exists = `Path(p).exists()`（目录也算存在）。
func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsDir = `Path(p).is_dir()`。
func (systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (systemFS) ListDir(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, filepath.Join(path, entry.Name()))
	}
	return out, nil
}

// MkdirAll = `Path(p).mkdir(parents=True, exist_ok=True)`。
func (systemFS) MkdirAll(path string) error { return os.MkdirAll(path, 0o755) }

func (systemFS) WriteText(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func (systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (systemFS) RemoveAll(path string) error { return os.RemoveAll(path) }

type systemDetectFS struct{}

// Exists = `Path(p).exists()`（目录也算存在）。
func (systemDetectFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsFile = `Path(p).is_file()`。
func (systemDetectFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// IsDir = `Path(p).is_dir()`。
func (systemDetectFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (systemDetectFS) ListDir(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, filepath.Join(path, entry.Name()))
	}
	return out
}

// Glob = `Path(p).glob(pattern)`（只一层；`*` 匹配隐藏文件）。
func (systemDetectFS) Glob(base string, pattern string) []string {
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		if matched, err := filepath.Match(pattern, entry.Name()); err == nil && matched {
			out = append(out, filepath.Join(base, entry.Name()))
		}
	}
	return out
}

func (systemDetectFS) RGlob(base string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == base {
			return nil
		}
		if matched, err := filepath.Match(pattern, entry.Name()); err == nil && matched {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// ReadText = `Path(p).read_text(encoding="utf-8", errors="ignore")`。
func (systemDetectFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

// OpenText = `Path(p).open("r", encoding="utf-8")` 之后把正文读出来（健康目标那条路）。
func (systemDetectFS) OpenText(path string) (string, error) {
	return systemDetectFS{}.ReadText(path)
}

func (systemDetectFS) Resolve(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

func systemRunner(getenv func(string) string) Runner {
	return func(argv []string, timeout time.Duration) (netproxy.RunResult, error) {
		if !gateenv.On(getenv, EnvAllowSubprocess) {
			return netproxy.RunResult{}, ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		result, err := proc.RunText(argv, proc.Options{Timeout: timeout})
		if err != nil {
			return netproxy.RunResult{}, err
		}
		return netproxy.RunResult{Code: result.ReturnCode, Stdout: result.Stdout,
			Stderr: result.Stderr}, nil
	}
}

func systemClone(getenv func(string) string, cfg map[string]any) CloneRepo {
	credential := gitCredentialFrom(cfg, getenv, secrets.SystemKeychain(), secrets.CurrentPlatform())
	return func(url, dest string, say func(string)) netproxy.CloneResult {
		if !gateenv.On(getenv, EnvAllowClone) {
			return netproxy.CloneResult{OK: false, Err: ErrCloneGateClosed.Error()}
		}
		externalCalls.Add(1)
		return netproxy.System().Clone(url, dest, netproxy.CloneOptions{Say: say,
			ExplainAuthFailures: true,
			Credential:          credential})
	}
}

type llmGateway struct {
	deps      llm.Deps
	providers []llm.ProviderConfig
	timeout   float64
	retries   int
}

// Chat = `LLMGateway(retries_per_provider=1, timeout=…).chat(messages, temperature=…)`
// 之后取 `result.content or ""`。
func (g llmGateway) Chat(messages []ChatMessage, temperature float64) (string, error) {
	providers := g.providers
	if providers == nil {
		loaded, err := g.deps.ProvidersFromConfig(nil)
		if err != nil {
			return "", err
		}
		providers = loaded
	}
	timeout := g.timeout
	if timeout == 0 {
		timeout = llmFallbackTimeout
	}
	retries := g.retries
	if retries == 0 {
		retries = 1
	}
	gateway := llm.NewGateway(g.deps, providers, timeout, retries)
	items := make([]any, 0, len(messages))
	for _, message := range messages {
		items = append(items, pyjson.NewObjectFrom(
			pyjson.F("role", message.Role), pyjson.F("content", message.Content)))
	}
	result, err := gateway.Chat(items, llm.ChatOptions{Temperature: temperature})
	if err != nil {
		return "", err
	}
	return result.ContentOrEmpty(), nil
}

const llmFallbackTimeout = 60.0

const intentGatewayTimeout = 240.0

func systemClassifyGateway(getenv func(string) string) ClassifyGateway {
	deps := llm.System(llm.SystemOptions{GateEnv: getenv})
	return func(config map[string]any) (Gateway, error) {
		providers, err := deps.ProvidersFromConfig(config)
		if err != nil {
			return nil, err
		}
		if len(providers) == 0 && config != nil {
			providers, err = deps.ProvidersFromConfig(nil)
			if err != nil {
				return nil, err
			}
		}
		timeout := intentGatewayTimeout
		if value, ok := llmTimeoutFromConfig(config); ok {
			timeout = value
		}
		return llmGateway{deps: deps, providers: providers, timeout: timeout, retries: 1}, nil
	}
}

func llmTimeoutFromConfig(config map[string]any) (float64, bool) {
	section, ok := config["llm"].(map[string]any)
	if !ok {
		return 0, false
	}
	value, present := section["timeout_s"]
	if !present {
		return 0, false
	}
	switch value.(type) {
	case bool, int, int64, float64, float32, json.Number, string:
	default:
		return 0, false
	}
	number := floatOf(value)
	if number == 0 {
		return 0, false
	}
	return number, true
}

func systemPortProbe(port int) bool {
	listener, err := net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(port))
	if err != nil {
		return true
	}
	_ = listener.Close()
	return false
}

func systemCompose(getenv func(string) string) ComposeCmd {
	deps := compose.System(compose.SystemOptions{GateEnv: getenv})
	return func() ([]string, error) { return deps.ResolveCompose(nil), nil }
}

// reuseAdapter 把 `internal/reuse` 接到本层的 `Reuse` 注入点上。
type reuseAdapter struct{ deps reuse.Deps }

// RemoteOf = `reuse.remote_of(root)`。
func (a reuseAdapter) RemoteOf(root string) string { return a.deps.RemoteOf(root) }

// SameOrigin = `reuse.same_origin(root, url)`。
func (a reuseAdapter) SameOrigin(root string, url *string) bool {
	return a.deps.SameOrigin(root, url)
}
