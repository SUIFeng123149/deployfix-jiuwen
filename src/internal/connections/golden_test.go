package connections_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/secrets"
)

// 连接管理（登记表 / 凭据引用 / 体检 / 能力维度 / 审批桥）的金标（P1 第九包）。
//
// 三条纪律在这里：**凭据只引用不落盘**（注册表 0600，只有私钥路径与 keychain 引用）、
// **健康检查要说人话**（把 ssh 的失败翻成"下一步怎么办"；私钥权限太松要先收紧再连）、
// **补发不许造假**（`Replayable=False` 时退回 transcript 回放）。
//
// 注册表读写跑的是**真实现**（每条用例一个真临时 home）；时间/凭据库/远端探测/私钥收紧是注入的。
func TestGoldenConnections(t *testing.T) {
	cases, expected, err := golden.Load("connections")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "REGISTRY_NAME", connections.RegistryName, golden.Str(want, "REGISTRY_NAME"))
		compareJSON(t, "REGISTRY_SCHEMA", connections.RegistrySchema,
			int(golden.Int(want, "REGISTRY_SCHEMA")))
		compareJSON(t, "LOCAL_NAME", connections.LocalName, golden.Str(want, "LOCAL_NAME"))
		compareJSON(t, "DIMENSIONS", stringsToAny(connections.Dimensions),
			golden.Value(want, "DIMENSIONS"))
	})

	t.Run("normalize_name", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "normalize_name"))
		for _, raw := range golden.Arr(cases, "normalize_name_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := map[string]any{}
			name, err := connections.NormalizeName(golden.Str(c, "text"))
			if err != nil {
				got["error"] = connErrText(err)
			} else {
				got["name"] = name
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("suggest_name", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "suggest_name"))
		for _, raw := range golden.Arr(cases, "suggest_name_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := map[string]any{}
			name, err := connections.SuggestName(golden.Str(c, "spec"))
			if err != nil {
				got["error"] = connErrText(err)
			} else {
				got["name"] = name
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("password_ref", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "password_ref"))
		for _, raw := range golden.Arr(cases, "password_ref_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, connections.PasswordRefFor(golden.Str(c, "name")),
				golden.Value(want, id))
		}
	})

	t.Run("credential", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "credential"))
		for _, raw := range golden.Arr(cases, "credential_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			var credential connections.Credential
			if kwargs := golden.Obj(golden.Value(c, "kwargs")); kwargs != nil {
				credential = connections.Credential{
					Identity:    golden.Str(kwargs, "identity"),
					PasswordRef: golden.Str(kwargs, "password_ref"),
					UseAgent:    golden.Bool(kwargs, "use_agent"),
				}
			} else {
				credential = connections.CredentialFromDict(asMap(golden.Obj(golden.Value(c, "data"))))
			}
			compareJSON(t, id, map[string]any{"kind": credential.Kind(),
				"to_dict": credential.ToDict()}, golden.Value(want, id))
		}
	})

	t.Run("entry", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "entry"))
		for _, raw := range golden.Arr(cases, "entry_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			entry, err := connections.EntryFromDict(asMap(golden.Obj(golden.Value(c, "data"))))
			got := map[string]any{}
			if err != nil {
				// `int("abc")` 在参考实现里是 ValueError
				got["error"] = "ValueError: " + err.Error()
			} else {
				got["spec"] = entry.Spec()
				got["label"] = entry.Label()
				got["to_dict"] = entry.ToDict()
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("registry_path", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry_path"))
		for _, raw := range golden.Arr(cases, "registry_path_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			opts := connections.Options{
				// `<TMP>` 在这条组里指**共享的临时根**（regen 用整轮共用的 tmp 去替换+掩码）
				Config:  substMap(golden.Obj(golden.Value(c, "config")), root),
				Environ: substStrings(stringMap(golden.Obj(golden.Value(c, "environ"))), root),
			}
			_ = caseDir
			got := map[string]any{"path": connections.System().RegistryPath(opts)}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("registry_load", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry_load"))
		for _, raw := range golden.Arr(cases, "registry_load_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			if golden.Has(c, "file") && !isNull(c, "file") {
				writeText(t, filepath.Join(caseDir, connections.RegistryName), golden.Str(c, "file"))
			}
			deps := connections.System()
			entries, err := deps.LoadRegistry(homeOptions(caseDir))
			got := map[string]any{"entries": nil, "error": nil}
			if err != nil {
				got["error"] = connErrText(err)
			} else {
				rows := map[string]any{}
				for name, entry := range entries {
					rows[name] = entry.ToDict()
				}
				got["entries"] = rows
			}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("registry_save", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry_save"))
		for _, raw := range golden.Arr(cases, "registry_save_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			entries := map[string]connections.Entry{}
			for _, item := range golden.Arr(c, "entries") {
				entry, err := connections.EntryFromDict(asMap(golden.Obj(item)))
				if err != nil {
					t.Fatalf("%s：造条目失败：%v", id, err)
				}
				entries[entry.Name] = entry
			}
			deps := fixedDeps()
			path, err := deps.SaveRegistry(entries, homeOptions(caseDir))
			if err != nil {
				t.Fatalf("%s：写注册表失败：%v", id, err)
			}
			mode, text := readRegistry(caseDir)
			got := map[string]any{"path": path, "mode": mode, "text": text}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("registry_op", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry_op"))
		for _, raw := range golden.Arr(cases, "registry_op_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			got := runRegistryOp(t, c, caseDir)
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("get_remote", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "get_remote"))
		for _, raw := range golden.Arr(cases, "get_remote_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			writeJSON(t, filepath.Join(caseDir, connections.RegistryName),
				golden.Obj(golden.Value(c, "pre")))
			entry, err := connections.System().GetRemote(golden.Str(c, "name"), homeOptions(caseDir))
			got := map[string]any{"entry": nil, "error": nil}
			if err != nil {
				got["error"] = connErrText(err)
			} else {
				got["entry"] = entry.ToDict()
			}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("probe_from_dict", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe_from_dict"))
		for _, raw := range golden.Arr(cases, "probe_from_dict_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := connections.ProbeFromDict(asMap(golden.Obj(golden.Value(c, "data")))).ToDict()
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("list_remotes", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "list_remotes"))
		for _, raw := range golden.Arr(cases, "list_remotes_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			writeJSON(t, filepath.Join(caseDir, connections.RegistryName),
				golden.Obj(golden.Value(c, "pre")))
			rows, err := connections.System().ListRemotes(homeOptions(caseDir))
			if err != nil {
				t.Fatalf("%s：列目标失败：%v", id, err)
			}
			compareJSON(t, id, maskConn(rowsToAny(rows), root), golden.Value(want, id))
		}
	})

	t.Run("health", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "health"))
		for _, raw := range golden.Arr(cases, "health_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			entry, err := connections.EntryFromDict(asMap(golden.Obj(golden.Value(c, "entry"))))
			if err != nil {
				t.Fatalf("%s：造条目失败：%v", id, err)
			}
			calls := []any{}
			deps := caseDeps(c, &calls)
			result := deps.CheckHealth(entry, int(golden.Int(c, "timeout")))
			got := map[string]any{"result": result.ToDict(), "summary": result.Summary(),
				"keychain_calls": calls}
			got = maskConn(got, root).(map[string]any)
			detail := got["result"].(map[string]any)["detail"].(string)
			got["result"].(map[string]any)["detail"] = excPrefixRe.ReplaceAllString(detail, "${1}<ERR>: ")
			got["summary"] = excPrefixRe.ReplaceAllString(got["summary"].(string), "${1}<ERR>: ")
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("explain", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "explain"))
		for _, raw := range golden.Arr(cases, "explain_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			entry, err := connections.EntryFromDict(asMap(golden.Obj(golden.Value(c, "entry"))))
			if err != nil {
				t.Fatalf("%s：造条目失败：%v", id, err)
			}
			got := map[string]any{"text": connections.ExplainFailure(golden.Str(c, "error"), entry)}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("looks_actionable", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "looks_actionable"))
		for _, raw := range golden.Arr(cases, "looks_actionable_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, connections.LooksActionable(golden.Str(c, "error")),
				golden.Value(want, id))
		}
	})

	t.Run("check_all", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "check_all"))
		for _, raw := range golden.Arr(cases, "check_all_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			writeJSON(t, filepath.Join(caseDir, connections.RegistryName),
				golden.Obj(golden.Value(c, "pre")))
			calls := []any{}
			deps := caseDeps(c, &calls)
			results, err := deps.CheckAll(homeOptions(caseDir), connections.CheckAllOptions{
				OnlyEnabled: !golden.Has(c, "only_enabled") || golden.Bool(c, "only_enabled"),
				WriteBack:   !golden.Has(c, "write_back") || golden.Bool(c, "write_back"),
				Timeout:     30,
			})
			if err != nil {
				t.Fatalf("%s：体检失败：%v", id, err)
			}
			rows := []any{}
			for _, result := range results {
				rows = append(rows, result.ToDict())
			}
			_, text := readRegistry(caseDir)
			got := map[string]any{"results": rows, "registry": text, "keychain_calls": calls}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("dedupe", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "dedupe"))
		for _, raw := range golden.Arr(cases, "dedupe_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			events := []map[string]any{}
			for _, item := range golden.Arr(c, "events") {
				events = append(events, asMap(golden.Obj(item)))
			}
			got := connections.DedupeEvents(events, int(golden.Int(c, "since_seq")))
			compareJSON(t, id, mapsToAny(got), golden.Value(want, id))
		}
	})

	t.Run("dimensions", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "dimensions"))
		for _, raw := range golden.Arr(cases, "dimensions_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := connections.CapabilityDimensions(asMap(golden.Obj(golden.Value(c, "caps"))))
			compareJSON(t, id, stringMapAny(got), golden.Value(want, id))
		}
	})

	t.Run("toolchain_cell", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "toolchain_cell"))
		for _, raw := range golden.Arr(cases, "toolchain_cell_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := connections.ToolchainCell(asMap(golden.Obj(golden.Value(c, "toolchains"))))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("merge", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "merge"))
		for _, raw := range golden.Arr(cases, "merge_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			sources := map[string]map[string]any{}
			if spec := golden.Obj(golden.Value(c, "sources")); spec != nil {
				for _, field := range spec.Fields() {
					sources[field.Key] = asMap(golden.Obj(field.Value))
				}
			}
			merged := connections.MergeCapabilities(sources)
			rows := map[string]any{}
			for _, dimension := range golden.StrList(c, "rows") {
				rows[dimension] = stringMapAny(merged.Row(dimension))
			}
			got := map[string]any{"to_dict": merged.ToDict(), "rows": rows,
				"names": stringsToAny(merged.Names())}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("approval", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "approval"))
		for _, raw := range golden.Arr(cases, "approval_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			var decide connections.DecideFunc
			if golden.Has(c, "decide") && !isNull(c, "decide") {
				answer := golden.Bool(c, "decide")
				decide = func(map[string]any) bool { return answer }
			}
			autoAllow := !golden.Has(c, "auto_allow_tier0") || golden.Bool(c, "auto_allow_tier0")
			params := asMap(golden.Obj(golden.Value(c, "params")))
			policy := connections.MakeApprovalPolicy(decide, autoAllow)
			got := map[string]any{
				"direct":   connections.ApprovalPolicy(params, decide, autoAllow),
				"callback": policy(params),
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("resume", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "resume"))
		for _, raw := range golden.Arr(cases, "resume_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			calls := []any{}
			channel := newFakeChannel(c, &calls)
			slept := []any{}
			result := connections.ResumeSession(channel, golden.Str(c, "session_id"),
				int(golden.Int(c, "since_seq")), attemptsOf(c, 3), backoffOf(c, 0.5),
				func(seconds float64) { slept = append(slept, seconds) })
			got := map[string]any{"to_dict": result.ToDict(), "events": mapsToAny(result.Events),
				"calls": calls, "slept": slept}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("reconnect", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "reconnect"))
		for _, raw := range golden.Arr(cases, "reconnect_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			opened := []any{}
			calls := []any{}
			slept := []any{}
			var target remote.Target
			if entrySpec := golden.Obj(golden.Value(c, "entry")); entrySpec != nil {
				entry, err := connections.EntryFromDict(asMap(entrySpec))
				if err != nil {
					t.Fatalf("%s：造条目失败：%v", id, err)
				}
				target = entry.Target(true, caseDeps(c, &calls).KeychainImpl())
			} else {
				parsed, err := remote.ParseTarget(golden.Str(c, "spec"))
				if err != nil {
					t.Fatalf("%s：解析目标失败：%v", id, err)
				}
				target = parsed
			}
			var onApproval connections.DecideFunc
			if golden.Has(c, "on_approval") && !isNull(c, "on_approval") {
				answer := golden.Bool(c, "on_approval")
				onApproval = func(map[string]any) bool { return answer }
			}
			deps := caseDeps(c, &calls)
			out := map[string]any{"result": nil, "error": nil, "opened": opened,
				"calls": calls, "slept": slept}
			channel, result, err := deps.Reconnect(target, golden.Str(c, "session_id"),
				connections.ReconnectOptions{
					SinceSeq: int(golden.Int(c, "since_seq")),
					OpenChannel: func(item remote.Target) (connections.Channel, error) {
						opened = append(opened, item.Label())
						if len(opened) <= int(golden.Int(c, "open_fail_times")) {
							return nil, &plainError{Message: "boom"}
						}
						return newFakeChannel(c, &calls), nil
					},
					Attempts:   attemptsOf(c, 3),
					Backoff:    backoffOf(c, 0.5),
					Sleep:      func(seconds float64) { slept = append(slept, seconds) },
					OnApproval: onApproval,
				})
			if err != nil {
				out["error"] = "RemoteError: " + err.Error()
			} else {
				out["result"] = map[string]any{
					"resume":      result.ToDict(),
					"on_approval": channelApproval(channel, c),
					"close":       channel.Close(),
				}
			}
			out["opened"] = opened
			out["calls"] = calls
			out["slept"] = slept
			got := maskConn(out, root).(map[string]any)
			if text, ok := got["error"].(string); ok && text != "" {
				// 与 regen 的 `INNER_EXC_RE` 同一条规则：只掩里层那个注入异常的类名
				got["error"] = innerExcRe.ReplaceAllString(text, "${1}<ERR>: ")
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("collect", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "collect"))
		for _, raw := range golden.Arr(cases, "collect_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := caseRoot(t, root, id)
			writeJSON(t, filepath.Join(caseDir, connections.RegistryName),
				golden.Obj(golden.Value(c, "pre")))
			calls := []any{}
			deps := caseDeps(c, &calls)
			local := golden.Obj(golden.Value(c, "local_caps"))
			deps.LocalCapabilities = func(map[string]any) (map[string]any, error) {
				if local == nil {
					return nil, &plainError{Message: "本机能力表在金标里被冻结成「取不到」"}
				}
				return asMap(local), nil
			}
			merged, err := deps.CollectCapabilities(homeOptions(caseDir),
				connections.CollectOptions{
					IncludeLocal: golden.Bool(c, "include_local"),
					Timeout:      30,
					OpenChannel: func(target remote.Target) (connections.Channel, error) {
						spec := golden.Obj(golden.Value(
							golden.Obj(golden.Value(c, "channels")), target.Label()))
						calls = append(calls, map[string]any{"label": target.Label(),
							"askpass_path": target.AskpassSecret != ""})
						if spec == nil || golden.Bool(spec, "fail") {
							return nil, &plainError{Message: "boom"}
						}
						return newFakeChannelSpec(c, &calls, spec), nil
					},
					RemoteNames: remoteNames(c),
				})
			if err != nil {
				t.Fatalf("%s：合并能力表失败：%v", id, err)
			}
			rows := map[string]any{}
			for _, dimension := range golden.StrList(c, "rows") {
				rows[dimension] = stringMapAny(merged.Row(dimension))
			}
			got := map[string]any{"to_dict": merged.ToDict(), "rows": rows,
				"names": stringsToAny(merged.Names()), "opened": calls}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})
}

// ── 注入点的装配 ─────────────────────────────────────────────────────────────

// fixedDeps 时间固定、凭据库为空的注入点（写注册表用）。
func fixedDeps() connections.Deps {
	deps := connections.System()
	deps.Now = fixedClock
	deps.Monotonic = advancingClock()
	return deps
}

// caseDeps 按 case 的 facts 造注入点（时间固定 + 凭据库/探测/私钥收紧全注入）。
func caseDeps(c *pyjson.Object, calls *[]any) connections.Deps {
	deps := connections.System()
	deps.Now = fixedClock
	deps.Monotonic = advancingClock()
	deps.Keychain = &fakeKeychain{spec: golden.Obj(golden.Value(c, "keychain")), calls: calls}
	if spec := golden.Obj(golden.Value(c, "probes")); spec != nil {
		deps.Probe = func(target remote.Target) (remote.ProbeResult, error) {
			return probeFromSpec(golden.Obj(golden.Value(spec, target.Label()))), nil
		}
	} else {
		probeSpec := golden.Obj(golden.Value(c, "probe"))
		if golden.Has(c, "probe_error") {
			message := golden.Str(c, "probe_error")
			deps.Probe = func(remote.Target) (remote.ProbeResult, error) {
				return remote.ProbeResult{}, &plainError{Message: message}
			}
		} else {
			deps.Probe = func(remote.Target) (remote.ProbeResult, error) {
				return probeFromSpec(probeSpec), nil
			}
		}
	}
	if spec := golden.Obj(golden.Value(c, "ensure_key")); spec != nil {
		fixed := asMap(spec)
		deps.EnsurePrivateKey = func(string) map[string]any { return fixed }
	}
	return deps
}

// probeFromSpec 按金标里的手写事实造探测结果。
func probeFromSpec(spec *pyjson.Object) remote.ProbeResult {
	if spec == nil {
		return remote.ProbeResult{}
	}
	return remote.ProbeResult{
		Reachable:        golden.Bool(spec, "reachable"),
		OSName:           golden.Str(spec, "os"),
		Arch:             golden.Str(spec, "arch"),
		Python:           golden.Str(spec, "python"),
		PythonVersion:    golden.Str(spec, "python_version"),
		Installed:        golden.Bool(spec, "installed"),
		InstalledVersion: golden.Str(spec, "installed_version"),
		Error:            golden.Str(spec, "error"),
		Raw:              golden.Str(spec, "raw"),
	}
}

// fakeKeychain 罐头凭据库（记录调用；`fail_*` 让某一步失败）。
type fakeKeychain struct {
	spec  *pyjson.Object
	calls *[]any
}

func (f *fakeKeychain) Backend() secrets.Backend {
	if f.spec == nil {
		return secrets.Backend{Name: "libsecret", Available: true, Detail: "`secret-tool`（金标）"}
	}
	if spec := golden.Obj(golden.Value(f.spec, "backend")); spec != nil {
		return secrets.Backend{Name: golden.Str(spec, "name"),
			Available: golden.Bool(spec, "available"), Detail: golden.Str(spec, "detail")}
	}
	return secrets.Backend{Name: "libsecret", Available: true, Detail: "`secret-tool`（金标）"}
}

func (f *fakeKeychain) GetRef(ref string) (string, bool) {
	*f.calls = append(*f.calls, map[string]any{"op": "get_ref", "ref": ref})
	if f.spec != nil && golden.Has(f.spec, "fail_get") {
		return "", false
	}
	if f.spec == nil {
		return "", false
	}
	refs := golden.Obj(golden.Value(f.spec, "refs"))
	if refs == nil {
		return "", false
	}
	value := golden.Str(refs, ref)
	return value, value != ""
}

func (f *fakeKeychain) SetSecret(account, secret, service string) error {
	*f.calls = append(*f.calls, map[string]any{"op": "set_secret", "account": account,
		"service": service, "secret": secret})
	if f.spec != nil && golden.Has(f.spec, "fail_set") {
		return &plainError{Message: golden.Str(f.spec, "fail_set")}
	}
	return nil
}

func (f *fakeKeychain) PurgeRef(ref string) bool {
	*f.calls = append(*f.calls, map[string]any{"op": "purge_ref", "ref": ref})
	if f.spec != nil && golden.Has(f.spec, "fail_purge") {
		return false
	}
	return true
}

// plainError 只用来演"调用本身失败"（类型名不进契约 → 会被掩成 `<ERR>`）。
type plainError struct{ Message string }

func (e *plainError) Error() string { return e.Message }

// runRegistryOp 复刻 regen 的 `call_registry_op`（登记表的五个写操作）。
func runRegistryOp(t *testing.T, c *pyjson.Object, caseDir string) map[string]any {
	t.Helper()
	op := golden.Str(c, "op")
	calls := []any{}
	deps := caseDeps(c, &calls)
	opts := homeOptions(caseDir)
	if pre := golden.Value(c, "pre"); pre != nil {
		writeJSON(t, filepath.Join(caseDir, connections.RegistryName), golden.Obj(pre))
	}
	out := map[string]any{"error": nil, "notes": nil, "entry": nil}
	switch op {
	case "add":
		kwargs := orEmpty(golden.Obj(golden.Value(c, "kwargs")))
		entry, err := deps.AddRemote(golden.Str(c, "spec"), connections.AddOptions{
			Name:      golden.Str(kwargs, "name"),
			Root:      golden.Str(kwargs, "root"),
			Python:    golden.Str(kwargs, "python"),
			Identity:  golden.Str(kwargs, "identity"),
			ProxyJump: golden.Str(kwargs, "proxy_jump"),
			Tags:      golden.StrList(kwargs, "tags"),
			Password:  golden.Str(kwargs, "password"),
		}, opts)
		if err != nil {
			out["error"] = connErrText(err)
		} else {
			out["entry"] = entry.ToDict()
		}
	case "enable_password":
		entry, err := deps.EnablePasswordCredential(golden.Str(c, "name"), opts)
		if err != nil {
			out["error"] = connErrText(err)
		} else {
			out["entry"] = entry.ToDict()
		}
	case "update":
		entry, notes, err := deps.UpdateRemote(golden.Str(c, "name"), updateOptions(c), opts)
		if err != nil {
			out["error"] = connErrText(err)
		} else {
			out["entry"] = entry.ToDict()
			notesOut := make([]any, 0, len(notes))
			for _, note := range notes {
				notesOut = append(notesOut, note)
			}
			out["notes"] = notesOut
		}
	case "remove":
		removed, err := deps.RemoveRemote(golden.Str(c, "name"), opts)
		if err != nil {
			out["error"] = connErrText(err)
		}
		out["removed"] = removed
	case "update_probe":
		entry, err := deps.UpdateProbe(golden.Str(c, "name"),
			connections.ProbeFromDict(asMap(golden.Obj(golden.Value(c, "probe")))), opts)
		if err != nil {
			out["error"] = connErrText(err)
		} else {
			out["entry"] = entry.ToDict()
		}
	default:
		t.Fatalf("未知的 op：%s", op)
	}
	mode, text := readRegistry(caseDir)
	out["registry_mode"] = mode
	out["registry"] = text
	out["keychain_calls"] = calls
	return out
}

// updateOptions 把 case 的 `kwargs` 翻成 `UpdateOptions`（**缺键 = 不动**，与参考实现一致）。
func updateOptions(c *pyjson.Object) connections.UpdateOptions {
	kwargs := orEmpty(golden.Obj(golden.Value(c, "kwargs")))
	out := connections.UpdateOptions{}
	if kwargs.Len() == 0 {
		return out
	}
	out.NewName = golden.Str(kwargs, "new_name")
	out.Host = golden.Str(kwargs, "host")
	out.User = golden.Str(kwargs, "user")
	out.Python = golden.Str(kwargs, "python")
	if golden.Has(kwargs, "port") {
		value := int(golden.Int(kwargs, "port"))
		out.Port = &value
	}
	if golden.Has(kwargs, "root") {
		value := golden.Str(kwargs, "root")
		out.Root = &value
	}
	if golden.Has(kwargs, "identity") {
		value := golden.Str(kwargs, "identity")
		out.Identity = &value
	}
	if golden.Has(kwargs, "proxy_jump") {
		value := golden.Str(kwargs, "proxy_jump")
		out.ProxyJump = &value
	}
	if golden.Has(kwargs, "tags") {
		value := golden.StrList(kwargs, "tags")
		out.Tags = &value
	}
	if golden.Has(kwargs, "enabled") {
		value := golden.Bool(kwargs, "enabled")
		out.Enabled = &value
	}
	if golden.Has(kwargs, "password_ref") {
		value := golden.Str(kwargs, "password_ref")
		out.PasswordRef = &value
	}
	return out
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// fixedClock 固定时间（注册表里的 `updated_at`/`created_at`/`last_seen_at`）。
func fixedClock() time.Time { return time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC) }

// advancingClock 每次 +250ms（体检的 `elapsed_ms` → 固定 250）。
func advancingClock() func() time.Time {
	base := time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC)
	step := 0
	return func() time.Time {
		step++
		return base.Add(time.Duration(step) * 250 * time.Millisecond)
	}
}

