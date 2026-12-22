package kb

import (
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"deployfix/src/internal/errs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 知识库检索编排（参考实现 `kb/search.py` 266 行）的**可迁面**。
//
// 检索链**逐字照抄**参考实现：
//
//	sig = extract_signature(raw_error)                      复用 internal/errs（唯一一份）
//	case = store.get_case_by_signature(sig.sig_hash)        **签名 fast-path 在最前**
//	query = sig.normalized_text or raw_error[:300]
//	dense = vector.search(query, top_k*2) if vector else []
//	words = " ".join(query.split()[:30])
//	bm25  = bm25.search(words, top_k*2)
//	hits  = merge_scores(dense, bm25, top_k=top_k)          RRF
//	  rerank（可选）→ **Go 走参考实现缺 fastembed 的那条既有分支：原样返回**
//	返回 {signature, case, hits, mode}
//
// `get_kb(config)` 的**进程内缓存**（按 `kb.db` 的 mtime 失效）**没有迁**：
// 它只是"少开几次连接"的性能优化，对返回体没有影响；调用方每次新建一个
// `KnowledgeBase` 并 `Close()`（参考实现靠 GC 收连接，Go 侧显式关）。
//
// `search_project_issues` 是**真出网**那半（GitHub Search API）：请求形状与结果裁剪逐字照抄，
// 生产 HTTP 原语挂 `DEPLOYFIX_KB_ALLOW_NETWORK`（默认关）。

// KnowledgeBase 是 `kb/search.py::KnowledgeBase` 的可迁面。
type KnowledgeBase struct {
	deps          Deps
	Root          string
	Store         *KBStore
	BM25          *BM25Index
	RerankCfg     map[string]any
	VectorError   string
	Embedder      *Embedder
	Vector        VectorStore
	VectorEnabled bool
}

// NewKnowledgeBase 复刻 `KnowledgeBase.__init__`（含**向量降级分支**）。
//
// 参考实现的顺序也是判据（金标 `opens` / `calls` 记着它）：
// 先 `KBStore` 再 `BM25Index`（两次 connect），最后才碰向量后端。
//
// 降级：`deps.NewVectorStore` 回 `VectorDepsMissing` → 记 `VectorError` 并继续（**不崩**），
// 这就是 `prompt.md` §3.13 / §4.1 P5 行写的"缺依赖时降级 BM25（与现状一致）"。
// **别的**错误照参考实现冒泡（`except VectorDepsMissing` 只吞这一种）——
// 例如"向量库由别的 embedding 模型构建"那条 `RuntimeError`。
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
		} else {
			out.Vector = vector
		}
	}
	return out, nil
}

// RootOf 是**知识库根目录**的唯一一份口径（`KnowledgeBase.__init__` 的前三行）：
//
//	kb_cfg = (config or {}).get("kb") or {}
//	root = Path(os.path.expanduser(kb_cfg.get("path", "~/deployfix-data/kb")))
//
// 检索面与**写面**（`harvest.go` 的落案例/写索引）都用它 —— 抄第二份必然漂移
// （同一个 `kb.db` 被两条路径解析成两个地方 = 案例写进去了却检索不到）。
func RootOf(deps Deps, config map[string]any) string {
	kbConfig := asTable(config["kb"])
	rawPath := PathDefault
	if value, present := kbConfig["path"]; present {
		rawPath = pyStr(value)
	}
	return pytext.PosixPathNormalize(deps.ExpandUser(rawPath))
}

// Mode 复刻 `mode` 属性：`"vector" if self.vector is not None else "bm25"`。
func (kb *KnowledgeBase) Mode() string {
	if kb.Vector != nil {
		return "vector"
	}
	return "bm25"
}

// Close 关掉两条只读连接（参考实现不做；Go 侧调用方必须做）。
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

// SignatureView 是返回体里的 `signature` 段（键序 = 参考实现的 dict 字面量序）。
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

// SearchResult 是 `KnowledgeBase.search` 的返回体（键序 = 参考实现的 dict 字面量序）。
type SearchResult struct {
	Signature *SignatureView
	Case      *FixCase
	Hits      []*pyjson.Object
	Mode      string
}

// Object 折成保序对象（给"进用户可见返回体"的调用方用，docs §10.4 第 77 条）。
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

// Search 复刻 `KnowledgeBase.search(raw_error, top_k=5)`。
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

	dense := []*pyjson.Object{}
	if kb.Vector != nil {
		dense, err = kb.Vector.Search(query, topK*SearchTopKMultiplier)
		if err != nil {
			return nil, err
		}
	}
	words := strings.Join(firstFields(query, SearchWordsLimit), " ")
	keyword, err := kb.BM25.Search(words, topK*SearchTopKMultiplier)
	if err != nil {
		return nil, err
	}
	hits := MergeScores(dense, keyword, WeightDense, WeightBM25, topK)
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
		Case: caseRow,
		Hits: hits,
		Mode: kb.Mode(),
	}, nil
}

