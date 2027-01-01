package kb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"deployfix/src/internal/errs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// KnowledgeBase 是 `kb/search.py::KnowledgeBase` 的可迁面。
type KnowledgeBase struct {
	deps          Deps
	config        map[string]any
	Root          string
	Store         *KBStore
	BM25          *BM25Index
	RerankCfg     map[string]any
	VectorError   string
	Embedder      *Embedder
	Vector        VectorStore
	VectorIndex   *SQLiteVectorStore
	VectorEnabled bool
}

func NewKnowledgeBase(deps Deps, config map[string]any) (*KnowledgeBase, error) {
	deps = deps.Require()
	kbConfig := asTable(config["kb"])
	root := RootOf(deps, config)
	dbPath := pytext.PosixPathJoin(root, DBFileName)

	store, err := NewKBStore(deps, dbPath)
	if err != nil {
		return nil, err
	}
	index, err := NewBM25Index(deps, dbPath)
	if err != nil {
		store.Close()
		return nil, err
	}
	out := &KnowledgeBase{
		deps:      deps,
		config:    config,
		Root:      root,
		Store:     store,
		BM25:      index,
		RerankCfg: asTable(config["rerank"]),
	}
	out.VectorEnabled = truthy(kbConfig["vector"])
	if out.VectorEnabled {
		out.Embedder = NewEmbedder(asTable(config["embedding"]))
		vector, storeErr := deps.NewVectorStore(pytext.PosixPathJoin(root, ChromaDirName), out.Embedder)
		if storeErr != nil {
			var missing VectorDepsMissing
			if !errors.As(storeErr, &missing) {
				out.Close()
				return nil, storeErr
			}
			out.VectorError = storeErr.Error() // 降级：bm25 only（原因给能力表/CLI）
			out.Vector = nil
			out.VectorIndex = nil
		} else {
			out.Vector = vector
			out.VectorIndex, _ = vector.(*SQLiteVectorStore)
		}
	}
	return out, nil
}

func RootOf(deps Deps, config map[string]any) string {
	kbConfig := asTable(config["kb"])
	rawPath := PathDefault
	if value, present := kbConfig["path"]; present {
		rawPath = pyStr(value)
	}
	return pytext.PosixPathNormalize(deps.ExpandUser(rawPath))
}

func (kb *KnowledgeBase) Mode() string {
	if kb.Vector != nil {
		return "vector"
	}
	return "bm25"
}

func (kb *KnowledgeBase) Close() {
	if kb == nil {
		return
	}
	if kb.Store != nil {
		kb.Store.Close()
	}
	if kb.BM25 != nil {
		kb.BM25.Close()
	}
}

type SignatureView struct {
	SigHash    string
	Kind       string
	Structured map[string]any
	Normalized string
}

// Object 把 signature 段折成保序对象。
func (s *SignatureView) Object() *pyjson.Object {
	structured := any(s.Structured)
	if s.Structured == nil {
		structured = map[string]any{}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("sig_hash", s.SigHash),
		pyjson.F("kind", s.Kind),
		pyjson.F("structured", structured),
		pyjson.F("normalized", s.Normalized),
	)
}

type SearchResult struct {
	Signature *SignatureView
	Case      *FixCase
	Hits      []*pyjson.Object
	Mode      string
	// MatchMode 只说明本地 BM25 的查询策略；向量降级时它是全量检索的可靠解释。
	MatchMode SearchMatchMode
	// QueryTerms / KeywordHits 是只读评测诊断，不进入 Object() 的用户可见返回体。
	QueryTerms  []string
	KeywordHits []*pyjson.Object
	// EvidenceText supplies all indexed chunks for the first ranked document to
	// the evidence gate. It is read-only diagnostics and never changes ranking.
	EvidenceText EvidenceTextProvider
}

func (r *SearchResult) Object() *pyjson.Object {
	var caseValue any
	if r.Case != nil {
		caseValue = r.Case.Object()
	}
	hits := make([]any, 0, len(r.Hits))
	for _, hit := range r.Hits {
		hits = append(hits, hit)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("signature", r.Signature.Object()),
		pyjson.F("case", caseValue),
		pyjson.F("hits", hits),
		pyjson.F("mode", r.Mode),
	)
}

