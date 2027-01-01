package kb

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

const (
	// IngestSearchAPIURL GitHub Search API 的地址（`client.get("…/search/issues", …)`）。
	IngestSearchAPIURL = "https://api.github.com/search/issues"
	IngestAccept       = "application/vnd.github+json"
	// IngestUserAgent GitHub REST API 要求的可识别客户端标识。
	IngestUserAgent = "deployfix"
	// IngestTimeoutSeconds `httpx.Client(..., timeout=30)`.
	IngestTimeoutSeconds = 30.0
	// IngestDelaySeconds 仓库/子句之间的限流 sleep（未认证限额 10 次/分）。
	IngestDelaySeconds = 6.0
	// IngestMaxIssuesDefault `max_issues: int = 30`（进 `per_page`）。
	IngestMaxIssuesDefault = 30
	// IngestSort / IngestOrder 两个排序参数（逐字）。
	IngestSort           = "updated"
	IngestOrder          = "desc"
	IngestQualityMinBody = 60
	// IngestDocTitleChars `item["title"][:180]`。
	IngestDocTitleChars = 180
	// IngestDocIDSeparator `f"{url}#c{idx}"` 里的 `#c`。
	IngestDocIDSeparator = "#c"
	// IngestDocSource 摄取进来的块 `source="github"`（`KBDoc` 的默认值）。
	IngestDocSource        = "github"
	IngestHTTPStatusPrefix = " (HTTP "
	IngestFailureSuffix    = ")"
	NetworkFailureKind     = "NetworkError"
)

var IngestSearchQueries = []string{
	`(error OR failed OR exception OR panic OR cannot)`,
	`(port OR "already in use" OR allocated OR bind OR network OR permission)`,
}

const mysqlServerRepo = "mysql/mysql-server"

func rejectAutomatedIssue(repo string, title any) bool {
	text, ok := title.(string)
	if !ok || !strings.EqualFold(repo, mysqlServerRepo) {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "[aw]")
}

const IngestErrorKeywordPattern = "(error|failed|exception|traceback|panic|not found|cannot|denied|fatal|报错|失败|不可用)"

var IngestErrorKeyword = regexp.MustCompile("(?i)" + IngestErrorKeywordPattern)

// ── 状态库（`fetch_state.db`）的三条语句 ─────────────────────────────────────

const (
	IngestSyncStateCreateSQL = "CREATE TABLE IF NOT EXISTS sync_state (repo TEXT PRIMARY KEY, cursor TEXT)"
	IngestKBSeenCreateSQL    = "CREATE TABLE IF NOT EXISTS kb_seen (url TEXT PRIMARY KEY, ts TEXT)"
	IngestSeenSelectSQL      = "SELECT url FROM kb_seen"
	IngestSeenInsertSQL      = "INSERT OR IGNORE INTO kb_seen (url, ts) VALUES (?,?)"
)

// ── 注入面（摄取面 10 项 + 批量提交控制）────────────────────────────────────

type IngestDeps struct {
	Deps
	SQLiteWrite SQLiteDB
	DeferSeen   bool
	// EnableComments explicitly enables the production comment phase. Golden and
	// injected paths leave it false, independent of their storage implementation.
	EnableComments bool
	NowUTCISO      func() string
	Sleep          func(seconds float64)
}

func (d IngestDeps) Require() IngestDeps {
	d.Deps = d.Deps.Require()
	missing := []string{}
	if d.SQLiteWrite == nil {
		missing = append(missing, "SQLiteWrite")
	}
	if d.NowUTCISO == nil {
		missing = append(missing, "NowUTCISO")
	}
	if d.Sleep == nil {
		missing = append(missing, "Sleep")
	}
	if len(missing) > 0 {
		panic("kb: IngestDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 SQLiteWrite 状态库永远写不进、缺 NowUTCISO 时间不可复现、" +
			"缺 Sleep 6s 限流被静默吃掉 —— 全是假结论）")
	}
	return d
}

func IngestInjectionPointCount() int { return 10 }

// ── build_search_queries ─────────────────────────────────────────────────────

func BuildSearchQueries(repo string) []string {
	out := make([]string, 0, len(IngestSearchQueries))
	for _, keyword := range IngestSearchQueries {
		out = append(out, "repo:"+repo+" type:issue is:issue state:closed "+keyword)
	}
	return out
}

