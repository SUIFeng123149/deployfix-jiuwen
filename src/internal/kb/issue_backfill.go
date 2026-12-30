package kb

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	// IssueBackfillDefaultLimit bounds a repository-wide apply operation.
	IssueBackfillDefaultLimit = 10
	// IssueBackfillMaxLimit is the hard ceiling even when the caller asks larger.
	IssueBackfillMaxLimit = 50
	// IssueBackfillIssueURLTemplate is the canonical single-Issue endpoint.
	IssueBackfillIssueURLTemplate = "https://api.github.com/repos/%s/%s/issues/%s"
	// IssueBackfillCommentsURLTemplate is the bounded comments endpoint used by
	// targeted refresh. It fetches the last page, not the complete comment history.
	IssueBackfillCommentsURLTemplate = "https://api.github.com/repos/%s/%s/issues/%s/comments"
)

var issueBackfillTargetPattern = regexp.MustCompile(
	`^https://github\.com/([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)/issues/([1-9][0-9]*)$`)

// IssueBackfillRequest selects canonical Issues already present in kb_fts.
// Empty IssueURLs/Repo means all indexed Issues, always bounded by Limit.
type IssueBackfillRequest struct {
	DBPath       string
	IssueURLs    []string
	Repo         string
	Limit        int
	AllowMissing bool
	StatePath    string
}

// IssueBackfillTarget is one deterministic selection with its current chunk count.
type IssueBackfillTarget struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	ChunkCount int    `json:"chunk_count"`
}

// IssueBackfillResult reports one selected target. Details is always non-secret.
type IssueBackfillResult struct {
	URL         string `json:"url"`
	Status      string `json:"status"`
	OldChunks   int    `json:"old_chunks"`
	NewChunks   int    `json:"new_chunks"`
	HTTPAttempt int    `json:"http_attempts"`
	Details     string `json:"details,omitempty"`
}

// IssueBackfillReport is suitable for JSON output and deterministic dry-run.
type IssueBackfillReport struct {
	DryRun             bool                  `json:"dry_run"`
	Targets            []IssueBackfillTarget `json:"targets"`
	Results            []IssueBackfillResult `json:"results,omitempty"`
	MaxHTTPAttempts    int                   `json:"max_http_attempts"`
	Applied            int                   `json:"applied"`
	Failed             int                   `json:"failed"`
	VectorsUnsupported bool                  `json:"vectors_unsupported"`
}

// SelectIssueBackfillTargets reads only kb_fts. It does not require a token,
// network gate, or write gate and is safe to use for dry-run.
func SelectIssueBackfillTargets(deps Deps, req IssueBackfillRequest) ([]IssueBackfillTarget, error) {
	deps = deps.Require()
	if strings.TrimSpace(req.DBPath) == "" {
		return nil, errors.New("kb: 缺少知识库路径")
	}
	if req.Limit <= 0 {
		req.Limit = IssueBackfillDefaultLimit
	}
	if req.Limit > IssueBackfillMaxLimit {
		req.Limit = IssueBackfillMaxLimit
	}
	repo := strings.TrimSpace(strings.ToLower(req.Repo))
	if repo != "" {
		if _, _, _, ok := splitCanonicalIssueURL("https://github.com/" + repo + "/issues/1"); !ok {
			return nil, ErrIngestShape
		}
	}
	wanted := map[string]bool{}
	for _, raw := range req.IssueURLs {
		canonical, _, _, ok := splitCanonicalIssueURL(strings.TrimSpace(raw))
		if !ok {
			return nil, ErrIngestShape
		}
		wanted[canonical] = true
	}

	if req.AllowMissing {
		if len(wanted) != 1 || strings.TrimSpace(req.Repo) == "" {
			return nil, errors.New("kb: 定向新增要求一个精确 Issue URL 和允许的仓库")
		}
	}

	conn, err := deps.SQLite.Open(req.DBPath)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	cursor, err := conn.Execute("SELECT url, title FROM kb_fts WHERE url LIKE 'https://github.com/%/issues/%'")
	if err != nil {
		return nil, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return nil, err
	}
	type aggregate struct {
		title string
		count int
	}
	byURL := map[string]aggregate{}
	for _, row := range rows {
		if len(row) != 2 {
			return nil, ErrRowShape
		}
		raw, ok := row[0].(string)
		if !ok {
			return nil, ErrRowShape
		}
		canonical, owner, repoName, ok := splitCanonicalIssueURL(raw)
		if !ok {
			continue
		}
		if repo != "" && strings.ToLower(owner+"/"+repoName) != repo {
			continue
		}
		if len(wanted) > 0 && !wanted[canonical] {
			continue
		}
		item := byURL[canonical]
		item.count++
		if item.title == "" {
			item.title, _ = row[1].(string)
		}
		byURL[canonical] = item
	}
	if len(wanted) > 0 {
		for canonical := range wanted {
			if byURL[canonical].count == 0 && !req.AllowMissing {
				return nil, fmt.Errorf("kb: 精确 Issue URL 不在知识库中：%s", canonical)
			}
		}
	}
	if req.AllowMissing {
		for canonical := range wanted {
			if byURL[canonical].count == 0 {
				byURL[canonical] = aggregate{}
			}
		}
	}
	urls := make([]string, 0, len(byURL))
	for canonical := range byURL {
		urls = append(urls, canonical)
	}
	sort.Strings(urls)
	if len(urls) > req.Limit {
		urls = urls[:req.Limit]
	}
	out := make([]IssueBackfillTarget, 0, len(urls))
	for _, canonical := range urls {
		item := byURL[canonical]
		out = append(out, IssueBackfillTarget{
			URL: canonical, Title: item.title, ChunkCount: item.count,
		})
	}
	return out, nil
}

