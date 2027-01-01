package tools

import (
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/kb/known"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

func KnownIssueLookup(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	text := argString(args, "text")
	if strings.TrimSpace(text) == "" {
		return ToolResult{OK: false,
			Output: "text 不能为空：把报错原文（异常首行/响应体/命令 stderr）粘进来"}
	}
	if extra := argString(args, "context"); extra != "" {
		text = text + "\n" + extra
	}
	limit := argInt(args, "limit", 3)
	if limit < 1 {
		limit = 1
	}
	if total := len(known.Issues()); limit > total {
		limit = total
	}
	matches := known.Match(text, limit)
	keys := make([]any, 0, len(matches))
	scopes := make([]any, 0, len(matches))
	for _, match := range matches {
		keys = append(keys, match.Issue.Key)
		scopes = append(scopes, match.Issue.Scope)
	}
	return ToolResult{OK: true, Output: Cap(ctx, known.Render(matches, text)),
		Data: pyjson.NewObjectFrom(
			pyjson.F("matched", len(matches)),
			pyjson.F("keys", keys),
			pyjson.F("scopes", scopes),
		)}
}

func HTTPProbe(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	url := strings.TrimSpace(argString(args, "url"))
	if url == "" {
		return ToolResult{OK: false, Output: "url 不能为空。例：http://127.0.0.1:8085/message"}
	}
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	expectRaw, hasExpect := args.Get("expect_status")
	expect := []int{}
	expectText := "任意"
	if hasExpect && expectRaw != nil {
		value := asInt(expectRaw, 0)
		expect = append(expect, value)
		expectText = strconv.Itoa(value)
	} else {
		for status := 200; status < 400; status++ {
			expect = append(expect, status)
		}
		parts := make([]string, 0, len(expect))
		for _, status := range expect {
			parts = append(parts, strconv.Itoa(status))
		}
		expectText = strings.Join(parts, ", ")
	}
	timeout := argFloat(args, "timeout_s", 10)
	if timeout == 0 {
		timeout = 10
	}
	timeout = clampFloat(timeout, 1.0, 120.0)
	bodyChars := argInt(args, "body_chars", 400)
	if bodyChars == 0 {
		bodyChars = 400
	}
	bodyChars = min(max(bodyChars, 0), 4000)
	follow := argBool(args, "follow_redirects", false)

	method := strings.ToUpper(strings.TrimSpace(argString(args, "method")))
	if method == "" {
		method = "GET"
	}
	if !allowedHTTPMethods[method] {
		return ToolResult{OK: false, Output: "method 不支持: " + method +
			"（可用：GET / POST / PUT / PATCH / DELETE / HEAD）"}
	}
	headers := [][2]string{{"User-Agent", "DeployFix-http-probe/1.0"}}
	for _, pair := range argHeaderPairs(args) {
		headers = append(headers, pair)
	}
	var payload []byte
	if bodyText := argString(args, "body"); bodyText != "" {
		payload = []byte(bodyText)
	}
	if len(payload) > 0 && (method == "GET" || method == "HEAD") {
		return ToolResult{OK: false, Output: method + " 不能带 body（要发请求体请用 POST/PUT/PATCH）"}
	}

	response, err := deps.HTTP(HTTPRequest{
		URL:            url,
		Method:         method,
		Headers:        headers,
		Body:           payload,
		TimeoutSeconds: timeout,
		ReadLimit:      bodyChars,
		FollowRedirect: follow,
	})
	if err != nil {
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) {
			response = &HTTPResponse{Status: statusErr.Status, Headers: statusErr.Headers,
				Body: statusErr.Body}
		} else {
			if gate, closed := asGateClosed(err); closed {
				return ToolResult{OK: false, Data: pyjson.NewObjectFrom(
					pyjson.F("status", nil), pyjson.F("url", url)),
					Output: "HTTP 探测未发起（闸门未开：" + gate.Env + "=1）: " + url + "\n" +
						"排查提示：闸门开着才会真连目标地址；本机服务连通性也可以用 exec_command " +
						"的端口探测（同样受子进程闸门约束）。"}
			}
			return ToolResult{OK: false, Data: pyjson.NewObjectFrom(
				pyjson.F("status", nil), pyjson.F("url", url)),
				Output: "HTTP 探测失败（未拿到状态码）: " + pyErrorLine(err) + "\n" +
					"排查提示：服务是否真的在监听该端口（docker ps / 端口探测）；" +
					"地址是否用了容器内端口而非宿主映射端口。"}
		}
	}
	status := response.Status
	raw := response.Body
	truncated := len(raw) > bodyChars
	if truncated {
		raw = raw[:bodyChars]
	}
	body := decodeUTF8Replace(raw)
	statusOK := slices.Contains(expect, status)
	shellNote := staticShellNote(response.Headers, body)
	ok := statusOK && shellNote == ""
	verdict := "不符合预期（这就是要修的失败证据）"
	if statusOK {
		verdict = "符合预期"
	}
	if shellNote != "" {
		verdict = "符合预期（HTTP 层），但**证据无效**：回的是静态外壳，不记作应用可用"
	}
	lines := []string{
		httpRequestLine(method, status, url),
		"期望: " + expectText,
		"判定: " + verdict,
	}
	if shellNote != "" {
		lines = append(lines, shellNote)
	}
	lines = append(lines, headerLine(response.Headers),
		"响应体前 "+strconv.Itoa(len([]rune(body)))+" 字符（"+
			map[bool]string{true: "已截断", false: "完整"}[truncated]+"）:",
		orElse(body, "（空）"))
	sortedExpect := append([]int{}, expect...)
	sortInts(sortedExpect)
	expected := make([]any, 0, len(sortedExpect))
	for _, item := range sortedExpect {
		expected = append(expected, item)
	}
	data := pyjson.NewObjectFrom(
		pyjson.F("status", status),
		pyjson.F("url", url),
		pyjson.F("expected", expected),
	)
	if method != "GET" {
		data.Set("method", method)
	}
	return ToolResult{OK: ok, Output: Cap(ctx, strings.Join(lines, "\n")), Data: data}
}

