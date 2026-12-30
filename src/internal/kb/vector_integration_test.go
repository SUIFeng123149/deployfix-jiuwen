package kb_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/kb"
)

type fakeEmbedding struct {
	byKeyword map[string][]float64
}

func (f *fakeEmbedding) Embed(texts []string) ([][]float64, error) {
	out := make([][]float64, 0, len(texts))
	for _, text := range texts {
		vector := []float64{0.01, 0.02, 0.03}
		lowered := strings.ToLower(text)
		for keyword, candidate := range f.byKeyword {
			if strings.Contains(lowered, keyword) {
				vector = candidate
				break
			}
		}
		out = append(out, append([]float64{}, vector...))
	}
	return out, nil
}

func TestAPIEmbeddingClientUsesOpenAICompatibleProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/embeddings" {
			t.Errorf("path=%q", request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("authorization=%q", request.Header.Get("Authorization"))
		}
		var payload struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Model != "m1" || len(payload.Input) != 2 {
			t.Errorf("payload=%+v", payload)
		}
		_, _ = response.Write([]byte(
			`{"data":[{"index":1,"embedding":[0,1,0]},{"index":0,"embedding":[1,0,0]}]}`))
	}))
	defer server.Close()
	client := &kb.APIEmbeddingClient{
		BaseURL: server.URL, Model: "m1", APIKey: "secret", HTTPClient: server.Client(),
	}
	got, err := client.Embed([]string{"first", "second"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0][0] != 1 || got[1][1] != 1 {
		t.Fatalf("响应 index 未恢复输入顺序：%v", got)
	}
}

func TestSQLiteVectorStoreRebuildSearchAndModelIsolation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "kb.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatal(err)
	}
	for _, row := range [][]string{
		{"d1", "docker", "https://example.test/docker", "docker compose network volume"},
		{"d2", "maven", "https://example.test/maven", "maven dependency resolution failure"},
	} {
		if _, err := db.Exec("INSERT INTO kb_fts(doc_id,title,url,text) VALUES(?,?,?,?)",
			row[0], row[1], row[2], row[3]); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	embedder := &fakeEmbedding{byKeyword: map[string][]float64{
		"docker":  {1, 0, 0},
		"network": {1, 0, 0},
		"maven":   {0, 1, 0},
	}}
	store, err := kb.NewSQLiteVectorStore(dbPath, "m1", embedder)
	if err != nil {
		t.Fatal(err)
	}
	count, err := store.Rebuild()
	if err != nil || count != 2 {
		t.Fatalf("rebuild count=%d err=%v", count, err)
	}
	hits, err := store.Search("docker network", 2)
	if err != nil || len(hits) == 0 {
		t.Fatalf("vector search failed: %v / %v", err, hits)
	}
	first, _ := hits[0].Get("doc_id")
	if first != "d1" {
		t.Fatalf("vector ranking returned %v, want d1", first)
	}
	other, err := kb.NewSQLiteVectorStore(dbPath, "m2", embedder)
	if err != nil {
		t.Fatal(err)
	}
	hits, err = other.Search("docker network", 2)
	if err != nil || len(hits) != 0 {
		t.Fatalf("model isolation failed: %v / %v", err, hits)
	}
}

func TestConfiguredAPIEmbeddingEnablesVectorMode(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, kb.DBFileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.CaseSchemaScript); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatal(err)
	}
	db.Close()
	config := map[string]any{
		"kb": map[string]any{"path": root, "vector": true},
		"embedding": map[string]any{
			"mode": "api", "api_base": "http://127.0.0.1:1", "api_model": "m1", "api_key": "secret",
		},
	}
	store, err := kb.NewKnowledgeBase(kb.System(kb.SystemOptions{GateEnv: openAllGates}), config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.Vector == nil || store.Mode() != "vector" || store.VectorError != "" {
		t.Fatalf("完整 API 配置未启用向量后端：mode=%q error=%q", store.Mode(), store.VectorError)
	}
}

