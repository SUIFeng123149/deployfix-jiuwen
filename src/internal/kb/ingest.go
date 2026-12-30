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

// GitHub Issues **摄取**（G2）：参考实现 `kb/ingest.py`（143 行）的整条链
// （`build_search_queries` / `github_fetch_sync` / `_quality_gate` / `ingest_github`）
// + `kb/search.py::KnowledgeBase.index_docs` 的写入口（`write.go::IndexDocs`）。
//
// # 两条不可让步的纪律
//
//  1. **出网默认关着**：`github_fetch_sync` 打的是 `https://api.github.com/search/issues`。
//     生产 HTTP 原语挂 `DEPLOYFIX_KB_ALLOW_NETWORK`（`gatedHTTP`），而这里**另有一道**
//     "进门第一步"的判定：关着时立刻回 `ErrNetworkGateClosed`，**一次请求都不发**，
//     用户看到的是"这一步没做（闸门未开：…）" —— **绝不**返回参考实现里
//     "试过了但没结果"那个形状（`failed` 里塞一条、`out` 空表），那会让用户以为
//     机器上真的查过了。`NetworkCalls()` 关着时恒 0。
//  2. **写盘默认关着**：状态库（`fetch_state.db`）的写连接走 `IngestDeps.SQLiteWrite`
//     ——**就是**落案例那条链用的 `systemSQLiteWrite`（既有闸门 `DEPLOYFIX_KB_ALLOW_WRITE`）。
//     关着时**一个目录都不建、一个文件都不开**，`WriteCalls()` 恒 0。
//  3. **状态只在索引成功后提交**：生产 `kb sync` 先写 `kb.db`，再调用 `CommitSeen`
//     写 `kb_seen`；索引失败不能留下"已见"记录，否则下一次同步会误报"无新增"
//     并永久漏掉该文档。
//
// # 逐条对位（金标 `kbingest` 冻的是这些）
//
//	build_search_queries(repo)     两条子句族 × `repo:… type:issue is:issue state:closed …`
//	github_fetch_sync(...)         URL 与 4 个查询参数、两个请求头、`per_page=max_issues`、
//	                               **每次查询后 sleep(delay_s)**（含失败那一档）、
//	                               非 200 → `f"{repo} (HTTP {status})"` 且继续、
//	                               仓库内按 `html_url` **去重**、输出的 5 个键的次序
//	_quality_gate(item)            正文/标题命中错误特征词 **且** 正文长度 > 60（**码点**）
//	ingest_github(...)             状态库两条建表 → `SELECT url FROM kb_seen` 增量记忆 →
//	                               `chunk_text` 500/50 分块 → `KBDoc` 的 8 个字段 →
//	                               `INSERT OR IGNORE INTO kb_seen (url, ts)` 逐条
//
// # 分页：**参考实现没有分页**
//
// `github_fetch_sync` 只发**一次**请求/每条子句（`per_page=max_issues`，没有 `page` 参数）——
// 「终止条件」就是"每个仓库 × 两条子句跑完"。Go 侧照抄：**不加** `page`、**不加**循环
// （自己加一层分页 = 一个参考实现没有的行为，金标会当场红）。这条写在这里，
// 免得下一轮有人"顺手补全分页"。
//
// # 与参考实现的三处显式差异（登记在案）
//
//   - **传输层失败的类名**：参考实现记 `type(exc).__name__`（httpx 的 `ConnectError` /
//     `ReadTimeout` / …）。Go 没有 httpx 的异常类名 ⇒ 统一记 `NetworkError`
//     （见 `NetworkFailureKind`；金标 `kbingest` 的 `allowed_differences.json` 有这一条）。
//   - **代理**：参考实现走 `httpx.Client`，它**认** `HTTP_PROXY`/`HTTPS_PROXY`；Go 的生产
//     HTTP 原语**忽略宿主代理**（`Proxy: nil`，`internal/tools` 早就统一到这条口径，
//     本机 shell 里的 `http_proxy` 指向一个未启动的 Clash）。
//   - **1xx/3xx**：参考实现按 `status_code != 200` 判失败，而 Go 的生产 HTTP 原语只在
//     `>= 400` 时回错（1xx/3xx 被当成功，且 Go 的 `http.Client` 默认跟随跳转）。
//     GitHub API 在这条端点上只会回 200 或 4xx ⇒ 这一档**不可达**，如实登记。

// ── 常量（进金标 `constants` 组）─────────────────────────────────────────────

