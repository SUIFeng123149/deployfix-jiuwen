package kb

import (
	"fmt"
	"regexp"
	"strings"
)

// CorpusLayer identifies the role a repository plays in the knowledge corpus.
type CorpusLayer string

const (
	// LayerInfrastructure covers operating-system, networking, and dependency services.
	LayerInfrastructure CorpusLayer = "infrastructure"
	// LayerProduct covers user-facing applications.
	LayerProduct CorpusLayer = "product"
	// LayerLocalCase covers project-specific deployment evidence.
	LayerLocalCase CorpusLayer = "local_case"
)

// CorpusSource is one declared GitHub repository in the corpus manifest.
type CorpusSource struct {
	Repo    string
	Layer   CorpusLayer
	Purpose string
	Enabled bool
}

var canonicalCorpusRepoRE = regexp.MustCompile(
	`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$`,
)

// These are declarations for future review, not claims that any source has been
// fetched or verified. Infrastructure stays disabled until a live sync and
// labeled retrieval evaluation have succeeded.
var disabledInfrastructureCorpusSeedInventory = []CorpusSource{
	{
		Repo: "systemd/systemd", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "Linux service manager startup, unit, and dependency failures",
	},
	{
		Repo: "kubernetes/kubernetes", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "Kubernetes control-plane, scheduling, and workload failures",
	},
	{
		Repo: "coredns/coredns", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "Cluster DNS resolution and CoreDNS configuration failures",
	},
	{
		Repo: "cert-manager/cert-manager", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "TLS certificate issuance and renewal failures",
	},
	{
		Repo: "postgres/postgres", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "PostgreSQL startup, connectivity, and data-store failures",
	},
	{
		Repo: "redis/redis", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "Redis connectivity, persistence, and memory-pressure failures",
	},
	{
		Repo: "MariaDB/server", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "MariaDB and MySQL-compatible database failures",
	},
	{
		Repo: "caddyserver/caddy", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "Reverse-proxy routing, TLS, and configuration failures",
	},
	{
		Repo: "apache/apisix", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "API gateway routing and plugin failures",
	},
	{
		Repo: "kubernetes/ingress-nginx", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "Kubernetes ingress routing and controller failures",
	},
	{
		Repo: "fedora-selinux/selinux-policy", Layer: LayerInfrastructure, Enabled: false,
		Purpose: "SELinux denial, labeling, and policy startup failures",
	},
}

// CorpusSourcesFromConfig parses a legacy repository string list or a layered
// source object list from kb.github_repos.
func CorpusSourcesFromConfig(value any) ([]CorpusSource, error) {
	switch items := value.(type) {
	case []string:
		return corpusSourcesFromLegacyStrings(items)
	case []any:
		return corpusSourcesFromAny(items)
	case []map[string]any:
		return corpusSourcesFromObjects(items)
	default:
		return nil, fmt.Errorf("kb.github_repos must be a list of repository strings or source objects")
	}
}

func corpusSourcesFromAny(items []any) ([]CorpusSource, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("kb.github_repos: no corpus sources")
	}

	hasString := false
	hasObject := false
	for _, item := range items {
		switch item.(type) {
		case string:
			hasString = true
		case map[string]any:
			hasObject = true
		default:
			return nil, fmt.Errorf(
				"kb.github_repos: source entries must be strings or objects, got %T", item)
		}
	}
	if hasString && hasObject {
		return nil, fmt.Errorf("kb.github_repos: mixed legacy string and object sources are not allowed")
	}
	if hasObject {
		objects := make([]map[string]any, len(items))
		for index, item := range items {
			objects[index] = item.(map[string]any)
		}
		return corpusSourcesFromObjects(objects)
	}

	stringsList := make([]string, len(items))
	for index, item := range items {
		stringsList[index] = item.(string)
	}
	return corpusSourcesFromLegacyStrings(stringsList)
}

func corpusSourcesFromLegacyStrings(items []string) ([]CorpusSource, error) {
	sources := make([]CorpusSource, 0, len(items))
	seen := map[string]bool{}
	for index, item := range items {
		repo := strings.TrimSpace(item)
		if repo == "" {
			continue
		}
		if err := validateCorpusRepo(repo); err != nil {
			return nil, fmt.Errorf("kb.github_repos[%d]: %w", index, err)
		}
		key := strings.ToLower(repo)
		if seen[key] {
			continue
		}
		seen[key] = true
		sources = append(sources, CorpusSource{
			Repo:    repo,
			Layer:   LayerProduct,
			Enabled: true,
		})
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("kb.github_repos: no corpus sources")
	}
	return sources, nil
}

