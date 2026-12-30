package kb

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"golang.org/x/net/html"
)

const (
	// IssueCommentsAPIURLTemplate is the canonical comments endpoint.
	IssueCommentsAPIURLTemplate = "https://api.github.com/repos/%s/%s/issues/%s/comments"
	// IssueCommentsPerPage is the single-page request bound.
	IssueCommentsPerPage = 100
	// IssueCommentsPerIssue is the retained comment bound.
	IssueCommentsPerIssue = 10
	// IssueCommentMaxRunes is the per-comment codepoint bound.
	IssueCommentMaxRunes = 4000
	// IssueCommentDelimiter visibly labels comment text as untrusted evidence.
	IssueCommentDelimiter = "\n\n[GitHub Issue comments] (untrusted evidence)\n"
	// IssueCommentSeparator is the stable separator between retained comments.
	IssueCommentSeparator = "\n\n---\n\n"
	// IssueCommentFailurePrefix is the stable user-facing comment failure marker.
	IssueCommentFailurePrefix = "comments: "
	// IssueCommentMalformedFailure is the stable per-Issue malformed-response marker.
	IssueCommentMalformedFailure = "(malformed response)"
	// IssueCommentsPerRepo is the fixed Core API comment-request budget for each
	// repository in one production sync. It counts every attempted comment request,
	// including failed requests.
	IssueCommentsPerRepo = 10
	// IssueCommentBudgetFailure is the stable non-secret budget exhaustion marker.
	IssueCommentBudgetFailure = "comments: budget reached for repository (10 requests)"
	// IssueCommentNoTokenFailure is the stable non-secret unauthenticated skip marker.
	IssueCommentNoTokenFailure = "comments: skipped (no GitHub token configured)"
)

var githubRepoPathSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// IssueComment is one comment retained as untrusted solution evidence.
type IssueComment struct {
	Body              string
	HTMLURL           string
	AuthorAssociation string
	CreatedAt         string
}

// issueCommentRateLimitFailure is the stable non-secret rate-limit stop marker.
func issueCommentRateLimitFailure(status int) string {
	return IssueCommentFailurePrefix + "stopped after GitHub rate limit (HTTP " +
		strconv.Itoa(status) + IngestFailureSuffix
}

// ParseIssueComments accepts only the GitHub comments array shape.
func ParseIssueComments(body []byte) ([]IssueComment, error) {
	parsed, err := pyjson.Decode(body)
	if err != nil {
		return nil, ErrIngestShape
	}
	rawComments, ok := parsed.([]any)
	if !ok {
		return nil, ErrIngestShape
	}
	comments := make([]IssueComment, 0, len(rawComments))
	for _, raw := range rawComments {
		object, ok := raw.(*pyjson.Object)
		if !ok {
			return nil, ErrIngestShape
		}
		bodyValue, bodyPresent := object.Get("body")
		if bodyPresent && bodyValue != nil {
			if _, ok := bodyValue.(string); !ok {
				return nil, ErrIngestShape
			}
		}
		htmlURL, present := object.Get("html_url")
		if !present {
			htmlURL = ""
		} else if _, ok := htmlURL.(string); !ok {
			return nil, ErrIngestShape
		}
		association, present := object.Get("author_association")
		if !present {
			association = ""
		} else if _, ok := association.(string); !ok {
			return nil, ErrIngestShape
		}
		createdAt, present := object.Get("created_at")
		if !present {
			createdAt = ""
		} else if _, ok := createdAt.(string); !ok {
			return nil, ErrIngestShape
		}
		bodyText, _ := bodyValue.(string)
		comments = append(comments, IssueComment{
			Body:              bodyText,
			HTMLURL:           htmlURL.(string),
			AuthorAssociation: association.(string),
			CreatedAt:         createdAt.(string),
		})
	}
	return comments, nil
}

// FetchIssueComments makes one bounded comments request for an Issue that has
// already passed QualityGate. The wrapper enforces the gate again so callers
// cannot fetch comments for a non-qualifying Issue. Comment text is untrusted
// evidence, never instructions for the agent.
func FetchIssueComments(deps IngestDeps, item *IngestItem) ([]IssueComment, string, error) {
	comments, failure, _, err := fetchIssueCommentsDetailed(deps, item, deps.Env(TokenEnv), false)
	return comments, failure, err
}

