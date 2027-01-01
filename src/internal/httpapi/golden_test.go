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

func TestGoldenHTTP(t *testing.T) {
	cases, expected, err := golden.Load("http")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	token := golden.Str(cases, "token")
	responses := golden.Obj(golden.Value(expected, "responses"))
	root := t.TempDir()

	healthBody := bodyOf(t, responses, "health")
	version := fmtString(healthBody, "version")
	protocol := int(floatOf(healthBody, "protocol"))

	indexPath := filepath.Join(golden.Root(), "internal", "webstatic", "static", "index.html")

	capsDeps := capabilities.System(capabilities.SystemOptions{
		Version: version,
		Home:    root,
		State:   capabilities.NewBuildState(),
		GateEnv: func(string) string { return "" },
	})

	intakeDeps := intake.System(intake.SystemOptions{
		GateEnv: func(string) string { return "" },
	})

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

	cxDeps := connections.System()
	cxDeps.AppDir = func() string { return filepath.Join(root, "deployfix-home") }
	cxDeps.Environ = func() map[string]string { return map[string]string{} }
	cxDeps.Keychain = recordingKeychain{}
	connectionsWiring := httpapi.SystemConnections(cxDeps, func(string) string { return "" })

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

	deployedEnv := deployed.SystemEnv(filepath.Join(root, "deployfix-home"))

	// 会话面：真 `internal/store`（临时 sessions.db）。
	sessionStore, err := store.Open(filepath.Join(root, "sessions.db"))
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	t.Cleanup(func() { _ = sessionStore.Close() })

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
		Capabilities: func(refresh bool) (any, error) {
			useCache := !refresh
			return capabilities.Build(capsDeps, capabilities.BuildOptions{UseCache: &useCache}), nil
		},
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
		MetaTemplates: func() ([]any, error) {
			return intakeDeps.Templates.Catalog()
		},
		Detect: func(location string) (any, error) { return intakeDeps.DetectProject(location) },
		Bundle: func() (any, error) {
			return packaging.System().FindEngineBundle(packaging.FindOptions{}), nil
		},
		ContainerEnvSummary: func() any { return capsDeps.ContainerEnv() },
		Templates: func() ([]any, error) {
			return intakeDeps.TemplateRows(nil)
		},
		TemplatePreview: func(key string) (any, error) { return intakeDeps.Preview(key) },
		LLMStatus:       func() any { return llmDeps.Status() },
		LLMSetKey: func(apiKey, provider any) (any, error) {
			return llmDeps.SetKey(apiKey, provider)
		},
		Connections: connectionsWiring,
		Diagnostics: func(withSelfcheck bool, sessions int, anonymize bool) (*diag.Bundle, error) {
			return diagDeps.Collect(diag.CollectOptions{Config: nil, WithSelfcheck: withSelfcheck,
				Sessions: sessions, Anonymize: anonymize}), nil
		},
		DeployedDetail: func(itemID string) (map[string]any, bool) {
			return deployedEnv.Detail(itemID)
		},
		Sessions:       sessionStore,
		SessionFiles:   func(sessionID string) string { return filepath.Join(root, "sessions", sessionID) },
		LiveSession:    func(string) (any, bool) { return nil, false },
		SessionFacts:   func(string) (any, bool) { return nil, false },
		SessionPending: func(string) (any, bool) { return nil, false },
		SessionEvents: func(sessionID string) (*httpapi.EventQueue, bool) {
			queue, ok := sseQueues[sessionID]
			return queue, ok
		},
		SelfcheckJobs: selfcheckJobs,
		RemoteEvents: func(bridgeID string) (*httpapi.RemoteStream, bool) {
			stream, ok := remoteStreams[bridgeID]
			return stream, ok
		},
		Ask: func(body *pyjson.Object) (any, error) {
			return nil, errors.New("金标里的 /api/ask 用例是坏载荷 —— " +
				"它不该走到业务层（路由字段校验漏了？）；整条链见 acceptance/311")
		},
	})
	handler := server.Handler()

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
			if id == "protocol" {
				gotCanon = strings.ReplaceAll(gotCanon, strconv.Itoa(4242), `"<MASKED>"`)
			}
			if id == "templates" {
				gotCanon = maskHome(gotCanon)
				gotCanon = secretBoolRe.ReplaceAllString(gotCanon, `"secret":"<REDACTED>"`)
			}
			if strings.HasPrefix(id, "llm_") {
				gotCanon = maskConfigPath(gotCanon, llmConfigPath)
			}
			if id == "detect_empty_dir" {
				gotCanon = strings.ReplaceAll(gotCanon, root, "<TMP>")
			}
			gotCanon = maskGoldenValues(gotCanon, maskKeys(cases))
			if gotCanon != wantCanon {
				t.Errorf("%s 响应体不一致\n  参考: %s\n  Go  : %s", id, wantCanon, gotCanon)
			}
		case sseCases[id]:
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
				if strings.Contains(body, "sk-golden-0123456789abcdef") {
					t.Error("诊断包里出现了明文 API key（脱敏失效）")
				}
				if !strings.Contains(body, "config.redacted.toml") {
					t.Error("诊断包里必须有 config.redacted.toml（脱敏配置文件）")
				}
			}
		case notYet[id] != "":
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