// BackfillIssueComments fetches the current canonical Issue and its latest
// bounded comments, then replaces that Issue's chunks transactionally. Dry-run
// returns selections without opening HTTP or a write connection.
func BackfillIssueComments(deps IngestDeps, req IssueBackfillRequest, token string,
	apply bool) (*IssueBackfillReport, error) {
	deps = deps.Require()
	targets, err := SelectIssueBackfillTargets(deps.Deps, req)
	if err != nil {
		return nil, err
	}
	report := &IssueBackfillReport{
		DryRun: !apply, Targets: targets, MaxHTTPAttempts: len(targets) * 2,
	}
	if !apply {
		return report, nil
	}
	if strings.TrimSpace(token) == "" {
		return nil, ErrIssueBackfillToken
	}
	if GateClosedNetwork(deps.GateEnv) {
		return nil, ErrNetworkGateClosed
	}
	if GateClosedWrite(deps.GateEnv) {
		return nil, ErrWriteGateClosed
	}
	if err := checkBackfillVectors(deps.Deps, req.DBPath, targets); err != nil {
		if errors.Is(err, ErrIssueBackfillHasVectors) {
			report.VectorsUnsupported = true
		}
		return nil, err
	}
	for _, target := range targets {
		result := IssueBackfillResult{URL: target.URL, OldChunks: target.ChunkCount}
		item, count, failure, err := fetchIssueCanvas(deps, target.URL, token)
		result.HTTPAttempt = count
		if err != nil {
			return nil, err
		}
		if failure != "" {
			result.Status = "failed"
			result.Details = failure
			report.Results = append(report.Results, result)
			report.Failed++
			continue
		}
		if count < 2 {
			result.HTTPAttempt = 2
		}
		docs := IssueDocs(item, deps.NowUTCISO())
		store, err := OpenWriteStoreWithConfig(HarvestDeps{
			Deps: deps.Deps, SQLiteWrite: deps.SQLiteWrite,
			UUID: func() string { return "" }, NowUTCISO: deps.NowUTCISO,
		}, req.DBPath, nil)
		if err != nil {
			return nil, err
		}
		written, replaceErr := store.ReplaceIssueDocs(target.URL, docs)
		store.Close()
		if replaceErr != nil {
			return nil, replaceErr
		}
		result.Status = "applied"
		if target.ChunkCount == 0 {
			result.Status = "imported"
		}
		result.NewChunks = written
		if target.ChunkCount == 0 && strings.TrimSpace(req.StatePath) != "" {
			if err := CommitSeen(deps, req.StatePath, docs, ""); err != nil {
				return nil, err
			}
		}
		report.Results = append(report.Results, result)
		report.Applied++
	}
	return report, nil
}

var (
	ErrIssueBackfillToken      = errors.New("kb: 评论回填 apply 需要显式 GitHub token")
	ErrIssueBackfillHasVectors = errors.New("kb: 目标 Issue 已有向量，拒绝只替换词法索引")
)

func checkBackfillVectors(deps Deps, dbPath string, targets []IssueBackfillTarget) error {
	conn, err := deps.SQLite.Open(dbPath)
	if err != nil {
		return err
	}
	defer conn.Close()
	cursor, err := conn.Execute("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='kb_vectors'")
	if err != nil {
		return err
	}
	row, present, err := cursor.FetchOne()
	if err != nil {
		return err
	}
	if !present || len(row) != 1 {
		return ErrRowShape
	}
	count, err := asInt(row[0])
	if err != nil || count == 0 {
		return err
	}
	for _, target := range targets {
		count, err := countByURL(conn, IssueVectorCountSQL, target.URL)
		if err != nil {
			return err
		}
		if count > 0 {
			return ErrIssueBackfillHasVectors
		}
	}
	return nil
}

