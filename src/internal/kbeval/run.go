package kbeval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"deployfix/src/internal/kb"
)

// Options 控制一次只读检索评测。
type Options struct {
	DBPath      string
	QueriesPath string
	TopK        int
	Vector      bool
	Embedding   map[string]any
}

// Report 是机器可读的完整评测结果。
type Report struct {
	Queries []QueryScore `json:"queries"`
	Metrics Metrics      `json:"metrics"`
}

// Run 只读打开现有知识库，并走生产 KnowledgeBase.Search 检索链。
func Run(options Options) (*Report, error) {
	if options.TopK < 0 {
		return nil, errors.New("top-k 不能为负数")
	}
	dbPath, err := absoluteExistingFile(options.DBPath, "知识库")
	if err != nil {
		return nil, err
	}
	queriesPath, err := absoluteExistingFile(options.QueriesPath, "查询集")
	if err != nil {
		return nil, err
	}
	file, err := os.Open(queriesPath)
	if err != nil {
		return nil, fmt.Errorf("打开查询集：%w", err)
	}
	defer file.Close()
	queries, err := LoadQueries(file)
	if err != nil {
		return nil, fmt.Errorf("读取查询集：%w", err)
	}

	root := filepath.Dir(dbPath)
	deps := kb.System(kb.SystemOptions{
		GateEnv: func(string) string { return "" },
	})
	engine, err := kb.NewKnowledgeBase(deps, map[string]any{
		"kb": map[string]any{
			"path":   root,
			"vector": options.Vector,
		},
		"embedding": options.Embedding,
	})
	if err != nil {
		return nil, fmt.Errorf("打开知识库：%w", err)
	}
	defer engine.Close()

	scores := make([]QueryScore, 0, len(queries))
	vectorError := engine.VectorError
	for _, query := range queries {
		started := time.Now()
		result, err := engine.Search(query.Query, options.TopK)
		elapsed := time.Since(started)
		if err != nil {
			return nil, fmt.Errorf("查询 %q：%w", query.ID, err)
		}
		ranked := CollapseHits(result.Hits)
		score := ScoreQuery(query, ranked, options.TopK, result.MatchMode)
		score.RetrievalSignals = ExplainRetrieval(result)
		// RetrievalSignals intentionally describes the first raw BM25 document.
		// In a no-vector run that is also the first fused hit; in hybrid mode a
		// dense-only top result may differ. Report entry gating for the actual
		// answer evidence rather than silently explaining a different document.
		if engine.Vector == nil {
			score.WouldAbstain = IsWeakEvidence(score.RetrievalSignals)
		} else {
			score.WouldAbstain = kb.ShouldWithholdHits(result)
		}
		score.WouldAbstainCorrect = score.WouldAbstain == query.NoAnswer
		score.LatencyMs = DurationMilliseconds(started, started.Add(elapsed))
		scores = append(scores, score)
	}
	metrics := Aggregate(scores)
	metrics.Mode = engine.Mode()
	metrics.VectorError = vectorError
	return &Report{Queries: scores, Metrics: metrics}, nil
}

func absoluteExistingFile(path string, label string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%s路径不能为空", label)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("解析%s路径：%w", label, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("读取%s：%w", label, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s不是普通文件：%s", label, absolute)
	}
	return absolute, nil
}
