package kb

import (
	"crypto/sha1"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// BM25Index 是 `rag/bm25.py::BM25Index` 的只读对位（连接同样"打开一次、复用"）。
type BM25Index struct {
	deps   Deps
	dbPath string
	conn   SQLiteConn
}

// SearchMatchMode 说明这组命中来自严格 AND，还是空结果后的强 OR 兜底。
type SearchMatchMode string

const (
	SearchMatchAllTerms SearchMatchMode = "all_terms"
	SearchMatchAnyTerms SearchMatchMode = "any_terms"
)

func NewBM25Index(deps Deps, dbPath string) (*BM25Index, error) {
	conn, err := deps.SQLite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	return &BM25Index{deps: deps, dbPath: dbPath, conn: conn}, nil
}

// Close 关掉这条连接。
func (b *BM25Index) Close() {
	if b != nil && b.conn != nil {
		b.conn.Close()
		b.conn = nil
	}
}

func (b *BM25Index) Search(query string, topK int) ([]*pyjson.Object, error) {
	hits, _, err := b.SearchWithMode(query, topK)
	return hits, err
}

func (b *BM25Index) SearchWithMode(query string, topK int) ([]*pyjson.Object, SearchMatchMode, error) {
	terms := enhancedQueryTerms(query)
	ftsTerms := ftsQueryTerms(terms)
	if len(ftsTerms) == 0 {
		if len(terms) == 0 || len(missingFTSSubstrings(terms)) == 0 {
			return b.searchFTS(BM25NoMatchQuery, SearchMatchAllTerms, topK)
		}
		return b.searchShortTerms(terms, topK)
	}
	escaped := joinQuoted(ftsTerms, " AND ")
	rows, err := b.queryFTSRows(escaped, topK)
	if err != nil {
		return []*pyjson.Object{}, "", nil
	}
	mode := SearchMatchAllTerms
	if len(rows) == 0 && len(ftsTerms) > 1 {
		mode = SearchMatchAnyTerms
		rows, err = b.queryFTSRows(joinQuoted(ftsTerms, " OR "), topK)
		if err != nil {
			return []*pyjson.Object{}, "", nil
		}
		if phrase, ok := exactHTTPErrorPhrase(query); ok {
			phraseRows, phraseErr := b.queryFTSRows(quotePhrase(phrase), topK)
			if phraseErr == nil {
				rows = mergeRowsByDocID(phraseRows, rows)
			}
		}
		rows = filterStrongAnyTermRows(rows, terms)
		rows = filterRequiredSubstringRows(rows, terms)
		if len(rows) == 0 {
			mode = SearchMatchAllTerms
		}
	} else if len(rows) > 0 {
		rows = filterRequiredSubstringRows(rows, terms)
	}
	out := make([]*pyjson.Object, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			return nil, "", ErrRowShape
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("doc_id", rowText(row[0])),
			pyjson.F("title", rowValue(row[1])),
			pyjson.F("url", rowValue(row[2])),
			pyjson.F("text", pytext.TruncateRunes(rowText(row[3]), BM25TextChars)),
			pyjson.F("score", pyRound(rowFloat(row[4]), BM25ScoreDigits)),
		))
	}
	return out, mode, nil
}

func (b *BM25Index) searchFTS(escaped string, mode SearchMatchMode, topK int) ([]*pyjson.Object, SearchMatchMode, error) {
	rows, err := b.queryFTSRows(escaped, topK)
	if err != nil {
		return []*pyjson.Object{}, "", nil
	}
	out := make([]*pyjson.Object, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			return nil, "", ErrRowShape
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("doc_id", rowText(row[0])),
			pyjson.F("title", rowValue(row[1])),
			pyjson.F("url", rowValue(row[2])),
			pyjson.F("text", pytext.TruncateRunes(rowText(row[3]), BM25TextChars)),
			pyjson.F("score", pyRound(rowFloat(row[4]), BM25ScoreDigits)),
		))
	}
	return out, mode, nil
}