func homeOptions(caseDir string) connections.Options {
	return connections.Options{Config: map[string]any{"home": caseDir}}
}

func connErrText(err error) string { return "RegistryError: " + err.Error() }

// excPrefixRe 与 regen 的 `EXC_PREFIX_RE` **同一条规则**：`TypeName: ` 前缀掩成 `<ERR>: `。
// 分隔符（行首或前面的 `：`）要**留在原位**（RE2 没有 lookbehind，所以用捕获组带上）。
var excPrefixRe = regexp.MustCompile(`(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: `)

// innerExcRe 与 regen 的 `INNER_EXC_RE` 同一条规则：**只掩里层**（前面必须是分隔符）——
// `重连失败（试了 N 次）：RuntimeError: boom` 里外层的 `RemoteError:` 要留着。
var innerExcRe = regexp.MustCompile(`([：:])[A-Za-z_*][A-Za-z0-9_.*]*: `)

// errPrefixRe 与 regen 的 `mask_err` 同一条规则：`X失败：<细节>` 的细节整段掩掉，
// **但要停在包裹用的右括号/分隔符前**（否则两侧"结构"就不一样了）。
var errMarkers = []string{"注册表读取失败", "读旧凭据失败", "写新凭据失败", "SSH 调用失败"}

func maskErrText(text string) string {
	for _, marker := range errMarkers {
		head := marker + "："
		offset := 0
		for {
			found := strings.Index(text[offset:], head)
			if found < 0 {
				break
			}
			start := offset + found + len(head)
			end := len(text)
			for _, stop := range []string{"）", "｜"} {
				if hit := strings.Index(text[start:], stop); hit >= 0 && start+hit < end {
					end = start + hit
				}
			}
			text = text[:start] + "<ERR>" + text[end:]
			offset = start + len("<ERR>")
		}
	}
	return text
}

