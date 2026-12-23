package kbeval

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

// Query 是一条带明确判定标签的检索评测记录。
//
// 空 RelevantCaseIDs 不是"暂未标注"，而是 NoAnswer=true 的**真无答案**查询。
// 这个区别必须显式写进 JSONL，否则"漏标"会伪装成"应该弃答"。
type Query struct {
	ID              string
	Query           string
	RelevantCaseIDs []string
	RelevantDocURLs []string
	EvidenceURLs    []string
	NoAnswer        bool
	Evidence        string
	Source          string
	Category        string
}

// LoadQueries 读取 JSONL 查询集并逐行校验。
func LoadQueries(reader io.Reader) ([]Query, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	queries := []Query{}
	seen := map[string]bool{}
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		query, err := decodeQuery([]byte(line))
		if err != nil {
			return nil, fmt.Errorf("第 %d 行：%w", lineNumber, err)
		}
		if seen[query.ID] {
			return nil, fmt.Errorf("第 %d 行：id %q 重复", lineNumber, query.ID)
		}
		seen[query.ID] = true
		queries = append(queries, query)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(queries) == 0 {
		return nil, errors.New("查询集为空")
	}
	return queries, nil
}

func decodeQuery(raw []byte) (Query, error) {
	object, err := pyjson.DecodeObject(raw)
	if err != nil {
		return Query{}, fmt.Errorf("JSON 无效：%w", err)
	}
	out := Query{
		ID:       objectString(object, "id"),
		Query:    objectString(object, "query"),
		NoAnswer: objectBool(object, "no_answer"),
		Evidence: objectString(object, "evidence"),
		Source:   objectString(object, "source"),
		Category: objectString(object, "category"),
	}
	if strings.TrimSpace(out.ID) == "" {
		return Query{}, errors.New("id 不能为空")
	}
	if strings.TrimSpace(out.Query) == "" {
		return Query{}, fmt.Errorf("id %q 的 query 不能为空", out.ID)
	}
	relevant, err := objectStrings(object, "relevant_case_ids")
	if err != nil {
		return Query{}, fmt.Errorf("id %q：%w", out.ID, err)
	}
	for _, caseID := range relevant {
		if strings.TrimSpace(caseID) == "" {
			return Query{}, fmt.Errorf("id %q 的 relevant_case_ids 含空值", out.ID)
		}
	}
	out.RelevantCaseIDs = relevant
	docURLs, err := objectStrings(object, "relevant_doc_urls")
	if err != nil {
		return Query{}, fmt.Errorf("id %q：%w", out.ID, err)
	}
	for _, docURL := range docURLs {
		if strings.TrimSpace(docURL) == "" {
			return Query{}, fmt.Errorf("id %q 的 relevant_doc_urls 含空值", out.ID)
		}
	}
	out.RelevantDocURLs = docURLs
	evidenceURLs, err := objectStrings(object, "evidence_urls")
	if err != nil {
		return Query{}, fmt.Errorf("id %q：%w", out.ID, err)
	}
	for _, evidenceURL := range evidenceURLs {
		if !strings.HasPrefix(evidenceURL, "https://") && !strings.HasPrefix(evidenceURL, "http://") {
			return Query{}, fmt.Errorf("id %q 的 evidence_urls 必须是 HTTP(S) URL", out.ID)
		}
	}
	out.EvidenceURLs = evidenceURLs
	if out.NoAnswer && (len(out.RelevantCaseIDs) != 0 || len(out.RelevantDocURLs) != 0) {
		return Query{}, fmt.Errorf("id %q 同时标了 no_answer 与相关命中标签", out.ID)
	}
	if !out.NoAnswer && len(out.RelevantCaseIDs) == 0 && len(out.RelevantDocURLs) == 0 {
		return Query{}, fmt.Errorf(
			"id %q 必须给出 relevant_case_ids / relevant_doc_urls，或显式标 no_answer=true",
			out.ID,
		)
	}
	return out, nil
}

