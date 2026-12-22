package httpapi_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/diag"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/store"
)

// Web/HTTP 面（`web/app.py`）金标（P2 第一块）。
//
// 这一层比前面各包"薄"：**值**（storage 的足迹、gc 的回收结果、connections 的登记表……）
// 早由各自的金标逐字节冻住了，这里冻的是**信封** —— 状态码、Content-Type、v1 鉴权、
// FastAPI 的 404/401 形状，以及"哪些端点这一轮还没接线"（`notYet` 表，**每个 id 都必须落在
// 三个桶之一**：本轮逐字节比对 / 只比对信封 / 明确未接线 + 原因 —— 这样不会有端点悄悄腐烂）。
func TestGoldenHTTP(t *testing.T) {
	cases, expected, err := golden.Load("http")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	token := golden.Str(cases, "token")
	responses := golden.Obj(golden.Value(expected, "responses"))
	root := t.TempDir()

	// 版本与协议版本从金标里取（免得每次 bump 都让这个测试红）
	healthBody := bodyOf(t, responses, "health")
	version := fmtString(healthBody, "version")
	protocol := int(floatOf(healthBody, "protocol"))

	// 首页就是仓库里那份真实产物（金标存的是它的字节数与 sha256）
	// 界面源的落点：Go 模块根（`golden.Root()` = `src/`）下的 `internal/webstatic/static/`。
	// v0.56.85 之后 Python 参考实现已归档出 `src/`（见 `python-reference/README.md`），
	// 这份**就是唯一界面源**（`DECISIONS` D66）。
	indexPath := filepath.Join(golden.Root(), "internal", "webstatic", "static", "index.html")

	// 能力面接的是**真 `internal/capabilities` 生产装配**（`System()`），但**闸门全关**
	// （`GateEnv` 恒空）：单测里一次网都不出、一个容器都不探（§10.4 第 55 条，
	// 真跑 docker 探测会把本机的网络打断）。表里的机器相关段落只比信封。
	capsDeps := capabilities.System(capabilities.SystemOptions{
		Version: version,
		Home:    root,
		State:   capabilities.NewBuildState(),
		GateEnv: func(string) string { return "" },
	})

	// 模板面接的是**真 `internal/intake` 生产装配**（`System()`：读 `go:embed` 的 16 个模板
	// 副本 + 跑一遍别名自检）。`/api/meta` 的 `templates` 段、`/api/templates`、
	// `/api/templates/{key}/preview` 三个端点共用它。
	//
	// 模板目录是**仓库数据文件**（不是"这台机器"）→ 不注入、读 embed 副本；
	// 而 `~` 展开走真 `config.ExpandUser` → `default_root` 里会带**真 HOME**
	// （金标里那一处被掩码成 `<HOME>`，见 `maskHome`）。
	intakeDeps := intake.System(intake.SystemOptions{
		GateEnv: func(string) string { return "" },
	})

	// LLM 面接的是**真 `internal/llm` 生产装配**（`llm.System()`：真 config 读写 + 真出网原语），
	// 但两处都指向**临时目录**：配置路径换成 `<root>/config.toml`（金标里那一处被掩码成
	// `<TMP>/config.toml`）、闸门全关（`GateEnv` 恒空 → 一次网都不出，§10.4 第 55 条）。
	// 配置先落一份**默认模板** —— 与 http regen 那台临时 HOME 上的状态一致
	// （`llm_status_unconfigured` 看到的两个 provider 就是默认模板里的 api / ollama）。
	llmConfigPath := filepath.Join(root, "config.toml")
	if _, err := config.WriteDefaultConfig(llmConfigPath, false); err != nil {
		t.Fatalf("写默认配置失败：%v", err)
	}
	llmDeps := llm.System(llm.SystemOptions{
		GateEnv: func(string) string { return "" },
		Environ: func(string) string { return "" },
	})
	llmDeps.ConfigPath = func() string { return llmConfigPath }
	llmDeps.LoadConfig = func() (map[string]any, error) { return config.LoadConfig(llmConfigPath) }
	llmDeps.SetAPIKey = func(apiKey, path, provider string) (string, error) {
		return config.SetLLMAPIKey(apiKey, path, provider)
	}

	// ── P3 第一块要用的装配 ───────────────────────────────────────────────────
	// 连接写接口：接**真 `internal/connections`** + **真生产装配** `SystemConnections`
	// （`Run` 是挂了子进程闸门的那一个 —— 闸门在这里恒关着，所以金标里一次子进程都没有）。
	cxDeps := connections.System()
	cxDeps.AppDir = func() string { return filepath.Join(root, "deployfix-home") }
	cxDeps.Environ = func() map[string]string { return map[string]string{} }
	cxDeps.Keychain = recordingKeychain{}
	connectionsWiring := httpapi.SystemConnections(cxDeps, func(string) string { return "" })

	// 诊断包：接**真 `internal/diag`**，三个"读这台机器"的口子全指到临时目录；
	// 能力表用的是闸门全关的那份生产装配（一次 docker 探测都不发起）。
	diagDeps := diag.System()
	diagDeps.Environ = func() map[string]string { return map[string]string{} }
	diagDeps.AppDir = func() string { return filepath.Join(root, "deployfix-home") }
	diagDeps.ConfigPath = func() string { return llmConfigPath }
	diagDeps.Version = version
	diagDeps.LoadConfig = func() map[string]any {
		cfg, _ := config.LoadConfig(llmConfigPath)
		return cfg
	}
	diagDeps.EngineLogPath = func() string { return filepath.Join(root, "engine.log") }
	diagDeps.BuildCaps = func(cfg map[string]any) (any, error) {
		return capabilities.Build(capsDeps, capabilities.BuildOptions{Config: cfg}), nil
	}
	diagDeps.ListToolchains = func(map[string]any) (any, error) { return []any{}, nil }
	diagDeps.ListSessions = func(int) (any, error) { return []any{}, nil }

	// 已部署详情：真 `internal/deployed`（空登记表）。
	deployedEnv := deployed.SystemEnv(filepath.Join(root, "deployfix-home"))

	// 会话面：真 `internal/store`（临时 sessions.db）。
	sessionStore, err := store.Open(filepath.Join(root, "sessions.db"))
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	t.Cleanup(func() { _ = sessionStore.Close() })

	// SSE：三条流的队列/缓冲**预置成"已结束"**（与 regen 的 `seeded_streams()` 逐条同形）——
	// 单测里绝不真跑自检、绝不真连远端（§10.4 第 55 条）。
	sseQueues := map[string]*httpapi.EventQueue{}
	sessionQueue := httpapi.NewEventQueue()
	sessionQueue.Push("state", pyjson.NewObjectFrom(pyjson.F("state", "DIAGNOSE")))
	sessionQueue.Push("tool_call", pyjson.NewObjectFrom(pyjson.F("name", "exec_command")))
	sessionQueue.Close()
	sseQueues["sse0001"] = sessionQueue
	emptyQueue := httpapi.NewEventQueue()
	emptyQueue.Close()
	sseQueues["sse0002"] = emptyQueue

	selfcheckJobs := httpapi.NewProgressJobs(nil, 0)
	jobQueue := httpapi.NewEventQueue()
	jobQueue.Progress("正在检查 Docker…")
	jobQueue.Progress("正在检查端口占用…")
	jobQueue.Push("job_done", pyjson.NewObjectFrom(
		pyjson.F("result", pyjson.NewObjectFrom(
			pyjson.F("blocked", false), pyjson.F("summary", "环境自检通过"))),
		pyjson.F("transient", true)))
	jobQueue.Close()
	selfcheckJobs.Adopt("ssejob0001", jobQueue)

	remoteStreams := map[string]*httpapi.RemoteStream{}
	remote := httpapi.NewRemoteStream()
	remote.Push(pyjson.NewObjectFrom(pyjson.F("type", "step"), pyjson.F("seq", 1),
		pyjson.F("payload", pyjson.NewObjectFrom(pyjson.F("text", "正在推送引擎分发包…")))))
	remote.Push(pyjson.NewObjectFrom(pyjson.F("type", "step"), pyjson.F("seq", 2),
		pyjson.F("payload", pyjson.NewObjectFrom(pyjson.F("text", "远端解压完成")))))
	remote.Push(pyjson.NewObjectFrom(pyjson.F("type", "step"), pyjson.F("seq", 0),
		pyjson.F("payload", pyjson.NewObjectFrom(pyjson.F("text", "seq=0 的事件不参与补发过滤")))))
	remote.Close(nil, "", nil)
	remoteStreams["sserem0001"] = remote

	server := httpapi.New(httpapi.Deps{
		Version:         version,
		ProtocolVersion: protocol,
		Token:           func() string { return token },
		GateEnv:         func(string) string { return "" },
		Footprint: func() map[string]any {
			return map[string]any{"home": root, "home_source": "env", "pointer": "", "default_home": "", "rows": []any{}, "junk_count": 0, "junk_size": 0}
		},
		CleanupTemp: func(bool) map[string]any {
			return map[string]any{"ok": true, "dry_run": false, "freed": 0, "freed_human": "0 B", "removed": []any{}, "skipped": []any{}, "message": "清理 0 个残留，释放 0 B"}
		},
		// `/api/v1/connections` 与六条写接口共用**同一个**真登记表（临时数据目录）——
		// 写-读闭环才成立（金标里 `connections_list_after_create` 就是这条闭环）。
		ListRemotes: func() ([]map[string]any, error) {
			return connectionsWiring.Deps.ListRemotes(connections.Options{})
		},
		ListDeployed: func() ([]map[string]any, error) { return []map[string]any{}, nil },
		ListSessions: func() ([]map[string]any, error) { return []map[string]any{}, nil },
		CollectSessions: func() (map[string]any, error) {
			return map[string]any{"kept": 20, "max_age_days": 14, "removed_orphans": []any{}, "removed_sessions": []any{}}, nil
		},
		IndexHTML: indexPath,
		PID:       4242,
		// 设置面接的是**真 `internal/settings`**（它的值由 settings 域自己的金标冻住，
		// 这里只验 HTTP 层的信封与 400 文案）。
		SettingsSnapshot: func() (map[string]any, error) {
			return settings.Snapshot(settings.Deps{
				LoadConfig: func() map[string]any { return map[string]any{} },
				Defaults:   map[string]any{},
				ConfigPath: func() string { return filepath.Join(root, "config.toml") },
			}), nil
		},
		SettingsApply: func(items any) (map[string]any, error) {
			return settings.Apply(items, settings.Deps{
				LoadConfig: func() map[string]any { return map[string]any{} },
				Defaults:   map[string]any{},
				ConfigPath: func() string { return filepath.Join(root, "config.toml") },
				WriteValues: func(scalars []settings.Scalar, providers []any) ([]string, error) {
					changed := []string{}
					for _, scalar := range scalars {
						changed = append(changed, scalar.Section+"."+scalar.Key)
					}
					if providers != nil {
						changed = append(changed, settings.ProvidersPath)
					}
					return changed, nil
				},
			})
		},
		// 能力表：`build_capabilities(config, use_cache=not refresh)`（参考实现的原样返回）。
		Capabilities: func(refresh bool) (any, error) {
			useCache := !refresh
			return capabilities.Build(capsDeps, capabilities.BuildOptions{UseCache: &useCache}), nil
		},
		// 多目标能力矩阵：走真 `internal/connections`（本机那一列是同一个 caps 生产装配），
		// 注册表指向临时目录 —— 金标是在**空登记表**下生成的（`names` 只有 local）。
		ConnectionCapabilities: func(local bool, timeout int, names []string) (map[string]any, error) {
			deps := connections.SystemWithLocalCapabilities(
				func(config map[string]any) (map[string]any, error) {
					return capabilities.ObjectAsMap(capabilities.Build(capsDeps,
						capabilities.BuildOptions{Config: config})), nil
				})
			deps.AppDir = func() string { return filepath.Join(root, "deployfix-home") }
			merged, err := deps.CollectCapabilities(
				connections.Options{Config: map[string]any{}, Environ: map[string]string{}},
				connections.CollectOptions{IncludeLocal: local, Timeout: timeout,
					RemoteNames: names})
			if err != nil {
				return nil, err
			}
			return merged.ToDict(), nil
		},
		// 模板面：三段都走真 `internal/intake`（`templates` 段的值由 templates 域自己的
		// 金标逐条冻住 —— 16 行 × 每行的键序）。
		MetaTemplates: func() ([]any, error) {
			return intakeDeps.Templates.Catalog()
		},
		// 识别面（P2 第十七块）：`POST /api/v1/detect` 走**真** `internal/intake` 的
		// discover 面（`Deps.DetectProject` = `web/app.py` 的 `v1_detect` 路由体）。
		//
		// 两道闸门**全关**（`GateEnv` 恒空）：单测里绝不起 `git rev-parse`、绝不出网 ——
		// `HeadCommit` 折进参考实现那条"git 说不上来 → None"的既有分支
		// （金标里那个临时目录本来也不是 git 仓库，`head_commit` 就是 `""`）。
		// 值的**语义**由 `detect` 域自己的金标逐条冻住，这里验 HTTP 层的形状与 `<TMP>` 掩码。
		Detect: func(location string) (any, error) { return intakeDeps.DetectProject(location) },
		// 引擎分发包（P2 第十九块）：接**真 `internal/packaging`**（只读；沙盒里没有 `dist/`
		// → `found=false` + 这台机器的候选清单，所以这一条在信封桶里只比顶层键）。
		Bundle: func() (any, error) {
			return packaging.System().FindEngineBundle(packaging.FindOptions{}), nil
		},
		// 容器环境就绪度：与 `/api/v1/capabilities` 共用**同一个**生产装配的
		// `ContainerEnv`（闸门关着 → `UnprobedContainerEnv()`，"未探测"那个形状）。
		ContainerEnvSummary: func() any { return capsDeps.ContainerEnv() },
		Templates: func() ([]any, error) {
			return intakeDeps.TemplateRows(nil)
		},
		TemplatePreview: func(key string) (any, error) { return intakeDeps.Preview(key) },
		// LLM 配置面：`llm.Deps.Status()` / `llm.Deps.SetKey()`（真 `internal/llm`，
		// 值由 llm 域自己的金标逐条冻住 —— 这里只验 HTTP 层的信封与解包）。
		LLMStatus: func() any { return llmDeps.Status() },
		LLMSetKey: func(apiKey, provider any) (any, error) {
			return llmDeps.SetKey(apiKey, provider)
		},
		// ── P3 第一块 ────────────────────────────────────────────────────────
		// 连接写接口：接**真 `internal/connections`**（登记表读写全走它），数据目录指到
		// 临时目录（**金标里一次真写盘都不发生在用户目录上**）；ssh 原语注入成"闸门关着"，
		// 凭据库注入成记账用的假件（金标这些用例一个密码都没带 → 记到 0 次）。
		Connections: connectionsWiring,
		// 诊断包：接**真 `internal/diag`**（`System()` + 临时数据目录 + 闸门全关的能力表）。
		// 值里全是这台机器的状态 → 这条在信封桶里只比顶层键；
		// `TestDiagnosticsNeverEchoesTheKey` 另外盯"写完 key 之后诊断包里没有明文"。
		Diagnostics: func(withSelfcheck bool, sessions int, anonymize bool) (*diag.Bundle, error) {
			return diagDeps.Collect(diag.CollectOptions{Config: nil, WithSelfcheck: withSelfcheck,
				Sessions: sessions, Anonymize: anonymize}), nil
		},
		// 已部署详情：接**真 `internal/deployed`**（空登记表 → 404 那条是金标用例）。
		DeployedDetail: func(itemID string) (map[string]any, bool) {
			return deployedEnv.Detail(itemID)
		},
		// 会话面：接**真 `internal/store`**（临时 sessions.db）+ 临时会话目录布局。
		Sessions:     sessionStore,
		SessionFiles: func(sessionID string) string { return filepath.Join(root, "sessions", sessionID) },
		// **如实**：Go 引擎里没有 Agent 循环 → 没有任何活会话（填 nil 会让端点不注册，
		// 金标期望的是"会话不存在"那条 404，所以这里显式回答"没有活的"）。
		LiveSession:  func(string) (any, bool) { return nil, false },
		SessionFacts: func(string) (any, bool) { return nil, false },
		// 未决询问面（P3 第六块把它与 `LiveSession` 拆开之后）：同样**如实**回"没有活会话"，
		// 于是 `/pending` 走的还是那条 404「会话不存在」。
		SessionPending: func(string) (any, bool) { return nil, false },
		// SSE 三条活流：**注入的假生产者**（队列预置成"已结束"）—— 单测里绝不真跑自检、
		// 绝不真连远端（§10.4 第 55 条）。
		SessionEvents: func(sessionID string) (*httpapi.EventQueue, bool) {
			queue, ok := sseQueues[sessionID]
			return queue, ok
		},
		SelfcheckJobs: selfcheckJobs,
		RemoteEvents: func(bridgeID string) (*httpapi.RemoteStream, bool) {
			stream, ok := remoteStreams[bridgeID]
			return stream, ok
		},
		// ── P3 第十一块后半 ──────────────────────────────────────────────────
		// `POST /api/ask`：金标里唯一那条用例是**坏载荷**（空 body）—— 它必须在
		// **路由的字段校验阶段**就被挡下（422 `missing`），一次都不该走到业务层。
		// 所以这里接一个**响亮的哨兵**：真走到了就是"校验漏了"，金标当场红（而不是
		// 悄悄回一个 500 再让人以为是别的问题）。整条链的端到端在 `acceptance/311`。
		Ask: func(body *pyjson.Object) (any, error) {
			return nil, errors.New("金标里的 /api/ask 用例是坏载荷 —— " +
				"它不该走到业务层（路由字段校验漏了？）；整条链见 acceptance/311")
		},
	})
	handler := server.Handler()

	// `detect_empty_dir` 的请求体里是占位符 `<TMP>`（同 http regen：用例不能写死本机的
	// 临时路径）→ 换成**本测试自己的**临时 HOME（金标里那一处也掩码成 `<TMP>`）。
	patchTmpLocation(cases, root)

	done := map[string]bool{}
	for _, raw := range golden.Arr(cases, "requests") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		done[id] = true
		want := golden.Obj(golden.Value(responses, id))
		if want == nil {
			t.Fatalf("%s 在金标里没有期望响应", id)
		}
		switch {
		case id == "index_html":
			// ⚠ **页面身份（`bytes` / `sha256`）自 v0.56.56 起不在这条用例里**
			// （换锚，`DECISIONS` D66）：界面源是 Go 侧的
			// `internal/webstatic/static/index.html`，它随时会被改 —— 把页面按字节冻进
			// "参考实现记录"会让每次界面改动都变成"改金标"。
			// 这条判据现在住在三处独立的面上：`webstatic` 域的 `constants` 用例
			// （`INDEX_BYTES` / `INDEX_SHA256`，从界面源算）+ `internal/web/static_test.go`
			// + 真机 `acceptance/38` ④.7/④.8。**这里只钉"这条路由真把首页发出去了"**。
			status, contentType, body := call(t, handler, c, token)
			wantType := golden.Str(want, "content_type")
			if status != 200 || contentType != wantType || len(body) == 0 {
				t.Errorf("index_html 不一致：status=%d ct=%q bytes=%d（期望 200 / %s / >0）",
					status, contentType, len(body), wantType)
			}
		case exactCases[id]:
			status, contentType, body := call(t, handler, c, token)
			if status != int(golden.Int(want, "status")) {
				t.Errorf("%s 状态码不一致：got %d want %d", id, status, golden.Int(want, "status"))
				continue
			}
			if wantContentType := golden.Str(want, "content_type"); !strings.HasPrefix(contentType, wantContentType) {
				t.Errorf("%s Content-Type 不一致：got %q want %q", id, contentType, wantContentType)
			}
			gotCanon := pyjson.CanonicalString(decodeAny(t, body))
			wantCanon := pyjson.CanonicalString(golden.Value(want, "body"))
			if id == "protocol" { // pid 在金标里被掩成**字符串** `<MASKED>`
				gotCanon = strings.ReplaceAll(gotCanon, strconv.Itoa(4242), `"<MASKED>"`)
			}
			if id == "templates" {
				// `default_root` 里带**真 HOME**（`~/deployfix-workspace/<key>` 展开），
				// 金标里那一处是 `<HOME>` —— 与本机用户名无关的掩码（同 http regen 的口径）。
				gotCanon = maskHome(gotCanon)
				// http regen 的密钥掩码把**任何叫 `secret` 的键**一律掩成 `<REDACTED>`
				// （它本来是为"别把密钥写进金标"设的），而模板参数里的 `secret` 是个
				// **布尔开关**。两侧施加同一个掩码再比 —— 真实值由 templates 域自己的
				// 金标（`catalog` 组）与 `TestCatalogKeepsRowAndParamKeyOrder` 逐条冻住。
				gotCanon = secretBoolRe.ReplaceAllString(gotCanon, `"secret":"<REDACTED>"`)
			}
			if strings.HasPrefix(id, "llm_") {
				// `config_path` / `saved_to` 里是 `t.TempDir()`（每次跑都不同），
				// 金标里那一处是 `<TMP>/config.toml`（同 http regen 的临时 HOME 掩码口径）。
				gotCanon = maskConfigPath(gotCanon, llmConfigPath)
			}
			if id == "detect_empty_dir" {
				// 识别出来的 `root` 就是这个临时目录 → 与 regen 一样掩码成 `<TMP>`
				// （金标里那一处也是 `<TMP>`；不掩就没法在一台机器上复现）。
				gotCanon = strings.ReplaceAll(gotCanon, root, "<TMP>")
			}
			// **键掩码与 ISO 掩码两侧同施加**（`created_at` 这类每次跑都不同的值：
			// 金标里已经是 `<MASKED>`，Go 侧的实时值必须掩成同一个形状）。
			// 掩码幂等 → 对已经掩好的金标无副作用。
			gotCanon = maskGoldenValues(gotCanon, maskKeys(cases))
			if gotCanon != wantCanon {
				t.Errorf("%s 响应体不一致\n  参考: %s\n  Go  : %s", id, wantCanon, gotCanon)
			}
		case sseCases[id]:
			// SSE：**帧序列**逐条对账（整段 sha256 看不出帧形状哪儿变了）。
			status, contentType, body := call(t, handler, c, token)
			if status != int(golden.Int(want, "status")) {
				t.Errorf("%s 状态码不一致：got %d want %d", id, status, golden.Int(want, "status"))
				continue
			}
			if wantContentType := golden.Str(want, "content_type"); contentType != wantContentType {
				t.Errorf("%s Content-Type 不一致：got %q want %q", id, contentType, wantContentType)
			}
			gotFrames := splitSSEFrames(body)
			wantFrames := goldenStrings(golden.Arr(want, "frames"))
			if strings.Join(gotFrames, "\u0000") != strings.Join(wantFrames, "\u0000") {
				t.Errorf("%s 帧序列不一致\n  参考(%d 帧): %v\n  Go  (%d 帧): %v",
					id, len(wantFrames), wantFrames, len(gotFrames), gotFrames)
			}
		case len(envelopeCases[id]) > 0:
			status, contentType, body := call(t, handler, c, token)
			if status != int(golden.Int(want, "status")) {
				t.Errorf("%s 状态码不一致：got %d want %d", id, status, golden.Int(want, "status"))
			}
			if wantContentType := golden.Str(want, "content_type"); !strings.HasPrefix(contentType, wantContentType) {
				t.Errorf("%s Content-Type 不一致：got %q want %q", id, contentType, wantContentType)
			}
			gotKeys := keysOf(decodeAny(t, body))
			wantKeys := append([]string(nil), envelopeCases[id]...)
			sort.Strings(wantKeys)
			if strings.Join(gotKeys, ",") != strings.Join(wantKeys, ",") {
				t.Errorf("%s 信封键不一致：got %v want %v", id, gotKeys, wantKeys)
			}
			if id == "diagnostics_after_key_write" {
				// `llm_key_set_ok` 刚把真 key 写进临时 config.toml —— 诊断包里**一个字都不能有**：
				// `config.redacted.toml` 的脱敏是这条端点的用户可见承诺（铁律 6）。
				if strings.Contains(body, "sk-golden-0123456789abcdef") {
					t.Error("诊断包里出现了明文 API key（脱敏失效）")
				}
				if !strings.Contains(body, "config.redacted.toml") {
					t.Error("诊断包里必须有 config.redacted.toml（脱敏配置文件）")
				}
			}
		case notYet[id] != "":
			// 明确未接线：只登记，不比对（`notYet` 的每个 id 都必须写清原因）
		default:
			t.Errorf("%s 既没实现也没登记未接线（不许悄悄腐烂）", id)
		}
	}
	if len(done) != 60 {
		t.Errorf("金标里有 60 条请求，实际遍历到 %d 条", len(done))
	}
	if len(notYet) == 0 {
		t.Error("未接线清单不该为空（P3 还有 Agent 循环那一大批端点）")
	}
	// `notYet` 的口径：**以「已迁」开头 = 端点已接线（桶在 exact/envelope/sse 里）**，
	// 其余 = 这一轮明确未接线 + 原因。两个数**现算**（不靠人记）。
	//
	// 本轮的账（P3 第十一块后半）：**44 / 1 → 45 / 0**。最后一条未接线（`/api/ask`）接线了：
	//   - `Deps.Ask` + `POST /api/ask` 注册（`internal/web/ask.go` 的 13 条分支）；
	//   - `ask_bad_payload` 从"未接线桶"移进 **exactCases**（逐字节比对 422 形状）；
	//   - **未接线桶清零** —— 以后新端点若不接线，这条守卫（`pending != 0`）就是提醒。
	migrated, pending := 0, 0
	for _, reason := range notYet {
		if strings.HasPrefix(reason, "已迁") {
			migrated++
		} else {
			pending++
		}
	}
	if migrated != 45 || pending != 0 {
		t.Errorf("notYet 的账变了：已迁 %d（期望 45）/ 未接线 %d（期望 0）—— "+
			"接线/登记时记得同步这一对数字", migrated, pending)
	}
	// `notYet` 里那些**已迁**的登记项必须真的落在实现的桶里。
	//
	// 为什么要这一条（P2 第十一块抓到的洞）：`notYet` 既放"还没接线 + 原因"，也放"已迁 → 见
	// envelopeCases"这种**说明性**登记；而上面的 switch 只要 `notYet[id] != ""` 就放行 ——
	// 于是"某人把 envelopeCases 里的一行删了"会**静默通过**（端点其实已经烂了，闸门却不开）。
	// 修法：已迁的登记项必须能在 exactCases / envelopeCases / sseCases 里找到自己。
	for id, reason := range notYet {
		if !strings.HasPrefix(reason, "已迁") {
			continue
		}
		if !exactCases[id] && !sseCases[id] && len(envelopeCases[id]) == 0 {
			t.Errorf("%s 在 notYet 里登记成「已迁」，但它既不在 exactCases 也不在 envelopeCases"+
				"（也不在 sseCases）—— 端点悄悄腐烂了（登记的是：%s）", id, reason)
		}
	}
}

