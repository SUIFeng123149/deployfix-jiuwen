package stackid

import (
	"testing"
)

func TestFamilyMapsToExistingStackNames(t *testing.T) {
	cases := map[string]string{
		"node:20-alpine":                "node",
		"python:3.12-slim":              "python",
		"golang:1.22":                   "go",
		"go:1.22":                       "go",
		"openjdk:17":                    "java",
		"eclipse-temurin:21-jre":        "java",
		"mcr.microsoft.com/openjdk/jdk": "java",
		"rust:1.75":                     "rust",
		"mcr.microsoft.com/dotnet/sdk":  "dotnet",
		"ruby:3.3":                      "ruby",
		"php:8.3-apache":                "php",
		"wordpress:6.7.1-php8.3-apache": "wordpress",
	}
	for image, want := range cases {
		got, ok := Family(image)
		if !ok || got != want {
			t.Errorf("Family(%q) = (%q, %v)，期望 (%q, true)", image, got, ok, want)
		}
	}
}

func TestFamilyReportsImageFamilyForPureComposeStacks(t *testing.T) {
	cases := map[string]string{
		"redis:7-alpine":                      "redis",
		"mysql:8.0":                           "mysql",
		"postgres:16":                         "postgres",
		"minio/minio:RELEASE.2024-12-18":      "minio",
		"qdrant/qdrant:v1.12.4":               "qdrant",
		"grafana/grafana:11.4.0":              "grafana",
		"nacos/nacos-server:v2.4.3":           "nacos",
		"portainer/portainer-ce:2.21.5":       "portainer",
		"clickhouse/clickhouse-server:24.8":   "clickhouse",
		"gvenzl/oracle-free:23-slim":          "oracle",
		"mcr.microsoft.com/mssql/server:2022": "mssql",
		"apache/kafka:3.9.0":                  "kafka",
		"elasticsearch:8.14.1":                "elasticsearch",
		"registry.local:5000/team/redis:7":    "redis",
		"redis@sha256:0123456789abcdef":       "redis",
	}
	for image, want := range cases {
		got, ok := Family(image)
		if !ok || got != want {
			t.Errorf("Family(%q) = (%q, %v)，期望 (%q, true)", image, got, ok, want)
		}
	}
}

func TestFamilyRefusesToGuess(t *testing.T) {
	for _, image := range []string{
		"", "   ", "my-company-internal-app:1.2", "busybox:1.36", "alpine:3.19",
		"ghcr.io/someone/whatever:latest",
	} {
		if got, ok := Family(image); ok {
			t.Errorf("Family(%q) 不该认出结果，实际 %q", image, got)
		}
	}
}

func TestEvidenceAddKeepsOrderDedupesAndTracksSources(t *testing.T) {
	e := Empty()
	if !e.IsEmpty() {
		t.Fatal("空证据的 IsEmpty 应当为 true")
	}
	e.Add("compose:/p/docker-compose.yml", []string{"redis:7-alpine", "", " redis:7-alpine ", "minio/minio:x"})
	e.Add("compose:/p/docker-compose.yml", []string{"redis:7-alpine"})
	e.Add("dockerfile:/p/Dockerfile", []string{"node:20-alpine"})
	if !contains(e.Images, "redis:7-alpine") || len(e.Images) != 3 {
		t.Errorf("镜像应当保序去重共 3 条，实际 %#v", e.Images)
	}
	if len(e.Stacks) != 3 {
		t.Errorf("栈/族名应当 3 条（redis/minio/node），实际 %#v", e.Stacks)
	}
	if len(e.Sources) != 2 {
		t.Errorf("来源应当 2 条，实际 %#v", e.Sources)
	}
	// 认不出的镜像只进 Images、不进 Stacks
	e.Add("compose:/p/other.yml", []string{"busybox:1.36"})
	if len(e.Images) != 4 || len(e.Stacks) != 3 {
		t.Errorf("认不出的镜像不许进 Stacks：images=%#v stacks=%#v", e.Images, e.Stacks)
	}
	obj := e.Object()
	for key, want := range map[string]int{"images": 4, "stacks": 3, "sources": 3} {
		value, present := obj.Get(key)
		if !present {
			t.Errorf("payload 缺 %q 这一格", key)
			continue
		}
		items, ok := value.([]any)
		if !ok || len(items) != want {
			t.Errorf("payload 的 %q 应当 %d 条，实际 %#v", key, want, value)
		}
	}
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
