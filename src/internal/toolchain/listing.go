package toolchain

import (
	"deployfix/src/internal/pyjson"
)

func ListInstalled(deps Deps, config map[string]any) ([]any, error) {
	deps.Require()
	table, err := deps.Specs.Specs()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, key := range table.Keys {
		spec := table.Items[key]
		base := ptrText(InstalledTool(deps, spec, config))
		shim := ""
		for _, candidate := range []string{
			ShimPath(deps, spec, config, ""),
			PosixJoin(ShimDir(deps, config), spec.Executable),
		} {
			if deps.FS.Exists(candidate) {
				shim = candidate
				break
			}
		}
		host := ""
		if deps.Which(spec.Executable) != "" {
			host = ptrText(HostTool(deps, spec).Version)
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("key", spec.Key),
			pyjson.F("title", spec.Title),
			pyjson.F("version", spec.Version),
			pyjson.F("installed", base),
			pyjson.F("host", host),
			pyjson.F("shim", shim),
		))
	}
	return out, nil
}

func Remove(deps Deps, key string, config map[string]any) (bool, error) {
	deps.Require()
	spec, err := deps.Specs.Get(key)
	if err != nil {
		return false, err
	}
	if spec == nil {
		return false, nil
	}
	changed := false
	if base := InstallDir(deps, spec, config); deps.FS.Exists(base) {
		_ = deps.WriteFS.RemoveAll(base)
		changed = true
	}
	candidates := []string{}
	seen := map[string]bool{}
	for _, candidate := range []string{
		ShimPath(deps, spec, config, ""),
		PosixJoin(ShimDir(deps, config), spec.Executable),
		PosixJoin(ShimDir(deps, config), spec.Executable+".cmd"),
	} {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		candidates = append(candidates, candidate)
	}
	for _, candidate := range candidates {
		if deps.FS.Exists(candidate) {
			_ = deps.WriteFS.Remove(candidate)
			changed = true
		}
	}
	return changed, nil
}
