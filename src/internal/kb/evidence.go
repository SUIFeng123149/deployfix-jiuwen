package kb

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

// EvidenceAssessment 描述首位原始 BM25 候选对查询词的实际覆盖。
//
// 它不改变检索排序，也不产生用户可见返回体字段。同一文档的多个分块先按
// url / doc_id 折叠为同一候选，再合并该文档的全部分块来判定覆盖：答案可能横跨
// 相邻块，不能因为 BM25 只返回少量命中块而把一个能回答的文档误判成弱证据。
type EvidenceAssessment struct {
	QueryTermCount      int
	QueryTerms          []string
	KeywordHitCount     int
	HasBM25Hit          bool
	BM25Coverage        float64
	MatchedQueryTerms   []string
	UnmatchedQueryTerms []string
	ExactHTTPStatus     string
}

// EvidenceTextProvider returns all indexed title/text chunks for one canonical
// document URL. The search query itself remains unchanged; this only gives the
// evidence gate the complete first candidate before it measures coverage.
type EvidenceTextProvider func(url string) ([]string, error)

// AssessEvidence 计算首位去重原始 BM25 候选的查询词覆盖率。
func AssessEvidence(result *SearchResult) EvidenceAssessment {
	if result != nil && result.EvidenceText != nil {
		return AssessEvidenceWithProvider(result, result.EvidenceText)
	}
	return AssessEvidenceWithProvider(result, nil)
}

// AssessEvidenceWithProvider is AssessEvidence plus an optional complete-document
// reader for the first ranked document. Provider errors fall back to the chunks
// already returned by BM25 so a damaged auxiliary read cannot hide usable hits.
func AssessEvidenceWithProvider(result *SearchResult, provider EvidenceTextProvider) EvidenceAssessment {
	out := EvidenceAssessment{
		QueryTerms:          []string{},
		MatchedQueryTerms:   []string{},
		UnmatchedQueryTerms: []string{},
	}
	if result == nil {
		return out
	}
	out.QueryTermCount = len(result.QueryTerms)
	out.QueryTerms = append(out.QueryTerms, result.QueryTerms...)
	seen := map[string]bool{}
	keywordHits := make([]*pyjson.Object, 0, len(result.KeywordHits))
	for _, hit := range result.KeywordHits {
		key := evidenceHitKey(hit)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		keywordHits = append(keywordHits, hit)
	}
	out.KeywordHitCount = len(keywordHits)
	if len(keywordHits) == 0 {
		out.UnmatchedQueryTerms = append(out.UnmatchedQueryTerms, result.QueryTerms...)
		return out
	}

	topKey := evidenceHitKey(keywordHits[0])
	candidateText := []string{}
	for _, hit := range result.KeywordHits {
		if evidenceHitKey(hit) != topKey {
			continue
		}
		candidateText = append(candidateText, objectString(hit, "title"), objectString(hit, "text"))
	}
	if provider != nil && strings.HasPrefix(topKey, "url:") {
		if chunks, err := provider(strings.TrimPrefix(topKey, "url:")); err == nil {
			candidateText = append(candidateText, chunks...)
		}
	}
	out.ExactHTTPStatus, _ = exactHTTPErrorPhrase(strings.Join(candidateText, "\n"))
	candidateTokens := diagnosticTokens(strings.Join(candidateText, "\n"))
	for _, term := range result.QueryTerms {
		if tokenCovered(term, candidateTokens) {
			out.MatchedQueryTerms = append(out.MatchedQueryTerms, term)
			continue
		}
		out.UnmatchedQueryTerms = append(out.UnmatchedQueryTerms, term)
	}
	if out.QueryTermCount > 0 {
		out.BM25Coverage = float64(len(out.MatchedQueryTerms)) / float64(out.QueryTermCount)
	}
	out.HasBM25Hit = true
	return out
}

