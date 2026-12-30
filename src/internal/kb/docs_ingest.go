package kb

// 文档语料摄取（v0.56.155，`CURRENT.md` 产品能力审查 ②「KB 不吃 README/docs」）。
//
// 参考实现的 KB 只吃两路语料：GitHub issue（`ingest.go`）与自家沉淀的修复案例。
// 于是一个项目最该被读的那份「这个项目怎么跑、有哪些环境变量、坑在哪」——README ——
// 反而检索不到。这一层补上它，落到同一张 `kb.db`、同一套 BM25/hybrid 检索里。
//
// 三条纪律（都按 D15「确认不了就不算」与 D81「先写观察、再写原因」来）：
//  1. **闸门先查**：`DEPLOYFIX_KB_ALLOW_NETWORK` 关着时一次请求都不发，回 `ErrNetworkGateClosed`
//     （与 `GithubFetchSync` 同款）；用户看到的是「这一步没做」，不是「试过了但没结果」。
//  2. **断点续抓**：复用 issue 那条路的状态表 `kb_seen`，按 URL 记；重跑不会把同一份 README
//     重复切块塞进库（否则检索结果里全是同一段话的不同副本）。
//  3. **404 不算失败**：有的仓库确实没有 README；那是「没有」，不是「抓坏了」。
//     只有真错误（4xx/5xx、连不上）才进失败清单。
//
// 为什么走 `api.github.com/repos/{repo}/readme` 而不是 `raw.githubusercontent.com`：
// 2026-10-27 本机实测 `raw.githubusercontent.com` 连不上（curl rc=7，IPv4 直接超时），
// 而 `api.github.com` 通（同一次实测 issue 抓取成功）。README 的正文由这家 API 以 base64 给，
// 顺带还给了 `path` 与 `html_url` —— 比猜四个文件名更准，也少三次请求。

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pytext"
)

const (
	// DocsAPIURLTemplate 是「取某个仓库的 README」的接口（GitHub 自己认 README.md/README.rst…）。
	DocsAPIURLTemplate = "https://api.github.com/repos/%s/readme"
	// DocsAccept 与 issue 那条路同一个媒体类型：GitHub 认它才回 v3 JSON。
	DocsAccept = "application/vnd.github+json"
	// DocsSource 是 `KBDoc.Source` 里「文档语料」那个值（`models.go` 早就写着 docs）。
	DocsSource = "docs"
	// DocsTimeoutSeconds 比 issue 那条路宽一点：README 可能几百 KB。
	DocsTimeoutSeconds = 30.0
	// DocsMinRunes 是「太短就不收」的门槛（占位 README、纯徽章页会被挡在这条线下面）。
	DocsMinRunes = 200
	// DocsTitleChars 与 issue 那条路一致：标题截断到 180 个码点。
	DocsTitleChars = 180
)

// RepoDoc 是一份抓回来的原始文档（还没切块）。
type RepoDoc struct {
	Repo string
	Path string
	URL  string
	Text string
}