// rerank 是**参考实现缺 fastembed 时的那条既有分支**（`except ImportError: return hits`）。
//
// Go 侧没有 fastembed，所以**永远**走这条分支：原样返回，不改变任何顺序。
// **装机差异（登记在 docs §12.23）**：装了 fastembed 的机器上 Python 版会真的重排，
// Go 版不会 —— 这是"可选依赖缺了就降级"的既有语义，不是漏做。
func (kb *KnowledgeBase) rerank(query string, hits []*pyjson.Object) []*pyjson.Object {
	return hits
}

// rerankEnabled 复刻 `self.rerank_cfg.get("enabled")` 的真值判定。
func rerankEnabled(cfg map[string]any) bool {
	return truthy(cfg["enabled"])
}

// firstFields 复刻 `query.split()[:limit]`（Python 的无参 split 按空白切并去首尾空段）。
func firstFields(text string, limit int) []string {
	fields := strings.Fields(text)
	if limit >= 0 && len(fields) > limit {
		fields = fields[:limit]
	}
	return fields
}

// ── GitHub 项目自身 Issue（**真出网**）─────────────────────────────────────

// repoRE 复刻 `r"github\.com[/:]([A-Za-z0-9_.\-]+)/([A-Za-z0-9_.\-]+?)(?:\.git)?$"`。
var repoRE = regexp.MustCompile(`github\.com[/:]([A-Za-z0-9_.\-]+)/([A-Za-z0-9_.\-]+?)(?:\.git)?$`)

// ParseGitHubRepo 复刻 `parse_github_repo`：从 git URL 提 `owner/repo`；
// 非 github（或空）→ nil。注意 `git_url.rstrip("/")` 会吃掉**所有**尾随斜杠。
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

// Issue 是一条项目自身 Issue（键序 = 参考实现那个 dict 字面量序）。
type Issue struct {
	Number   any // `item.get("number")`（缺 → nil）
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

// ErrIssueShape 是"GitHub 回了不是对象的东西"（参考实现是 `data.get` 的 AttributeError）。
var ErrIssueShape = errors.New("kb: GitHub Search API 的响应不是 JSON 对象")

// SearchProjectIssues 复刻 `kb/search.py::search_project_issues(repo, raw_error, top_k=3, token=None)`。
//
// **⚠ 真出网**：打 `https://api.github.com/search/issues?q=…&per_page=<top_k*2>&sort=updated`。
//
// 闸门（`DEPLOYFIX_KB_ALLOW_NETWORK`，默认关）挂在**生产 HTTP 原语**上；
// 这里另有一道"**进门第一步**"：关着时直接回 `ErrNetworkGateClosed`，**一次连接都不发**，
// 用户看到的是"这一步没做"，而不是参考实现里"试过了但没结果"那个形状
// （`except (OSError, ValueError, HTTPError): return []` —— 那会让机器看起来查过了）。
//
// 其余失败**照抄参考实现**：静默降级成空表（Issues 检索是锦上添花，网络/限流/无 token
// 都不该影响主流程）。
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
		return []*Issue{}, nil // 网络/限流：静默降级（与参考实现同形）
	}
	parsed, err := pyjson.Decode(body)
	if err != nil {
		return []*Issue{}, nil // `json.loads` 失败也吞（参考实现抓的是 ValueError）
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

// issueField 复刻 `item.get(key, fallback)`（缺失 → fallback；显式 None → None）。
func issueField(item *pyjson.Object, key string, fallback any) any {
	value, present := item.Get(key)
	if !present {
		return fallback
	}
	return value
}

// issueText 复刻 `(item.get(key) or "")`（缺失 / None / 空串都成空串）。
func issueText(item *pyjson.Object, key string) string {
	value, present := item.Get(key)
	if !present || !truthy(value) {
		return ""
	}
	return pyStr(value)
}

// issueTextOr 复刻 `item.get(key, fallback)` 且结果必须是字符串。
func issueTextOr(item *pyjson.Object, key string, fallback string) string {
	value, present := item.Get(key)
	if !present || value == nil {
		return fallback
	}
	return pyStr(value)
}

// splitIssueTerms 复刻 `re.split(r"[\s,;:()\[\]\"'<>]+", text)`。
//
// Python 的 `re.split` 会在分隔符处切出空段（首尾/连续分隔符），但调用方紧接着
// `if 3 <= len(w) <= 24` 把它们全滤掉了 —— 所以"不产生空段"的扫描器**等价**。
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

// pyQuote 复刻 `urllib.parse.quote(query)`（默认 `safe='/'`、UTF-8、大写十六进制）。
//
// **不能换 `url.QueryEscape`**：它把空格编成 `+`、把 `/` 编成 `%2F` ——
// 那是 form 编码，不是 `quote`；而这条 URL **逐字进金标**（GitHub 那边也按它解释 `repo:`）。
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