func objectString(object *pyjson.Object, key string) string {
	value, present := object.Get(key)
	if !present || value == nil {
		return ""
	}
	text, _ := value.(string)
	return text
}

func objectBool(object *pyjson.Object, key string) bool {
	value, present := object.Get(key)
	if !present || value == nil {
		return false
	}
	flag, _ := value.(bool)
	return flag
}

func objectStrings(object *pyjson.Object, key string) ([]string, error) {
	value, present := object.Get(key)
	if !present || value == nil {
		return []string{}, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s 必须是字符串数组", key)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%s 必须是字符串数组", key)
		}
		out = append(out, text)
	}
	return out, nil
}

// CaseIDFromDocID 只接受本仓库写入的案例分块 ID：`self:<case-id>:<chunk-index>`。
//
// README / GitHub issue 等其它语料照旧参与检索，但它们不是人工标注的"修复案例"，
// 不能用来虚增案例级 Recall 或 MRR。
func CaseIDFromDocID(docID string) (string, bool) {
	if !strings.HasPrefix(docID, kb.IndexDocIDPrefix) {
		return "", false
	}
	parts := strings.Split(docID, ":")
	if len(parts) != 3 || parts[1] == "" {
		return "", false
	}
	chunk, err := strconv.Atoi(parts[2])
	if err != nil || chunk < 0 {
		return "", false
	}
	return parts[1], true
}

// HitKey 是一条命中在评测里的稳定身份：
//   - `self:<case-id>:<chunk>` → `case:<case-id>`
//   - GitHub Issue / README 等文档 → `doc:<canonical-url>`
//
// 文档分块共用同一个 URL，因此同一文档的多个分块也只占一个排名位置。
func HitKey(hit *pyjson.Object) (string, bool) {
	if hit == nil {
		return "", false
	}
	rawDocID, _ := hit.Get("doc_id")
	docID, _ := rawDocID.(string)
	if caseID, ok := CaseIDFromDocID(docID); ok {
		return "case:" + caseID, true
	}
	rawURL, _ := hit.Get("url")
	url, _ := rawURL.(string)
	url = strings.TrimSpace(url)
	if docID == "" || url == "" {
		return "", false
	}
	return "doc:" + url, true
}

// CollapseHits 按首次出现顺序把命中折成去重后的评测身份。
func CollapseHits(hits []*pyjson.Object) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, hit := range hits {
		key, ok := HitKey(hit)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// LabelKey 把人工标签折成与 HitKey 相同的口径。
func LabelKey(label string) (string, bool) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", false
	}
	if strings.HasPrefix(label, "case:") || strings.HasPrefix(label, "doc:") {
		return label, true
	}
	if strings.Contains(label, "://") {
		return "doc:" + label, true
	}
	if _, ok := CaseIDFromDocID(kb.IndexDocIDPrefix + label + ":0"); ok {
		return "case:" + label, true
	}
	return "", false
}

// QueryScore 是一条查询的案例级结果。
type QueryScore struct {
	ID                    string             `json:"id"`
	Query                 string             `json:"query"`
	NoAnswer              bool               `json:"no_answer"`
	RelevantCaseIDs       []string           `json:"relevant_case_ids"`
	RelevantDocURLs       []string           `json:"relevant_doc_urls"`
	RankedLabels          []string           `json:"ranked_labels"`
	RelevantRanks         []int              `json:"relevant_ranks"`
	HitAtK                int                `json:"hit_at_k"`
	RecallAtK             float64            `json:"recall_at_k"`
	ReciprocalRank        float64            `json:"reciprocal_rank"`
	MatchMode             kb.SearchMatchMode `json:"match_mode"`
	WeakResult            bool               `json:"weak_result"`
	ReturnedCaseHits      int                `json:"returned_case_hits"`
	NoAnswerFalsePositive bool               `json:"no_answer_false_positive"`
	RetrievalSignals      RetrievalSignals   `json:"retrieval_signals"`
	WouldAbstain          bool               `json:"would_abstain"`
	WouldAbstainCorrect   bool               `json:"would_abstain_correct"`
	LatencyMs             float64            `json:"latency_ms"`
}