// ── github_fetch_sync ────────────────────────────────────────────────────────

type IngestItem struct {
	Repo    string
	Number  any
	Title   any
	Body    string
	HTMLURL any
	// comments is populated only by the production fetcher after this Issue
	// passes QualityGate. Injected fetchers leave it empty.
	comments []IssueComment
}

// Object 折成保序对象（`repo` / `number` / `title` / `body` / `html_url`）。
func (i *IngestItem) Object() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("repo", i.Repo),
		pyjson.F("number", i.Number),
		pyjson.F("title", i.Title),
		pyjson.F("body", i.Body),
		pyjson.F("html_url", i.HTMLURL),
	)
}

type IngestFetcher func(whitelist []string, token string, maxIssues int) ([]*IngestItem, []string, error)

func IngestSearchURL(query string, maxIssues int) string {
	return IngestSearchAPIURL + "?q=" + quotePlus(query) +
		"&per_page=" + strconv.Itoa(maxIssues) +
		"&sort=" + IngestSort + "&order=" + IngestOrder
}

func quotePlus(text string) string {
	const safe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-~"
	builder := strings.Builder{}
	for _, b := range []byte(text) {
		if strings.IndexByte(safe, b) >= 0 {
			builder.WriteByte(b)
			continue
		}
		if b == ' ' {
			builder.WriteByte('+')
			continue
		}
		builder.WriteString("%")
		builder.WriteString(strings.ToUpper(hexPair(b)))
	}
	return builder.String()
}

// hexPair 把一字节写成两位大写十六进制（`fmt` 太慢且会带 `%!` 噪声）。
func hexPair(b byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[b>>4], digits[b&0x0f]})
}

func GithubFetchSync(deps IngestDeps, whitelist []string, token string, maxIssues int, delayS float64) ([]*IngestItem, []string, error) {
	return fetchGithubSync(deps, whitelist, token, maxIssues, delayS, nil)
}

// fetchGithubSync optionally receives the already-seen URL set from IngestGithub
// so the production comment phase never spends Core API quota on a seen Issue.
func fetchGithubSync(deps IngestDeps, whitelist []string, token string, maxIssues int,
	delayS float64, seen map[string]bool) ([]*IngestItem, []string, error) {
	deps = deps.Require()
	if GateClosedNetwork(deps.GateEnv) {
		return nil, nil, ErrNetworkGateClosed
	}
	if delayS < 0 {
		delayS = IngestDelaySeconds
	}
	headers := [][2]string{{"Accept", IngestAccept}}
	if token != "" {
		headers = append(headers, [2]string{"Authorization", "Bearer " + token})
	}
	out := []*IngestItem{}
	failed := []string{}
	for _, repo := range whitelist {
		seenRepo := map[any]bool{}
		for _, query := range BuildSearchQueries(repo) {
			request := HTTPGet{
				URL:            IngestSearchURL(query, maxIssues),
				Headers:        headers,
				TimeoutSeconds: IngestTimeoutSeconds,
			}
			body, err := deps.HTTP(request)
			var httpErr *PyHTTPError
			if errors.As(err, &httpErr) && isSecondaryRateLimit(httpErr) {
				if seconds, ok := parseRetryAfter(httpErr.RetryAfter); ok {
					deps.Sleep(seconds)
					body, err = deps.HTTP(request)
				}
			}
			if err != nil {
				if errors.As(err, &httpErr) {
					failed = append(failed, repo+IngestHTTPStatusPrefix+
						strconv.Itoa(httpErr.Status)+IngestFailureSuffix)
					deps.Sleep(delayS)
					continue
				}
				if isNetworkGateClosed(err) {
					// 闸门关着不是"网络失败"：如实上抛，调用方据此说"没做"。
					return nil, failed, err
				}
				failed = append(failed, repo+" ("+NetworkFailureKind+IngestFailureSuffix)
				deps.Sleep(delayS)
				continue
			}
			items, err := parseSearchItems(body)
			if err != nil {
				return nil, failed, err
			}
			for _, item := range items {
				if seenRepo[item.HTMLURL] {
					continue // 仓库内按 html_url 去重（两条子句会撞同一批 issue）
				}
				seenRepo[item.HTMLURL] = true
				item.Repo = repo
				if rejectAutomatedIssue(repo, item.Title) {
					continue
				}
				out = append(out, item)
			}
			deps.Sleep(delayS)
		}
	}
	if deps.EnableComments {
		commentsFailed, err := fetchProductionIssueComments(deps, out, token, seen)
		if err != nil {
			return nil, failed, err
		}
		failed = append(failed, commentsFailed...)
	}
	return out, failed, nil
}

