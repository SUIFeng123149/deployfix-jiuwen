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

var networkCalls atomic.Int64

// NetworkCalls 本层的出网原语真的发了几次请求（体检 ping / Ollama 就绪度）。
func NetworkCalls() int64 { return networkCalls.Load() }

func ResetSentinels() { networkCalls.Store(0) }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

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

func (g doctorGateway) Chat(messages []any, temperature int) (string, error) {
	result, err := g.gateway.Chat(messages, llm.ChatOptions{Temperature: float64(temperature)})
	if err != nil {
		return "", err
	}
	return result.ContentOrEmpty(), nil
}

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