var secretBoolRe = regexp.MustCompile(`"secret":(?:true|false)`)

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

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var exactCases = map[string]bool{
	"health_without_token": true, "health": true, "protocol": true,
	"settings_without_token": true, "settings_wrong_token": true,
	"deployed_without_token": true, "sessions_without_token": true,
	"sessions_empty": true, "connections_empty": true, "deployed": true,
	"unknown_route":              true,
	"settings_patch_unknown_key": true, "settings_patch_empty": true,
	"settings_patch_ok": true,
	"templates":         true, "template_preview_mysql": true, "template_preview_unknown": true,
	"llm_status_unconfigured": true, "llm_status_configured": true,
	"llm_key_set_invalid": true, "llm_key_set_ok": true,
	"detect_empty_dir": true, "detect_bad_payload": true,
	"detect_location_wrong_type": true, "detect_location_null": true,
	"detect_not_a_directory":    true,
	"connections_probe_unknown": true, "connections_create": true,
	"connections_list_after_create": true, "connections_patch": true,
	"connections_delete": true, "connections_list_after_delete": true,
	"sessions_unknown_detail": true, "sessions_unknown_pending": true,
	"sessions_unknown_transcript": true, "sessions_unknown_tool_output": true,
	"deployed_unknown_detail": true,
	"sessions_unknown_events": true, "selfcheck_unknown_events": true,
	"remote_unknown_events": true,
	"ask_bad_payload":       true,
}

var sseCases = map[string]bool{
	"sse_session_events": true, "sse_session_events_after": true, "sse_session_events_empty": true,
	"sse_job_events": true, "sse_job_events_after": true, "sse_job_events_bad_last_id": true,
	"sse_remote_events": true, "sse_remote_events_after": true,
}

var envelopeCases = map[string][]string{
	"storage":              {"home", "home_source", "pointer", "default_home", "rows", "junk_count", "junk_size"},
	"storage_cleanup":      {"ok", "dry_run", "freed", "freed_human", "removed", "skipped", "message"},
	"sessions_gc":          {"kept", "max_age_days", "removed_orphans", "removed_sessions"},
	"settings":             {"config_path", "groups", "scopes", "version"},
	"settings_after_patch": {"config_path", "groups", "scopes", "version"},
	"capabilities": {"protocol", "engine", "host", "container", "container_env", "forms",
		"services", "toolchains", "llm", "kb", "generated_at", "cache_ttl_s", "from_cache",
		"capabilities_missing"},
	// 多目标矩阵：值是 connections 域 `collect` 组 + capabilities 域冻住的。
	"connections_capabilities": {"names", "dimensions", "by_remote", "errors"},
	"meta": {"version", "entries", "advanced", "session_kinds", "templates",
		"container_env", "capabilities"},
	"remote_bundle":               {"found", "path", "version", "size_mb", "candidates", "hint"},
	"diagnostics_after_key_write": {"meta", "missing", "files"},
}

