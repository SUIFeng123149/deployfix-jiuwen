package cli

import (
	"io"
	"sort"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/shellenv"
)

// commandRemoteAdd `cli/main.py::remote_add`（1796–1824）。
func commandRemoteAdd(deps Deps, values map[string][]string) int {
	password := flagValue(values, "password")
	passwordRef := ""
	if password {
		passwordRef = "<keychain>"
	}
	entry, err := deps.RemoteAdd(firstValue(values, "spec"), connections.AddOptions{
		Name:      firstValue(values, "name"),
		Root:      firstValue(values, "root"),
		Python:    firstValue(values, "python"),
		Identity:  firstValue(values, "identity"),
		ProxyJump: firstValue(values, "proxy_jump"),
		Tags:      values["tag"],
		Password:  passwordRef,
	})
	if err != nil {
		writeConsole(deps, "✗ 登记失败："+err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已登记 "+entry.Label()+"（凭据："+entry.Credential.Kind()+
		"｜远端根 "+entry.Root+"）\n")
	if password {
		writeConsole(deps, "密码目标：注册表里只记 keychain 引用；"+
			"真值请用 ssh-agent 或系统凭据管理器（明文不落盘）\n")
	}
	writeConsole(deps, "下一步：deployfix remote probe "+entry.Name+"（体检）\n")
	return ExitOK
}

// commandRemoteRemove `cli/main.py::remote_remove`（2035–2048）。
func commandRemoteRemove(deps Deps, values map[string][]string) int {
	name := firstValue(values, "name")
	removed, err := deps.RemoteRemove(name)
	if err != nil {
		writeConsole(deps, "✗ "+err.Error()+"\n")
		return ExitBusiness
	}
	if !removed {
		writeConsole(deps, "没有这个目标："+name+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已删除 "+name+"\n")
	return ExitOK
}

func commandRemoteProbe(deps Deps, values map[string][]string) int {
	name := firstValue(values, "name")
	timeout := intValue(values, "timeout", 30)

	results := []connections.HealthResult{}
	if name != "" {
		entry, err := deps.RemoteGet(name)
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		result, err := deps.RemoteHealth(entry, timeout)
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		if result.OK {
			if err := deps.RemoteUpdateProbe(entry.Name,
				connections.ProbeFromDict(result.Probe)); err != nil {
				writeConsole(deps, "✗ "+err.Error()+"\n")
				return ExitBusiness
			}
		}
		results = append(results, result)
	} else {
		all, err := deps.RemoteCheckAll(timeout)
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		results = all
	}

	if flagValue(values, "as_json") {
		payload := make([]any, 0, len(results))
		for _, result := range results {
			payload = append(payload, healthOrdered(result))
		}
		return writeJSON(deps, payload)
	}
	allOK := true
	for _, result := range results {
		writeConsole(deps, result.Summary()+"\n")
		if result.Advice != "" {
			writeConsole(deps, "    → "+result.Advice+"\n")
		}
		if !result.OK {
			allOK = false
		}
	}
	if len(results) == 0 {
		writeConsole(deps, "（没有可体检的目标）\n")
	}
	if allOK {
		return ExitOK
	}
	return ExitBusiness
}

func healthOrdered(result connections.HealthResult) any {
	probe := any(map[string]any{})
	if result.Probe != nil {
		probe = result.Probe
	}
	return pyjson.NewObjectFrom(
		pyjson.F("name", result.Name),
		pyjson.F("ok", result.OK),
		pyjson.F("detail", result.Detail),
		pyjson.F("advice", result.Advice),
		pyjson.F("elapsed_ms", result.ElapsedMS),
		pyjson.F("probe", probe),
	)
}

// commandRemoteCapabilities `cli/main.py::remote_capabilities`（2085–2113）。
func commandRemoteCapabilities(deps Deps, values map[string][]string) int {
	merged, err := deps.RemoteCapabilities(flagValueDefault(values, "local", true),
		intValue(values, "timeout", 30), values["name"])
	if err != nil {
		writeConsole(deps, "✗ "+err.Error()+"\n")
		return ExitBusiness
	}
	if flagValue(values, "as_json") {
		return writeJSON(deps, merged.ToDict())
	}
	names := merged.Names()
	if len(names) == 0 {
		writeConsole(deps, "没有可展示的目标（先 `deployfix remote add …`）\n")
		return ExitOK
	}
	table := RichTable{
		Title:      "能力矩阵（yes/no/unknown）",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns:    []RichColumn{{Header: "维度"}},
	}
	for _, item := range names {
		table.Columns = append(table.Columns, RichColumn{Header: item})
	}
	for _, dimension := range connections.Dimensions {
		row := merged.Row(dimension)
		cells := []string{dimension}
		for _, item := range names {
			cells = append(cells, pyStrOr(row[item], "unknown"))
		}
		table.Rows = append(table.Rows, cells)
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	for _, item := range sortedErrorKeys(merged.Errors) {
		writeConsole(deps, "⚠ "+item+"："+merged.Errors[item]+"\n")
	}
	return ExitOK
}

func sortedErrorKeys(errors map[string]string) []string {
	out := make([]string, 0, len(errors))
	for key := range errors {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func systemRemote(deps *Deps, ctx systemFacts) {
	connectionDeps := connections.System()
	options := connections.Options{Environ: ctx.ConnectionsEnv}

	deps.RemoteAdd = func(spec string, add connections.AddOptions) (connections.Entry, error) {
		return connectionDeps.AddRemote(spec, add, options)
	}
	deps.RemoteGet = func(name string) (connections.Entry, error) {
		return connectionDeps.GetRemote(name, options)
	}
	deps.RemoteRemove = func(name string) (bool, error) {
		return connectionDeps.RemoveRemote(name, options)
	}
	deps.RemoteEntries = func() ([]connections.Entry, error) {
		registry, err := connectionDeps.LoadRegistry(options)
		if err != nil {
			return nil, err
		}
		out := make([]connections.Entry, 0, len(registry))
		for _, entry := range registry {
			out = append(out, entry)
		}
		return out, nil
	}
	deps.RemoteHealth = func(entry connections.Entry,
		timeout int) (connections.HealthResult, error) {
		return connectionDeps.CheckHealth(entry, timeout), nil
	}
	deps.RemoteCheckAll = func(timeout int) ([]connections.HealthResult, error) {
		return connectionDeps.CheckAll(options, connections.CheckAllOptions{
			OnlyEnabled: true, WriteBack: true, Timeout: timeout,
		})
	}
	deps.RemoteUpdateProbe = func(name string, probe remote.ProbeResult) error {
		_, err := connectionDeps.UpdateProbe(name, probe, options)
		return err
	}
	deps.RemoteCapabilities = func(includeLocal bool, timeout int,
		names []string) (connections.MergedCapabilities, error) {
		return connectionDeps.CollectCapabilities(options, connections.CollectOptions{
			IncludeLocal: includeLocal, Timeout: timeout, RemoteNames: names,
		})
	}

	deps.RemoteSecretStatus = func(entry connections.Entry) map[string]any {
		return entry.SecretStatus(connectionDeps.KeychainImpl())
	}
	deps.RemoteEnablePasswordCredential = func(name string) (connections.Entry, error) {
		return connectionDeps.EnablePasswordCredential(name, options)
	}
	deps.RemoteKeychainPurge = func(ref string) bool {
		return connectionDeps.KeychainImpl().PurgeRef(ref)
	}
	deps.RemoteSetSecret = func(name string, secret string) (secrets.Backend, error) {
		return secrets.SystemKeychain().SetSecret(name, secret, secrets.KeychainService,
			secrets.CurrentPlatform())
	}

	keychainEnv := secrets.SystemKeychain()
	keychainEnv.Which = shellenv.LookPath
	deps.RemoteKeychain = func() secrets.KeychainEnv { return keychainEnv }
	deps.WhichCommand = shellenv.LookPath
	deps.EngineBundlePath = func() (string, bool) {
		pkg := packaging.System()
		extra := append([]string{},
			pkg.GlobDescending("dist/artifacts", "deployfix-engine-*.zip")...)
		extra = append(extra, pkg.GlobDescending("dist/gobuild", "deployfix-engine-*.zip")...)
		result := pkg.FindEngineBundle(packaging.FindOptions{Extra: extra})
		if found, _ := result.Get("found"); found == true {
			if path, ok := result.Get("path"); ok {
				if text, isText := path.(string); isText && text != "" {
					return text, true
				}
			}
		}
		return "", false
	}

	// 环境与标准输入（`--from-env` / `--stdin`）。
	deps.EnvValue = func(name string) string { return ctx.Environ(name) }
	deps.ReadStdin = func() string {
		reader := agentstdio.System(agentstdio.SystemOptions{Version: ctx.Version}).Stdin
		if reader == nil {
			return ""
		}
		raw, err := io.ReadAll(reader)
		if err != nil {
			return ""
		}
		return string(raw)
	}

	deps.RemoteDeploy = func(entry connections.Entry,
		deployOptions connections.DeployOptions) connections.RemoteDeployResult {
		return connectionDeps.DeployEntry(entry, deployOptions, connections.DeployWiring{})
	}
}
