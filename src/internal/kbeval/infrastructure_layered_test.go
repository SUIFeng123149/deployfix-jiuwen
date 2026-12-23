package kbeval_test

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/kbeval"
)

var infrastructureFixtures = []string{
	"infrastructure-layered-2026-12-20.jsonl",
	"infrastructure-layered-negative-2026-12-20.jsonl",
}

func TestInfrastructureLayeredFixtureCoversAllAdmittedRepositories(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	answerable := loadFixture(t, filepath.Join(root, infrastructureFixtures[0]))
	if len(answerable) != 24 {
		t.Fatalf("基础设施分层集应有 24 条可答题，实际为 %d", len(answerable))
	}
	want := []string{
		"apache/apisix",
		"argoproj/argo-cd",
		"caddyserver/caddy",
		"cert-manager/cert-manager",
		"coredns/coredns",
		"docker-library/postgres",
		"jenkinsci/docker",
		"kubernetes/kubernetes",
		"nginx/kubernetes-ingress",
		"redis/redis",
		"spring-projects/spring-boot",
		"systemd/systemd",
	}
	got := map[string]int{}
	for _, query := range answerable {
		if query.Source != "ai_corpus_verified" {
			t.Fatalf("%s 应标记为 AI 读库核查，实际为 %q", query.ID, query.Source)
		}
		if strings.TrimSpace(query.Evidence) == "" {
			t.Fatalf("%s 必须记录读库核查依据", query.ID)
		}
		if query.NoAnswer || len(query.RelevantCaseIDs) != 0 || len(query.RelevantDocURLs) != 1 {
			t.Fatalf("%s 必须且只能标一个可答文档：%+v", query.ID, query)
		}
		repo, ok := githubIssueRepository(query.RelevantDocURLs[0])
		if !ok {
			t.Fatalf("%s 的标签必须是 GitHub Issue URL：%s", query.ID, query.RelevantDocURLs[0])
		}
		got[repo]++
	}
	for _, repo := range want {
		if got[repo] != 2 {
			t.Fatalf("%s 应有 2 条读库核查正例；实际为 %d", repo, got[repo])
		}
	}
	if len(got) != len(want) {
		t.Fatalf("正例仓库集合必须冻结为 12 个：got=%v want=%v", sortedKeys(got), want)
	}
}

func TestInfrastructureLayeredFixtureQueriesAreFrozen(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "kb-eval")
	answerablePath := filepath.Join(root, infrastructureFixtures[0])
	negativePath := filepath.Join(root, infrastructureFixtures[1])
	answerable := loadFixture(t, answerablePath)
	negative := loadFixture(t, negativePath)
	if len(negative) != 14 {
		t.Fatalf("基础设施配对负例应有 14 条，实际为 %d", len(negative))
	}
	wantNegativeIDs := []string{
		"infra-negative-apisix",
		"infra-negative-argo-cd",
		"infra-negative-caddy",
		"infra-negative-cert-manager",
		"infra-negative-coredns",
		"infra-negative-jenkins",
		"infra-negative-kubernetes",
		"infra-negative-mysql",
		"infra-negative-nginx",
		"infra-negative-postgres",
		"infra-negative-redis",
		"infra-negative-selinux",
		"infra-negative-spring",
		"infra-negative-systemd",
	}
	gotNegativeIDs := make([]string, 0, len(negative))
	for _, query := range negative {
		gotNegativeIDs = append(gotNegativeIDs, query.ID)
		if query.Source != "ai_corpus_verified" {
			t.Fatalf("%s 应标记为 AI 读库核查，实际为 %q", query.ID, query.Source)
		}
		if strings.TrimSpace(query.Evidence) == "" {
			t.Fatalf("%s 必须记录无答案核查依据", query.ID)
		}
		if !query.NoAnswer || len(query.RelevantCaseIDs) != 0 || len(query.RelevantDocURLs) != 0 {
			t.Fatalf("%s 必须是无标签的显式无答案题：%+v", query.ID, query)
		}
	}
	sort.Strings(gotNegativeIDs)
	if strings.Join(gotNegativeIDs, "\n") != strings.Join(wantNegativeIDs, "\n") {
		t.Fatalf("负例 ID 集合必须冻结：got=%v want=%v", gotNegativeIDs, wantNegativeIDs)
	}

	seenQueries := map[string]bool{}
	seenIDs := map[string]bool{}
	for _, query := range append(append([]kbeval.Query{}, answerable...), negative...) {
		key := strings.TrimSpace(query.Query)
		if seenQueries[key] {
			t.Fatalf("分层集题面重复：%q", key)
		}
		seenQueries[key] = true
		if seenIDs[query.ID] {
			t.Fatalf("分层集 ID 重复：%q", query.ID)
		}
		seenIDs[query.ID] = true
	}
	if len(seenQueries) != 38 || len(seenIDs) != 38 {
		t.Fatalf("分层集应有 24+14 条互斥题面和 ID，实际为 %d + %d",
			len(seenQueries), len(seenIDs))
	}
}

func loadFixture(t *testing.T, path string) []kbeval.Query {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	queries, err := kbeval.LoadQueries(file)
	if err != nil {
		t.Fatal(err)
	}
	return queries
}

func githubIssueRepository(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" {
		return "", false
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" ||
		parts[2] != "issues" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	number, err := strconv.Atoi(parts[3])
	if err != nil || number <= 0 {
		return "", false
	}
	return parts[0] + "/" + parts[1], true
}

func sortedKeys(values map[string]int) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