func (kb *KnowledgeBase) Search(rawError string, topK int) (*SearchResult, error) {
	sig := errs.ExtractSignature(rawError)

	// ── fast-path：签名精确命中自建案例 ──────────────────────────────────────
	caseRow, err := kb.Store.GetCaseBySignature(sig.SigHash)
	if err != nil {
		return nil, err
	}

	query := sig.NormalizedText
	if query == "" {
		query = pytext.TruncateRunes(rawError, RawErrorFallbackChars)
	}
	query = pytext.TruncateRunes(restoreVersionFragments(query, rawError), RawErrorFallbackChars)
	query = removeVersionPlaceholders(query, rawError)

	dense := []*pyjson.Object{}
	if kb.Vector != nil {
		dense, err = kb.Vector.Search(query, topK*SearchTopKMultiplier)
		if err != nil {
			return nil, err
		}
	}
	words := strings.Join(firstFields(query, SearchWordsLimit), " ")
	keyword, matchMode, err := kb.BM25.SearchWithMode(words, topK*SearchTopKMultiplier)
	if err != nil {
		return nil, err
	}
	hits := MergeScores(dense, keyword, WeightDense, WeightBM25, topK)
	hits = preferResolvedTies(hits)
	if rerankEnabled(kb.RerankCfg) && len(hits) > 0 && kb.Vector != nil {
		hits = kb.rerank(query, hits)
	}
	return &SearchResult{
		Signature: &SignatureView{
			SigHash:    sig.SigHash,
			Kind:       sig.Kind,
			Structured: sig.Structured,
			Normalized: pytext.TruncateRunes(sig.NormalizedText, SignatureNormalizedChars),
		},
		Case:         caseRow,
		Hits:         hits,
		Mode:         kb.Mode(),
		MatchMode:    matchMode,
		QueryTerms:   BM25QueryTerms(words),
		KeywordHits:  keyword,
		EvidenceText: kb.BM25.DocumentText,
	}, nil
}

const (
	resolutionTieTolerance = 0.02
)

var resolutionPhraseRE = regexp.MustCompile(
	`(?i)\b(?:fixed|resolved|workaround)\b|\bupgrade\s+to\b`,
)

var directResolutionNegationRE = regexp.MustCompile(
	`(?i)\b(?:not|never)\s+(?:be\s+)?(?:fixed|resolved)\b`,
)

var issueCommentsHeadingRE = regexp.MustCompile(`(?i)\[github issue comments\]`)

// containsResolutionMarker recognizes explicit resolution language only in the
// labelled comment section. Comment presence alone is not semantic proof.
func containsResolutionMarker(text string) bool {
	location := issueCommentsHeadingRE.FindStringIndex(text)
	if location == nil {
		return false
	}
	comments := text[location[1]:]
	positive := directResolutionNegationRE.ReplaceAllString(comments, " ")
	if resolutionPhraseRE.MatchString(positive) {
		return true
	}
	positive = strings.ReplaceAll(positive, "未修复", "")
	positive = strings.ReplaceAll(positive, "未解决", "")
	return strings.Contains(positive, "修复") ||
		strings.Contains(positive, "已解决") ||
		strings.Contains(positive, "绕过")
}

// preferResolvedTies applies a bounded tie-break after RRF fusion. It returns a
// shallow copy. A resolved hit can cross at most one adjacent near-tie at a time;
// it cannot leapfrog a run of unresolved hits.
func preferResolvedTies(hits []*pyjson.Object) []*pyjson.Object {
	out := append([]*pyjson.Object(nil), hits...)
	for index := 0; index+1 < len(out); index++ {
		leftScore, leftOK := hitScore(out[index])
		rightScore, rightOK := hitScore(out[index+1])
		if !leftOK || !rightOK ||
			!scoresWithinResolutionTolerance(leftScore, rightScore) ||
			resolutionFlag(out[index]) ||
			!resolutionFlag(out[index+1]) {
			continue
		}
		out[index], out[index+1] = out[index+1], out[index]
		index++
	}
	return out
}