func fetchProductionIssueComments(deps IngestDeps, items []*IngestItem, token string,
	seen map[string]bool) ([]string, error) {
	if token == "" {
		return []string{IssueCommentNoTokenFailure}, nil
	}
	failed := []string{}
	requests := map[string]int{}
	budgetReported := map[string]bool{}
	rateLimited := map[string]bool{}
	attempted := map[string]map[string]bool{}
	for _, item := range items {
		if !QualityGate(item) {
			continue
		}
		url, _ := item.HTMLURL.(string)
		if seen != nil {
			if url != "" && seen[url] {
				continue
			}
		}
		repo := item.Repo
		if rateLimited[repo] {
			continue
		}
		if attempted[repo] == nil {
			attempted[repo] = map[string]bool{}
		}
		attemptKey := url
		if attemptKey == "" {
			attemptKey = issueCommentFailureTarget(item, true)
		}
		if attempted[repo][attemptKey] {
			continue
		}
		if requests[repo] >= IssueCommentsPerRepo {
			if !budgetReported[repo] {
				failed = append(failed, IssueCommentBudgetFailure)
				budgetReported[repo] = true
			}
			continue
		}
		attempted[repo][attemptKey] = true
		requests[repo]++
		comments, failure, httpErr, err := fetchIssueCommentsDetailed(deps, item, token, true)
		if err != nil {
			if isNetworkGateClosed(err) {
				return failed, err
			}
			if errors.Is(err, ErrIngestShape) {
				failure = IssueCommentFailurePrefix + issueCommentFailureTarget(item, true) +
					" " + IssueCommentMalformedFailure
			} else {
				return failed, err
			}
		}
		item.comments = comments
		if httpErr != nil && isCoreCommentRateLimit(httpErr) {
			rateLimited[repo] = true
			failed = append(failed, issueCommentRateLimitFailure(httpErr.Status))
			continue
		}
		if failure != "" {
			failed = append(failed, failure)
		}
	}
	return failed, nil
}

func isCoreCommentRateLimit(err *PyHTTPError) bool {
	if err == nil {
		return false
	}
	return err.Status == http.StatusForbidden || err.Status == http.StatusTooManyRequests
}

func isSecondaryRateLimit(err *PyHTTPError) bool {
	return err != nil && err.Status == 403 && err.Kind == "secondary_rate_limit"
}

func parseRetryAfter(value string) (float64, bool) {
	seconds, err := strconv.ParseFloat(value, 64)
	return seconds, err == nil && seconds >= 0
}

var ErrIngestShape = errors.New("kb: GitHub Search API 的响应形状与参考实现不符")

func parseSearchItems(body []byte) ([]*IngestItem, error) {
	parsed, err := pyjson.Decode(body)
	if err != nil {
		return nil, err
	}
	data, ok := parsed.(*pyjson.Object)
	if !ok {
		return nil, ErrIngestShape
	}
	value, _ := data.Get("items")
	rawItems, _ := value.([]any)
	out := make([]*IngestItem, 0, len(rawItems))
	for _, raw := range rawItems {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			return nil, ErrIngestShape
		}
		number, _ := item.Get("number")
		title, present := item.Get("title")
		if !present {
			title = "" // `item.get("title", "")`
		}
		bodyValue, present := item.Get("body")
		body := ""
		if present && truthy(bodyValue) { // `item.get("body") or ""`
			text, ok := bodyValue.(string)
			if !ok {
				return nil, ErrIngestShape
			}
			body = text
		}
		htmlURL, present := item.Get("html_url")
		if !present {
			htmlURL = "" // `item.get("html_url", "")`
		}
		out = append(out, &IngestItem{Number: number, Title: title, Body: body, HTMLURL: htmlURL})
	}
	return out, nil
}

// ── _quality_gate ────────────────────────────────────────────────────────────

func QualityGate(item *IngestItem) bool {
	if item == nil {
		return false
	}
	text := pyStr(item.Title) + "\n" + item.Body
	if !IngestErrorKeyword.MatchString(text) {
		return false
	}
	return utf8.RuneCountInString(item.Body) > IngestQualityMinBody
}