func (b *BM25Index) queryFTSRows(escaped string, topK int) ([]Row, error) {
	cursor, err := b.conn.Execute(BM25SearchSQL, escaped, topK)
	if err != nil {
		return nil, err
	}
	return cursor.FetchAll()
}

// DocumentText returns every indexed title and text chunk for one canonical URL.
// It is used only to assess the first ranked document after search has finished.
func (b *BM25Index) DocumentText(url string) ([]string, error) {
	if b == nil || b.conn == nil || strings.TrimSpace(url) == "" {
		return []string{}, nil
	}
	cursor, err := b.conn.Execute(
		"SELECT title, text FROM kb_fts WHERE url = ? ORDER BY doc_id", strings.TrimSpace(url))
	if err != nil {
		return nil, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows)*2)
	for _, row := range rows {
		if len(row) != 2 {
			return nil, ErrRowShape
		}
		out = append(out, rowText(row[0]), rowText(row[1]))
	}
	return out, nil
}

func (b *BM25Index) searchShortTerms(terms []string, topK int) ([]*pyjson.Object, SearchMatchMode, error) {
	if len(terms) == 0 || topK <= 0 {
		return []*pyjson.Object{}, SearchMatchAllTerms, nil
	}
	conditions := make([]string, 0, len(terms))
	args := make([]any, 0, len(terms))
	for _, term := range terms {
		conditions = append(conditions, "instr(lower(title || char(10) || text), ?) > 0")
		args = append(args, strings.ToLower(term))
	}
	sql := "SELECT doc_id, title, url, text, 0.0 AS score FROM kb_fts WHERE " +
		strings.Join(conditions, " AND ")
	cursor, err := b.conn.Execute(sql, args...)
	if err != nil {
		return []*pyjson.Object{}, "", nil
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return []*pyjson.Object{}, "", nil
	}
	rows = filterRequiredSubstringRows(rows, terms)
	if len(rows) > topK {
		rows = rows[:topK]
	}
	out := make([]*pyjson.Object, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			return nil, "", ErrRowShape
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("doc_id", rowText(row[0])),
			pyjson.F("title", rowValue(row[1])),
			pyjson.F("url", rowValue(row[2])),
			pyjson.F("text", pytext.TruncateRunes(rowText(row[3]), BM25TextChars)),
			pyjson.F("score", pyRound(rowFloat(row[4]), BM25ScoreDigits)),
		))
	}
	return out, SearchMatchAllTerms, nil
}

func BM25QueryTerms(query string) []string {
	return enhancedQueryTerms(query)
}

// ftsQueryTerms 只保留能够交给 FTS5 trigram 的词项。
// 短词与带版本标点的片段仍保留在 BM25QueryTerms 中，由精确子串过滤参与判定。
func ftsQueryTerms(terms []string) []string {
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		if exactSubstringRequired(term) && utf8.RuneCountInString(term) < BM25MinWordLen {
			continue
		}
		if utf8.RuneCountInString(term) >= BM25MinWordLen && allWordRunes(term) {
			out = append(out, term)
		}
	}
	return out
}

func filterStrongAnyTermRows(rows []Row, terms []string) []Row {
	if len(terms) < 2 {
		return rows
	}
	out := make([]Row, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			out = append(out, row) // 形状错误交给调用方响亮报错
			continue
		}
		haystack := rowText(row[1]) + "\n" + rowText(row[3])
		matched := 0
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				matched++
			}
		}
		if matched >= 2 {
			out = append(out, row)
		}
	}
	return out
}