func hitScore(hit *pyjson.Object) (float64, bool) {
	if hit == nil {
		return 0, false
	}
	value, present := hit.Get("score")
	if !present {
		return 0, false
	}
	switch score := value.(type) {
	case float64:
		return score, isFinite(score)
	case float32:
		return float64(score), isFinite(float64(score))
	case int:
		return float64(score), true
	case int64:
		return float64(score), true
	case json.Number:
		parsed, err := score.Float64()
		return parsed, err == nil && isFinite(parsed)
	default:
		return 0, false
	}
}

func isFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func scoresWithinResolutionTolerance(anchor float64, other float64) bool {
	// MergeScores returns positive RRF values. Use the larger magnitude so the
	// tolerance is truly relative and does not turn small scores into broad ties.
	scale := math.Max(math.Abs(anchor), math.Abs(other))
	if scale == 0 {
		return false
	}
	return math.Abs(anchor-other) <= resolutionTieTolerance*scale
}

func resolutionFlag(hit *pyjson.Object) bool {
	if hit == nil {
		return false
	}
	value, present := hit.Get("text")
	if !present {
		return false
	}
	text, ok := value.(string)
	return ok && containsResolutionMarker(text)
}

var versionInRawRE = regexp.MustCompile(`(?i)\bv?[0-9]+(?:\.[0-9]+){1,3}(?:[-+][0-9a-z.-]+)?\b|\b[0-9]{2,5}\b`)

func restoreVersionFragments(normalized string, raw string) string {
	if !strings.Contains(normalized, "VER") {
		return normalized
	}
	fragments := []string{}
	for _, match := range versionInRawRE.FindAllString(raw, -1) {
		if !containsString(fragments, match) {
			fragments = append(fragments, match)
		}
	}
	if len(fragments) == 0 {
		return normalized
	}
	return normalized + " " + strings.Join(fragments, " ")
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func removeVersionPlaceholders(text string, raw string) string {
	placeholderFields := map[string]bool{}
	for _, match := range versionInRawRE.FindAllString(raw, -1) {
		field := "VER"
		if strings.HasPrefix(match, "v") || strings.HasPrefix(match, "V") {
			field = "vVER"
		}
		placeholderFields[field] = true
	}
	if len(placeholderFields) == 0 {
		return text
	}
	fieldVersionMatches := func(text string, field string) bool {
		for _, match := range versionInRawRE.FindAllString(text, -1) {
			if strings.HasPrefix(match, "v") || strings.HasPrefix(match, "V") {
				if field == "vVER" {
					return true
				}
				continue
			}
			if field == "VER" {
				return true
			}
		}
		return false
	}
	fields := strings.Fields(text)
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		_, remainder, found := strings.Cut(field, "=")
		placeholder := field
		if found {
			placeholder = remainder
		}
		if placeholderFields[placeholder] && fieldVersionMatches(raw, placeholder) {
			continue
		}
		if strings.TrimSpace(field) != "" {
			out = append(out, field)
		}
	}
	return strings.Join(out, " ")
}

func (kb *KnowledgeBase) rerank(query string, hits []*pyjson.Object) []*pyjson.Object {
	return hits
}

func rerankEnabled(cfg map[string]any) bool {
	return truthy(cfg["enabled"])
}

func firstFields(text string, limit int) []string {
	fields := strings.Fields(text)
	if limit >= 0 && len(fields) > limit {
		fields = fields[:limit]
	}
	return fields
}

var repoRE = regexp.MustCompile(`github\.com[/:]([A-Za-z0-9_.\-]+)/([A-Za-z0-9_.\-]+?)(?:\.git)?$`)

func ParseGitHubRepo(gitURL string) *string {
	if gitURL == "" {
		return nil
	}
	found := repoRE.FindStringSubmatch(strings.TrimRight(gitURL, "/"))
	if found == nil {
		return nil
	}
	value := found[1] + "/" + found[2]
	return &value
}

type Issue struct {
	Number   any
	Title    string
	URL      string
	State    string
	Comments any // `item.get("comments", 0)`
	Text     string
}

// Object 折成保序对象。
func (i *Issue) Object() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("number", i.Number),
		pyjson.F("title", i.Title),
		pyjson.F("url", i.URL),
		pyjson.F("state", i.State),
		pyjson.F("comments", i.Comments),
		pyjson.F("text", i.Text),
	)
}

