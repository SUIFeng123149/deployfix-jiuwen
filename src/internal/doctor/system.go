package doctor

import (
	"os"
	"sync/atomic"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/toolchain"
)

// 生产装配 —— 把 `Deps` 的 14 个注入点接上**真实现**（照 `internal/selfcheck` /
// `internal/checker` 那一族：装配集中在一处 + `Require()` 逐项点名 + 两个装配守卫单测）。
//
// **闸门挂在生产原语上**（`docs/dev/go-architecture.md` §10.4 第 108 条）：
// `NewProvider`（构造 provider 网关）与 `OllamaStatus`（`GET /api/tags`）是这一层
// **唯二会出网**的东西，两道都挂 `DEPLOYFIX_DOCTOR_ALLOW_NETWORK`；关着时它们**自己先拒绝**，
// 业务层再把拒绝折成那一行「连通性体检未执行（闸门未开：…）」。
//
// `internal/llm` 的 `DEPLOYFIX_LLM_ALLOW_NETWORK` **仍在里层生效**（第二道防线）：
// 本层放行 ≠ 网关放行 —— 两层各管各的，不联动。
//
// 落痕哨兵 `NetworkCalls()` 关着时恒 0，且在**真出网之前** +1。

var networkCalls atomic.Int64

// NetworkCalls 本层的出网原语真的发了几次请求（体检 ping / Ollama 就绪度）。
func NetworkCalls() int64 { return networkCalls.Load() }

// ResetSentinels 把落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() { networkCalls.Store(0) }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（14 个注入点全部接上真实现）。
//
// 三处**复用**而不是重造：`ProvidersFromConfig` / `IsOllamaProvider` / `NewGateway` 来自
// `internal/llm`（那一层的闸门也留在那里），工具链表来自 `internal/toolchain`
// 的**进程级缓存**（`SystemSpecsState()` —— "表只读一次"本身就是契约），
// 配置来自 `internal/config`。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	llmDeps := llm.System(llm.SystemOptions{GateEnv: getenv})
	specsState := toolchain.SystemSpecsState()
	out := Deps{
		ProvidersFromConfig: func(config map[string]any) ([]llm.ProviderConfig, error) {
			return llmDeps.ProvidersFromConfig(config)
		},
		IsOllamaProvider: llm.IsOllamaProvider,
		OllamaStatus:     gatedOllamaStatus(getenv, llmDeps),
		NewProvider:      gatedNewProvider(getenv, llmDeps),
		Now:              func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
		ModelCacheDir:    modelCacheDir,
		IsDir: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		ListDir: listDirNames,
		// 路径**调用时**解析（导入期常量会漏掉 `DEPLOYFIX_HOME` 的变化，§10.4 第 18 条）。
		LoadConfig: func() (map[string]any, error) {
			return config.LoadConfig(config.ConfigPathOf(nil))
		},
		ListInstalled: func(cfg map[string]any) ([]any, error) {
			return toolchain.ListInstalled(toolchain.System(toolchain.SystemOptions{GateEnv: getenv}), cfg)
		},
		ToolsDir: func(cfg map[string]any) string {
			return toolchain.ToolsDir(toolchain.System(toolchain.SystemOptions{GateEnv: getenv}), cfg)
		},
		SpecByKey: func(key string) *toolchain.Spec {
			spec, err := specsState.Get(key)
			if err != nil {
				return nil
			}
			return spec
		},
		GateEnv: getenv,
	}
	return out.Require()
}

// gatedOllamaStatus 是 Ollama 就绪度原语：**先查闸门 → 再记落痕 → 再真发请求**。
func gatedOllamaStatus(getenv func(string) string, llmDeps llm.Deps) OllamaStatusFunc {
	return func(provider llm.ProviderConfig) (string, error) {
		if GateClosedNetwork(getenv) {
			return "", ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		gateway := llm.NewGateway(llmDeps, []llm.ProviderConfig{provider},
			llm.OllamaStatusTimeout, GatewayRetries)
		return gateway.OllamaModelStatus(provider)
	}
}

// gatedNewProvider 是构造 provider 网关的原语：**先查闸门 → 再记落痕 → 再构造真网关**。
//
// 构造发生在任何请求之前 ⇒ 哨兵在**真出网之前** +1。
func gatedNewProvider(getenv func(string) string, llmDeps llm.Deps) NewProviderFunc {
	return func(provider llm.ProviderConfig, timeoutSeconds float64,
		retriesPerProvider int) (Provider, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		return doctorGateway{gateway: llm.NewGateway(llmDeps, []llm.ProviderConfig{provider},
			timeoutSeconds, retriesPerProvider)}, nil
	}
}

// doctorGateway 把 `internal/llm` 的网关收窄成本层用到的那一半（`chat`）。
type doctorGateway struct {
	gateway *llm.Gateway
}

// Chat 复刻 `gateway.chat(messages, temperature=0)`，返回 `reply.content or ""`
// （Python 的 `None` 与空串在这一层被抹平 —— 参考实现写的就是 `reply.content or ”`）。
func (g doctorGateway) Chat(messages []any, temperature int) (string, error) {
	result, err := g.gateway.Chat(messages, llm.ChatOptions{Temperature: float64(temperature)})
	if err != nil {
		return "", err
	}
	return result.ContentOrEmpty(), nil
}

// listDirNames 复刻 `Path.iterdir()` 的**名字**那一半（只读面，不挂闸门）。
func listDirNames(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

// modelCacheDir 复刻 `rag/store.py::model_cache_dir()`：模型缓存放**持久目录**
// （fastembed 默认 `/tmp`，`wsl --shutdown` 即清空）—— 两级回落：
//
//	DEPLOYFIX_EMBED_CACHE  非空就用它
//	否则                   `Path.home() / "deployfix-data" / "models"`
//
// 一处**登记在案的差异**：`Path.home()` 在拿不到 home 时抛异常，Go 侧 `os.UserHomeDir()`
// 交回 error ⇒ 这里回空串（下游把它当成"缓存目录是空的"，结论仍是"模型未下载"，
// 不会假装"已缓存"）。真机上 home 永远拿得到。
func modelCacheDir() string {
	if value := os.Getenv(EmbedCacheEnv); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return hostpath.Concat(hostpath.Concat(home, EmbedCacheHome), EmbedCacheLeaf)
}