// IsWeakEvidence 判断首位原始 BM25 候选是否缺少足以支持回答的查询覆盖。
// 规则与评测期冻结候选一致：至少两个词、覆盖率至少达到 85%，并且不能漏掉两类
// 高信息词：数字/版本片段，以及正文中不在首尾的实义词。首尾虚词由查询自然语言带来，
// 单凭覆盖率容易让“同一产品、不同故障”的无答案样本通过。
func IsWeakEvidence(evidence EvidenceAssessment) bool {
	if !evidence.HasBM25Hit {
		return true
	}
	if evidence.BM25Coverage < 0.85 && strings.TrimSpace(evidence.ExactHTTPStatus) != "" &&
		exactHTTPStatusCovered(evidence) {
		return false
	}
	if len(evidence.MatchedQueryTerms) < 2 || evidence.BM25Coverage < 0.85 {
		return true
	}
	all := evidence.QueryTerms
	if len(all) == 0 {
		all = append([]string{}, evidence.MatchedQueryTerms...)
		all = append(all, evidence.UnmatchedQueryTerms...)
	}
	contentIndexes := []int{}
	for index, term := range all {
		if index == 0 || index == len(all)-1 || isStopWord(term) {
			continue
		}
		contentIndexes = append(contentIndexes, index)
	}
	maxMisses := 1
	if len(contentIndexes) <= 2 {
		maxMisses = 0
	}
	misses := 0
	for index, term := range all {
		matched := containsTerm(evidence.MatchedQueryTerms, term)
		if containsDigitRune(term) && !matched {
			return true
		}
		if index == 0 || index == len(all)-1 || isStopWord(term) {
			continue
		}
		if !matched {
			misses++
		}
	}
	return misses > maxMisses
}

// exactHTTPStatusCovered is a narrow exception for a concrete HTTP status
// failure. The status term must match exactly, and at least one other term must
// also match. It does not relax the general coverage threshold for product
// names, versions, ports, or ordinary partial matches.
func exactHTTPStatusCovered(evidence EvidenceAssessment) bool {
	if len(evidence.MatchedQueryTerms) < 2 {
		return false
	}
	status := strings.Fields(strings.ToLower(strings.TrimSpace(evidence.ExactHTTPStatus)))
	statusMatched := false
	otherMatched := false
	for _, term := range evidence.MatchedQueryTerms {
		lower := strings.ToLower(strings.TrimSpace(term))
		isStatusTerm := false
		for _, field := range status {
			if lower == field {
				isStatusTerm = true
				break
			}
		}
		if isStatusTerm {
			statusMatched = true
			continue
		}
		otherMatched = true
	}
	return statusMatched && otherMatched
}

func containsTerm(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}

// ShouldWithholdHits 说明是否应把本次 OR 兜底结果从答案证据中撤下。
// 严格 AND 命中不受这条规则影响；没有关键词命中时也没有可撤下的对象。
func ShouldWithholdHits(result *SearchResult) bool {
	if result == nil || result.MatchMode != SearchMatchAnyTerms || len(result.KeywordHits) == 0 {
		return false
	}
	return IsWeakEvidence(AssessEvidence(result))
}

func evidenceHitKey(hit *pyjson.Object) string {
	if hit == nil {
		return ""
	}
	if url := strings.TrimSpace(objectString(hit, "url")); url != "" {
		return "url:" + url
	}
	if docID := strings.TrimSpace(objectString(hit, "doc_id")); docID != "" {
		return "doc:" + docID
	}
	return ""
}

func objectString(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, present := object.Get(key)
	if !present || value == nil {
		return ""
	}
	text, _ := value.(string)
	return text
}