func corpusSourcesFromObjects(items []map[string]any) ([]CorpusSource, error) {
	sources := make([]CorpusSource, 0, len(items))
	seen := map[string]bool{}
	for index, item := range items {
		repoValue, ok := item["repo"]
		if !ok {
			return nil, fmt.Errorf("kb.github_repos[%d].repo is required", index)
		}
		repo, ok := repoValue.(string)
		if !ok {
			return nil, fmt.Errorf(
				"kb.github_repos[%d].repo must be a string, got %T", index, repoValue)
		}
		if err := validateCorpusRepo(repo); err != nil {
			return nil, fmt.Errorf("kb.github_repos[%d].repo: %w", index, err)
		}

		layerValue, ok := item["layer"]
		if !ok {
			return nil, fmt.Errorf("kb.github_repos[%d].layer is required", index)
		}
		layerText, ok := layerValue.(string)
		if !ok {
			return nil, fmt.Errorf(
				"kb.github_repos[%d].layer must be a string, got %T", index, layerValue)
		}
		layer, err := parseCorpusLayer(layerText)
		if err != nil {
			return nil, fmt.Errorf("kb.github_repos[%d].layer: %w", index, err)
		}

		purpose := ""
		if purposeValue, present := item["purpose"]; present {
			purpose, ok = purposeValue.(string)
			if !ok {
				return nil, fmt.Errorf(
					"kb.github_repos[%d].purpose must be a string, got %T", index, purposeValue)
			}
		}

		enabled := true
		if enabledValue, present := item["enabled"]; present {
			enabled, ok = enabledValue.(bool)
			if !ok {
				return nil, fmt.Errorf(
					"kb.github_repos[%d].enabled must be a boolean, got %T", index, enabledValue)
			}
		}

		key := strings.ToLower(repo)
		if seen[key] {
			continue
		}
		seen[key] = true
		sources = append(sources, CorpusSource{
			Repo:    repo,
			Layer:   layer,
			Purpose: purpose,
			Enabled: enabled,
		})
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("kb.github_repos: no corpus sources")
	}
	return sources, nil
}

func validateCorpusRepo(repo string) error {
	if !canonicalCorpusRepoRE.MatchString(repo) {
		return fmt.Errorf("repository %q must use canonical owner/name format", repo)
	}
	parts := strings.Split(repo, "/")
	for _, part := range parts {
		if part == "." || part == ".." {
			return fmt.Errorf("repository %q must use canonical owner/name format", repo)
		}
	}
	return nil
}

func parseCorpusLayer(value string) (CorpusLayer, error) {
	switch layer := CorpusLayer(value); layer {
	case LayerInfrastructure, LayerProduct, LayerLocalCase:
		return layer, nil
	default:
		return "", fmt.Errorf(
			"must be infrastructure, product, or local_case, got %q", value)
	}
}

// EnabledCorpusRepos returns enabled repository names in manifest order.
func EnabledCorpusRepos(sources []CorpusSource) []string {
	repos := make([]string, 0, len(sources))
	for _, source := range sources {
		if source.Enabled {
			repos = append(repos, source.Repo)
		}
	}
	return repos
}

// FilterCorpusSourcesByRepo keeps enabled, configured sources selected by the
// supplied repository set, preserving manifest order and layer metadata.
// Unknown or disabled repositories are rejected instead of being promoted to
// legacy product sources.
func FilterCorpusSourcesByRepo(sources []CorpusSource, repos []string) ([]CorpusSource, error) {
	if len(repos) == 0 {
		return nil, fmt.Errorf("no corpus sources selected")
	}
	selected := make(map[string]bool, len(repos))
	for _, repo := range repos {
		if !canonicalCorpusRepoRE.MatchString(repo) {
			return nil, fmt.Errorf("invalid repository %q: expected owner/name", repo)
		}
		selected[repo] = true
	}
	configured := make(map[string]CorpusSource, len(sources))
	for _, source := range sources {
		configured[source.Repo] = source
	}
	out := make([]CorpusSource, 0, len(selected))
	matched := make(map[string]bool, len(selected))
	for _, source := range sources {
		if !selected[source.Repo] {
			continue
		}
		if !source.Enabled {
			return nil, fmt.Errorf("repository %q is disabled in kb.github_repos", source.Repo)
		}
		out = append(out, source)
		matched[source.Repo] = true
	}
	for repo := range selected {
		if _, exists := configured[repo]; !exists {
			return nil, fmt.Errorf("repository %q is not declared in kb.github_repos", repo)
		}
		if !matched[repo] {
			return nil, fmt.Errorf("repository %q could not be selected", repo)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no enabled corpus sources selected")
	}
	return out, nil
}

// CorpusLayerSummary returns deterministic enabled and disabled counts by layer.
func CorpusLayerSummary(sources []CorpusSource) string {
	type counts struct {
		enabled  int
		disabled int
	}
	byLayer := map[CorpusLayer]*counts{
		LayerInfrastructure: {},
		LayerProduct:        {},
		LayerLocalCase:      {},
	}
	enabled, disabled := 0, 0
	for _, source := range sources {
		layerCounts := byLayer[source.Layer]
		if layerCounts == nil {
			continue
		}
		if source.Enabled {
			enabled++
			layerCounts.enabled++
		} else {
			disabled++
			layerCounts.disabled++
		}
	}
	total := enabled + disabled
	return fmt.Sprintf(
		"corpus layers: %d sources (%d enabled, %d disabled); infrastructure: %d enabled, %d disabled; product: %d enabled, %d disabled; local_case: %d enabled, %d disabled",
		total,
		enabled,
		disabled,
		byLayer[LayerInfrastructure].enabled,
		byLayer[LayerInfrastructure].disabled,
		byLayer[LayerProduct].enabled,
		byLayer[LayerProduct].disabled,
		byLayer[LayerLocalCase].enabled,
		byLayer[LayerLocalCase].disabled,
	)
}