func TestLocalEmbeddingDoesNotRequireAPIKey(t *testing.T) {
	for _, baseURL := range []string{
		"http://localhost:11434/v1",
		"http://127.0.0.1:11434/v1",
		"http://127.42.0.8:11434/v1",
		"http://[::1]:11434/v1",
	} {
		t.Run(baseURL, func(t *testing.T) {
			t.Setenv(kb.EmbeddingKeyEnv, "")
			_, err := kb.NewVectorStore(filepath.Join(t.TempDir(), "chroma"), kb.NewEmbedder(map[string]any{
				"mode": "api", "api_base": baseURL, "api_model": "bge-m3:latest",
			}))
			if err != nil {
				t.Fatalf("回环 embedding 服务不应强制密钥：%v", err)
			}
		})
	}

	t.Setenv(kb.EmbeddingKeyEnv, "")
	_, err := kb.NewVectorStore(filepath.Join(t.TempDir(), "chroma"), kb.NewEmbedder(map[string]any{
		"mode": "api", "api_base": "https://embeddings.example.test/v1", "api_model": "remote",
		"api_key": nil,
	}))
	if err == nil || !strings.Contains(err.Error(), kb.EmbeddingKeyEnv) {
		t.Fatalf("远程 embedding 服务缺少密钥时应报可操作错误：%v", err)
	}
}

func TestVectorEnabledIndexAndDropSharePinnedWriteConnection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		data := make([]map[string]any, 0, len(payload.Input))
		for index, text := range payload.Input {
			vector := []float64{0, 1, 0}
			if strings.Contains(strings.ToLower(text), "docker") {
				vector = []float64{1, 0, 0}
			}
			data = append(data, map[string]any{"index": index, "embedding": vector})
		}
		_ = json.NewEncoder(response).Encode(map[string]any{"data": data})
	}))
	defer server.Close()

	root := t.TempDir()
	config := map[string]any{
		"kb": map[string]any{"path": root, "vector": true},
		"embedding": map[string]any{
			"mode": "api", "api_base": server.URL,
			"api_model": "m1", "api_key": "secret",
		},
	}
	deps := kb.HarvestSystem(kb.SystemOptions{GateEnv: openAllGates})
	dbPath := filepath.Join(root, kb.DBFileName)
	store, err := kb.OpenWriteStoreWithConfig(deps, dbPath, config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	docs := []kb.KBDoc{{
		DocID: "doc-1", Title: "Docker", URL: "https://example.test/docker",
		Text: "docker compose network",
	}}
	if count, err := store.IndexDocs(docs); err != nil || count != 1 {
		t.Fatalf("同连接写入 FTS + 向量失败：count=%d err=%v", count, err)
	}
	if count, err := store.IndexDocs(docs); err != nil || count != 1 {
		t.Fatalf("重复写入应幂等：count=%d err=%v", count, err)
	}
	vector, err := kb.NewSQLiteVectorStore(dbPath, "m1", &kb.APIEmbeddingClient{
		BaseURL: server.URL, Model: "m1", APIKey: "secret", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := vector.Search("docker", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("索引后应有一条向量命中：%+v", hits)
	}
	if removed, err := store.DropDocs("https://example.test/%"); err != nil || removed != 1 {
		t.Fatalf("同连接删除 FTS + 向量失败：removed=%d err=%v", removed, err)
	}
	hits, err = vector.Search("docker", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("删除后不应还有向量命中：%+v", hits)
	}
}

func TestReindexRequiresWriteGateBeforeRebuild(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), kb.DBFileName)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO kb_fts(doc_id,title,url,text) VALUES('d1','t','u','docker')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	closedDeps := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	closed, err := kb.NewKnowledgeBase(closedDeps, map[string]any{
		"kb": map[string]any{"path": filepath.Dir(dbPath), "vector": true},
		"embedding": map[string]any{
			"mode": "api", "api_base": "http://127.0.0.1:1", "api_model": "m1", "api_key": "secret",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closed.Close()
	if _, err := closed.Reindex(); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关闭时 Reindex 必须回 ErrWriteGateClosed：%v", err)
	}
}

func TestVectorSearchWithoutVectorTableIsActionable(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), kb.DBFileName)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(kb.FTSCreateSQL); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := kb.NewSQLiteVectorStore(dbPath, "bge-m3:latest", &fakeEmbedding{
		byKeyword: map[string][]float64{"docker": {1, 0, 0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Search("docker", 5); !errors.Is(err, kb.ErrVectorIndexMissing) {
		t.Fatalf("未建向量表时应返回可操作错误，实际为 %v", err)
	}
}