func fetchIssueCanvas(deps IngestDeps, canonicalURL string, token string) (*IngestItem, int, string, error) {
	canonical, owner, repo, ok := splitCanonicalIssueURL(canonicalURL)
	if !ok {
		return nil, 0, "", ErrIngestShape
	}
	number := canonical[strings.LastIndex(canonical, "/")+1:]
	headers := [][2]string{{"Accept", IngestAccept}, {"User-Agent", IngestUserAgent}}
	if token != "" {
		headers = append(headers, [2]string{"Authorization", "Bearer " + token})
	}
	body, err := deps.HTTP(HTTPGet{
		URL:     fmt.Sprintf(IssueBackfillIssueURLTemplate, owner, repo, number),
		Headers: headers, TimeoutSeconds: IngestTimeoutSeconds,
	})
	if err != nil {
		return nil, 1, issueBackfillHTTPFailure(owner, repo, number, err), nil
	}
	item, totalComments, err := parseIssueCanvas(body, owner, repo, number)
	if err != nil {
		return nil, 1, "", err
	}
	if totalComments == 0 {
		return item, 1, "", nil
	}
	page := (totalComments + IssueCommentsPerPage - 1) / IssueCommentsPerPage
	commentsURL := fmt.Sprintf(IssueBackfillCommentsURLTemplate, owner, repo, number) +
		"?per_page=" + strconv.Itoa(IssueCommentsPerPage) + "&page=" + strconv.Itoa(page)
	commentsBody, err := deps.HTTP(HTTPGet{URL: commentsURL, Headers: headers, TimeoutSeconds: IngestTimeoutSeconds})
	if err != nil {
		return item, 2, issueBackfillHTTPFailure(owner, repo, number, err), nil
	}
	comments, err := ParseIssueComments(commentsBody)
	if err != nil {
		return item, 2, "", err
	}
	usable := make([]IssueComment, 0, len(comments))
	for _, comment := range comments {
		if !CommentBodyHasVisibleText(comment.Body) {
			continue
		}
		comment.Body = pytext.TruncateRunes(comment.Body, IssueCommentMaxRunes)
		usable = append(usable, comment)
	}
	if len(usable) > IssueCommentsPerIssue {
		usable = usable[len(usable)-IssueCommentsPerIssue:]
	}
	item.comments = usable
	return item, 2, "", nil
}

func issueBackfillHTTPFailure(owner, repo, number string, err error) string {
	var httpErr *PyHTTPError
	if errors.As(err, &httpErr) {
		return fmt.Sprintf("comments: %s/%s#%s (HTTP %d)", owner, repo, number, httpErr.Status)
	}
	return fmt.Sprintf("comments: %s/%s#%s (%s)", owner, repo, number, NetworkFailureKind)
}

func parseIssueCanvas(body []byte, owner, repo, number string) (*IngestItem, int, error) {
	parsed, err := pyjson.Decode(body)
	if err != nil {
		return nil, 0, ErrIngestShape
	}
	object, ok := parsed.(*pyjson.Object)
	if !ok {
		return nil, 0, ErrIngestShape
	}
	getString := func(key string) (string, bool) {
		value, present := object.Get(key)
		if !present {
			return "", false
		}
		text, ok := value.(string)
		return text, ok
	}
	htmlURL, ok := getString("html_url")
	if !ok || htmlURL != "https://github.com/"+owner+"/"+repo+"/issues/"+number {
		return nil, 0, ErrIngestShape
	}
	title, ok := getString("title")
	if !ok || strings.TrimSpace(title) == "" {
		return nil, 0, ErrIngestShape
	}
	bodyText := ""
	if value, present := object.Get("body"); present && value != nil {
		bodyText, ok = value.(string)
		if !ok {
			return nil, 0, ErrIngestShape
		}
	}
	comments, present := object.Get("comments")
	if !present {
		return nil, 0, ErrIngestShape
	}
	commentCount, err := asInt(comments)
	if err != nil || commentCount < 0 {
		return nil, 0, ErrIngestShape
	}
	return &IngestItem{
		Repo: owner + "/" + repo, Number: jsonNumber(number), Title: title,
		Body: bodyText, HTMLURL: htmlURL,
	}, commentCount, nil
}

func jsonNumber(text string) any { return json.Number(text) }

func splitCanonicalIssueURL(raw string) (string, string, string, bool) {
	match := issueBackfillTargetPattern.FindStringSubmatch(raw)
	if match == nil {
		return "", "", "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", "", "", false
	}
	return "https://github.com/" + match[1] + "/" + match[2] + "/issues/" + match[3],
		match[1], match[2], true
}

// IssueDocs is the single deterministic Issue chunk builder shared by sync and
// targeted comment backfill.
func IssueDocs(item *IngestItem, createdAt string) []KBDoc {
	if item == nil {
		return nil
	}
	canonical := issueString(item.HTMLURL)
	title, ok := item.Title.(string)
	if !ok {
		return nil
	}
	text := IssueSolutionText(title, item.Body, item.comments)
	chunks := ChunkText(text, ChunkSizeDefault, ChunkOverlapDefault)
	docs := make([]KBDoc, 0, len(chunks))
	for index, chunk := range chunks {
		docs = append(docs, KBDoc{
			DocID:  strings.ReplaceAll(canonical+IngestDocIDSeparator+strconv.Itoa(index), "/", "_"),
			Source: IngestDocSource, URL: canonical,
			Title: pytext.TruncateRunes(title, IngestDocTitleChars),
			Stack: lastRepoSegment(item.Repo), Text: chunk, ChunkIndex: index,
			CreatedAt: createdAt,
		})
	}
	return docs
}

func issueString(value any) string { text, _ := value.(string); return text }
