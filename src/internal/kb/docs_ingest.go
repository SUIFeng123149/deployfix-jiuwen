package kb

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

func DocsQualityGate(text string) bool {
	return len([]rune(strings.TrimSpace(text))) >= DocsMinRunes
}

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
		if err := execStatement(conn, IngestSeenInsertSQL, url, stamp); err != nil {
			return out, skipped, err
		}
	}
	return out, skipped, nil
}