func httpRequestLine(method string, status int, url string) string {
	if method == "" || method == "GET" {
		return "HTTP " + strconv.Itoa(status) + " " + url
	}
	return "HTTP " + method + " " + strconv.Itoa(status) + " " + url
}

var allowedHTTPMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true,
}

func argHeaderPairs(args *pyjson.Object) [][2]string {
	raw, ok := args.Get("headers")
	if !ok || raw == nil {
		return nil
	}
	object, isObject := raw.(*pyjson.Object)
	if !isObject {
		if text, isText := raw.(string); isText && strings.TrimSpace(text) != "" {
			if decoded, err := pyjson.Decode([]byte(text)); err == nil {
				object, isObject = decoded.(*pyjson.Object)
			}
		}
		if !isObject {
			return nil
		}
	}
	pairs := make([][2]string, 0, object.Len())
	for _, field := range object.Fields() {
		if field.Value == nil {
			continue
		}
		pairs = append(pairs, [2]string{field.Key, pyStr(field.Value)})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i][0] < pairs[j][0] })
	return pairs
}

func staticShellNote(headers [][2]string, body string) string {
	if !contentTypeIsHTML(headers) {
		return ""
	}
	lower := strings.ToLower(body)
	shell := strings.Contains(lower, `id="app"`) || strings.Contains(lower, `id='app'`) ||
		strings.Contains(lower, `id="root"`) || strings.Contains(lower, `id='root'`) ||
		strings.Contains(lower, "main.js") || strings.Contains(lower, `type="module"`)
	if !shell {
		return ""
	}
	return "⚠ 这是静态页/SPA 外壳（HTML 外壳回 200）：只证明开发服务器/静态服务器起来了，" +
		"**不等于应用可用** —— 后端接口全挂时页面照样回 200；" +
		"要证明服务可用，请再探一个**返回 JSON 的真实接口**并核对响应内容。"
}

func contentTypeIsHTML(headers [][2]string) bool {
	for _, item := range headers {
		if strings.EqualFold(item[0], "Content-Type") &&
			strings.Contains(strings.ToLower(item[1]), "text/html") {
			return true
		}
	}
	return false
}

func headerLine(headers [][2]string) string {
	if len(headers) == 0 {
		return "响应头: （无）"
	}
	limit := len(headers)
	if limit > 8 {
		limit = 8
	}
	seen := map[string]bool{}
	pairs := []string{}
	for _, item := range headers[:limit] {
		if seen[item[0]] {
			continue
		}
		seen[item[0]] = true
		pairs = append(pairs, pytext.Repr(item[0])+": "+pytext.Repr(item[1]))
	}
	return "响应头: {" + strings.Join(pairs, ", ") + "}"
}

func pyErrorLine(err error) string {
	var netErr *PyNetError
	if errors.As(err, &netErr) {
		return netErr.Name + ": " + netErr.Msg
	}
	return "URLError: " + err.Error()
}

func sortInts(items []int) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j-1] > items[j]; j-- {
			items[j-1], items[j] = items[j], items[j-1]
		}
	}
}

func clampFloat(value float64, low float64, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