// filterRequiredSubstringRows 强制所有“不能安全交给 FTS5”的短词或版本片段
// 必须原样出现在标题或正文中。查询用户输入的小写形式做比较；不改 SQLite 排序。
func filterRequiredSubstringRows(rows []Row, terms []string) []Row {
	required := missingFTSSubstrings(terms)
	if len(required) == 0 {
		return rows
	}
	type scoredRow struct {
		row    Row
		missed int
	}
	totalRequired := 0
	for _, term := range required {
		if exactSubstringRequired(term) {
			totalRequired++
		}
	}
	candidates := make([]scoredRow, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			candidates = append(candidates, scoredRow{row: row, missed: totalRequired + 1})
			continue
		}
		haystack := strings.ToLower(rowText(row[1]) + "\n" + rowText(row[3]))
		matched := 0
		for _, term := range required {
			if !exactSubstringRequired(term) {
				continue
			}
			if containsRequiredFragment(haystack, term) {
				matched++
			}
		}
		candidates = append(candidates, scoredRow{row: row, missed: totalRequired - matched})
	}
	best := totalRequired + 1
	for _, candidate := range candidates {
		if candidate.missed < best {
			best = candidate.missed
		}
	}
	if best > totalRequired {
		return []Row{}
	}
	out := make([]Row, 0, len(rows))
	for _, candidate := range candidates {
		if candidate.missed == best {
			out = append(out, candidate.row)
		}
	}
	return out
}

// containsRequiredFragment 对数字片段要求 token 边界，避免 1.25.4 误命中
// 11.25.40。非数字短词（如中文“端口”）仍按普通子串匹配。
func containsRequiredFragment(haystack string, term string) bool {
	if term == "" {
		return false
	}
	haystack = strings.ToLower(haystack)
	term = strings.ToLower(term)
	if !containsDigit(term) {
		return strings.Contains(haystack, term)
	}
	for offset := 0; offset <= len(haystack)-len(term); {
		index := strings.Index(haystack[offset:], term)
		if index < 0 {
			return false
		}
		index += offset
		end := index + len(term)
		beforeOK := index == 0 || !isFragmentRune(rune(haystack[index-1]))
		afterOK := end == len(haystack) || !isFragmentRune(rune(haystack[end]))
		if beforeOK && afterOK {
			return true
		}
		offset = index + 1
	}
	return false
}

func isFragmentRune(char rune) bool {
	return unicode.IsLetter(char) || unicode.IsDigit(char) || char == '.' || char == '_' || char == '-'
}

func missingFTSSubstrings(terms []string) []string {
	out := []string{}
	for _, term := range terms {
		if exactSubstringRequired(term) && utf8.RuneCountInString(term) < BM25MinWordLen {
			out = append(out, strings.ToLower(term))
			continue
		}
		if utf8.RuneCountInString(term) >= BM25MinWordLen && allWordRunes(term) {
			continue
		}
		out = append(out, strings.ToLower(term))
	}
	return out
}

func exactSubstringRequired(term string) bool {
	if containsDigit(term) {
		return true
	}
	return utf8.RuneCountInString(term) < BM25MinWordLen && allWordRunes(term)
}

func containsDigit(text string) bool {
	for _, char := range text {
		if unicode.IsDigit(char) {
			return true
		}
	}
	return false
}

func EscapeQuery(query string) string {
	return joinQuoted(queryTerms(query), " AND ")
}

func queryTerms(query string) []string {
	words := []string{}
	current := []rune{}
	flush := func() {
		if len(current) >= BM25MinWordLen {
			words = append(words, string(current))
		}
		current = nil
	}
	for _, char := range query {
		if isWordRune(char) {
			current = append(current, char)
			continue
		}
		flush()
	}
	flush()
	if len(words) > BM25MaxWords {
		words = words[:BM25MaxWords]
	}
	return words
}

