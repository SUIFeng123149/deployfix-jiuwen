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

// 本文件是两块"排障证据"工具：`known_issue_lookup`（纯本地正则库）与
// `http_probe`（**出网** —— 所以生产原语上挂着 `DEPLOYFIX_TOOLS_ALLOW_NETWORK` 闸门）。

// KnownIssueLookup 把报错原文 → 已知故障模式（判定 / 取证 / 最小修复 / 验证）。
//
// **未命中时返回取证清单** —— 避免「没命中 = 没问题」的误读。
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

// HTTPProbe HTTP 探针（只读）：状态码 + 响应头 + 响应体头部。
//
// 「页面能打开」不算证据 —— 这里给出可引用的状态码与 body，用于判定
// "服务在跑但请求报错（5xx）"。直连目标地址（**忽略宿主代理**），默认不跟随重定向。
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
	// 参考实现：`float(args.get("timeout_s") or 10)` —— 0 是假值 → 回落到 10
	timeout := argFloat(args, "timeout_s", 10)
	if timeout == 0 {
		timeout = 10
	}
	timeout = clampFloat(timeout, 1.0, 120.0)
	bodyChars := argInt(args, "body_chars", 400)
	if bodyChars == 0 {
		// 参考实现是 `int(args.get("body_chars") or 400)` —— **0 是假值 → 回落到 400**
		bodyChars = 400
	}
	bodyChars = min(max(bodyChars, 0), 4000)
	follow := argBool(args, "follow_redirects", false)

	// v0.56.108（P1-⑦）：方法 / 自定义头 / 请求体。参考实现只会 GET，
	// 于是「需要登录或提交才能验证的接口」在工具集里没有通道 —— 只有 `curl`（T2 审批）能绕，
	// 而审批一拒模型就只能猜。这三个参数把通道补齐，**默认值保持 GET + 零 body + 原 UA**。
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
		// 4xx/5xx：**仍要拿到 body**（否则"有报错但无证据"）。参考实现抓的是 `HTTPError`。
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) {
			response = &HTTPResponse{Status: statusErr.Status, Headers: statusErr.Headers,
				Body: statusErr.Body}
		} else {
			if gate, closed := asGateClosed(err); closed {
				// 闸门关着时**一个字节都没出网** —— 措辞如实，别让用户以为试过了。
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
	// ⚠ 判完"符合预期"**必须**再看看这是不是外壳（v0.56.99，在册缺陷⑪）：静态页/SPA 外壳的
	// 200 经常被当成"应用可用"的证据 —— 真机事故就是这么收尾的（见 `staticShellNote`）。
	//
	// v0.56.103（P2-⑦ 判据③）：这句话**从警告升格成判据** —— 命中外壳时 `ok` 翻 false，
	// 于是 `access_points` 采集器（`web/accesspoints.go::observe` 首句 `!result.OK` 就返回）
	// **不会**把这个端口记成"真探通过的访问点"，终局对账（`web/scopereality.go` 的第三条
	// 硬证据「端口在采集器快照里」）就拿不到这条假证据。
	//
	// 为什么必须动 `ok` 而不是只加文案：v0.56.99 只加了一行说明，而 `onMarkDone` 判的是
	// `probe.OK`、采集器判的也是 `result.OK` —— 一句"⚠ 不等于应用可用"贴在成功结论后面，
	// 机器和模型都读成"通过（附带提示）"。教训：**证据的强弱必须写进 ok，不要写进附注**。
	statusOK := slices.Contains(expect, status)
	shellNote := staticShellNote(response.Headers, body)
	ok := statusOK && shellNote == ""
	verdict := "不符合预期（这就是要修的失败证据）"
	if statusOK {
		verdict = "符合预期"
	}
	if shellNote != "" {
		// HTTP 这一层确实符合预期，但它证明不了应用可用 —— **两件事分开说**，
		// 别让"判定: 符合预期"和末尾的 `ok:false` 互相打脸。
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
	// 只在非 GET 时才把 method 写进 Data：GET 是**默认形态**，金标里 9 条 http_* 用例
	// 逐字节冻结了 `data` 的形状，加一个恒等字段会让它们全部变红 —— 而这个字段对
	// GET 调用没有任何信息量。
	if method != "GET" {
		data.Set("method", method)
	}
	return ToolResult{OK: ok, Output: Cap(ctx, strings.Join(lines, "\n")), Data: data}
}

// httpRequestLine 拼首行。GET 保持历史形状（`HTTP <status> <url>`，金标逐字节冻结），
// 非 GET 才把方法写进去 —— 让"这次探的是哪个动词"在摘要里无处可藏。
func httpRequestLine(method string, status int, url string) string {
	if method == "" || method == "GET" {
		return "HTTP " + strconv.Itoa(status) + " " + url
	}
	return "HTTP " + method + " " + strconv.Itoa(status) + " " + url
}

// allowedHTTPMethods 是 method 参数的白名单。**故意不收 OPTIONS/TRACE**：
// 部署验证用不到它们，放开只是给模型多一条能发出异常请求的路。
var allowedHTTPMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true,
}

// argHeaderPairs 把 `headers` 参数折成 `[][2]string`。
//
// 为什么是对象而不是 `[["K","V"]]`：模型写 `{"name":"x"}` 一次就成，写嵌套数组更容易错。
// 键**按字典序**输出 —— `http_open` 的调用序列是金标比对项，顺序不能随机。
//
// 容错：模型偶尔把对象序列化成**字符串**再塞进来（`"{\"a\":\"b\"}"`），
// 这种也认（解成对象后同样按字典序输出）；真解不动就当没给，别让整次探测因为一个头失败。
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

// staticShellNote 认"这是不是一个静态页 / SPA 外壳"（v0.56.99，在册缺陷⑪）。
//
// 真机事故（会话 `se10b382021`，RuoYi-Vue3）：`http://127.0.0.1:80/` 回 200 的其实是 vite 的
// **开发页外壳**（`<div id="app">` + `<script type="module" src="/src/main.js">`），后端 8080
// 全程不通（vite 日志 `[vite] http proxy error: /captchaImage` + `AggregateError [ECONNREFUSED]`），
// 可终局摘要写的是「【健康探针（全部 HTTP 200，非仅"端口通"）】… 证明前端工程可运行而非只吐静态 HTML」
// ⇒ 于是这次部署**被判成功**。教训：HTML 外壳的 200 只证明**静态/开发服务器起来了**，
// 证明不了应用可用（后端接口全挂，页面照样 200）；这句话必须由工具说，别指望模型自己想到。
//
// 判定只认外壳特征（`id="app"` / `id="root"` / `main.js` / `type="module"`），
// 普通服务端渲染的 HTML 页不算 —— 免得把"本来就该是 HTML 的页面"误报成"证据无效"。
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

// headerLine 复刻 `f"响应头: {headers}"`（**Python dict 的 repr**，最多 8 条）。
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

// pyErrorLine 复刻 `f"{type(exc).__name__}: {exc}"`（类名 + 正文）。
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