const (
	// IngestSearchAPIURL GitHub Search API 的地址（`client.get("…/search/issues", …)`）。
	IngestSearchAPIURL = "https://api.github.com/search/issues"
	// IngestAccept / IngestUserAgent 请求头。
	//
	// **注意与 `search_project_issues` 的差别**：`kb/ingest.py` 只给 `Accept`
	// （没有 `User-Agent`），带 token 时再加 `Authorization`。
	IngestAccept = "application/vnd.github+json"
	// IngestUserAgent GitHub REST API 要求的可识别客户端标识。
	IngestUserAgent = "deployfix"
	// IngestTimeoutSeconds `httpx.Client(..., timeout=30)`.
	IngestTimeoutSeconds = 30.0
	// IngestDelaySeconds 仓库/子句之间的限流 sleep（未认证限额 10 次/分）。
	IngestDelaySeconds = 6.0
	// IngestMaxIssuesDefault `max_issues: int = 30`（进 `per_page`）。
	IngestMaxIssuesDefault = 30
	// IngestSort / IngestOrder 两个排序参数（逐字）。
	IngestSort  = "updated"
	IngestOrder = "desc"
	// IngestQualityMinBody `len(item.get("body") or "") > 60`（**码点**数）。
	IngestQualityMinBody = 60
	// IngestDocTitleChars `item["title"][:180]`。
	IngestDocTitleChars = 180
	// IngestDocIDSeparator `f"{url}#c{idx}"` 里的 `#c`。
	IngestDocIDSeparator = "#c"
	// IngestDocSource 摄取进来的块 `source="github"`（`KBDoc` 的默认值）。
	IngestDocSource = "github"
	// IngestHTTPStatusPrefix / IngestFailureSuffix 失败清单的**逐字形状**：
	// `f"{repo} (HTTP {status})"` / `f"{repo} ({type(exc).__name__})"`。
	IngestHTTPStatusPrefix = " (HTTP "
	IngestFailureSuffix    = ")"
	// NetworkFailureKind 传输层失败在 Go 侧的类名（见文件头第三条差异）。
	NetworkFailureKind = "NetworkError"
)

// IngestSearchQueries 是两条 GitHub 搜索子句族（`SEARCH_QUERIES`，**顺序与内容都是契约**）。
//
// 参考实现的注释写着为什么**不用** `label:bug`：各仓库标签名不统一会被精确匹配卡死
// （docker/compose 实测 0 结果）。照抄，不"优化"。
var IngestSearchQueries = []string{
	`(error OR failed OR exception OR panic OR cannot)`,
	`(port OR "already in use" OR allocated OR bind OR network OR permission)`,
}

const mysqlServerRepo = "mysql/mysql-server"

// rejectAutomatedIssue drops GitHub Agentic Workflows maintenance records that
// pass the generic error keyword gate but are not deployment knowledge. The
// exception is limited to mysql/mysql-server, whose issue history contains
// enough generated noise to materially displace operational issues.
func rejectAutomatedIssue(repo string, title any) bool {
	text, ok := title.(string)
	if !ok || !strings.EqualFold(repo, mysqlServerRepo) {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "[aw]")
}

// IngestErrorKeywordPattern 是 `ERROR_KEYWORD` 的**模式串**（不含编译标志）——
// 与 `re.compile(r"…", re.IGNORECASE)` 的 `.pattern` 逐字同形，所以它能进金标 `constants`。
const IngestErrorKeywordPattern = "(error|failed|exception|traceback|panic|not found|cannot|denied|fatal|报错|失败|不可用)"

// IngestErrorKeyword 是 `ERROR_KEYWORD`（大小写不敏感；Go 侧用内联 `(?i)`，
// Python 侧是 `re.IGNORECASE` —— 表现形式不同、口径相同，由 `quality_gate` 的用例钉）。
var IngestErrorKeyword = regexp.MustCompile("(?i)" + IngestErrorKeywordPattern)

// ── 状态库（`fetch_state.db`）的三条语句 ─────────────────────────────────────

const (
	// IngestSyncStateCreateSQL / IngestKBSeenCreateSQL `ingest_github` 的两条建表
	// （**DDL，不进金标契约**：参考实现是 `execute` + `commit`，Go 侧同一个 `Execute` 原语）。
	IngestSyncStateCreateSQL = "CREATE TABLE IF NOT EXISTS sync_state (repo TEXT PRIMARY KEY, cursor TEXT)"
	IngestKBSeenCreateSQL    = "CREATE TABLE IF NOT EXISTS kb_seen (url TEXT PRIMARY KEY, ts TEXT)"
	// IngestSeenSelectSQL 增量记忆的读（**进契约**：`{r[0] for r in …fetchall()}`）。
	IngestSeenSelectSQL = "SELECT url FROM kb_seen"
	// IngestSeenInsertSQL 新 URL 的回填（参考实现走 `executemany`，Go 逐条 `Execute`
	// ——**同一条语句、同一个次序**，只是驱动形态不同；金标按**逐条**记账，两侧同形）。
	IngestSeenInsertSQL = "INSERT OR IGNORE INTO kb_seen (url, ts) VALUES (?,?)"
)