// RetrievalSignals 是只读校准信号，不参与生产排序或用户可见返回体。
type RetrievalSignals struct {
	QueryTermCount      int      `json:"query_term_count"`
	QueryTerms          []string `json:"query_terms"`
	KeywordHitCount     int      `json:"keyword_hit_count"`
	HasBM25Hit          bool     `json:"has_bm25_hit"`
	ExactHTTPStatus     string   `json:"exact_http_status"`
	BM25Coverage        float64  `json:"bm25_coverage"`
	MatchedQueryTerms   []string `json:"matched_query_terms"`
	UnmatchedQueryTerms []string `json:"unmatched_query_terms"`
	TopBM25Score        float64  `json:"top_bm25_score"`
	RunnerUpBM25Score   float64  `json:"runner_up_bm25_score"`
	BM25ScoreGap        float64  `json:"bm25_score_gap"`
}

// ExplainRetrieval 从生产检索结果提取校准信号。关键词覆盖率按首位去重后的
// BM25 候选计算；分数间隔使用原始 SQLite BM25 分数，而不是近乎常量化的 RRF 分数。
func ExplainRetrieval(result *kb.SearchResult) RetrievalSignals {
	out := RetrievalSignals{
		MatchedQueryTerms:   []string{},
		UnmatchedQueryTerms: []string{},
	}
	if result == nil {
		return out
	}
	evidence := kb.AssessEvidence(result)
	out.QueryTermCount = evidence.QueryTermCount
	out.QueryTerms = evidence.QueryTerms
	out.KeywordHitCount = evidence.KeywordHitCount
	out.HasBM25Hit = evidence.HasBM25Hit
	out.ExactHTTPStatus = evidence.ExactHTTPStatus
	out.BM25Coverage = evidence.BM25Coverage
	out.MatchedQueryTerms = evidence.MatchedQueryTerms
	out.UnmatchedQueryTerms = evidence.UnmatchedQueryTerms
	seen := map[string]bool{}
	keywordHits := make([]*pyjson.Object, 0, len(result.KeywordHits))
	for _, hit := range result.KeywordHits {
		key, ok := HitKey(hit)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		keywordHits = append(keywordHits, hit)
	}
	if len(keywordHits) == 0 {
		return out
	}
	top := keywordHits[0]
	out.TopBM25Score = objectFloat(top, "score")
	if len(keywordHits) > 1 {
		out.RunnerUpBM25Score = objectFloat(keywordHits[1], "score")
		out.BM25ScoreGap = out.RunnerUpBM25Score - out.TopBM25Score
	}
	return out
}

const (
	// MinMatchedQueryTerms / MinBM25Coverage 只用校准集和已确认可答集冻结。
	// 0.85 高于校准/留出集最高误报覆盖 10/11，且低于首个文档级可答样本 8/9。
	MinMatchedQueryTerms = 2
	MinBM25Coverage      = 0.85
)

// IsWeakEvidence 判断首位原始 BM25 候选是否缺少足以支持回答的查询覆盖。
// 覆盖率必须至少达到 85%；低于阈值的部分覆盖仍弃答。
// 原始 BM25 分数间隔只保留为诊断信号，不作为硬门槛。
func IsWeakEvidence(signals RetrievalSignals) bool {
	return kb.IsWeakEvidence(kb.EvidenceAssessment{
		HasBM25Hit:          signals.HasBM25Hit,
		ExactHTTPStatus:     signals.ExactHTTPStatus,
		BM25Coverage:        signals.BM25Coverage,
		QueryTerms:          signals.QueryTerms,
		MatchedQueryTerms:   signals.MatchedQueryTerms,
		UnmatchedQueryTerms: signals.UnmatchedQueryTerms,
	})
}

