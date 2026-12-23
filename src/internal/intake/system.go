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

// 生产装配 —— 把 `Deps` 的 8 个注入点接上**真实现**。
//
// **为什么单独一层**（§10.4 第 33/43 条）：金标与单测里的注入点**永远是注入的**，于是
// "生产装配漏一处"在它们眼里完全看不见 —— 兜底桩会给出"看着像成功"的假结论
// （缺 FS → 静默不落盘、缺 Secrets → 把密码写进工程目录、缺 Templates → 整张注册表为空），
// 一路到真机才发现。所以：① 装配集中在这一个函数里；② 另有守卫单测
// `TestProductionDepsHasEveryInjectionPoint` 逐项点名；③ `Require()` 缺哪个 panic 哪个。
//
// # 一条安全闸门（用户明令，违反 = 这一轮白干）
//
// 本层**唯一**会碰外部世界的那条路（LLM 兜底）挂显式闸门，默认关着：
//
//	DEPLOYFIX_INTAKE_ALLOW_LLM=1   真调用大模型生成 compose
//
// 闸门关着时 `GenerateWithLLM` 进门第一步就返回 `ErrLLMGateClosed`（点名闸门）——
// 一个"碰外部世界"的原语都不会被调到（落痕哨兵 `ExternalCalls()` 恒为 0）。
//
// 只**读**机器（模板目录 / 文件系统 / `~` 展开）与只**写**用户显式指定的工程目录
// **不挂闸门**：参考实现本来也这么做（`generate_project` 从来不是危险动作）。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Registry 模板注册表（nil → **进程级那一份** `SystemRegistry()`：embed 副本 + 自检）。
	//
	// 显式可注入的理由与参考实现那个模块级 `TEMPLATES` 一样：验收程序要拿它读"真表"。
	Registry *Registry
	// FS 文件系统（nil → 真文件系统）。
	FS FS
	// ExpandUser `~` 展开（nil → `config.ExpandUser`）。
	ExpandUser ExpandUser
	// Secrets 敏感数据仓（nil → `secrets.Store`，绑 `Config` 与 `config.AppDirOf(nil)`）。
	Secrets Secrets
	// Config 引擎配置（`[scaffold].workspace` / `[secrets].dir` 都从这里取）。
	Config map[string]any
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Gateway / YAML / ComposeCmd / Reuse 覆盖。
	//
	//   - `Gateway` nil → 真 `internal/llm` 网关（**它自己也有一道出网闸门**：
	//     `DEPLOYFIX_LLM_ALLOW_NETWORK`，见 `internal/llm` 的包注释）；
	//   - `YAML` nil → 真 `internal/pyyaml`（PyYAML `safe_load` 语义；**不读机器**）；
	//   - `ComposeCmd` nil → 真 `internal/compose`（**会起探测子进程**，
	//     闸门 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 挂在那层的生产原语上）；
	//   - `Reuse` nil → 真 `internal/reuse`（git 事实；同一个子进程闸门）。
	Gateway    Gateway
	YAML       YAMLLoader
	ComposeCmd ComposeCmd
	Reuse      Reuse
	// Runner / CloneRepo / AppDir（P2 第十七块：`discover` 本机面）覆盖。
	//
	//   - `Runner` nil → 真 `internal/proc`（`git rev-parse HEAD`）；
	//     **它自己挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门**（默认关着 → 不起任何进程）；
	//   - `CloneRepo` nil → 真 `internal/netproxy`（**出网**）；
	//     **它自己挂 `DEPLOYFIX_INTAKE_ALLOW_CLONE` 闸门**（默认关着 → 一个字节都不拉）。
	//     （`PrepareProject` 那道是"进门第一步"，这一道是"原语自己也不许被绕过"）
	//   - `AppDir` nil → `config.AppDirOf(nil)`（**调用时**解析 `DEPLOYFIX_HOME`，§10.4 第 18 条）。
	Runner    Runner
	CloneRepo CloneRepo
	AppDir    AppDir
	// ClassifyGateway / PortProbe（P3 第十块：三个补盲模块）覆盖。
	//
	//   - `ClassifyGateway` nil → 真 `internal/llm` 按**当次 config** 建网关
	//     （`gateway_for_config(config, retries_per_provider=1)`；出网闸门在那一层）；
	//   - `PortProbe` nil → 真 `net.Listen("tcp4", "0.0.0.0:port")` 一下再关掉
	//     （**纯本机 bind，不出网**；金标/验收一律喂假件）。
	ClassifyGateway ClassifyGateway
	PortProbe       PortProbe
}