func diagnosticTokens(text string) []string {
	text = strings.ToLower(text)
	out := strings.FieldsFunc(text, func(char rune) bool {
		return char != '_' && !unicode.IsLetter(char) && !unicode.IsDigit(char)
	})
	current := []rune{}
	flush := func() {
		compound := strings.Trim(string(current), ".-_")
		if compound != "" && (strings.ContainsRune(compound, '.') ||
			strings.ContainsRune(compound, '-')) {
			out = append(out, compound)
		}
		current = nil
	}
	for _, char := range text {
		if char == '_' || char == '.' || char == '-' || unicode.IsLetter(char) ||
			unicode.IsDigit(char) {
			current = append(current, char)
			continue
		}
		flush()
	}
	flush()
	return out
}

func tokenCovered(term string, candidates []string) bool {
	term = strings.ToLower(term)
	for _, candidate := range candidates {
		if candidate == term {
			return true
		}
		if containsDigitRune(term) || strings.ContainsRune(term, '.') ||
			strings.ContainsRune(term, '_') {
			continue
		}
		if containsHanRune(term) && utf8.RuneCountInString(term) >= 2 &&
			strings.Contains(candidate, term) {
			return true
		}
		if morphologicalPolicyVariant(term, candidate) {
			return true
		}
		if morphologicalVariant(term, candidate) {
			return true
		}
	}
	return false
}

func morphologicalPolicyVariant(term string, candidate string) bool {
	termRunes := utf8.RuneCountInString(term)
	candidateRunes := utf8.RuneCountInString(candidate)
	if !containsDigitRune(term) && termRunes >= 4 &&
		strings.HasPrefix(candidate, term) && candidateRunes-termRunes <= 3 {
		if strings.HasPrefix(term, "un") != strings.HasPrefix(candidate, "un") {
			return false
		}
		if !morphologyKnownCollision(term, candidate) {
			return true
		}
	}
	return false
}

// morphologicalVariant recognizes conservative English inflectional differences
// such as distributed/distribution and received/receiver. Prefixes must agree;
// matching then requires either compatible suffixes or the same suffix-normalized
// root of at least four characters. It never falls back to arbitrary substrings,
// so unresolved cannot cover resolved and thread cannot cover read.
func morphologicalVariant(term string, candidate string) bool {
	if containsDigitRune(term) || containsDigitRune(candidate) ||
		strings.ContainsRune(term, '_') || strings.ContainsRune(candidate, '_') ||
		!allASCIILetters(term) || !allASCIILetters(candidate) {
		return false
	}
	if morphologyIrregularPair(term, candidate) {
		return true
	}
	if morphologyKnownExclusion(term, candidate) {
		return false
	}
	if (strings.HasPrefix(term, "un")) != (strings.HasPrefix(candidate, "un")) {
		return false
	}
	return morphologyPair(term, candidate) || morphologyPair(candidate, term) ||
		morphologyRootsMatch(term, candidate)
}

func morphologyPair(left string, right string) bool {
	if base, ok := morphologySuffixBase(left, "s"); ok {
		if morphologyEqual(base, right) || morphologyPair(base, right) {
			return true
		}
		if strings.HasSuffix(right, "ed") {
			return strings.TrimSuffix(base, "e") == strings.TrimSuffix(right, "ed")
		}
		current := []rune(base)
		if len(current) >= 2 && current[len(current)-1] == current[len(current)-2] &&
			!strings.ContainsRune("aeiou", current[len(current)-1]) {
			if morphologyPair(string(current[:len(current)-1]), right) {
				return true
			}
		}
	}
	if base, ok := morphologySuffixBase(left, "ed"); ok {
		if morphologyEqual(base, right) || base+"e" == right ||
			(strings.HasSuffix(right, "ed") && morphologyEqual(base+"e", right)) {
			return true
		}
		for _, suffix := range []string{"ion", "er"} {
			if other, found := morphologySuffixBase(right, suffix); found && base == other {
				return true
			}
		}
	}
	if base, ok := morphologySuffixBase(left, "ing"); ok {
		if base == right || base+"e" == right {
			return true
		}
	}
	return false
}

