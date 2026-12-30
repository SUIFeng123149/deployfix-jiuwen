package kb

import (
	"reflect"
	"strings"
	"testing"
)

func TestCorpusSourcesFromLegacyStringList(t *testing.T) {
	sources, err := CorpusSourcesFromConfig([]string{
		" docker/compose ",
		"Docker/Compose",
		"",
		"immich-app/immich",
	})
	if err != nil {
		t.Fatalf("legacy string list should parse: %v", err)
	}
	want := []CorpusSource{
		{Repo: "docker/compose", Layer: LayerProduct, Enabled: true},
		{Repo: "immich-app/immich", Layer: LayerProduct, Enabled: true},
	}
	if !reflect.DeepEqual(sources, want) {
		t.Fatalf("legacy sources = %#v, want %#v", sources, want)
	}
}

func TestCorpusSourcesFromLegacyAnyList(t *testing.T) {
	sources, err := CorpusSourcesFromConfig([]any{
		"docker/compose",
		"traefik/traefik",
		"traefik/traefik",
	})
	if err != nil {
		t.Fatalf("legacy []any should parse: %v", err)
	}
	if got := EnabledCorpusRepos(sources); !reflect.DeepEqual(
		got, []string{"docker/compose", "traefik/traefik"}) {
		t.Fatalf("enabled repos = %v", got)
	}
}

func TestCorpusSourcesFromObjects(t *testing.T) {
	sources, err := CorpusSourcesFromConfig([]any{
		map[string]any{
			"repo":    "kubernetes/kubernetes",
			"layer":   "infrastructure",
			"purpose": "cluster behavior",
		},
		map[string]any{
			"repo":    "docker/compose",
			"layer":   "product",
			"purpose": "compose diagnostics",
			"enabled": false,
			"future":  "ignored",
		},
		map[string]any{
			"repo":    "acme/site",
			"layer":   "local_case",
			"enabled": true,
		},
	})
	if err != nil {
		t.Fatalf("object list should parse: %v", err)
	}
	want := []CorpusSource{
		{
			Repo: "kubernetes/kubernetes", Layer: LayerInfrastructure,
			Purpose: "cluster behavior", Enabled: true,
		},
		{
			Repo: "docker/compose", Layer: LayerProduct,
			Purpose: "compose diagnostics", Enabled: false,
		},
		{
			Repo: "acme/site", Layer: LayerLocalCase, Enabled: true,
		},
	}
	if !reflect.DeepEqual(sources, want) {
		t.Fatalf("object sources = %#v, want %#v", sources, want)
	}

	if got := EnabledCorpusRepos(sources); !reflect.DeepEqual(
		got, []string{"kubernetes/kubernetes", "acme/site"}) {
		t.Fatalf("disabled source must be excluded: %v", got)
	}
}

func TestCorpusSourcesRejectInvalidInput(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "nil", value: nil, want: "list"},
		{name: "empty strings", value: []string{"", "   "}, want: "no corpus sources"},
		{name: "empty objects", value: []map[string]any{}, want: "no corpus sources"},
		{name: "mixed legacy and object", value: []any{
			"docker/compose",
			map[string]any{"repo": "traefik/traefik", "layer": "product"},
		}, want: "mixed"},
		{name: "bad legacy repo", value: []string{"docker"}, want: "owner/name"},
		{name: "bad object repo", value: []any{
			map[string]any{"repo": "github.com/docker/compose", "layer": "product"},
		}, want: "owner/name"},
		{name: "object repo has surrounding whitespace", value: []any{
			map[string]any{"repo": " docker/compose ", "layer": "product"},
		}, want: "owner/name"},
		{name: "dot repository segment", value: []any{
			map[string]any{"repo": "docker/.", "layer": "product"},
		}, want: "owner/name"},
		{name: "dot dot repository segment", value: []any{
			map[string]any{"repo": "docker/..", "layer": "product"},
		}, want: "owner/name"},
		{name: "unknown layer", value: []any{
			map[string]any{"repo": "docker/compose", "layer": "random"},
		}, want: "layer"},
		{name: "object layer has surrounding whitespace", value: []any{
			map[string]any{"repo": "docker/compose", "layer": " product "},
		}, want: "layer"},
		{name: "missing layer", value: []any{
			map[string]any{"repo": "docker/compose"},
		}, want: "layer"},
		{name: "wrong repo type", value: []any{
			map[string]any{"repo": int64(7), "layer": "product"},
		}, want: "repo"},
		{name: "wrong layer type", value: []any{
			map[string]any{"repo": "docker/compose", "layer": true},
		}, want: "layer"},
		{name: "wrong purpose type", value: []any{
			map[string]any{"repo": "docker/compose", "layer": "product", "purpose": 1},
		}, want: "purpose"},
		{name: "wrong enabled type", value: []any{
			map[string]any{"repo": "docker/compose", "layer": "product", "enabled": "true"},
		}, want: "enabled"},
		{name: "non-string legacy item", value: []any{int64(7)}, want: "string"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := CorpusSourcesFromConfig(test.value)
			if err == nil {
				t.Fatal("invalid source list must return an error")
			}
			if !strings.Contains(strings.ToLower(err.Error()), test.want) {
				t.Fatalf("error %q does not identify %q", err, test.want)
			}
		})
	}
}

