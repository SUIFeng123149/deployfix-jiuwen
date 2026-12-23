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

// ── `remote *`（`cli/main.py` 1796–2113）──────────────────────────────────────
//
// 本批接的是**四条不需要真 ssh 也能走完装配链**的：`add` / `remove` / `probe` /
// `capabilities`。三条**如实留在册**（`secret` / `doctor` / `deploy`）：
// 它们要的是凭据库的三个动作 + 本机 SSH/askpass 体检 + 远程部署链（真 ssh + 事件直播 +
// 审批策略），`internal/connections` 那一侧**判据层是齐的**（金标域 `remotedeploy` 27 例、
// `acceptance/36` 真机跑过），欠的是**本轨的时间预算**，不是判据层缺东西 ——
// 详见 docs_section 的"如实留档"一节（**不许**写成"等哪条轨的哪块"）。
//
// 一处**如实差异（登记在 docs_section）**：`--json` 那一档参考实现走 `json.dumps` 的
// **插入序**，Go 侧 `HealthResult.ToDict()` 交回 `map[string]any`（没有插入序）⇒
// 本层按**字段声明序**现拼保序对象（嵌套的 `probe` 仍是 map，按 `pyjson.Indent` 的
// 键排序输出）。这样同一台机器两次跑的输出**逐字节一致**。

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

// commandRemoteProbe `cli/main.py::remote_probe`（2051–2082）。
//
// 退出码是这一条的要点：**全部目标可达 = 0，否则 1**（`all([])` 也是 True ⇒ 一个目标都没有
// 时回 0，并多打一句"（没有可体检的目标）"）。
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

// healthOrdered 按 `HealthResult.ToDict()` 的**字段声明序**折成保序对象（`--json` 那一档）。
//
// 参考实现是 `r.to_dict()` → `json.dumps`（Python dict 的插入序）；Go 侧
// `HealthResult.ToDict()` 交回 `map[string]any`（没有插入序）⇒ 这里按同一份字段序现拼，
// 保证同一台机器两次跑的输出**逐字节一致**（嵌套的 `probe` 仍是 map，按排序输出）。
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
	// `local: bool = typer.Option(True, "--local/--no-local")` ⇒ **不给就是 True**。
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

// sortedErrorKeys 按**键排序**遍历能力矩阵的 `errors`（Python `dict` 是插入序；
// Go 的 map 没有插入序 ⇒ 排序是唯一确定的口径，登记在 docs_section）。
func sortedErrorKeys(errors map[string]string) []string {
	out := make([]string, 0, len(errors))
	for key := range errors {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// systemRemote 装配 `remote add|remove|probe|capabilities` 的八条钩子
// （判据层 `internal/connections`）。
//
// 三处口径与 `System()` 里那条既有的 `ListRemotes` **同源**：同一个 `connections.System()`
// （纯构造、无副作用）、同一份 `Options{Environ: ConnectionsEnv}` ——
// 分开造两份就会出现"`remote list` 看得见、`remote probe` 看不见"这种最难查的错。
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
		// 参考实现：`cx.update_probe(entry.name, cx.probe_from_dict(results[0].probe))`
		// —— `UpdateProbe` 交回 `(Entry, error)`，本层只关心错误。
		_, err := connectionDeps.UpdateProbe(name, probe, options)
		return err
	}
	deps.RemoteCapabilities = func(includeLocal bool, timeout int,
		names []string) (connections.MergedCapabilities, error) {
		return connectionDeps.CollectCapabilities(options, connections.CollectOptions{
			IncludeLocal: includeLocal, Timeout: timeout, RemoteNames: names,
		})
	}

	// ── 第十二批 · S 轨：`remote secret` / `remote doctor` / `remote deploy` ─────────
	//
	// **同一份** `connectionDeps` / `options`（上面那两行）—— 分开造第二份就会出现
	// "`remote list` 看得见、`remote secret status` 看不见"这种最难查的错。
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
		// `keychain.set_secret(account, secret, service=SERVICE)`：**同一份生产原语**
		//（`connections.systemKeychain` 就是这三行的包装）—— 这里直接用它的下层是为了
		// 拿回 `Backend`（"存进了哪个后端"那句用户可见文案要用它）。
		return secrets.SystemKeychain().SetSecret(name, secret, secrets.KeychainService,
			secrets.CurrentPlatform())
	}

	// `remote doctor` 的体检面：凭据库那一层的 `KeychainEnv`。
	//
	// ⚠ 必须把 `Which` 接上（`secrets.SystemKeychain()` 交回的那一份是 **nil**）：
	// `Backend()` 靠它问"这台机器有没有 `secret-tool` / `security`"，缺了就会把
	// **有 keyring 的 Linux 机器**误报成 `libsecret 不可用`（见 `run_remote_doctor.go` 文件头）。
	keychainEnv := secrets.SystemKeychain()
	keychainEnv.Which = shellenv.LookPath
	deps.RemoteKeychain = func() secrets.KeychainEnv { return keychainEnv }
	deps.WhichCommand = shellenv.LookPath
	deps.EngineBundlePath = func() (string, bool) {
		// ⚠ **2026-10-08 修**：这里原来**逐字照抄**参考实现那句
		// `Path("dist/build/engine") if Path("dist/build/engine").exists() else None`
		// —— 于是 Go 发行链**永远找不到自己的产物**：
		//   · `internal/packaging.FindEngineBundle` 的默认搜索只覆盖
		//     `dist/artifacts/deployfix-engine-<版本>.zip` 与老布局 `dist/engine[.zip]`
		//     （**该默认搜索被金标域 `packaging` 24 条用例逐字冻结，不能动**）；
		//   · 而 Go 链的产物落在 **`dist/gobuild/deployfix-engine-<版本>.zip`**
		//     （`_scratch/round_batch16/blockD/build_engine_release.sh`）。
		// 正确做法是用那条**已存在的扩展缝** `FindOptions.Extra`（它的语义就是
		// "再加几个候选"，且 `UseRoots=false` 时默认搜索照常跑）—— 不去改被冻结的默认搜索。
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
		// `sys.stdin.read()`：读**进程标准输入**。本层不许 import `os`（源码守卫），
		// 所以借 `internal/agentstdio` 的 `Deps.Stdin`（**全树唯一**一处把标准输入
		// 交出来的地方：它那一层就是 `os.Stdin`）。
		//
		// ⚠ 两处如实登记（docs_section）：① 它是"借"来的原语（语义上属于凭据层）；
		// ② `agentstdio.System` 要求 `Version`（**实测踩到**：不传就当场 panic，
		// 那条 panic 是 `acceptance/61` ⑤.7 抓到的）⇒ 这里把机器事实传进去。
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

	// `remote deploy`：`DeployEntry` 自己做 `entry.target(with_secret=True)` 那一步
	//（凭据库的注入面在 connections 上）；`DeployWiring` 留空 = **真 ssh** 那条路。
	deps.RemoteDeploy = func(entry connections.Entry,
		deployOptions connections.DeployOptions) connections.RemoteDeployResult {
		return connectionDeps.DeployEntry(entry, deployOptions, connections.DeployWiring{})
	}
}