var ErrIssueShape = errors.New("kb: GitHub Search API 的响应不是 JSON 对象")

func SearchProjectIssues(deps Deps, repo string, rawError string, topK int, token *string) ([]*Issue, error) {
	if GateClosedNetwork(deps.GateEnv) {
		return nil, ErrNetworkGateClosed
	}
	sig := errs.ExtractSignature(rawError)
	terms := sig.NormalizedText
	if terms == "" {
		terms = rawError
	}
	words := []string{}
	for _, word := range splitIssueTerms(strings.ToLower(terms)) {
		length := utf8.RuneCountInString(word)
		if length < IssueWordMin || length > IssueWordMax {
			continue
		}
		words = append(words, word)
		if len(words) >= IssueWordsLimit {
			break
		}
	}
	if len(words) == 0 {
		return []*Issue{}, nil
	}
	query := "repo:" + repo + " " + strings.Join(words, " ")
	url := IssueURLPrefix + pyQuote(query) +
		"&per_page=" + strconv.Itoa(topK*SearchTopKMultiplier) + "&sort=updated"
	headers := [][2]string{{"Accept", IssueAccept}, {"User-Agent", IssueUserAgent}}
	tok := ""
	if token != nil {
		tok = *token
	}
	if tok == "" {
		tok = deps.Env(TokenEnv)
	}
	if tok != "" {
		headers = append(headers, [2]string{"Authorization", "Bearer " + tok})
	}
	body, err := deps.HTTP(HTTPGet{URL: url, Headers: headers, TimeoutSeconds: IssueTimeoutSeconds})
	if err != nil {
		if isNetworkGateClosed(err) {
			return nil, err // 闸门关着不是"网络失败"，如实上抛（调用方据此说"没做"）
		}
		return []*Issue{}, nil
	}
	parsed, err := pyjson.Decode(body)
	if err != nil {
		return []*Issue{}, nil
	}
	data, ok := parsed.(*pyjson.Object)
	if !ok {
		return nil, ErrIssueShape
	}
	itemsValue, _ := data.Get("items")
	items, _ := itemsValue.([]any)
	out := []*Issue{}
	for index, raw := range items {
		if index >= topK {
			break
		}
		item, ok := raw.(*pyjson.Object)
		if !ok {
			return nil, ErrIssueShape
		}
		out = append(out, &Issue{
			Number:   issueField(item, "number", nil),
			Title:    pytext.TruncateRunes(issueText(item, "title"), IssueTitleChars),
			URL:      issueTextOr(item, "html_url", ""),
			State:    issueTextOr(item, "state", ""),
			Comments: issueField(item, "comments", 0),
			Text:     pytext.TruncateRunes(issueText(item, "body"), IssueBodyChars),
		})
	}
	return out, nil
}

func issueField(item *pyjson.Object, key string, fallback any) any {
	value, present := item.Get(key)
	if !present {
		return fallback
	}
	return value
}

func issueText(item *pyjson.Object, key string) string {
	value, present := item.Get(key)
	if !present || !truthy(value) {
		return ""
	}
	return pyStr(value)
}

func issueTextOr(item *pyjson.Object, key string, fallback string) string {
	value, present := item.Get(key)
	if !present || value == nil {
		return fallback
	}
	return pyStr(value)
}

func splitIssueTerms(text string) []string {
	out := []string{}
	current := []rune{}
	flush := func() {
		if len(current) > 0 {
			out = append(out, string(current))
		}
		current = nil
	}
	for _, char := range text {
		if unicode.IsSpace(char) || strings.ContainsRune(`,;:()[]"'<>`, char) {
			flush()
			continue
		}
		current = append(current, char)
	}
	flush()
	return out
}

func pyQuote(text string) string {
	const safe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-~/"
	builder := strings.Builder{}
	for _, b := range []byte(text) {
		if strings.IndexByte(safe, b) >= 0 {
			builder.WriteByte(b)
			continue
		}
		builder.WriteString("%")
		builder.WriteString(strings.ToUpper(hex.EncodeToString([]byte{b})))
	}
	return builder.String()
}