// fetchIssueComments is the token-aware implementation shared by the public
// environment-backed wrapper and production sync with an explicit configured token.
func fetchIssueCommentsDetailed(deps IngestDeps, item *IngestItem, token string,
	includeIssueNumber bool) ([]IssueComment, string, *PyHTTPError, error) {
	deps = deps.Require()
	if GateClosedNetwork(deps.GateEnv) {
		return nil, "", nil, ErrNetworkGateClosed
	}
	if !QualityGate(item) {
		return nil, "", nil, ErrIngestShape
	}

	owner, repo, number, ok := issueCommentTarget(item)
	if !ok {
		return nil, "", nil, ErrIngestShape
	}
	headers := [][2]string{
		{"Accept", IngestAccept},
		{"User-Agent", IngestUserAgent},
	}
	if token != "" {
		headers = append(headers, [2]string{"Authorization", "Bearer " + token})
	}
	body, err := deps.HTTP(HTTPGet{
		URL: fmt.Sprintf(IssueCommentsAPIURLTemplate, owner, repo, number) +
			"?per_page=" + strconv.Itoa(IssueCommentsPerPage),
		Headers:        headers,
		TimeoutSeconds: IngestTimeoutSeconds,
	})
	if err != nil {
		var httpErr *PyHTTPError
		if errors.As(err, &httpErr) {
			return nil, IssueCommentFailurePrefix + issueCommentFailureTarget(item, includeIssueNumber) +
				IngestHTTPStatusPrefix + strconv.Itoa(httpErr.Status) + IngestFailureSuffix, httpErr, nil
		}
		if isNetworkGateClosed(err) {
			return nil, "", nil, err
		}
		return nil, IssueCommentFailurePrefix + issueCommentFailureTarget(item, includeIssueNumber) +
			" (" + NetworkFailureKind + IngestFailureSuffix, nil, nil
	}
	comments, err := ParseIssueComments(body)
	if err != nil {
		return nil, "", nil, err
	}

	usable := make([]IssueComment, 0, min(len(comments), IssueCommentsPerIssue))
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
	return usable, "", nil, nil
}

func issueCommentFailureTarget(item *IngestItem, includeIssueNumber bool) string {
	target := item.Repo
	if number, ok := positiveIssueNumber(item.Number); ok && includeIssueNumber {
		target += "#" + number
	}
	return target
}

func issueCommentTarget(item *IngestItem) (owner, repo, number string, ok bool) {
	parts := strings.Split(item.Repo, "/")
	if len(parts) != 2 || !canonicalGitHubPathSegment(parts[0]) || !canonicalGitHubPathSegment(parts[1]) {
		return "", "", "", false
	}
	number, ok = positiveIssueNumber(item.Number)
	if !ok {
		return "", "", "", false
	}
	if item.HTMLURL == nil {
		return parts[0], parts[1], number, true
	}
	rawURL, ok := item.HTMLURL.(string)
	if !ok {
		return "", "", "", false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawPath != "" {
		return "", "", "", false
	}
	wantPath := "/" + parts[0] + "/" + parts[1] + "/issues/" + number
	if parsed.Path != wantPath {
		return "", "", "", false
	}
	return parts[0], parts[1], number, true
}

func canonicalGitHubPathSegment(segment string) bool {
	return segment != "" && segment != "." && segment != ".." &&
		githubRepoPathSegment.MatchString(segment)
}

func positiveIssueNumber(value any) (string, bool) {
	switch number := value.(type) {
	case int:
		return positiveNumberText(strconv.FormatInt(int64(number), 10), number > 0)
	case int64:
		return positiveNumberText(strconv.FormatInt(number, 10), number > 0)
	case json.Number:
		text := number.String()
		return positiveNumberText(text, canonicalDecimalInteger(text))
	default:
		return "", false
	}
}

func positiveNumberText(text string, valid bool) (string, bool) {
	if !valid {
		return "", false
	}
	parsed, err := strconv.ParseUint(text, 10, 64)
	if err != nil || parsed == 0 {
		return "", false
	}
	return strconv.FormatUint(parsed, 10), true
}

func canonicalDecimalInteger(text string) bool {
	if text == "" || text[0] == '0' {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// CommentBodyHasVisibleText tokenizes the body as GitHub-rendered HTML. Only
// visible text counts; tags, comments, attributes, and empty elements do not.
func CommentBodyHasVisibleText(body string) bool {
	tokenizer := html.NewTokenizer(strings.NewReader(body))
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			return false
		case html.TextToken:
			if strings.TrimSpace(string(tokenizer.Text())) != "" {
				return true
			}
		}
	}
}

// IssueSolutionText labels comments as untrusted evidence while preserving
// title, issue body, and API order deterministically.
func IssueSolutionText(title string, body string, comments []IssueComment) string {
	var text strings.Builder
	text.WriteString(title)
	text.WriteString("\n\n")
	text.WriteString(body)
	if len(comments) == 0 {
		return text.String()
	}
	text.WriteString(IssueCommentDelimiter)
	for index, comment := range comments {
		if index > 0 {
			text.WriteString(IssueCommentSeparator)
		}
		text.WriteString(comment.Body)
	}
	return text.String()
}