func TestCorpusSourcesObjectMapSlice(t *testing.T) {
	sources, err := CorpusSourcesFromConfig([]map[string]any{
		{"repo": "systemd/systemd", "layer": "infrastructure"},
		{"repo": "docker/compose", "layer": "product"},
	})
	if err != nil {
		t.Fatalf("[]map[string]any should parse: %v", err)
	}
	if got := CorpusLayerSummary(sources); got !=
		"corpus layers: 2 sources (2 enabled, 0 disabled); infrastructure: 1 enabled, 0 disabled; product: 1 enabled, 0 disabled; local_case: 0 enabled, 0 disabled" {
		t.Fatalf("summary = %q", got)
	}
}

func TestFilterCorpusSourcesByRepoPreservesLayers(t *testing.T) {
	sources := []CorpusSource{
		{Repo: "docker/compose", Layer: LayerProduct, Enabled: true},
		{Repo: "systemd/systemd", Layer: LayerInfrastructure, Enabled: true},
		{Repo: "redis/redis", Layer: LayerInfrastructure, Enabled: true},
	}
	selected, err := FilterCorpusSourcesByRepo(
		sources,
		[]string{"redis/redis", "docker/compose"},
	)
	if err != nil {
		t.Fatalf("FilterCorpusSourcesByRepo: %v", err)
	}
	if len(selected) != 2 {
		t.Fatalf("selected %d sources, want 2", len(selected))
	}
	if selected[0].Repo != "docker/compose" || selected[0].Layer != LayerProduct {
		t.Fatalf("manifest order/layer not preserved: %#v", selected[0])
	}
	if selected[1].Repo != "redis/redis" || selected[1].Layer != LayerInfrastructure {
		t.Fatalf("manifest order/layer not preserved: %#v", selected[1])
	}
}

func TestFilterCorpusSourcesByRepoRejectsDisabled(t *testing.T) {
	sources := []CorpusSource{
		{Repo: "systemd/systemd", Layer: LayerInfrastructure, Enabled: false},
	}
	_, err := FilterCorpusSourcesByRepo(sources, []string{"systemd/systemd"})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled source must be rejected, got %v", err)
	}
}

func TestFilterCorpusSourcesByRepoRejectsUndeclared(t *testing.T) {
	sources := []CorpusSource{
		{Repo: "systemd/systemd", Layer: LayerInfrastructure, Enabled: true},
	}
	_, err := FilterCorpusSourcesByRepo(sources, []string{"redis/redis"})
	if err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Fatalf("undeclared source must be rejected, got %v", err)
	}
}

func TestCorpusLayerSummaryIsDeterministicAndCountsDisabled(t *testing.T) {
	sources := []CorpusSource{
		{Repo: "acme/local", Layer: LayerLocalCase, Enabled: true},
		{Repo: "systemd/systemd", Layer: LayerInfrastructure, Enabled: false},
		{Repo: "kubernetes/kubernetes", Layer: LayerInfrastructure, Enabled: true},
		{Repo: "docker/compose", Layer: LayerProduct, Enabled: false},
		{Repo: "traefik/traefik", Layer: LayerProduct, Enabled: true},
	}
	const want = "corpus layers: 5 sources (3 enabled, 2 disabled); infrastructure: 1 enabled, 1 disabled; product: 1 enabled, 1 disabled; local_case: 1 enabled, 0 disabled"
	for run := 0; run < 5; run++ {
		if got := CorpusLayerSummary(sources); got != want {
			t.Fatalf("summary run %d = %q, want %q", run, got, want)
		}
	}
}

func TestCorpusInfrastructureSeedIsDisabled(t *testing.T) {
	want := []string{
		"systemd/systemd",
		"kubernetes/kubernetes",
		"coredns/coredns",
		"cert-manager/cert-manager",
		"postgres/postgres",
		"redis/redis",
		"MariaDB/server",
		"caddyserver/caddy",
		"apache/apisix",
		"kubernetes/ingress-nginx",
		"fedora-selinux/selinux-policy",
	}

	for _, repo := range want {
		var source *CorpusSource
		for index := range disabledInfrastructureCorpusSeedInventory {
			if disabledInfrastructureCorpusSeedInventory[index].Repo == repo {
				source = &disabledInfrastructureCorpusSeedInventory[index]
				break
			}
		}
		if source == nil {
			t.Errorf("infrastructure seed missing %s", repo)
			continue
		}
		if source.Layer != LayerInfrastructure || source.Enabled {
			t.Errorf("seed %s must be disabled infrastructure: %#v", repo, source)
		}
		if strings.TrimSpace(source.Purpose) == "" {
			t.Errorf("seed %s needs a rationale/purpose", repo)
		}
	}
	if got := len(disabledInfrastructureCorpusSeedInventory); got != len(want) {
		t.Fatalf("infrastructure seed count = %d, want %d", got, len(want))
	}
}
