package agentstdio

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/web"
)

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Version       string
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
	GateEnv       func(string) string
	Home          string
	ConfigPath    string
	Config        any
	Capabilities  func() any
	Store         Store
	WorkerFactory WorkerFactory
}

func System(opts SystemOptions) Deps {
	if opts.Version == "" {
		panic("agentstdio: System 需要 Version（Go 侧没有 __version__ 模块级常量，" +
			"引擎版本必须由启动处给；钉一个常量会让每次 bump 都漏一处）")
	}
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	configPath := opts.ConfigPath
	if configPath == "" {
		configPath = config.ConfigPathOf(nil)
	}
	home := opts.Home

	provider := opts.Capabilities
	if provider == nil {
		capsDeps := capabilities.System(capabilities.SystemOptions{
			Version: opts.Version,
			Home:    home,
			GateEnv: getenv,
		})
		provider = func() any {
			return capabilities.Build(capsDeps, capabilities.BuildOptions{})
		}
	}
	sessionStore := opts.Store
	if sessionStore == nil {
		explicit := home
		sessionStore = &storeAdapter{pathOf: func() string {
			if explicit != "" {
				return explicit + "/sessions.db"
			}
			return config.AppDirOf(nil) + "/sessions.db"
		}}
	}

	loaded := opts.Config
	workerFactory := opts.WorkerFactory
	if workerFactory == nil {
		workerFactory = webWorkerFactory(webWorkerOptions{
			Version:    opts.Version,
			Home:       home,
			ConfigPath: configPath,
			GateEnv:    getenv,
		})
	}
	deps := Deps{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,

		Version:        opts.Version,
		PID:            os.Getpid,
		RuntimeVersion: func() string { return runtime.Version() },
		Clock: &Clock{
			Now: func() float64 {
				return float64(time.Now().UnixNano()) / float64(time.Second)
			},
			Sleep: func(seconds float64) {
				time.Sleep(time.Duration(seconds * float64(time.Second)))
			},
		},
		UUID:  randomHex,
		Spawn: func(run func()) { go run() },

		WorkerFactory: workerFactory,
		Store:         sessionStore,

		Capabilities:      provider,
		NormalizeLocation: normalizeLocation,
		Classify:          intentClassify(intake.System(intake.SystemOptions{GateEnv: getenv})),
		Selfcheck:         notMigratedSelfcheck,

		GateEnv: getenv,
		Config: func() any {
			if loaded != nil {
				return loaded
			}
			return loadConfig(configPath)
		},
		LoadConfig: func() map[string]any { return loadConfig(configPath) },
	}
	return deps.Require()
}

func SystemSmoke() error {
	deps := System(SystemOptions{
		Version: "0.0.0-smoke",
		Stdin:   emptyReader{},
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: func(string) string { return "" },
	})
	if count := InjectionPointCount(); count != 17 {
		return errors.New("agentstdio: 注入点个数变了（单测/验收的表要同步）")
	}
	_ = deps.Require()
	if deps.Version != "0.0.0-smoke" {
		return errors.New("agentstdio: Version 没有被原样接上（钉死的常量会让每次 bump 都漏一处）")
	}
	info := New(deps).agentInfo()
	if version, _ := info.Get("version"); version != "0.0.0-smoke" {
		return errors.New("agentstdio: agent.version 没有走注入的 Version")
	}
	return nil
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

// ── 生产原语 ────────────────────────────────────────────────────────────────

func randomHex() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic("agentstdio: 随机源不可用：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

func loadConfig(path string) map[string]any {
	table, err := config.LoadConfig(path)
	if err != nil || table == nil {
		return map[string]any{}
	}
	return table
}

// normalizeLocation 是 `Deps.NormalizeLocation` 的生产实现：
// `normalize_location(location) or location`（归一化失败就用原值）。
func normalizeLocation(location string) string {
	if out := intake.NormalizeLocation(location); out != nil && *out != "" {
		return *out
	}
	return location
}

// webWorkerOptions 是"惰性构造 Web 装配"需要的那几个机器事实（与 `SystemOptions` 同源）。
type webWorkerOptions struct {
	Version    string
	Home       string
	ConfigPath string
	GateEnv    func(string) string
}

func webWorkerFactory(opts webWorkerOptions) WorkerFactory {
	var once sync.Once
	var system *web.System
	var failure string
	return func(sessionID string, location string, mission string,
		autoDeploy bool) (Worker, error) {
		once.Do(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					failure = fmt.Sprint(recovered)
				}
			}()
			system = web.Build(web.SystemOptions{
				Version:    opts.Version,
				Home:       opts.Home,
				ConfigFile: opts.ConfigPath,
				GateEnv:    opts.GateEnv,
			})
		})
		if failure != "" {
			return nil, AssemblyError{Module: "internal/web 的 Web 装配",
				Detail: "构造会话执行器时失败：" + failure}
		}
		worker, err := system.Workers.SpawnAgentWorker(sessionID, location, mission)
		if err != nil {
			return nil, err
		}
		_ = autoDeploy
		return worker, nil
	}
}

type AssemblyError struct {
	Module string
	Detail string
}

func (e AssemblyError) Error() string {
	text := e.Module + " 装配失败"
	if e.Detail != "" {
		text += "：" + e.Detail
	}
	return text
}

func intentClassify(deps intake.Deps) ClassifyFunc {
	return func(text string, cfg any) (string, *string, error) {
		config, _ := cfg.(map[string]any)
		decision := deps.ClassifyIntent(text, intake.ClassifyOptions{Config: config})
		location := decision.Location
		if location != nil && !deps.LooksLikeProject(*location) {
			location = nil
		}
		return decision.Intent, location, nil
	}
}

// notMigratedSelfcheck 是 `Deps.Selfcheck` 的生产实现（`web/app.py::_selfcheck_payload`）。
func notMigratedSelfcheck(location string, fix bool) (*pyjson.Object, error) {
	return nil, NotMigratedError{
		Module: "web/app.py::_selfcheck_payload（配 preflight/selfcheck.py）",
		Detail: "部署前自检报告的生产装配面还没迁到 Go（判据层 internal/selfcheck 已迁完）",
	}
}

type storeAdapter struct {
	pathOf func() string
}

func (s *storeAdapter) List(limit int) ([]*pyjson.Object, error) {
	db, err := store.Open(s.pathOf())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return db.List(limit)
}