// maskConn 与 regen 的 `mask()` 同一套：临时根 → `<TMP>`、真实 home → `<HOME>`、错误细节 → `<ERR>`。
func maskConn(value any, root string) any {
	switch x := value.(type) {
	case string:
		out := strings.ReplaceAll(x, root, "<TMP>")
		if real, err := os.UserHomeDir(); err == nil && real != "" && real != "/" {
			out = strings.ReplaceAll(out, real, "<HOME>")
		}
		return maskErrText(out)
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskConn(item, root)
		}
		return out
	case map[string]string:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskConn(item, root)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskConn(item, root))
		}
		return out
	}
	return value
}

// asMap 把金标对象折成 `map[string]any`（nil → 空表）。
func asMap(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return map[string]any{}
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// orEmpty `golden.Str`/`golden.Bool` 不接受 nil 对象 → 这里给一个空对象顶上。
func orEmpty(obj *pyjson.Object) *pyjson.Object {
	if obj == nil {
		return pyjson.NewObject()
	}
	return obj
}

// substMap 把 `<TMP>` 换成这条用例的目录（只在需要路径的组里用）。
func substMap(obj *pyjson.Object, caseDir string) map[string]any {
	out := asMap(obj)
	for key, value := range out {
		if text, ok := value.(string); ok {
			out[key] = strings.ReplaceAll(text, "<TMP>", caseDir)
		}
	}
	return out
}

func substStrings(table map[string]string, caseDir string) map[string]string {
	out := map[string]string{}
	for key, value := range table {
		out[key] = strings.ReplaceAll(value, "<TMP>", caseDir)
	}
	return out
}

// stringMap 读金标里的字符串对象（缺失 / null → nil）。
func stringMap(obj *pyjson.Object) map[string]string {
	if obj == nil {
		return nil
	}
	out := map[string]string{}
	for _, field := range obj.Fields() {
		if text, ok := field.Value.(string); ok {
			out[field.Key] = text
		}
	}
	return out
}

func stringMapAny(table map[string]string) map[string]any {
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}

func rowsToAny(rows []map[string]any) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out
}