// ── 注入面（摄取面 10 项 + 批量提交控制）────────────────────────────────────

// IngestDeps 是**摄取面**的注入面：检索面 `Deps`（7 项）嵌入 + 摄取面自己的 3 项。
//
// 为什么嵌入而不是另起一套：出网闸门（`GateEnv`）、`HTTP`、`Env`（`GITHUB_TOKEN`）、
// `ExpandUser` 的口径必须与检索面**逐字相同**；分开写就会漂出第二份口径
// （与 `HarvestDeps` 同一条理由）。
//
// `DeferSeen` 是可选批处理控制，不计入 10 项装配契约：金标与既有无写面
// 调用方传 false 时保持纯分块语义；生产 `kb sync` 延迟 `kb_seen`，
// 由 `CommitSeen` 在整批索引成功后提交。
type IngestDeps struct {
	Deps
	// SQLiteWrite 状态库（`fetch_state.db`）的**写**连接 —— 与落案例那条链**同一个**
	// 生产原语（`systemSQLiteWrite`，闸门 `DEPLOYFIX_KB_ALLOW_WRITE` 挂在它身上）。
	SQLiteWrite SQLiteDB
	// DeferSeen 只给生产批量同步用：抓取/分块阶段不提交 `kb_seen`，整批索引成功后
	// 由 CommitSeen 一次提交。默认 false 保持旧金标与单函数语义。
	DeferSeen bool
	// EnableComments explicitly enables the production comment phase. Golden and
	// injected paths leave it false, independent of their storage implementation.
	EnableComments bool
	// NowUTCISO `datetime.now(timezone.utc).isoformat(timespec="seconds")` —— `now` 参数
	// 缺省时用它（`kb_seen.ts` 与 `KBDoc.created_at`）。
	NowUTCISO func() string
	// Sleep `time.sleep(delay_s)`（限流）。生产接真 `time.Sleep`；单测/金标传假件
	// ——**真 sleep 6 秒**会让金标与单测跑成分钟级，那是"为了测试而改产品"的反面，
	// 所以把等待做成注入点，**判据是"等了几次、每次多久"**。
	Sleep func(seconds float64)
}

// Require 断言每一项都接上了 —— 先让检索面那张表点名，再点摄取面这三项。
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

// IngestInjectionPointCount 是摄取面必填注入面的个数（检索面 7 + 摄取面 3）。
//
// 改一个要同步改三处：`IngestDeps.Require()`、`ingest_assembly_test.go` 的两张表、
// 真机验收 `acceptance/59` ①。
func IngestInjectionPointCount() int { return 10 }

// ── build_search_queries ─────────────────────────────────────────────────────

// BuildSearchQueries 复刻 `build_search_queries(repo)`：
// `f"repo:{repo} type:issue is:issue state:closed {kw}"`（两条，顺序即契约）。
func BuildSearchQueries(repo string) []string {
	out := make([]string, 0, len(IngestSearchQueries))
	for _, keyword := range IngestSearchQueries {
		out = append(out, "repo:"+repo+" type:issue is:issue state:closed "+keyword)
	}
	return out
}

// ── github_fetch_sync ────────────────────────────────────────────────────────

// IngestItem 是 `github_fetch_sync` 交出来的一条（键序 = 参考实现那个 dict 字面量序）。
//
// `Number` / `Title` / `HTMLURL` 是 `any`：参考实现写的是 `item.get("number")`、
// `item.get("title", "")`、`item.get("html_url", "")` —— 缺键与显式 `None` 是**两档**
// （`get(k, default)` 对显式 None 回 None），Go 侧照抄这个宽度，不提前折成空串。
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

// IngestFetcher 是 `fetch` 参数（参考实现的可注入 fetcher：测试用假数据、不联网）。
type IngestFetcher func(whitelist []string, token string, maxIssues int) ([]*IngestItem, []string, error)

// IngestSearchURL 复刻 httpx 的 `params={...}` 拼出来的**请求 URL**：
//
//	https://api.github.com/search/issues?q=<quote_plus(query)>&per_page=<n>&sort=updated&order=desc
//
// `quote_plus` 与 `urllib.parse.urlencode` 的默认 `quote_via` 同口径：空格 → `+`、
// 安全集 = 字母数字 + `_.-~`（**`/` 要编**，`repo:owner/name` 里的斜杠也在内）。
// 这条 URL **逐字进金标**（换了编码口径 = 另一条请求）。
func IngestSearchURL(query string, maxIssues int) string {
	return IngestSearchAPIURL + "?q=" + quotePlus(query) +
		"&per_page=" + strconv.Itoa(maxIssues) +
		"&sort=" + IngestSort + "&order=" + IngestOrder
}