// ScoreQuery 计算单条查询的 Recall@K、MRR 与无答案误报。
func ScoreQuery(query Query, ranked []string, topK int, mode kb.SearchMatchMode) QueryScore {
	unique := uniqueStrings(ranked)
	if topK >= 0 && len(unique) > topK {
		unique = unique[:topK]
	}
	relevant := map[string]bool{}
	for _, caseID := range query.RelevantCaseIDs {
		if key, ok := LabelKey(caseID); ok {
			relevant[key] = true
		}
	}
	for _, docURL := range query.RelevantDocURLs {
		if key, ok := LabelKey(docURL); ok {
			relevant[key] = true
		}
	}
	ranks := []int{}
	hits := 0
	reciprocal := 0.0
	for index, label := range unique {
		if !relevant[label] {
			continue
		}
		ranks = append(ranks, index+1)
		hits++
		if reciprocal == 0 {
			reciprocal = 1.0 / float64(index+1)
		}
	}
	recall := 0.0
	if len(relevant) > 0 {
		recall = float64(hits) / float64(len(relevant))
	}
	weak := mode == kb.SearchMatchAnyTerms && len(unique) > 0
	return QueryScore{
		ID:                    query.ID,
		Query:                 query.Query,
		NoAnswer:              query.NoAnswer,
		RelevantCaseIDs:       append([]string{}, query.RelevantCaseIDs...),
		RelevantDocURLs:       append([]string{}, query.RelevantDocURLs...),
		RankedLabels:          append([]string{}, unique...),
		RelevantRanks:         ranks,
		HitAtK:                hits,
		RecallAtK:             recall,
		ReciprocalRank:        reciprocal,
		MatchMode:             mode,
		WeakResult:            weak,
		ReturnedCaseHits:      len(unique),
		NoAnswerFalsePositive: query.NoAnswer && len(unique) > 0,
	}
}

// Metrics 是整个查询集的聚合指标。
type Metrics struct {
	Mode                           string  `json:"mode"`
	VectorError                    string  `json:"vector_error"`
	Queries                        int     `json:"queries"`
	AnswerableQueries              int     `json:"answerable_queries"`
	NoAnswerQueries                int     `json:"no_answer_queries"`
	RecallAtK                      float64 `json:"recall_at_k"`
	MRR                            float64 `json:"mrr"`
	ORFallbackRate                 float64 `json:"or_fallback_rate"`
	WeakResultFalsePositiveRate    float64 `json:"weak_result_false_positive_rate"`
	NoAnswerFalsePositiveRate      float64 `json:"no_answer_false_positive_rate"`
	AnswerableQueriesWithHit       int     `json:"answerable_queries_with_hit"`
	ORFallbackQueries              int     `json:"or_fallback_queries"`
	WeakResultFalsePositiveQueries int     `json:"weak_result_false_positive_queries"`
	NoAnswerFalsePositiveQueries   int     `json:"no_answer_false_positive_queries"`
	AbstainedQueries               int     `json:"abstained_queries"`
	AnswerableAbstentions          int     `json:"answerable_abstentions"`
	NoAnswerAbstentions            int     `json:"no_answer_abstentions"`
	CorrectAbstentionRate          float64 `json:"correct_abstention_rate"`
	AbstentionFalsePositiveRate    float64 `json:"abstention_false_positive_rate"`
	AbstentionFalseNegativeRate    float64 `json:"abstention_false_negative_rate"`
	StrongEvidenceNoAnswerQueries  int     `json:"strong_evidence_no_answer_queries"`
	StrongEvidenceNoAnswerRate     float64 `json:"strong_evidence_no_answer_rate"`
	LatencyP50Ms                   float64 `json:"latency_p50_ms"`
	LatencyP95Ms                   float64 `json:"latency_p95_ms"`
}