func mapsToAny(rows []map[string]any) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func isNull(c *pyjson.Object, key string) bool {
	value, ok := c.Get(key)
	return !ok || value == nil
}

func writeText(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s 失败：%v", path, err)
	}
}

// writeJSON 写预置注册表（**逐字节与参考实现一致**：`pyjson.Indent` 保留金标对象的键序，
// 与 Python 的 `json.dumps(..., indent=2)` 同形；再显式 0644，否则 `registry_mode` 会随 umask 漂）。
func writeJSON(t *testing.T, path string, obj *pyjson.Object) {
	t.Helper()
	text, err := pyjson.Indent(orEmpty(obj), "  ")
	if err != nil {
		t.Fatalf("序列化预置注册表失败：%v", err)
	}
	writeText(t, path, text)
	_ = os.Chmod(path, 0o644)
}

// readRegistry 读回注册表（存在 → `(mode, text)`；不存在 → `(nil, "")`）。
func readRegistry(caseDir string) (any, string) {
	path := filepath.Join(caseDir, connections.RegistryName)
	info, err := os.Stat(path)
	if err != nil {
		return nil, ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, ""
	}
	return "0o" + octal(info.Mode().Perm()), string(raw)
}

func octal(mode os.FileMode) string {
	const digits = "01234567"
	value := int(mode)
	out := []byte{}
	for value > 0 {
		out = append([]byte{digits[value&7]}, out...)
		value >>= 3
	}
	if len(out) == 0 {
		return "0"
	}
	return string(out)
}

func caseRoot(t *testing.T, root, id string) string {
	t.Helper()
	path := filepath.Join(root, id)
	if err := os.MkdirAll(path, 0o777); err != nil {
		t.Fatalf("建用例目录失败：%v", err)
	}
	return path
}

var _ = json.Marshal