// ── ingest_github ────────────────────────────────────────────────────────────

func IngestGithub(deps IngestDeps, whitelist []string, rawDir string, statePath string, token string,
	maxIssues int, fetch IngestFetcher, now string) ([]KBDoc, []string, error) {
	deps = deps.Require()
	seen := map[string]bool(nil)
	if fetch == nil {
		if GateClosedNetwork(deps.GateEnv) {
			return nil, nil, ErrNetworkGateClosed
		}
	}
	conn, err := deps.SQLiteWrite.Open(statePath)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()
	if err := ensureIngestSchema(conn); err != nil {
		return nil, nil, err
	}
	if fetch == nil {
		existing, err := readSeenURLs(conn)
		if err != nil {
			return nil, nil, err
		}
		seen = existing
		fetch = func(repos []string, token string, issues int) ([]*IngestItem, []string, error) {
			return fetchGithubSync(deps, repos, token, issues, IngestDelaySeconds, seen)
		}
	}
	items, failed, err := fetch(whitelist, token, maxIssues)
	if err != nil {
		return nil, failed, err
	}

	existing, err := readSeenValues(conn)
	if err != nil {
		return nil, failed, err
	}

	createdAt := func() string {
		if now != "" {
			return now
		}
		return deps.NowUTCISO()
	}
	newSeen := []string{}
	docs := []KBDoc{}
	for _, item := range items {
		if item == nil {
			return nil, failed, ErrIngestShape
		}
		if !QualityGate(item) {
			continue
		}
		url, ok := item.HTMLURL.(string)
		if !ok {
			return nil, failed, ErrIngestShape // `KBDoc(url=None)` 在 pydantic 那边是 ValidationError
		}
		_, ok = item.Title.(string)
		if !ok {
			return nil, failed, ErrIngestShape // `item["title"][:180]` 对 None 是 TypeError
		}
		if existing[item.HTMLURL] {
			continue
		}
		existing[item.HTMLURL] = true
		newSeen = append(newSeen, url)
		docs = append(docs, IssueDocs(item, createdAt())...)
	}
	if len(newSeen) > 0 && !deps.DeferSeen {
		for _, url := range newSeen {
			if err := execStatement(conn, IngestSeenInsertSQL, url, createdAt()); err != nil {
				return nil, failed, err
			}
		}
	}
	return docs, failed, nil
}

func readSeenURLs(conn SQLiteConn) (map[string]bool, error) {
	values, err := readSeenValues(conn)
	if err != nil {
		return nil, err
	}
	urls := make(map[string]bool, len(values))
	for value := range values {
		if url, ok := value.(string); ok {
			urls[url] = true
		}
	}
	return urls, nil
}

func readSeenValues(conn SQLiteConn) (map[any]bool, error) {
	cursor, err := conn.Execute(IngestSeenSelectSQL)
	if err != nil {
		return nil, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return nil, err
	}
	existing := map[any]bool{}
	for _, row := range rows {
		if len(row) != 1 {
			return nil, ErrRowShape
		}
		existing[row[0]] = true
	}
	return existing, nil
}

// CommitSeen 在整批索引成功后，按 URL 去重提交到 `fetch_state.db/kb_seen`。
func CommitSeen(deps IngestDeps, statePath string, docs []KBDoc, now string) error {
	deps = deps.Require()
	conn, err := deps.SQLiteWrite.Open(statePath)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := ensureIngestSchema(conn); err != nil {
		return err
	}
	stamp := now
	if stamp == "" {
		stamp = deps.NowUTCISO()
	}
	seen := map[string]bool{}
	for _, doc := range docs {
		if doc.URL == "" || seen[doc.URL] {
			continue
		}
		seen[doc.URL] = true
		if err := execStatement(conn, IngestSeenInsertSQL, doc.URL, stamp); err != nil {
			return err
		}
	}
	return nil
}

func ensureIngestSchema(conn SQLiteConn) error {
	if err := execStatement(conn, IngestSyncStateCreateSQL); err != nil {
		return err
	}
	return execStatement(conn, IngestKBSeenCreateSQL)
}

func lastRepoSegment(repo string) string {
	if index := strings.LastIndex(repo, "/"); index >= 0 {
		return repo[index+1:]
	}
	return repo
}