// TestCapabilitiesResponseKeepsKeyOrder 能力表的**键序**是契约（`protocol / engine / host /
// container / …`，§10.4 第 49 条）：`encoding/json` 只认 map（序列化时按键排序）会把这张表
// 排成字母序，客户端壳与诊断包读到的文本就变了。所以这一条走保序序列化器。
//
// `CanonicalString`（键排序）看不见顺序 —— 这正是"信封桶"看不见的那一半，所以单测补上。
func TestCapabilitiesResponseKeepsKeyOrder(t *testing.T) {
	caps := capabilities.Build(capabilities.System(capabilities.SystemOptions{
		Version: "0.0.0-test",
		Home:    "/opt/deployfix-test",
		State:   capabilities.NewBuildState(),
		GateEnv: func(string) string { return "" },
	}), capabilities.BuildOptions{Config: map[string]any{}})

	server := httpapi.New(httpapi.Deps{
		Version:      "0.0.0-test",
		Token:        func() string { return "tok" },
		Capabilities: func(bool) (any, error) { return caps, nil },
	})
	request := httptest.NewRequest("GET", "/api/v1/capabilities", strings.NewReader(""))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("状态码应当是 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	prefix := `{"protocol":1,"engine":{"version":"0.0.0-test","pid":`
	if !strings.HasPrefix(body, prefix) {
		t.Fatalf("能力表的键序应当是参考实现的 dict 顺序（首段 %s…），实际开头：%s",
			prefix, body[:min(120, len(body))])
	}
	for _, ordered := range []string{`"host":{`, `"container":{`, `"container_env":{`,
		`"forms":{`, `"services":{`, `"toolchains":{`, `"llm":{`, `"kb":{`,
		`"generated_at":`, `"cache_ttl_s":`, `"from_cache":`, `"capabilities_missing":`} {
		if !strings.Contains(body, ordered) {
			t.Errorf("响应体里找不到 %s（键序/字段丢了？）", ordered)
		}
	}
	if strings.Index(body, `"host":{`) > strings.Index(body, `"container_env":{`) {
		t.Error("host 必须排在 container_env 之前（参考实现的 dict 字面量顺序）")
	}
}

// TestMetaBodyMatchesGoldenSegments `/api/meta` 的 body 有两半需要**逐字节**验证，
// 而信封桶看不见它们：
//
//   - `entries` / `advanced` / `session_kinds` / `capabilities` 是参考实现里写在路由函数里的
//     **静态字面量**（含用户看得见的中文文案与 emoji）→ 与 http 金标逐字比对；
//   - `templates` 段是 `intake.template_catalog()` 的输出 → 与 `templates` 域自己的金标
//     逐字比对（http 金标把 `secret` 这个键名掩成了 `<REDACTED>`，那一份**不能**用来比）。
//
// 为什么不整条逐字节：`container_env` 是**真机探测**（金标里冻的是生成金标那台机器的
// `docker info` 退出码）、`version` 每次 bump 都变。
func TestMetaBodyMatchesGoldenSegments(t *testing.T) {
	_, httpExpected, err := golden.Load("http")
	if err != nil {
		t.Fatalf("装载 http 金标失败：%v", err)
	}
	templatesCases, templatesExpected, err := golden.Load("templates")
	if err != nil {
		t.Fatalf("装载 templates 金标失败：%v", err)
	}
	_ = templatesCases

	server := metaServer(t)
	body := getMeta(t, server)

	wantMeta := golden.Obj(golden.Value(golden.Obj(golden.Value(
		httpExpected, "responses")), "meta"))
	wantBody := golden.Obj(golden.Value(wantMeta, "body"))
	for _, key := range []string{"entries", "advanced", "session_kinds", "capabilities"} {
		got := pyjson.CanonicalString(golden.Value(body, key))
		want := pyjson.CanonicalString(golden.Value(wantBody, key))
		if got != want {
			t.Errorf("/api/meta 的 %s 段不一致\n  参考: %s\n  Go  : %s", key,
				truncate(want, 400), truncate(got, 400))
		}
	}

	catalog := golden.Obj(golden.Value(golden.Obj(golden.Value(
		templatesExpected, "catalog")), "catalog_real"))
	wantRows := golden.Value(golden.Obj(golden.Value(catalog, "result")), "rows")
	gotRows := golden.Value(body, "templates")
	if got := pyjson.CanonicalString(gotRows); got != pyjson.CanonicalString(wantRows) {
		t.Errorf("/api/meta 的 templates 段不一致\n  参考: %s\n  Go  : %s",
			truncate(pyjson.CanonicalString(wantRows), 600), truncate(got, 600))
	}
	rows, _ := gotRows.([]any)
	if len(rows) != 16 {
		t.Errorf("templates 段应当有 16 行，实际 %d", len(rows))
	}
	if _, ok := golden.Value(body, "version").(string); !ok {
		t.Error("body 里必须有 version（字符串）")
	}
	if !golden.Has(body, "container_env") {
		t.Error("body 里必须有 container_env（闸门关着时是「未探测」那个形状）")
	}
}

// TestMetaKeepsKeyOrder `/api/meta` 的顶层键序与 `templates` 段里每一行/每个参数的键序
// 都是**响应体契约**（前端按 key 取字段、诊断包直接读文本）—— `CanonicalString` 键排序
// 看不见它（§10.4 第 49 条），所以这一条断言**原文里的先后位置**。
func TestMetaKeepsKeyOrder(t *testing.T) {
	server := metaServer(t)
	raw := rawMeta(t, server)
	order := []string{`"version":`, `"entries":`, `"advanced":`, `"session_kinds":`,
		`"templates":`, `"container_env":`, `"capabilities":`}
	last := -1
	for _, key := range order {
		index := strings.Index(raw, key)
		if index < 0 {
			t.Fatalf("响应体里找不到 %s", key)
		}
		if index < last {
			t.Errorf("%s 的位置不对（键序变了）：%d < %d", key, index, last)
		}
		last = index
	}
	// 模板行的键序（参考实现 dict 字面量顺序）。
	row := `{"key":"elasticsearch","title":"Elasticsearch","category":"search",` +
		`"description":"单节点 Elasticsearch 8（关闭安全插件，便于本地开发）",` +
		`"aliases":["elasticsearch","全文检索"],"port":9200,` +
		`"images":["elasticsearch:8.14.1"],"params":[{"key":"port","label":"宿主端口",` +
		`"default":"9200","choices":[],"type":"text","secret":false,"env":"",` +
		`"required":false,"hint":"","save_hint":""}],"secret_params":[]}`
	if !strings.Contains(raw, row) {
		index := strings.Index(raw, `"templates":[`)
		snippet := ""
		if index >= 0 {
			snippet = truncate(raw[index:], 420)
		}
		t.Errorf("模板行的键序/内容与参考实现不一致（`templates` 段开头：%s）", snippet)
	}
}

// metaServer 造一个只接了模板面三个钩子的 server（其余钩子留空 → 那些端点不注册）。
func metaServer(t *testing.T) http.Handler {
	t.Helper()
	deps := intake.System(intake.SystemOptions{
		GateEnv: func(string) string { return "" },
	})
	return httpapi.New(httpapi.Deps{
		Version:   "0.0.0-test",
		Token:     func() string { return "tok" },
		IndexHTML: "",
		MetaTemplates: func() ([]any, error) {
			return deps.Templates.Catalog()
		},
		ContainerEnvSummary: func() any {
			return capabilities.UnprobedContainerEnv()
		},
		Templates:       func() ([]any, error) { return deps.TemplateRows(nil) },
		TemplatePreview: func(key string) (any, error) { return deps.Preview(key) },
	}).Handler()
}

func getMeta(t *testing.T, handler http.Handler) *pyjson.Object {
	t.Helper()
	body := rawMeta(t, handler)
	decoded, err := pyjson.DecodeObject([]byte(body))
	if err != nil {
		t.Fatalf("/api/meta 不是 JSON：%v\n%s", err, body)
	}
	return decoded
}

func rawMeta(t *testing.T, handler http.Handler) string {
	t.Helper()
	request := httptest.NewRequest("GET", "/api/meta", strings.NewReader(""))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("/api/meta 状态码应当是 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	return recorder.Body.String()
}

// secretBoolRe 匹配模板参数里那个"布尔开关" `secret`（见 `TestGoldenHTTP` 里对 `templates`
// 那一处掩码的说明）。
var secretBoolRe = regexp.MustCompile(`"secret":(?:true|false)`)

// maskHome 把真 HOME 换成 `<HOME>`（与 `testdata/golden/http/regen.py` 的掩码口径一致：
// 本机用户名不进仓库、金标也不绑死在某台机器上）。
func maskHome(text string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		return text
	}
	quoted := pyjson.Quote(home)
	text = strings.ReplaceAll(text, home, "<HOME>")
	if len(quoted) > 2 {
		text = strings.ReplaceAll(text, quoted[1:len(quoted)-1], "<HOME>")
	}
	return text
}

// maskConfigPath 把临时配置路径换成金标里的 `<TMP>/config.toml`
// （`/api/v1/llm*` 的 `config_path` / `saved_to` 两处；同 http regen 的临时 HOME 掩码口径）。
func maskConfigPath(text, configPath string) string {
	if configPath == "" {
		return text
	}
	text = strings.ReplaceAll(text, configPath, "<TMP>/config.toml")
	quoted := pyjson.Quote(configPath)
	if len(quoted) > 2 {
		text = strings.ReplaceAll(text, quoted[1:len(quoted)-1], "<TMP>/config.toml")
	}
	return text
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

// min 取两个整数里的小值（Go 1.22 的 min 内建只在 1.21+ 且要 go 1.21 —— 用 go.mod 的 1.22 即可，
// 这里显式写一个避免依赖内建函数被 lint 挑）。
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// exactCases 本轮**逐字节比对**（掩码后的规范化文本）的那些。
var exactCases = map[string]bool{
	"health_without_token": true, "health": true, "protocol": true,
	"settings_without_token": true, "settings_wrong_token": true,
	"deployed_without_token": true, "sessions_without_token": true,
	"sessions_empty": true, "connections_empty": true, "deployed": true,
	"unknown_route": true,
	// PATCH 的请求体用的是 `key` 而不是 `path`（金标就这么冻的）→ 参考实现回 400
	// `未知设置项：(空)`；这条"写-读闭环"其实没写任何东西 —— **Go 侧照抄**。
	"settings_patch_unknown_key": true, "settings_patch_empty": true,
	"settings_patch_ok": true,
	// 模板面（P2 第十四块）：值由 `templates` 域自己的金标逐条冻住，这里逐字节比对。
	// `templates` 那一行唯一的机器相关处是 `default_root` 里的 HOME（掩码后比）；
	// `template_preview_*` 完全确定性（含 404 的原样文案）。
	"templates": true, "template_preview_mysql": true, "template_preview_unknown": true,
	// LLM 配置面（P2 第十五块）：四条都是**确定性**的（状态载荷 + 三条校验/写入文案），
	// 唯一的机器相关处是 `config_path` / `saved_to` 里那个临时目录（掩码成 `<TMP>/config.toml`）。
	// 值的**语义**由 llm 域自己的金标逐条冻住（`Status` / `MaskKey`），这里逐字节比对信封 + 文案。
	"llm_status_unconfigured": true, "llm_status_configured": true,
	"llm_key_set_invalid": true, "llm_key_set_ok": true,
	// 识别面（P2 第十七块）：五条都是**确定性**的 ——
	// `detect_empty_dir` 唯一的机器相关处是 `root`（掩码成 `<TMP>`）；另外四条分别是
	// FastAPI 的三条校验形状与路由自己拼的那句 400 文案。值的语义由 `detect` 域自己的
	// 金标（302 例）逐条冻住。
	"detect_empty_dir": true, "detect_bad_payload": true,
	"detect_location_wrong_type": true, "detect_location_null": true,
	"detect_not_a_directory": true,
	// P3 第一块：连接写接口六条 + 会话详情四条 + 已部署详情一条。
	// 全部是**确定性**的（404 文案 / 登记行；唯一会漂的是 `created_at`，两侧同施加键掩码）。
	// 登记表读写落在临时数据目录上 —— **金标里一次真写盘都不发生在用户目录**。
	"connections_probe_unknown": true, "connections_create": true,
	"connections_list_after_create": true, "connections_patch": true,
	"connections_delete": true, "connections_list_after_delete": true,
	"sessions_unknown_detail": true, "sessions_unknown_pending": true,
	"sessions_unknown_transcript": true, "sessions_unknown_tool_output": true,
	"deployed_unknown_detail": true,
	// SSE 三条流的**未命中形状**也走逐字节（404 的三种形状各不相同：`detail` 两种文案 +
	// 一个 `error.code=-32602`）—— 命中形状走 `sseCases` 的帧序列桶。
	"sessions_unknown_events": true, "selfcheck_unknown_events": true,
	"remote_unknown_events": true,
	// P3 第十一块后半：`/api/ask` 的坏载荷（空 body → pydantic 的 422 `missing`）——
	// "端点注册了 + 校验阶段就挡住了"由它逐字节钉住。
	"ask_bad_payload": true,
}

// sseCases 走**帧序列逐条比对**（`body_kind: "sse"`）：整段 sha256 看不出帧形状哪儿变了，
// 而帧格式是冻结契约（§10.4 第 21 条）。
var sseCases = map[string]bool{
	"sse_session_events": true, "sse_session_events_after": true, "sse_session_events_empty": true,
	"sse_job_events": true, "sse_job_events_after": true, "sse_job_events_bad_last_id": true,
	"sse_remote_events": true, "sse_remote_events_after": true,
}

// envelopeCases 只比对**信封**（状态码 + Content-Type + 顶层键）：值由各自的金标冻住
// （storage / gc / connections 三域各自逐字节比对）。
var envelopeCases = map[string][]string{
	"storage":         {"home", "home_source", "pointer", "default_home", "rows", "junk_count", "junk_size"},
	"storage_cleanup": {"ok", "dry_run", "freed", "freed_human", "removed", "skipped", "message"},
	"sessions_gc":     {"kept", "max_age_days", "removed_orphans", "removed_sessions"},
	// 设置面：值是 settings 域自己的金标冻住的，这里只比信封（含 web.py 额外塞的 `version`）。
	"settings":             {"config_path", "groups", "scopes", "version"},
	"settings_after_patch": {"config_path", "groups", "scopes", "version"},
	// 能力面：**值**由 `capabilities` 域自己的金标逐条冻住（29 组用例），这里只比信封 ——
	// 表里的 host / container_env / kb 段落取决于**跑测试这台机器**（金标里连 `host.kernel`、
	// `kb.cases` 都是真机状态），逐字节比会在换台机器时假红。
	"capabilities": {"protocol", "engine", "host", "container", "container_env", "forms",
		"services", "toolchains", "llm", "kb", "generated_at", "cache_ttl_s", "from_cache",
		"capabilities_missing"},
	// 多目标矩阵：值是 connections 域 `collect` 组 + capabilities 域冻住的。
	"connections_capabilities": {"names", "dimensions", "by_remote", "errors"},
	// meta（P2 第十四块）：body 里 `entries` / `advanced` / `session_kinds` /
	// `capabilities` 是**静态字面量**、`templates` 段由 templates 域自己冻住 ——
	// 这两半都由 `TestMetaBodyMatchesGoldenSegments` 逐字节比对；`container_env` 是
	// **真机探测**（闸门关着时是"未探测"形状）、`version` 每次 bump 都变，所以这一条
	// 在信封桶里只比顶层键（外加 `TestMetaKeepsKeyOrder` 盯键序）。
	"meta": {"version", "entries", "advanced", "session_kinds", "templates",
		"container_env", "capabilities"},
	// 引擎分发包（P2 第十九块）：**值**由 `packaging` 域自己的金标逐条冻住
	// （候选顺序 / `size_mb` 舍入 / `version_of` 的四种失败形状），这里只比顶层键 ——
	// `candidates` 是**这台机器**的路径清单（沙盒里没有 `dist/`，开发机上有），
	// 逐字节比必然假红。
	"remote_bundle": {"found", "path", "version", "size_mb", "candidates", "hint"},
	// 诊断包（P3 第一块）：**值**全是这台机器的状态（宿主 / 平台 / 内核 / 工具链 / 会话摘要），
	// 逐字节比必然换台机器就假红 —— 这里只比顶层三键。
	// "文件都在 + 脱敏没漏" 那两件事由 `TestGoldenHTTP` 里随信封桶走的两条断言与
	// `TestDiagnosticsNeverEchoesTheKey` 正面盯住（值本身由 diag 域自己的金标冻住）。
	"diagnostics_after_key_write": {"meta", "missing", "files"},
}

// notYet 这一轮**明确没接线**的端点 + 原因（挂在哪个还没迁的模块上）。
var notYet = map[string]string{
	"capabilities":               "已迁 → 见 envelopeCases（值是 capabilities 域自己的金标）",
	"llm_status_unconfigured":    "已迁（逐字节比对：`config_path` 掩码成 `<TMP>/config.toml`；值由 llm 域自己的金标冻住）",
	"llm_status_configured":      "已迁（逐字节比对：写完 key 之后的读回，**永不回显完整 key**）",
	"llm_key_set_invalid":        "已迁（逐字节比对：400 + 原样文案 `key 不能为空`）",
	"llm_key_set_ok":             "已迁（逐字节比对：写 config.toml → 掩码 key_hint + saved 三件套）",
	"settings":                   "已迁 → 见 envelopeCases",
	"settings_patch_unknown_key": "已迁（400 文案逐字节比对）",
	"settings_patch_empty":       "已迁（400 文案逐字节比对）",
	"settings_patch_ok":          "已迁（金标里这条其实回 400：请求体用 `key` 而非 `path`）",
	"settings_after_patch":       "已迁 → 见 envelopeCases",
	"connections_capabilities":   "已迁 → 见 envelopeCases（本机列 + 空登记表）",
	// P3 第一块：六条 connectors 写接口全部接上（真 `internal/connections` + 真生产装配
	// `SystemConnections`）。值由 connections 域自己的金标逐条冻住；这里逐字节比
	// 状态码 + 文案 + `created_at` 掩码后的登记行。
	"connections_probe_unknown":     "已迁（逐字节比对：404 + `没有这个连接：nope（没有这个目标：nope。已登记：（还没有任何目标））` —— 未登记时**一步都不探测**）",
	"connections_create":            "已迁（逐字节比对：真写临时 `remotes.json` → 回登记行 + `auth=agent`）",
	"connections_list_after_create": "已迁（逐字节比对：写-读闭环）",
	"connections_patch":             "已迁（逐字节比对：改端口 → `notes` 那句「地址变了…重新测试连接」+ `item` 全字段）",
	"connections_delete":            "已迁（逐字节比对：回 `ok=true` + 空登记表）",
	"connections_list_after_delete": "已迁（逐字节比对：删完是空表）",
	"diagnostics_after_key_write":   "已迁 → 见 envelopeCases（诊断包的值是这台机器的状态；另加一条 `config.redacted.toml` 的明文 key 反查）",
	"sessions_unknown_detail":       "已迁（逐字节比对：404 `会话不存在` —— 活会话三分支里「都没有」那条）",
	"sessions_unknown_pending":      "已迁（逐字节比对：404 `会话不存在`）",
	"sessions_unknown_transcript":   "已迁（逐字节比对：404 `无回放轨迹` —— 会话目录里没有 transcript.jsonl）",
	"sessions_unknown_tool_output":  "已迁（逐字节比对：404 + 「只有命令类工具会落盘全文」那句原样文案）",
	"sessions_unknown_events":       "已迁（逐字节比对：404 `会话不存在`；**有限帧序列**见 `sse_session_*`）",
	"deployed_unknown_detail":       "已迁（逐字节比对：404 `没有这个项目：nope`）",
	"meta":                          "已迁 → 见 envelopeCases（+ TestMetaBodyMatchesGoldenSegments 逐字节比 entries/advanced/session_kinds/capabilities/templates 五段、TestMetaKeepsKeyOrder 盯键序）",
	"templates":                     "已迁（逐字节比对；default_root 里的 HOME 掩码后比）",
	"template_preview_mysql":        "已迁（逐字节比对：模板不存在以外的那条成功路）",
	"template_preview_unknown":      "已迁（404 + 原样文案 `模板不存在：nope`）",
	"remote_bundle":                 "已迁 → 见 envelopeCases（值由 packaging 域自己的金标冻住；候选清单是这台机器的路径）",
	"selfcheck_unknown_events":      "已迁（逐字节比对：404 `自检任务不存在`；**有限帧序列**见 `sse_job_*`）",
	"remote_unknown_events":         "已迁（逐字节比对：404 + 原样 `error.code=-32602` 形状；**有限帧序列**见 `sse_remote_*`）",
	// P2 第十七块：`/api/v1/detect` **接线完成**（discover 本机面 + k8s_parse 已迁）。
	// 五条用例（200 事实快照 + 三条 FastAPI 校验形状 + 一条 400 文案）都在逐字节桶里。
	"detect_empty_dir":           "已迁（逐字节比对：`root` 掩码成 `<TMP>`；事实快照的字段与顺序由 detect 域自己的金标 302 例冻住）",
	"detect_bad_payload":         "已迁（逐字节比对：FastAPI 的 422 `missing` 形状 —— 空 body 不落进「识别失败」那条路）",
	"detect_location_wrong_type": "已迁（逐字节比对：422 `string_type`；`input` 就是请求体里那个值）",
	"detect_location_null":       "已迁（逐字节比对：`null` 也算类型不对 → 422 `string_type`）",
	"detect_not_a_directory":     "已迁（逐字节比对：400 + 原样文案 `只能识别本机已存在的目录：…`，**不是** FastAPI 的 detail 形状）",
	// P3 第一块：SSE 三条活流的**有限帧序列**（`sse_*` 桶逐帧比对）。
	"sse_session_events":         "已迁（帧序列逐条比对：`id: N` + `data: <Python 默认分隔符的 JSON>` + 空行）",
	"sse_session_events_after":   "已迁（帧序列比对：`Last-Event-ID: 1` → 只补发 seq > 1 的帧）",
	"sse_session_events_empty":   "已迁（帧序列比对：已结束 + 空队列 → **零帧**）",
	"sse_job_events":             "已迁（帧序列比对：2 条 progress + 1 条 job_done）",
	"sse_job_events_after":       "已迁（帧序列比对：`Last-Event-ID: 2` → 只补发 job_done）",
	"sse_job_events_bad_last_id": "已迁（帧序列比对：非数字 `Last-Event-ID` 按 0 处理）",
	"sse_remote_events":          "已迁（帧序列比对：3 条事件 + **没有 id: 行**的 `_remote_done` 收尾帧）",
	"sse_remote_events_after":    "已迁（帧序列比对：`?after=1` 只补发 seq>1，而 `seq=0` 的事件**不参与过滤**照样补发）",
	// P3 第十一块后半：`/api/ask` **接线完成**（`Deps.Ask` + 路由 + `internal/web/ask.go`）。
	// 这一条金标用例只是**坏载荷**（空 body → pydantic 的 422 `missing`）——
	// 它证明"端点注册了、而且在校验阶段就挡住了"；**整条链**的契约由新金标域 `ask`
	// （29 例：状态码 + 成功响应键序 + 400/409 文案 + calls）与 `acceptance/311` 冻住。
	"ask_bad_payload": "已迁（逐字节比对：FastAPI 的 422 `missing` 形状 —— 空 body 不落进业务分支；整条链见金标域 `ask` 与 acceptance/311）",
}

// detectNotWiredReason 是 `/api/v1/detect` 这一轮**不接线**的理由（两条用例共用）。
//
// 注意它**不能以"已迁"开头**：`notYet` 里以"已迁"开头的条目会被下面那条守卫要求
// "必须真的落在 exactCases / envelopeCases 里"（P2 第十一块补的洞）。
const detectNotWiredReason = "intake 形态识别面已迁（internal/intake: locations/stack_detect/" +
	"deploy_detect + `detect` 金标域 220 例），但端点的实现落在**未迁**的 " +
	"intake/discover.prepare_project + facts_of（本机目录事实推导）→ 仍不注册"

// ── 小工具 ───────────────────────────────────────────────────────────────────

// patchTmpLocation 把用例里的 `<TMP>` 占位符换成**本测试自己的**临时目录
// （http regen 在参考侧做的是同一件事，见那里的 `body_of`）。
func patchTmpLocation(cases *pyjson.Object, root string) {
	for _, raw := range golden.Arr(cases, "requests") {
		body := golden.Obj(golden.Value(golden.Obj(raw), "json"))
		if body == nil {
			continue
		}
		if text, ok := body.Get("location"); ok {
			if value, ok := text.(string); ok && strings.Contains(value, "<TMP>") {
				body.Set("location", strings.ReplaceAll(value, "<TMP>", root))
			}
		}
	}
}

func call(t *testing.T, handler http.Handler, c *pyjson.Object, token string) (int, string, string) {
	t.Helper()
	method := golden.Str(c, "method")
	path := golden.Str(c, "path")
	var payload *strings.Reader
	if body := golden.Obj(golden.Value(c, "json")); body != nil {
		encoded, err := pyjson.Serialize(body)
		if err != nil {
			t.Fatalf("构造请求体失败：%v", err)
		}
		payload = strings.NewReader(encoded)
	} else {
		payload = strings.NewReader("")
	}
	request := httptest.NewRequest(method, path, payload)
	// 金标的约定：**默认带 token**，只有显式写 `"auth": false` 的才是"无 token"用例。
	sendAuth := true
	if golden.Has(c, "auth") {
		sendAuth = golden.Bool(c, "auth")
	}
	if sendAuth && token != "" {
		request.Header.Set("X-DeployFix-Token", token)
	}
	if supplied := golden.Str(c, "token"); supplied != "" {
		request.Header.Set("X-DeployFix-Token", supplied)
	}
	// `headers` 是通用的一档（SSE 的 `Last-Event-ID` 补发语义靠它 —— P3 第一块）。
	if headers := golden.Obj(golden.Value(c, "headers")); headers != nil {
		for _, field := range headers.Fields() {
			if text, ok := field.Value.(string); ok {
				request.Header.Set(field.Key, text)
			}
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String()
}

func bodyOf(t *testing.T, responses *pyjson.Object, id string) *pyjson.Object {
	t.Helper()
	item := golden.Obj(golden.Value(responses, id))
	if item == nil {
		t.Fatalf("金标里没有 %s", id)
	}
	return golden.Obj(golden.Value(item, "body"))
}

func fmtString(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	value, _ := obj.Get(key)
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func floatOf(obj *pyjson.Object, key string) float64 {
	if obj == nil {
		return 0
	}
	value, _ := obj.Get(key)
	if number, ok := value.(json.Number); ok {
		parsed, _ := number.Float64()
		return parsed
	}
	return 0
}

func decodeAny(t *testing.T, body string) any {
	t.Helper()
	if strings.TrimSpace(body) == "" {
		return nil
	}
	decoded, err := pyjson.Decode([]byte(body))
	if err != nil {
		t.Fatalf("响应不是 JSON：%v\n%s", err, body)
	}
	return decoded
}

func keysOf(value any) []string {
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := []string{}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	sort.Strings(out)
	return out
}

// ── P3 第一块：# 契约对账用的小工具 ───────────────────────────────────────────

// recordingKeychain 是**记账用的假凭据库**（金标里不许碰真 OS 凭据库）。
//
// 它与 `StoreSecret` 两条缝分开：那条缝记的是"路由要不要存"，这条记的是
// "存的时候用的是哪个引用"（`connections` 域自己的金标已经冻过它的语义）。
type recordingKeychain struct{}

func (recordingKeychain) Backend() secrets.Backend { return secrets.Backend{} }
func (recordingKeychain) GetRef(string) (string, bool) {
	return "", false
}
func (recordingKeychain) SetSecret(account, secret, service string) error { return nil }
func (recordingKeychain) PurgeRef(string) bool                            { return false }

// maskKeys 取 cases.json 的 mask_keys（小写）。
func maskKeys(cases *pyjson.Object) []string {
	out := []string{}
	for _, raw := range golden.Arr(cases, "mask_keys") {
		if text, ok := raw.(string); ok {
			out = append(out, strings.ToLower(text))
		}
	}
	return out
}

// isoStampRe 与 `testdata/golden/http/regen.py` 的 `ISO_RE` 逐字一致。
var isoStampRe = regexp.MustCompile(
	`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?`)

// maskGoldenValues 复刻 http regen 的**键掩码 + ISO 掩码**（值那一半）。
//
// 为什么必须有：金标里 `created_at` 这类键已经被掩成 `<MASKED>`，而 Go 侧是实时值 ——
// 不掩就永远不等。**顺序照 regen**：先按键掩（键掩赢），再掩 ISO 时间戳。
// 掩码是幂等的（`"<MASKED>"` 再掩一次还是它），所以对已经掩好的金标无副作用。
func maskGoldenValues(text string, keys []string) string {
	for _, key := range keys {
		pattern := regexp.MustCompile(`("` + regexp.QuoteMeta(key) +
			`"\s*:\s*)(?:"[^"]*"|[-+0-9.eE]+|true|false|null)`)
		text = pattern.ReplaceAllString(text, `${1}"<MASKED>"`)
	}
	return isoStampRe.ReplaceAllString(text, "<TS>")
}

// splitSSEFrames 按**与 regen 完全相同的口径**切帧：`"\n\n"` 分隔、丢掉空串。
func splitSSEFrames(body string) []string {
	out := []string{}
	for _, frame := range strings.Split(body, "\n\n") {
		if frame != "" {
			out = append(out, frame)
		}
	}
	return out
}

func goldenStrings(values []any) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
