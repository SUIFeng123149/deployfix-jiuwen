// Command intake 是 **P2 第十四块的真机验收**：`internal/intake` 的**生产装配**在真机上真的
// 能读出 `go:embed` 的 16 个模板副本、真的按参数渲染出一份工程骨架到**临时目录**、
// 真的读回 `.deployfix-scaffold.json`、`/api/meta` 的 `templates` 段真的与 `catalog()` 一致，
// 并且**闸门关着时如实报告"闸门未开"**（一个外部原语都不碰）。
//
// 为什么必须真机跑一次：金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条），于是
// "生产装配漏一处"在它们眼里完全看不见 —— 真读嵌入副本、真 `~` 展开、真文件系统落盘、
// 真 HTTP 处理器只在真机上才作数。
//
// # 安全纪律（用户明令，违反 = 这一轮白干）
//
// 本程序**绝不出网、绝不起子进程、绝不碰用户目录**：
//
//   - LLM 兜底闸门 `DEPLOYFIX_INTAKE_ALLOW_LLM` **故意不开**，并用 `intake.ExternalCalls()`
//     这个**落痕哨兵**证明"连一个外部原语都没碰"（生产装配的 gateway / yaml / compose
//     三个原语各自会 +1）；
//   - 工程与敏感数据仓都落在 `os.MkdirTemp` 造的临时目录里（`[secrets].dir` 显式指过去），
//     跑完整个删掉 —— **不碰** `~/.deployfix`；
//   - `/api/meta` 走 `httptest`（**不监听端口**），容器环境那一段用"未探测"形状。
//
// 为什么这台机器特别怕（2026-09-19 实测，代价是重启电脑，连踩两次）：本 WSL **当时**是 **mirrored
// 网络模式**，"真出网 / 真起子进程探测"这一类动作把 DSH Desktop 宿主应用打断过网
// （§10.4 第 55 条）。
//
// 用法：`intake-accept`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）；
// `WARN`/`SKIP` 不计入失败，但必须带证据（PLAYBOOK §2.3）。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/compose"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== P2 第十四块真机验收 · internal/intake（模板目录 / 渲染 / /api/meta / 闸门）==")
	fmt.Printf("  平台: %s/%s   pid=%d\n\n", runtime.GOOS, runtime.GOARCH, os.Getpid())

	if value := strings.TrimSpace(os.Getenv(intake.EnvAllowLLM)); value != "" {
		warn("0.1 LLM 兜底闸门被显式打开，本程序「零外部原语」的纪律会被破坏",
			fmt.Sprintf("%s=%s（真机验收不该开闸门）", intake.EnvAllowLLM, value))
	}

	// 工程与敏感数据仓都落临时目录（**绝不碰 ~/.deployfix**）。
	tmp, err := os.MkdirTemp("", "deployfix-intake-accept-")
	if err != nil {
		fail("0.0 造临时目录", err)
		return finish()
	}
	defer os.RemoveAll(tmp)

	// 闸门关着（不设任何闸门环境）—— 与生产默认一致。
	deps := intake.System(intake.SystemOptions{
		Config: map[string]any{"secrets": map[string]any{"dir": filepath.Join(tmp, "secrets")}},
	})
	intake.ResetExternalCalls()

	// ── 1. 内置模板目录（真读 go:embed 的 16 个副本）────────────────────────
	files := intake.TemplateFiles()
	check("1.1 内置模板目录有 16 个 .toml（按文件名排序）",
		len(files) == 16 && files[0] == "elasticsearch.toml" && files[15] == "wordpress.toml",
		fmt.Sprintf("%d 个：%s…%s", len(files), files[0], files[15]))

	registry := deps.Templates
	wantKeys := "elasticsearch,flink,grafana,kafka,minio,mongo,mysql,nacos,nginx,ollama," +
		"portainer,postgres,qdrant,rabbitmq,redis,wordpress"
	check("1.2 注册表 16 个模板（**文件名字典序**，不是按键排序）",
		strings.Join(registry.Keys(), ",") == wantKeys, strings.Join(registry.Keys(), ","))
	check("1.3 别名自检通过（导入期就该炸的那一类）", registry.Validate() == nil,
		fmt.Sprintf("%d 个模板", len(registry.Templates())))
	check("1.4 get_template 大小写不敏感、不存在的 key 给 nil",
		registry.Get("MYSQL") != nil && registry.Get("nope") == nil, "MYSQL→mysql / nope→nil")

	flink := registry.Get("flink")
	check("1.5 别名 / 分类来自真模板表（flink 是 Python 钩子那一个）",
		flink != nil && len(flink.Aliases) == 4 && flink.Category == "compute",
		fmt.Sprintf("flink: aliases=%v category=%s", flink.Aliases, flink.Category))

	// ── 2. catalog（`/api/meta` 的 templates 段）────────────────────────────
	rows, err := registry.Catalog()
	check("2.1 template_catalog 给出 16 行", err == nil && len(rows) == 16,
		fmt.Sprintf("rows=%d err=%v", len(rows), err))
	minio := findRow(rows, "minio")
	check("2.2 minio 行：port=9000 / secret_params=[password] / images 来自注册表",
		minio != nil && intOf(minio, "port") == 9000 &&
			len(strList(minio, "secret_params")) == 1,
		rowEvidence(minio))
	password := findParam(minio, "password")
	check("2.3 Param.public 的十格 + 密值不回传默认值",
		password != nil && boolOf(password, "secret") &&
			strOf(password, "default") == "" && strOf(password, "type") == "password" &&
			strOf(password, "env") == "MINIO_ROOT_PASSWORD",
		paramEvidence(password))
	check("2.4 模板行的键序（参考实现 dict 字面量顺序）",
		strings.Join(fieldNames(minio), ",") ==
			"key,title,category,description,aliases,port,images,params,secret_params",
		strings.Join(fieldNames(minio), ","))

	// ── 3. 真渲染到临时目录（真文件系统）─────────────────────────────────────
	root := filepath.Join(tmp, "minio")
	result, err := deps.GenerateProject(registry.Get("minio"), intake.GenerateOptions{
		Params:    intake.ParamsFrom("user", "accept-user", "password", "accept-pass"),
		OutDir:    root,
		HasOutDir: true,
	})
	check("3.1 真渲染一份工程骨架到临时目录", err == nil && result != nil,
		fmt.Sprintf("err=%v files=%v", err, fileNames(result)))
	if err == nil {
		compose := readFile(filepath.Join(root, "docker-compose.yml"))
		check("3.2 渲染结果里的镜像/端口来自真模板表",
			strings.Contains(compose, "minio/minio:RELEASE.") &&
				strings.Contains(compose, `"9000:9000"`), firstLine(compose))
		check("3.3 密值不进工程：compose 里只有 ${MINIO_ROOT_PASSWORD} 引用",
			strings.Contains(compose, "${MINIO_ROOT_PASSWORD}") &&
				!strings.Contains(compose, "accept-pass"),
			strings.Contains(compose, "${MINIO_ROOT_PASSWORD}"))
		saved := deps.Secrets.Load(secrets.SlugFor(root, "minio"))
		check("3.4 敏感数据仓真的落盘（落在**临时目录**：本程序不碰 ~/.deployfix）",
			saved["MINIO_ROOT_PASSWORD"] == "accept-pass",
			fmt.Sprintf("slug=%s 值已按值核对", secrets.SlugFor(root, "minio")))
		meta := deps.ReadMeta(root)
		check("3.5 read_meta 真读回 .deployfix-scaffold.json",
			strOf(meta, "component") == "minio" && intOf(meta, "mem_mb") == 512,
			fmt.Sprintf("component=%v ports=%v", value(meta, "component"), value(meta, "ports")))
		check("3.6 目录非空且未 force → 报错文案逐字（真文件系统那一路）",
			func() bool {
				_, again := deps.GenerateProject(registry.Get("minio"), intake.GenerateOptions{
					OutDir: root, HasOutDir: true})
				return again != nil && strings.Contains(again.Error(), "已存在且非空（--force 覆盖，或换个目录）")
			}(), "第二条话术")
	}

	// ── 4. 默认工作区 / preview / 404 ───────────────────────────────────────
	workspace := deps.DefaultWorkspace(nil)
	check("4.1 default_workspace 真展开 `~`（两平台各自的形状）",
		strings.HasSuffix(toSlash(workspace), "/deployfix-workspace"),
		fmt.Sprintf("%s（断言认两种分隔符）", workspace))
	preview, err := deps.Preview("mysql")
	previewObj, _ := preview.(*pyjson.Object)
	check("4.2 /api/templates/mysql/preview 的形态",
		err == nil && previewObj != nil && strOf(previewObj, "key") == "mysql",
		fmt.Sprintf("err=%v", err))
	_, err = deps.Preview("nope")
	var notFound *intake.ErrTemplateNotFound
	check("4.3 不存在的模板 → 点名 key 的 404 文案（逐字）",
		errors.As(err, &notFound) && err.Error() == "模板不存在：nope", err)
	noSecret, err := deps.GenerateProject(registry.Get("redis"), intake.GenerateOptions{
		OutDir: filepath.Join(tmp, "redis"), HasOutDir: true})
	check("4.4 无密值的模板不产生 start.sh（`any(to_save.values())` 那条判据）",
		err == nil && noSecret.SecretsPath == nil && !contains(noSecret.Files, "start.sh"),
		fileNames(noSecret))

	// ── 5. LLM 兜底闸门（关着时如实报告 + 落痕哨兵）──────────────────────────
	intake.ResetExternalCalls()
	llmResult, llmErr := deps.GenerateWithLLM("给我一个 redis", intake.LLMOptions{
		OutDir: filepath.Join(tmp, "llm"), HasOutDir: true})
	check("5.1 闸门关着时 GenerateWithLLM 回 ErrLLMGateClosed（点名闸门）",
		errors.Is(llmErr, intake.ErrLLMGateClosed) && llmResult == nil &&
			strings.Contains(llmErr.Error(), intake.EnvAllowLLM), llmErr)
	check("5.2 落痕哨兵：闸门关着时**一个外部原语都没碰**（零出网 / 零子进程）",
		intake.ExternalCalls() == 0, fmt.Sprintf("ExternalCalls=%d", intake.ExternalCalls()))
	// P2 第十八块：compose 探测与 YAML 解析都接上了**真实现**。
	//   - `ComposeCmd`：闸门（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）关着 → 探测"没探到"
	//     → 调用方照参考实现回落 `docker compose`（= 参考实现在干净机器上的结果）；
	//   - `YAML`：真 PyYAML 语义（**不读机器**）→ 直接解析出服务表。
	cmd, composeErr := deps.ComposeCmd()
	check("5.3 compose 探测走真实现（闸门关着 → 回落 docker compose，且不起子进程）",
		composeErr == nil && strings.Join(cmd, " ") == "docker compose" &&
			deps.ComposeCmdText() == intake.DefaultCompose &&
			compose.ProbeCalls() == 0,
		fmt.Sprintf("cmd=%v err=%v text=%q ProbeCalls=%d", cmd, composeErr,
			deps.ComposeCmdText(), compose.ProbeCalls()))
	parsed, yamlErr := deps.YAML("services:\n  web:\n    ports:\n      - \"8080:80\"\n")
	parsedOK := false
	if yamlErr == nil {
		if object, ok := parsed.(*pyjson.Object); ok {
			services, _ := object.Get("services")
			parsedOK = services != nil
		}
	}
	check("5.4 YAML 解析走真实现（PyYAML 语义的保序对象）",
		parsedOK, fmt.Sprintf("err=%v parsed=%T", yamlErr, parsed))

	// ── 6. `/api/meta`（httptest，不监听端口）───────────────────────────────
	server := httpapi.New(httpapi.Deps{
		Version: "0.0.0-accept",
		Token:   func() string { return "tok" },
		MetaTemplates: func() ([]any, error) {
			return deps.Templates.Catalog()
		},
		ContainerEnvSummary: func() any { return capabilities.UnprobedContainerEnv() },
		Templates:           func() ([]any, error) { return deps.TemplateRows(nil) },
		TemplatePreview:     func(key string) (any, error) { return deps.Preview(key) },
	}).Handler()
	raw := request(server, "/api/meta")
	check("6.1 /api/meta 的顶层键序（响应体契约）",
		orderedIndexes(raw, `"version":`, `"entries":`, `"advanced":`, `"session_kinds":`,
			`"templates":`, `"container_env":`, `"capabilities":`), firstN(raw, 90))
	check("6.2 templates 段就是 template_catalog()（16 行 + 首行键序）",
		strings.Contains(raw, `"templates":[{"key":"elasticsearch","title":"Elasticsearch"`) &&
			strings.Contains(raw, `"wordpress"`), fmt.Sprintf("首行=%v", value(firstRow(rows), "key")))
	check("6.3 container_env 是**未探测**那个形状（闸门关着，不是假结论）",
		strings.Contains(raw, "容器环境未探测（闸门未开）"), substringOf(raw, "容器环境"))
	metaRows := decodeRows(request(server, "/api/templates"))
	firstTemplateRow := firstRow(metaRows)
	check("6.4 /api/templates 每行带 default_root（工作区/模板名）",
		len(metaRows) == 16 && strings.HasSuffix(toSlash(strOf(firstTemplateRow, "default_root")),
			"/deployfix-workspace/elasticsearch"), strOf(firstTemplateRow, "default_root"))
	check("6.5 /api/templates/nope/preview 回 404 + 原样文案",
		requestStatus(server, "/api/templates/nope/preview") == 404 &&
			strings.Contains(request(server, "/api/templates/nope/preview"), "模板不存在：nope"),
		request(server, "/api/templates/nope/preview"))
	check("6.6 没接线的端点仍然 404（没填的钩子不注册）",
		requestStatus(server, "/api/selfcheck") == 404, requestStatus(server, "/api/selfcheck"))

	return finish()
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// toSlash 把宿主路径折成 POSIX 形态：真机验收的断言**认两种分隔符**
// （§10.4 第 81 条：Windows 上 `config.ExpandUser` 走 `filepath.Join`，给的是反斜杠）。
func toSlash(text string) string { return strings.ReplaceAll(text, "\\", "/") }