// SystemRegistry 是**进程级**的那一份模板注册表（参考实现的模块级 `TEMPLATES`）：
// 从 `go:embed` 的 16 个副本读（**只读一次**）并跑一遍 `validate_templates` 自检。
//
// 自检失败就 panic：参考实现在**导入期**就会因此炸掉（"宁可启动报错，也不要在用户机器上
// 静默选错组件"）—— 静默降级成空表是这一层最危险的"看似成功"。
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

// SystemRegistry 返回进程级模板注册表（**只读**；参考实现里它也是模块级常量）。
func SystemRegistry() *Registry { return systemRegistry }

// System 是**生产用**的 `Deps`（对应上面列的那些注入点）。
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
		// 真实现：`internal/llm`（P2 第十五块接上）。**闸门环境一路透传**，
		// 于是单测/验收里"两道闸门都关着"是同一个判据。
		gateway = llmGateway{deps: llm.System(llm.SystemOptions{GateEnv: opts.GateEnv})}
	}
	loader := opts.YAML
	if loader == nil {
		// 真实现：`internal/pyyaml`（P2 第十八块接上）。它**不读机器**（纯文本 → 值），
		// 所以既不挂闸门、也不进落痕哨兵（docs §10.4 第 87/105 条）。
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
		// 真实现：`internal/reuse`（P2 第十八块接上）。它的生产 `Runner` **自己挂**
		// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（同一个环境变量、同一道闸门）。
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

// gateEnvOf 生产装配里"读闸门环境"的那一份（`nil` → `os.Getenv`）——
// 闸门原语在**装配时**就把 getenv 绑好（单测/验收传"全空"= 只跑关着的那条路）。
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

// ListDir = `Path(p).iterdir()`（返回**完整路径**；顺序是文件系统顺序，调用方只问"空不空"）。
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

// WriteText = `Path(p).write_text(content, encoding="utf-8", newline="\n")`（**LF 强制**）。
//
// Go 的 `os.WriteFile` 不翻译换行，所以这里天然就是 LF —— 与参考实现的 `newline="\n"`
// 同义（Windows 上也不会变成 CRLF；CRLF 脚本挂进 Linux 容器会报 no such file or directory）。
func (systemFS) WriteText(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

// ReadText = `Path(p).read_text(encoding="utf-8")`。
//
// **登记在案**：参考实现的 `errors` 参数没给（严格 UTF-8），Go 的 `os.ReadFile` 也不解码
// —— 非法字节不会被替成 U+FFFD，但 `read_meta` 那条路随后会在 JSON 解析上失败并返回空对象，
// 用户看到的都是"读不到 → 现探"（同一条既有分支）。
func (systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// RemoveAll = `shutil.rmtree(path, ignore_errors=True)`（克隆失败后清半成品）。
//
// `ignore_errors=True` 的语义就是"**绝不抛**" → 调用方也不该看返回值（`PrepareProject` 里
// 是 `_ = d.FS.RemoveAll(dest)` 之后原样上抛克隆那个错误）。
func (systemFS) RemoveAll(path string) error { return os.RemoveAll(path) }

// systemDetectFS 是**形态识别面**的真实现（只读；对应 `Deps.DetectFS`）。
//
// 与 `systemFS` 分开的理由见 `DetectFS` 的注释：那一层不该有写盘方法。
// 三处"照参考实现"的细节：
//
//   - `ReadText` / `OpenText` 按 `errors="ignore"` **丢掉**非法 UTF-8 字节
//     （`strings.ToValidUTF8(s, "")`，不是替成 U+FFFD）；
//   - `Glob` **只一层**、`*` **匹配隐藏文件**（pathlib 的语义；与 `glob.glob` 不同，
//     `find_k8s_manifests` 里那句 `f.name.startswith(".")` 因此是活代码）；
//   - `ListDir` / `RGlob` 的顺序是**枚举顺序**：参考实现自己 `sorted()` 的地方由调用方
//     （`sortedStrings`）排 —— 所以这里按 `os.ReadDir` 的字典序给也不会改变结论。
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

// ListDir = `Path(p).iterdir()`（返回**完整路径**；读不了 → 空表，调用方本来就用 `is_dir` 挡着）。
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

// RGlob = `Path(p).rglob(pattern)`（递归；基目录不存在 → 空表）。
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

// Resolve = `Path(p).resolve()`（真实现：`filepath.EvalSymlinks` + `Abs`，失败退 `Abs`）。
//
// 参考实现在 Linux 上是 `os.path.realpath`（解析全部符号链接）、Windows 上还会把 `C:/x`
// 归一成 `C:\x` —— Go 的 `EvalSymlinks` 给同一件事；路径不存在时它报错 → 退回落
// `filepath.Abs`（与 pathlib "能解析多少解析多少"同义）。
func (systemDetectFS) Resolve(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

// ── 两道闸门下的生产原语（P2 第十七块）────────────────────────────────────────
//
// 与 `systemRunner` / `systemClone` 同一套写法：**先查闸门**（关着就回点名闸门的
// error、**一个原语都不碰**），过了闸门才 `externalCalls.Add(1)` —— 于是"闸门被绕开"
// 在单测里就是"哨兵涨了"（docs §10.4 第 55 / 72 / 105 条）。

// systemRunner 是 `Runner` 的生产实现（`git -C <root> rev-parse HEAD`）。
//
// 真实现走 `internal/proc.RunText`（那一层复刻了 Python `subprocess.run` 的解码兜底：
// utf-8 → GBK → Big5 → 逐字节替换，与参考实现的 `errors="replace"` 同义），
// `Check=false` 与参考实现的 `check=False` 同一个分工（非零退出不算错，调用方自己看 rc）。
func systemRunner(getenv func(string) string) Runner {
	return func(argv []string, timeout time.Duration) (netproxy.RunResult, error) {
		if !gateenv.On(getenv, EnvAllowSubprocess) {
			return netproxy.RunResult{}, ErrSubprocessGateClosed
		}
		externalCalls.Add(1) // 落痕哨兵：**真起子进程**才算一次外部原语
		result, err := proc.RunText(argv, proc.Options{Timeout: timeout})
		if err != nil {
			return netproxy.RunResult{}, err
		}
		return netproxy.RunResult{Code: result.ReturnCode, Stdout: result.Stdout,
			Stderr: result.Stderr}, nil
	}
}

// systemClone 是 `CloneRepo` 的生产实现（`netproxy.clone(url, dest, say=…)`）。
//
// `internal/netproxy` 那一层自己会：直连 → 失败且像网络问题 → 找本机代理重试
// （每个候选再试一次 http/socks 换协议）—— 与本层无关的部分照旧。
func systemClone(getenv func(string) string, cfg map[string]any) CloneRepo {
	// 凭据只从**引用**里取（v0.56.147，P4 第二步）：配置里写 `ref = "keychain:…"` 或
	// `env = "GITHUB_TOKEN"`，真值现取现用，`netproxy` 那一层只负责把它塞进子进程 env。
	credential := gitCredentialFrom(cfg, getenv, secrets.SystemKeychain(), secrets.CurrentPlatform())
	return func(url, dest string, say func(string)) netproxy.CloneResult {
		if !gateenv.On(getenv, EnvAllowClone) {
			// **不返回**"试过了都失败"那个形状（`attempts` 是空的，proxy 为空）：
			// 调用方（`PrepareProject`）在**进门第一步**就挡住了，走不到这里；
			// 这一道是"原语自己也不许被绕过"的兜底。
			return netproxy.CloneResult{OK: false, Err: ErrCloneGateClosed.Error()}
		}
		externalCalls.Add(1) // 落痕哨兵：**真去出网**才算一次外部原语
		return netproxy.System().Clone(url, dest, netproxy.CloneOptions{Say: say,
			// v0.56.144：生产恒补「私有仓库怎么配凭据」那一段（金标假件不设 ⇒ 老形状不变）。
			ExplainAuthFailures: true,
			// nil = 没配凭据（老行为，金标形状不变）。
			Credential: credential})
	}
}

// ── 真 LLM 网关 + 两处"响亮登记未迁移"的生产原语 ──────────────────────────────
//
// 参考实现在 `generate_with_llm` 里写的是 `LLMGateway(retries_per_provider=1, timeout=60.0)`
// —— 超时/重试是**写死**的，provider 链在**构造时**读一次配置（每次调用都是新实例，
// 所以 sticky 顺位与直连记忆不会跨调用残留）。`internal/llm` 那一层**自己还有一道出网闸门**
// （`DEPLOYFIX_LLM_ALLOW_NETWORK`），关着时它回 `llm.ErrNetworkGateClosed`。

// llmGateway 把 `internal/llm` 接到本层的 `Gateway` 注入点上。
//
// 三个字段都是**可选覆盖**（零值 = 参考实现里 `generate_with_llm` 那份写死的形状）：
// 意图判定那一档按**当次 config** 传 providers / timeout（见 `systemClassifyGateway`）。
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

// llmFallbackTimeout 是参考实现里兜底网关写死的超时（60.0 秒）。
const llmFallbackTimeout = 60.0

// intentGatewayTimeout 是 `LLMGateway.__init__` 的默认超时（240.0 秒）——
// `gateway_for_config` 在配置里没写 `[llm].timeout_s` 时用的就是它。
const intentGatewayTimeout = 240.0

// systemClassifyGateway 是 `ClassifyGateway` 的生产实现。
//
// 逐档照抄 `gateway_for_config(cfg, retries_per_provider=1)`：
//
//   - providers 来自 `cfg["llm"]["providers"]`；
//   - **传进来的配置里没有 provider 链时回到默认配置文件**（`cfg is not None` 那道判断）——
//     否则"配置对象不全 → 入口静默降级成关键词规则"这种退化很难查；
//   - 超时取 `cfg["llm"]["timeout_s"]`（缺省/非法 → `LLMGateway` 的 240s）。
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

// llmTimeoutFromConfig 复刻 `float(llm.get("timeout_s") or 0) or None` 的非 None 那一半：
// 取得到且非 0 → (值, true)；取不到 / 非法 / 为 0 → (0, false)（调用方用默认超时）。
//
// 类型白名单就是 Python `float()` 认的那几档（bool 在 Python 里也是数字 —— `float(True)`
// 是 1.0；这里同样认，因为参考实现的 `float(x or 0)` 也会走到那一档）。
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

// systemPortProbe 是 `PortProbe` 的生产实现（`probe_port_in_use`）。
//
// 参考实现是 `socket.socket(AF_INET, SOCK_STREAM).bind(("", port))`：bind 失败 = 被占用。
// Go 侧等价物是 `net.Listen("tcp4", "0.0.0.0:port")` 一下再关掉 —— **纯本机 bind**，
// 不出网、不连任何远端。（一处登记差异：Go 的 `net.Listen` 带 `SO_REUSEADDR`，
// 所以"TIME_WAIT 残留"这种边缘情形比参考实现宽松一点；活动监听者照样 bind 失败。）
func systemPortProbe(port int) bool {
	listener, err := net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(port))
	if err != nil {
		return true
	}
	_ = listener.Close()
	return false
}

// ── compose 探测 + 复用判定的生产适配器（P2 第十八块）──────────────────────────
//
// 两处都**不再有"静默返回成功值的桩"**：`ComposeCmd` 走 `internal/compose` 的真探测
// （闸门在那层的生产原语上，关着时"没探到" → 调用方照参考实现回落 `docker compose`，
// 与参考实现在干净机器上同结果）；`Reuse` 走 `internal/reuse` 的真 git 事实。

// systemCompose 是 `ComposeCmd` 的生产实现。
//
// `resolve_compose` 走的是**默认原语**那条路，参考实现的 `_run` 保证它不报错
// （探测不到就回落 `docker compose`）—— 所以这里没有 error 分支要造。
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