// quotePlus 复刻 `urllib.parse.quote_plus`（`safe=”`）。
//
// **不能换 `url.QueryEscape`**：它把 `~` 编成 `%7E`（Python 的 `always_safe` 里有 `~`）。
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

// GithubFetchSync 复刻 `github_fetch_sync(whitelist, token, max_issues, delay_s=6.0)`。
//
// 返回 `(items, failed, error)`：`failed` 里每条都是**用户要看到**的东西
// （调用方**必须**展示，不得静默 —— 参考实现的函数注释就是这么写的）。
//
// **进门第一步**：出网闸门关着时直接回 `ErrNetworkGateClosed`（**一次请求都不发**）。
// 其余失败**照抄参考实现**：
//
//   - 非 200：`f"{repo} (HTTP {status})"` 记一条，**sleep 一次**，换下一条子句（不中断整轮）；
//   - 传输层异常（`httpx.HTTPError`）：记一条 `f"{repo} ({类名})"`，sleep 一次，继续；
//   - **别的**异常（如 `resp.json()` 的 JSONDecodeError，Python 那个 `except` 抓不到）
//     **冒出去** —— Go 侧同样上抛（"库坏了"不能看起来像"没结果"）。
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
					// 每个搜索子句只接受一次服务端指定的恢复等待；第二次仍 403
					// 必须进入正常失败记账，不能把“重试后的错误”再次当成新警报。
				}
			}
			if err != nil {
				if errors.As(err, &httpErr) {
					// 参考实现：`resp.status_code != 200` → 记账 + sleep + continue。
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
				return nil, failed, err // `resp.json()` 坏了在参考实现里也会冒出去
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
			deps.Sleep(delayS) // 每条子句之后**总是**等一次（成功/失败都等）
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
	// A comment 403 is conservatively treated as quota/access exhaustion so one
	// failed Core request cannot fan out across every remaining Issue. The token
	// gate above prevents the common unauthenticated 0/60 case.
	return err.Status == http.StatusForbidden || err.Status == http.StatusTooManyRequests
}

func isSecondaryRateLimit(err *PyHTTPError) bool {
	return err != nil && err.Status == 403 && err.Kind == "secondary_rate_limit"
}

func parseRetryAfter(value string) (float64, bool) {
	seconds, err := strconv.ParseFloat(value, 64)
	return seconds, err == nil && seconds >= 0
}

// ErrIngestShape 是"GitHub 回的 JSON 不是参考实现能处理的形状"
// （对位参考实现里会一路冒出去的 `AttributeError` / `TypeError`）。
var ErrIngestShape = errors.New("kb: GitHub Search API 的响应形状与参考实现不符")

// parseSearchItems 复刻 `resp.json().get("items") or []` 那一段。
//
// 三档都照抄：JSON 解不开 → 报错（Python 是 JSONDecodeError，**不在** `except HTTPError` 里）；
// 顶层不是对象 → 报错（`.get` 的 AttributeError）；`items` 里的元素不是对象 → 报错。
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

// QualityGate 复刻 `_quality_gate(item)`：**正文或标题**命中错误特征词，
// **并且**正文长度 > 60。
//
// 长度按**码点**算：Python 的 `len(str)` 数的是字符，Go 的 `len(string)` 数的是字节
// （20 个汉字 = Python 20 / Go 60）—— 用 `len` 会让中文 issue **全部**被误判成"太短"。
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

// IngestGithub 复刻 `ingest_github(whitelist, raw_dir, state_path, token="", max_issues=30,
// fetch=None, now=None) -> tuple[list[KBDoc], list[str]]`。
//
// `rawDir` 与参考实现**一样**：收了参数但不参与计算（留着是为了"注入点两边同形"）。
// `fetch == nil` 时走生产 fetcher（`GithubFetchSync`）—— 那一路**先进门判出网闸门**，
// 关着时**在建目录之前**就响亮回错（不留下一个"建好了却什么都没抓"的状态库）。
//
// 增量记忆：`kb_seen` 记录已入库的 issue URL，重复同步不再重新分块。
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

// ensureIngestSchema 跑 `ingest_github` 开头那两条建表（**DDL 不进契约**）。
func ensureIngestSchema(conn SQLiteConn) error {
	if err := execStatement(conn, IngestSyncStateCreateSQL); err != nil {
		return err
	}
	return execStatement(conn, IngestKBSeenCreateSQL)
}

// lastRepoSegment 复刻 `repo.split("/")[-1]`（`"a/"` → `""`、`"a"` → `"a"`）。
func lastRepoSegment(repo string) string {
	if index := strings.LastIndex(repo, "/"); index >= 0 {
		return repo[index+1:]
	}
	return repo
}