func findRow(rows []any, key string) *pyjson.Object {
	for _, row := range rows {
		obj, ok := row.(*pyjson.Object)
		if ok && strOf(obj, "key") == key {
			return obj
		}
	}
	return nil
}

func firstRow(rows []any) *pyjson.Object {
	if len(rows) == 0 {
		return nil
	}
	obj, _ := rows[0].(*pyjson.Object)
	return obj
}

func findParam(row *pyjson.Object, key string) *pyjson.Object {
	if row == nil {
		return nil
	}
	for _, item := range arrOf(row, "params") {
		obj, ok := item.(*pyjson.Object)
		if ok && strOf(obj, "key") == key {
			return obj
		}
	}
	return nil
}

func arrOf(obj *pyjson.Object, key string) []any {
	if obj == nil {
		return nil
	}
	items, _ := value(obj, key).([]any)
	return items
}

func strList(obj *pyjson.Object, key string) []string {
	out := []string{}
	for _, item := range arrOf(obj, key) {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

func fieldNames(obj *pyjson.Object) []string {
	out := []string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func value(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	got, _ := obj.Get(key)
	return got
}

func strOf(obj *pyjson.Object, key string) string {
	if text, ok := value(obj, key).(string); ok {
		return text
	}
	return ""
}

func boolOf(obj *pyjson.Object, key string) bool {
	if flag, ok := value(obj, key).(bool); ok {
		return flag
	}
	return false
}

func intOf(obj *pyjson.Object, key string) int {
	switch number := value(obj, key).(type) {
	case int:
		return number
	case int64:
		return int(number)
	case float64:
		return int(number)
	case json.Number:
		if parsed, err := number.Int64(); err == nil {
			return int(parsed)
		}
	}
	return 0
}

func fileNames(result *intake.ScaffoldResult) []string {
	if result == nil {
		return nil
	}
	return result.Files
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func readFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func firstLine(text string) string {
	lines := strings.SplitN(text, "\n", 2)
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func firstN(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

func substringOf(text, marker string) string {
	index := strings.Index(text, marker)
	if index < 0 {
		return "(找不到)"
	}
	return firstN(text[index:], 60)
}

func orderedIndexes(text string, keys ...string) bool {
	last := -1
	for _, key := range keys {
		index := strings.Index(text, key)
		if index < 0 || index < last {
			return false
		}
		last = index
	}
	return true
}

func request(handler http.Handler, path string) string {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest("GET", path, strings.NewReader(""))
	req.Header.Set("X-DeployFix-Token", "tok")
	handler.ServeHTTP(recorder, req)
	return recorder.Body.String()
}

func requestStatus(handler http.Handler, path string) int {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest("GET", path, strings.NewReader(""))
	req.Header.Set("X-DeployFix-Token", "tok")
	handler.ServeHTTP(recorder, req)
	return recorder.Code
}

func decodeRows(raw string) []any {
	decoded, err := pyjson.Decode([]byte(raw))
	if err != nil {
		return nil
	}
	rows, _ := decoded.([]any)
	return rows
}

func rowEvidence(row *pyjson.Object) string {
	if row == nil {
		return "nil"
	}
	return fmt.Sprintf("key=%v port=%v images=%v secret_params=%v", value(row, "key"),
		value(row, "port"), value(row, "images"), value(row, "secret_params"))
}

func paramEvidence(param *pyjson.Object) string {
	if param == nil {
		return "nil"
	}
	return fmt.Sprintf("key=%v type=%v secret=%v env=%v default=%q", value(param, "key"),
		value(param, "type"), value(param, "secret"), value(param, "env"),
		strOf(param, "default"))
}

func finish() int {
	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 处）\n", failures)
	return 1
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 240 {
		return string([]rune(joined)[:240]) + "…"
	}
	return joined
}