// docsReadmePayload 是 `GET /repos/{repo}/readme` 的响应里我们用得上的那几个字段。
type docsReadmePayload struct {
	Path     string `json:"path"`
	HTMLURL  string `json:"html_url"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

// FetchRepoDocs 逐个仓库取 README（走闸门、只读、不写盘）。
//
// 回三样：抓到的正文、失败清单（人话）、错误。只有「闸门关着」会以 error 返回；
// 单个仓库抓不到只进失败清单，不影响别的仓库。
func FetchRepoDocs(deps IngestDeps, repos []string) ([]RepoDoc, []string, error) {
	deps = deps.Require()
	if GateClosedNetwork(deps.GateEnv) {
		return nil, nil, ErrNetworkGateClosed
	}
	headers := [][2]string{{"Accept", DocsAccept}}
	if token := deps.Env(TokenEnv); token != "" {
		headers = append(headers, [2]string{"Authorization", "Bearer " + token})
	}
	docs := make([]RepoDoc, 0, len(repos))
	var failed []string
	for _, repo := range repos {
		url := fmt.Sprintf(DocsAPIURLTemplate, repo)
		body, err := deps.HTTP(HTTPGet{URL: url, Headers: headers, TimeoutSeconds: DocsTimeoutSeconds})
		if err != nil {
			var httpErr *PyHTTPError
			if errors.As(err, &httpErr) {
				if httpErr.Status == 404 {
					// 没 README 是常态，不是失败。
					continue
				}
				failed = append(failed, repo+IngestHTTPStatusPrefix+
					strconv.Itoa(httpErr.Status)+IngestFailureSuffix)
				continue
			}
			if isNetworkGateClosed(err) {
				return nil, failed, err
			}
			failed = append(failed, repo+" ("+NetworkFailureKind+IngestFailureSuffix)
			continue
		}
		text, path, htmlURL, ok := decodeReadmePayload(body)
		if !ok {
			failed = append(failed, repo+"（README 响应读不懂）"+IngestFailureSuffix)
			continue
		}
		if text == "" {
			continue
		}
		if htmlURL == "" {
			htmlURL = url
		}
		if path == "" {
			path = "README"
		}
		docs = append(docs, RepoDoc{Repo: repo, Path: path, URL: htmlURL, Text: text})
	}
	return docs, failed, nil
}

// decodeReadmePayload 把 `GET /repos/{repo}/readme` 的响应解成正文 + 路径 + 网页地址。
//
// GitHub 规规矩矩给 `encoding: "base64"`，正文按 60 列换行（必须先把换行去掉再解）；
// 万一哪天改成明文，这里也照收 —— 解不开就返回 ok=false，让上层记一条「读不懂」。
func decodeReadmePayload(body []byte) (string, string, string, bool) {
	var payload docsReadmePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", "", "", false
	}
	if strings.EqualFold(payload.Encoding, "base64") {
		cleaned := strings.Map(func(r rune) rune {
			if r == 0x0A || r == 0x0D || r == 0x20 {
				return -1
			}
			return r
		}, payload.Content)
		decoded, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			return "", "", "", false
		}
		return string(decoded), payload.Path, payload.HTMLURL, true
	}
	return payload.Content, payload.Path, payload.HTMLURL, true
}

// DocsQualityGate 判「这份文档值得进库吗」。
//
// 只有一条：正文够长（按**码点**算，不按字节 —— 200 个汉字是 600 字节，
// 按字节算会把所有占位 README 都放进来）。降级不了的那一档（纯徽章页）就靠它挡。
func DocsQualityGate(text string) bool {
	return len([]rune(strings.TrimSpace(text))) >= DocsMinRunes
}

// IngestDocs 把抓回来的 README 切块（复用 `kb_seen` 做断点续抓）。
//
// 默认在分块后提交 `kb_seen`；生产同步设置 `DeferSeen`，由调用方在整批
// `kb.db` 索引成功后调用 `CommitSeen`，避免索引失败却把语料标成已见。
func IngestDocs(deps IngestDeps, statePath string, fetched []RepoDoc, now string) ([]KBDoc, []string, error) {
	deps = deps.Require()
	createdAt := func() string {
		if now != "" {
			return now
		}
		return deps.NowUTCISO()
	}
	conn, err := deps.SQLiteWrite.Open(statePath)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()
	if err := ensureIngestSchema(conn); err != nil {
		return nil, nil, err
	}
	seen, err := conn.Execute(IngestSeenSelectSQL)
	if err != nil {
		return nil, nil, err
	}
	rows, err := seen.FetchAll()
	if err != nil {
		return nil, nil, err
	}
	existing := make(map[any]bool, len(rows))
	for _, row := range rows {
		if len(row) != 1 {
			return nil, nil, ErrRowShape
		}
		existing[row[0]] = true
	}
	stamp := createdAt()
	var out []KBDoc
	var skipped []string
	newSeen := make([]any, 0, len(fetched))
	for _, item := range fetched {
		if existing[item.URL] {
			continue
		}
		if !DocsQualityGate(item.Text) {
			skipped = append(skipped, item.Repo+"/"+item.Path+"（太短，按占位 README 跳过）")
			continue
		}
		title := item.Repo + " / " + item.Path
		for index, chunk := range ChunkText(item.Text, ChunkSizeDefault, ChunkOverlapDefault) {
			out = append(out, KBDoc{
				DocID:      strings.ReplaceAll(item.URL+IngestDocIDSeparator+strconv.Itoa(index), "/", "_"),
				Source:     DocsSource,
				URL:        item.URL,
				Title:      pytext.TruncateRunes(title, DocsTitleChars),
				Stack:      lastRepoSegment(item.Repo),
				Text:       chunk,
				ChunkIndex: index,
				CreatedAt:  stamp,
			})
		}
		newSeen = append(newSeen, item.URL)
	}
	if deps.DeferSeen {
		return out, skipped, nil
	}
	for _, url := range newSeen {
		// 写面走 `execStatement`：它会把游标取空并关掉结果集。
		// 直接 `conn.Execute(...)` 丢掉游标的话，这条 `*sql.Rows` 会一直占着写面那条
		// **钉住的连接**（`systemSQLiteWrite` 为了单连接语义钉了一条），
		// 函数末尾 `conn.Close()` 就会卡在 `pin.Close()` 的 RWMutex 上 ——
		// 2026-10-27 真机取证时 `kb sync` 就是这么**整条挂住**的（不报错、不退出）。
		if err := execStatement(conn, IngestSeenInsertSQL, url, stamp); err != nil {
			return out, skipped, err
		}
	}
	return out, skipped, nil
}
