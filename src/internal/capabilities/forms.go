package capabilities

import (
	"deployfix/src/internal/pyjson"
)

func Forms(deps HostDeps, env any, osName string, isWSL bool, container any, composeOK bool,
	services any, toolchains any) *pyjson.Object {
	deps = deps.require()
	platformWinNative := osName == "windows" && !isWSL
	platformLocal := osName == "linux" || osName == "darwin" || isWSL || platformWinNative
	usable := toolchainsUsable(toolchains)
	daemon := truthy(asTable(container).get("daemon"))
	systemd := truthy(asTable(services).get("systemd"))
	return pyjson.NewObjectFrom(
		pyjson.F("compose", daemon && composeOK),
		pyjson.F("dockerfile", daemon),
		pyjson.F("local", platformLocal && usable),
		pyjson.F("script", platformLocal),
		pyjson.F("systemd", systemd),
		pyjson.F("helm", CLIPresent(deps, env, "helm")),
		pyjson.F("k8s", CLIPresent(deps, env, "kubectl")),
	)
}

func toolchainsUsable(toolchains any) bool {
	table := asTable(toolchains)
	for _, key := range table.keys() {
		row, ok := dictTable(table.get(key))
		if !ok {
			continue
		}
		kind, present := row.lookupOK("kind")
		if !present {
			kind = nil
		}
		if pyStr(kind) != "none" {
			return true
		}
	}
	return false
}