var notYet = map[string]string{
	"capabilities":                  "已迁 → 见 envelopeCases（值是 capabilities 域自己的金标）",
	"llm_status_unconfigured":       "已迁（逐字节比对：`config_path` 掩码成 `<TMP>/config.toml`；值由 llm 域自己的金标冻住）",
	"llm_status_configured":         "已迁（逐字节比对：写完 key 之后的读回，**永不回显完整 key**）",
	"llm_key_set_invalid":           "已迁（逐字节比对：400 + 原样文案 `key 不能为空`）",
	"llm_key_set_ok":                "已迁（逐字节比对：写 config.toml → 掩码 key_hint + saved 三件套）",
	"settings":                      "已迁 → 见 envelopeCases",
	"settings_patch_unknown_key":    "已迁（400 文案逐字节比对）",
	"settings_patch_empty":          "已迁（400 文案逐字节比对）",
	"settings_patch_ok":             "已迁（金标里这条其实回 400：请求体用 `key` 而非 `path`）",
	"settings_after_patch":          "已迁 → 见 envelopeCases",
	"connections_capabilities":      "已迁 → 见 envelopeCases（本机列 + 空登记表）",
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
	"detect_empty_dir":              "已迁（逐字节比对：`root` 掩码成 `<TMP>`；事实快照的字段与顺序由 detect 域自己的金标 302 例冻住）",
	"detect_bad_payload":            "已迁（逐字节比对：FastAPI 的 422 `missing` 形状 —— 空 body 不落进「识别失败」那条路）",
	"detect_location_wrong_type":    "已迁（逐字节比对：422 `string_type`；`input` 就是请求体里那个值）",
	"detect_location_null":          "已迁（逐字节比对：`null` 也算类型不对 → 422 `string_type`）",
	"detect_not_a_directory":        "已迁（逐字节比对：400 + 原样文案 `只能识别本机已存在的目录：…`，**不是** FastAPI 的 detail 形状）",
	"sse_session_events":            "已迁（帧序列逐条比对：`id: N` + `data: <Python 默认分隔符的 JSON>` + 空行）",
	"sse_session_events_after":      "已迁（帧序列比对：`Last-Event-ID: 1` → 只补发 seq > 1 的帧）",
	"sse_session_events_empty":      "已迁（帧序列比对：已结束 + 空队列 → **零帧**）",
	"sse_job_events":                "已迁（帧序列比对：2 条 progress + 1 条 job_done）",
	"sse_job_events_after":          "已迁（帧序列比对：`Last-Event-ID: 2` → 只补发 job_done）",
	"sse_job_events_bad_last_id":    "已迁（帧序列比对：非数字 `Last-Event-ID` 按 0 处理）",
	"sse_remote_events":             "已迁（帧序列比对：3 条事件 + **没有 id: 行**的 `_remote_done` 收尾帧）",
	"sse_remote_events_after":       "已迁（帧序列比对：`?after=1` 只补发 seq>1，而 `seq=0` 的事件**不参与过滤**照样补发）",
	"ask_bad_payload":               "已迁（逐字节比对：FastAPI 的 422 `missing` 形状 —— 空 body 不落进业务分支；整条链见金标域 `ask` 与 acceptance/311）",
}

const detectNotWiredReason = "intake 形态识别面已迁（internal/intake: locations/stack_detect/" +
	"deploy_detect + `detect` 金标域 220 例），但端点的实现落在**未迁**的 " +
	"intake/discover.prepare_project + facts_of（本机目录事实推导）→ 仍不注册"

// ── 小工具 ───────────────────────────────────────────────────────────────────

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

func maskGoldenValues(text string, keys []string) string {
	for _, key := range keys {
		pattern := regexp.MustCompile(`("` + regexp.QuoteMeta(key) +
			`"\s*:\s*)(?:"[^"]*"|[-+0-9.eE]+|true|false|null)`)
		text = pattern.ReplaceAllString(text, `${1}"<MASKED>"`)
	}
	return isoStampRe.ReplaceAllString(text, "<TS>")
}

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