// enhancedQueryTerms 在冻结的 FTS 词项之外，保守加入短中文、端口和版本片段。
// 这些片段必须按原始子串命中，不能仅凭 FTS5 的 trigram 近似命中。
func enhancedQueryTerms(query string) []string {
	preserveRawFragments := len(strings.Fields(query)) <= 4
	seen := map[string]bool{}
	terms := []string{}
	var add func(string)
	add = func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if isExactFragment(raw) {
			if !preserveRawFragments {
				return
			}
			normalized := strings.ToLower(raw)
			if !seen[normalized] {
				seen[normalized] = true
				terms = append(terms, raw)
			}
			return
		}
		if !isExactFragment(raw) && !allWordRunes(raw) {
			for _, piece := range queryTerms(raw) {
				add(piece)
			}
			return
		}
		normalized := strings.ToLower(raw)
		if seen[normalized] {
			return
		}
		seen[normalized] = true
		terms = append(terms, raw)
	}
	for _, raw := range strings.Fields(query) {
		if isExactFragment(raw) {
			add(raw)
			continue
		}
		if allWordRunes(raw) {
			if utf8.RuneCountInString(raw) >= BM25MinWordLen {
				add(raw)
			}
			continue
		}
		for _, term := range queryTerms(raw) {
			add(term)
		}
	}
	if phrase, ok := exactHTTPErrorPhrase(query); ok {
		for _, term := range queryTerms(phrase) {
			if containsDigit(term) {
				normalized := strings.ToLower(term)
				if !seen[normalized] {
					seen[normalized] = true
					terms = append(terms, term)
				}
			}
		}
	}
	if len(terms) > BM25MaxWords {
		terms = terms[:BM25MaxWords]
	}
	return terms
}

var exactHTTPErrorPhraseRE = regexp.MustCompile(
	`(?i)\bHTTP(?:\s+(?:ERROR|STATUS))?\s+[45][0-9]{2}\b`,
)

func exactHTTPErrorPhrase(query string) (string, bool) {
	phrase := exactHTTPErrorPhraseRE.FindString(strings.TrimSpace(query))
	if phrase == "" {
		return "", false
	}
	return strings.Join(strings.Fields(phrase), " "), true
}

func quotePhrase(text string) string {
	return `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
}

func mergeRowsByDocID(primary []Row, secondary []Row) []Row {
	out := make([]Row, 0, len(primary)+len(secondary))
	seen := map[string]bool{}
	for _, rows := range [][]Row{primary, secondary} {
		for _, row := range rows {
			if len(row) == 5 {
				docID := rowText(row[0])
				if docID != "" && seen[docID] {
					continue
				}
				if docID != "" {
					seen[docID] = true
				}
			}
			out = append(out, row)
		}
	}
	return out
}

func isExactFragment(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	runes := []rune(text)
	if utf8.RuneCountInString(text) == 2 && allCJK(runes) {
		return true
	}
	if !versionFragmentRE.MatchString(text) {
		return false
	}
	return true
}

var versionFragmentRE = regexp.MustCompile(
	`(?i)^v?[0-9]+(?:[.:][0-9]+)+(?:[-+][0-9a-z.-]+)?$|^[0-9]{2,5}$`)

func allCJK(runes []rune) bool {
	for _, char := range runes {
		if !unicode.Is(unicode.Han, char) {
			return false
		}
	}
	return len(runes) > 0
}

func allWordRunes(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if !isWordRune(char) {
			return false
		}
	}
	return true
}

// joinQuoted 生成短语查询；一个词都不剩时保留 zznope，避免 MATCH 语法错。
func joinQuoted(words []string, operator string) string {
	if len(words) == 0 {
		return BM25NoMatchQuery
	}
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, "\""+word+"\"")
	}
	return strings.Join(quoted, operator)
}

func isWordRune(char rune) bool {
	if char == '_' {
		return true
	}
	return unicode.IsLetter(char) || unicode.IsDigit(char)
}

func DocIDFor(source string, url string, chunkIndex int) string {
	sum := sha1.Sum([]byte(source + "|" + url + "|" + strconv.Itoa(chunkIndex)))
	return hex.EncodeToString(sum[:])[:16]
}

// ── 行取值小工具（Python 的 duck typing：值可能是 None / str / int / float）────────

func rowText(value any) string {
	if value == nil {
		return ""
	}
	return pyStr(value)
}

func rowValue(value any) any { return value }

func rowFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	default:
		if number, ok := value.(interface{ String() string }); ok {
			if parsed, err := strconv.ParseFloat(number.String(), 64); err == nil {
				return parsed
			}
		}
	}
	return 0
}