func morphologyEqual(left string, right string) bool {
	return left == right || strings.TrimSuffix(left, "e") == strings.TrimSuffix(right, "e")
}

func morphologySuffixBase(term string, suffix string) (string, bool) {
	if !strings.HasSuffix(term, suffix) {
		return "", false
	}
	base := strings.TrimSuffix(term, suffix)
	if utf8.RuneCountInString(base) < 3 {
		return "", false
	}
	return base, true
}

func morphologySuffixRoot(term string) (string, bool) {
	for _, suffix := range []string{"ing", "ed", "ion", "al", "er", "or", "s"} {
		if base, ok := morphologySuffixBase(term, suffix); ok {
			term = base
			break
		}
	}
	term = strings.TrimSuffix(term, "e")
	runes := []rune(term)
	if len(runes) >= 2 && runes[len(runes)-1] == runes[len(runes)-2] &&
		!strings.ContainsRune("aeiou", runes[len(runes)-1]) {
		term = string(runes[:len(runes)-1])
	}
	if strings.HasSuffix(term, "i") {
		term = strings.TrimSuffix(term, "i") + "y"
	}
	return term, utf8.RuneCountInString(term) >= 4
}

func morphologyRootsMatch(left string, right string) bool {
	leftBase, leftOK := morphologySuffixBase(left, "s")
	rightBase, rightOK := morphologySuffixBase(right, "s")
	if !leftOK || !rightOK {
		return false
	}
	leftRoot, leftRootOK := morphologySuffixRoot(leftBase)
	rightRoot, rightRootOK := morphologySuffixRoot(rightBase)
	if leftRootOK && rightRootOK && leftRoot == rightRoot {
		return true
	}
	return pluralRootVariant(leftBase) == pluralRootVariant(rightBase)
}

func pluralRootVariant(term string) string {
	term = strings.TrimSuffix(term, "e")
	term = strings.TrimSuffix(term, "i")
	if strings.HasSuffix(term, "es") {
		term = strings.TrimSuffix(term, "es")
	}
	return term
}

func morphologyIrregularPair(term string, candidate string) bool {
	switch term + ":" + candidate {
	case "denied:denial", "denial:denied":
		return true
	}
	return false
}

func morphologyKnownExclusion(term string, candidate string) bool {
	left, right := term, candidate
	if left > right {
		left, right = right, left
	}
	switch left + ":" + right {
	case "flow:flower", "read:reader", "sing:single":
		return true
	}
	return false
}

func morphologyKnownCollision(term string, candidate string) bool {
	left, right := term, candidate
	if left > right {
		left, right = right, left
	}
	switch left + ":" + right {
	case "amount:mount", "art:start", "bind:bookbinding", "cat:certificate",
		"contest:test", "database:metadata", "denial:undenial", "denied:undenied",
		"distributed:undistributed", "distribution:redistribution",
		"dropped:undropped", "false:falsehood", "flow:flower", "host:ghost",
		"locked:unlocked", "log:catalog", "mount:amount", "path:sympathy",
		"port:report", "read:ready", "read:reader", "read:thread",
		"resolved:unresolved", "test:contest", "true:untrue":
		return true
	}
	return false
}

func allASCIILetters(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') {
			return false
		}
	}
	return true
}

func containsHanRune(text string) bool {
	for _, char := range text {
		if unicode.Is(unicode.Han, char) {
			return true
		}
	}
	return false
}

func containsDigitRune(text string) bool {
	for _, char := range text {
		if unicode.IsDigit(char) {
			return true
		}
	}
	return false
}

func isStopWord(term string) bool {
	switch strings.ToLower(strings.TrimSpace(term)) {
	case "a", "an", "and", "are", "as", "at", "be", "before", "after",
		"by", "for", "from", "in", "into", "is", "of", "on", "only",
		"or", "the", "to", "with", "requires", "required", "require",
		"needs", "needed", "need":
		return true
	}
	return false
}