// Aggregate 汇总查询结果。answerable 与 no-answer 两组使用各自的分母。
func Aggregate(scores []QueryScore) Metrics {
	out := Metrics{Queries: len(scores)}
	recallSum := 0.0
	mrrSum := 0.0
	latencies := make([]float64, 0, len(scores))
	for _, score := range scores {
		latencies = append(latencies, score.LatencyMs)
		if score.MatchMode == kb.SearchMatchAnyTerms {
			out.ORFallbackQueries++
		}
		if score.NoAnswer {
			out.NoAnswerQueries++
			if !score.WouldAbstain {
				out.StrongEvidenceNoAnswerQueries++
			}
			if score.WouldAbstain {
				out.AbstainedQueries++
				out.NoAnswerAbstentions++
			}
			if score.ReturnedCaseHits > 0 {
				out.NoAnswerFalsePositiveQueries++
			}
			if score.WeakResult {
				out.WeakResultFalsePositiveQueries++
			}
			continue
		}
		out.AnswerableQueries++
		if score.WouldAbstain {
			out.AbstainedQueries++
			out.AnswerableAbstentions++
		}
		recallSum += score.RecallAtK
		mrrSum += score.ReciprocalRank
		if score.HitAtK > 0 {
			out.AnswerableQueriesWithHit++
		}
	}
	if out.AnswerableQueries > 0 {
		out.RecallAtK = recallSum / float64(out.AnswerableQueries)
		out.MRR = mrrSum / float64(out.AnswerableQueries)
	}
	if out.Queries > 0 {
		out.ORFallbackRate = float64(out.ORFallbackQueries) / float64(out.Queries)
	}
	if out.NoAnswerQueries > 0 {
		out.WeakResultFalsePositiveRate = float64(out.WeakResultFalsePositiveQueries) /
			float64(out.NoAnswerQueries)
		out.NoAnswerFalsePositiveRate = float64(out.NoAnswerFalsePositiveQueries) /
			float64(out.NoAnswerQueries)
		out.CorrectAbstentionRate = float64(out.NoAnswerAbstentions) /
			float64(out.NoAnswerQueries)
		out.StrongEvidenceNoAnswerRate = float64(out.StrongEvidenceNoAnswerQueries) /
			float64(out.NoAnswerQueries)
	}
	if out.AnswerableQueries > 0 {
		out.AbstentionFalseNegativeRate = float64(out.AnswerableAbstentions) /
			float64(out.AnswerableQueries)
	}
	out.AbstentionFalsePositiveRate = float64(out.AbstainedQueries-out.NoAnswerAbstentions) /
		float64(max(out.AbstainedQueries, 1))
	out.LatencyP50Ms = percentile(latencies, 0.50)
	out.LatencyP95Ms = percentile(latencies, 0.95)
	return out
}

// percentile 使用 nearest-rank；样本量小时不会因为插值制造出比实测更乐观的数。
func percentile(values []float64, ratio float64) float64 {
	if len(values) == 0 {
		return 0
	}
	ordered := append([]float64{}, values...)
	sort.Float64s(ordered)
	index := int(float64(len(ordered))*ratio+0.999999) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(ordered) {
		index = len(ordered) - 1
	}
	return ordered[index]
}

// DurationMilliseconds 保留三位小数，便于报告稳定复现且不夸大精度。
func DurationMilliseconds(start time.Time, end time.Time) float64 {
	return float64(end.Sub(start).Microseconds()) / 1000
}

func uniqueStrings(values []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func objectFloat(object *pyjson.Object, key string) float64 {
	value, present := object.Get(key)
	if !present {
		return 0
	}
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	}
	return 0
}

// MarshalJSON 保证空切片输出 [] 而不是 null，便于脚本消费。
func (s QueryScore) MarshalJSON() ([]byte, error) {
	type alias QueryScore
	value := alias(s)
	if value.RelevantCaseIDs == nil {
		value.RelevantCaseIDs = []string{}
	}
	if value.RelevantDocURLs == nil {
		value.RelevantDocURLs = []string{}
	}
	if value.RankedLabels == nil {
		value.RankedLabels = []string{}
	}
	if value.RelevantRanks == nil {
		value.RelevantRanks = []int{}
	}
	if value.RetrievalSignals.MatchedQueryTerms == nil {
		value.RetrievalSignals.MatchedQueryTerms = []string{}
	}
	if value.RetrievalSignals.UnmatchedQueryTerms == nil {
		value.RetrievalSignals.UnmatchedQueryTerms = []string{}
	}
	return json.Marshal(value)
}
