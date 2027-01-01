package verify

import (
	"strings"

	"deployfix/src/internal/containercli"
)

func containerBackend(deps Deps) (containercli.Backend, bool) {
	if deps.Container != nil {
		backend := *deps.Container
		if containercli.Known(backend.Name) || backend.Name == "" {
			return backend, true
		}
		return backend, false
	}
	if name := containerBackendOf(deps); name != "" {
		if !containercli.Known(name) {
			return containercli.Backend{Name: name}, false
		}
		return containercli.BackendFromName(name), true
	}
	return containercli.Default(), true
}

func containerBackendOf(deps Deps) string {
	if deps.ContainerBackend == nil {
		return ""
	}
	return strings.TrimSpace(deps.ContainerBackend())
}
