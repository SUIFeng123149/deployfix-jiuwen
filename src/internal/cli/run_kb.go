package cli

import (
	"strings"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pytext"
)

// ── `kb search` / `kb case`（`cli/main.py` 1161–1224）─────────────────────────
//
// 检索面（读）两条命令体。**写面**（`kb sync` / `kb drop` / `kb reindex` / `kb review` /
// `kb vote`）**仍然在册**：它们要的是 `internal/kb` 的摄取与写面（真出网 / 真写库），
// 那是 G 轨的账 —— 本层不假装接上（见 docs_section 的"如实留档"一节）。
//
// 两条的**退出码档**是这一层最容易接错的地方：
//
//	search  知识库没就绪（构造或检索抛异常）→ 红字 + **那句提示** + 退出码 1
//	case    空结果**不是**失败（参考实现只打一句"暂无案例"就 return）→ 退出码 0
func commandKBSearch(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	// 参考实现是 `KnowledgeBase(app_cfg).search(error_text, top_k=5)` **同一个 try** ——
	// 构造失败与检索失败都是"知识库未就绪"那一档。
	result, err := deps.KBSearch(appConfig, firstValue(values, "error_text"), 5)
	if err != nil {
		writeConsole(deps, "知识库未就绪: "+err.Error()+"\n")
		writeConsole(deps, "提示：先运行 deployfix kb sync 入库；embedding 模型首次调用需联网下载\n")
		return ExitBusiness
	}

	sigHash, sigKind := "", ""
	if result.Signature != nil {
		sigHash, sigKind = result.Signature.SigHash, result.Signature.Kind
	}
	writeConsole(deps, "错误签名: "+sigHash+"（"+sigKind+"）\n")
	if result.Mode == "bm25" {
		writeConsole(deps, "检索模式: 纯 BM25 关键词（默认，无需额外依赖）\n")
	}

	if result.Case != nil {
		body := "根因: " + pytext.TruncateRunes(result.Case.RootCause, 200) + "\n\n"
		if len(result.Case.Steps) > 0 {
			body += "修复步骤:"
			for index, step := range result.Case.Steps {
				body += "\n  " + pyStr(int64(index+1)) + ". " + step
			}
		} else {
			body += "（无步骤记录）"
		}
		panel := RichPanel{
			Title: "📦 自建案例 " + result.Case.ID + "（" + result.Case.Status + "）",
			Body:  splitLogical(body),
		}
		writeLines(deps.Stdout, renderWrappedPanel(panel, deps.width()))
	}

	if len(result.Hits) == 0 {
		writeConsole(deps, "无命中：可 deployfix kb sync 补充，或直接让 Agent 凭现场证据推理\n")
		return ExitOK
	}
	table := RichTable{
		Title:      "参考来源（混合检索）",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns:    []RichColumn{{Header: "score"}, {Header: "title"}, {Header: "url"}},
	}
	for _, hit := range result.Hits {
		table.Rows = append(table.Rows, []string{
			pyStr(rowGet(hit, "score")),
			pytext.TruncateRunes(pyStr(rowGet(hit, "title")), 60),
			pyStr(rowGet(hit, "url")),
		})
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	return ExitOK
}

// commandKBCase `cli/main.py::kb_case`（1205–1224）：列已沉淀的案例（空 → 一句引导话术）。
func commandKBCase(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	cases, err := deps.KBCases(appConfig, firstValue(values, "status_filter"))
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if len(cases) == 0 {
		writeConsole(deps, "暂无案例。成功修复的会话会自动沉淀为候选案例。\n")
		return ExitOK
	}
	table := RichTable{
		Title:      "修复案例",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{
			{Header: "id"}, {Header: "sig_hash"}, {Header: "stack"},
			{Header: "status"}, {Header: "created_at"},
		},
	}
	for _, item := range cases {
		table.Rows = append(table.Rows, []string{
			item.ID, item.SigHash, pyStrOr(item.Stack, "—"), item.Status, item.CreatedAt,
		})
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	return ExitOK
}

// ── `kb *` 的**写面 / 出网面**（`cli/main.py` 1078–1259；第十一批 G 轨交付判据层）──────
//
// 五条命令体的**退出码档**是契约（G 轨 §⑤ 的两条硬要求）：
//
//	① 写闸门关着 ⇒ `internal/kb` 回 `kb.ErrWriteGateClosed`（文案已带「未执行（闸门未开：…）」）
//	   ⇒ **原样打印 + 非 0**；（`ErrWriteGateClosed` 在 `internal/kb` 里导出，这里按
//	   `errors.Is` 判 —— 不做字符串比较：`"不可用"` 里也含 `"可用"` 那一类的坑。）
//	② `kb sync` 的出网闸门关着 ⇒ `IngestGithub` **建目录之前**就回 `ErrNetworkGateClosed`。
//
// 一处**如实差异（登记在 docs_section）**：参考实现给这几条套了 `console.status(...)`
// （rich 的转圈进度）—— 非 tty 下 rich 本来什么都不打，所以契约里没有它；本层不打。

// commandKBReview `cli/main.py::kb_review`（1227–1246）。
func commandKBReview(deps Deps, values map[string][]string) int {
	caseID := firstValue(values, "case_id")
	status := firstValue(values, "status")
	if status == "" {
		status = "confirmed"
	}
	if status != "confirmed" && status != "rejected" {
		writeConsole(deps, "status 只能是 confirmed / rejected\n")
		return ExitBusiness
	}
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	updated, err := deps.KBSetCaseStatus(appConfig, caseID, status)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if !updated {
		writeConsole(deps, "案例不存在: "+caseID+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 案例 "+caseID+" → "+status+"\n")
	return ExitOK
}

// commandKBVote `cli/main.py::kb_vote`（1249–1260）：找不到案例 → **退出码 1**。
func commandKBVote(deps Deps, values map[string][]string) int {
	caseID := firstValue(values, "case_id")
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	votes, found, err := deps.KBAddVote(appConfig, caseID, 1)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if !found {
		writeConsole(deps, "案例不存在: "+caseID+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 案例 "+caseID+" 票数 → "+pyStr(int64(votes))+"\n")
	return ExitOK
}

// commandKBDrop `cli/main.py::kb_drop`（1122–1132）：删指定来源的文档块。
//
// **`"%"` 后缀是命令体的事**（参考实现就写在这一行：`kb.drop_docs(url_prefix + "%")`）——
// G 轨的接线点表专门点了这一处，别挪进 `internal/kb`。
func commandKBDrop(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	removed, err := deps.KBDropDocs(appConfig, firstValue(values, "url_prefix")+"%")
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if removed > 0 {
		writeConsole(deps, "✓ 已删除 "+pyStr(int64(removed))+" 条文档块\n")
	} else {
		writeConsole(deps, "无匹配文档块\n")
	}
	return ExitOK
}

// commandKBReindex `cli/main.py::kb_reindex`（1135–1158）：**三分支**（降级那一支是常态）。
//
//	`kb.vector is None` → 两句常量 + `vector_error`（有才打）→ **退出码 0**
//	否则               → `count = kb.reindex()` → `✓ 已重建向量索引：N 条文档块，模型 <model>`
//
// ⚠ 生产装配下 `Vector` **永远是 nil**（Go 侧没有 chromadb/fastembed —— G 轨的决定，
// 见 `internal/kb/reindex.go`）；真有向量库那一支回的是 `kb.ErrVectorReindexNotMigrated`
// ⇒ 本层**响亮**报错 + 非 0（**绝不**静默回"重建成功 0 条"）。
func commandKBReindex(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	enabled, vectorError, err := deps.KBReindexState(appConfig)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if !enabled {
		writeConsole(deps, kb.ReindexDisabledMessage+"\n")
		if vectorError != "" {
			writeConsole(deps, vectorError+"\n")
		}
		writeConsole(deps, kb.ReindexNoNeedMessage+"\n")
		return ExitOK
	}
	count, err := deps.KBReindex(appConfig)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已重建向量索引："+pyStr(int64(count))+" 条文档块，模型 "+
		embeddingModel(appConfig)+"\n")
	return ExitOK
}

// commandKBSync `cli/main.py::kb_sync`（1078–1119）：增量同步 GitHub Issues → 知识库。
//
// 顺序即契约：① 白名单（`--repos` 覆盖配置）→ 空则黄字 + **退出码 1**；
// ② token（配置优先，其次环境）→ 有则打前 7 位的提示（参考实现原样），没有则打那句警告；
// ③ 摄取（**出网闸门关着时这一步就停**）；④ 逐条同步失败（按 401 / 422 给不同的下一步）；
// ⑤ 没有新增 → 黄字后 return；⑥ 有新增 → 建索引 + 绿字。
func commandKBSync(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	kbConfig, _ := appConfig["kb"].(map[string]any)
	if kbConfig == nil {
		kbConfig = map[string]any{}
	}

	whitelist := []string{}
	raw := firstValue(values, "repos")
	if raw == "" {
		for _, item := range asList(kbConfig["github_repos"]) {
			raw += pyStr(item) + ","
		}
	}
	for _, item := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			whitelist = append(whitelist, trimmed)
		}
	}
	if len(whitelist) == 0 {
		writeConsole(deps, "无仓库白名单（配置 kb.github_repos 或 --repos 指定）\n")
		return ExitBusiness
	}

	token := deps.KBGithubToken(appConfig)
	if token != "" {
		writeConsole(deps, "✓ 已读取 GITHUB_TOKEN（"+pytext.TruncateRunes(token, 7)+"...）\n")
	} else {
		writeConsole(deps, "⚠ 未读取到 GITHUB_TOKEN：请 export 到 ~/.bashrc 并新开终端\n")
	}

	maxIssues := 30
	if value := kbConfig["sync_issues_per_repo"]; truthy(value) {
		maxIssues = intNumber(value)
	}
	docs, failed, err := deps.KBIngest(appConfig, whitelist, token, maxIssues)
	if err != nil {
		// 出网闸门关着（`ErrNetworkGateClosed`）走这里：**原样打印 + 非 0**。
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	for _, item := range failed {
		hint := "（HTTP 422/403 = 未认证或限额，需有效 token）"
		if strings.Contains(item, "HTTP 401") {
			hint = "（HTTP 401 = token 无效，请重新生成）"
		}
		writeConsole(deps, "⚠ 同步失败: "+item+" "+hint+"\n")
	}
	if len(docs) == 0 {
		writeConsole(deps, "本次无新增文档（API 限额或已全部同步）\n")
		return ExitOK
	}
	indexed, err := deps.KBIndexDocs(appConfig, docs)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已入库 "+pyStr(int64(indexed))+" 条文档块（模型 "+
		embeddingModel(appConfig)+"）\n")
	// v0.56.155：README 语料单独报一句 —— 用户要知道"这次到底收了什么"，
	// 而不是只有一句总数（issue 与 README 混在一起看不出差别）。
	if readmeChunks, readmeFiles := docsCorpusCount(docs); readmeChunks > 0 {
		writeConsole(deps, "  —— 其中 README 语料 "+pyStr(int64(readmeChunks))+
			" 条（"+pyStr(int64(readmeFiles))+" 份文档）\n")
	}
	return ExitOK
}

// docsCorpusCount 数出"这次入库的块里，有多少来自 README 语料"（块数 + 文档份数）。
//
// 按 `Source` 认，不按 URL 猜：`source = "docs"` 是 v0.56.155 写进 `KBDoc` 的契约
// （另两个取值是 github / self）。
func docsCorpusCount(docs []kb.KBDoc) (int, int) {
	chunks := 0
	files := map[string]bool{}
	for _, doc := range docs {
		if doc.Source != kb.DocsSource {
			continue
		}
		chunks++
		files[doc.URL] = true
	}
	return chunks, len(files)
}

// embeddingModel 复刻 `app_cfg.get("embedding", {}).get("model", "")`。
func embeddingModel(config map[string]any) string {
	section, _ := config["embedding"].(map[string]any)
	if section == nil {
		return ""
	}
	return pyStr(section["model"])
}

// splitLogical 把一段多行文本折成"逻辑行"切片（`\n` 分段，保留空行 —— 面板正文要它）。
func splitLogical(text string) []string {
	out := []string{}
	current := ""
	for _, char := range text {
		if char == '\n' {
			out = append(out, current)
			current = ""
			continue
		}
		current += string(char)
	}
	return append(out, current)
}

// systemKB 装配 `kb search` / `kb case` 的两条钩子（判据层 `internal/kb` 的**读面**）。
//
// `RootOf` 是那一层的唯一一份路径解析（`~/deployfix-data/kb` 的展开 + 归一）——
// `kb case` 的库路径必须与检索面**同一处**解析，否则"案例写进去了却检索不到"
// （`internal/kb/search.go::RootOf` 的注释记着这条）。
func systemKB(deps *Deps, ctx systemFacts) {
	kbDeps := kb.System(kb.SystemOptions{GateEnv: ctx.Environ})
	harvestDeps := kb.HarvestSystem(kb.SystemOptions{GateEnv: ctx.Environ})
	ingestDeps := kb.IngestSystem(kb.SystemOptions{GateEnv: ctx.Environ})

	deps.KBSearch = func(config map[string]any, rawError string, topK int) (*kb.SearchResult, error) {
		store, err := kb.NewKnowledgeBase(kbDeps, config)
		if err != nil {
			return nil, err
		}
		defer store.Close()
		return store.Search(rawError, topK)
	}
	deps.KBCases = func(config map[string]any, status string) ([]*kb.FixCase, error) {
		store, err := kb.NewKBStore(kbDeps, hostJoin(kb.RootOf(kbDeps, config), "kb.db"))
		if err != nil {
			return nil, err
		}
		defer store.Close()
		var statusFilter *string
		if status != "" {
			statusFilter = &status
		}
		// 参考实现 `list_cases(status=…)` 的默认 limit 是 20（`kb/db.py` 的签名）。
		return store.ListCases(20, statusFilter)
	}
	// ── 写面 / 出网面（G 轨交付；闸门都在 `internal/kb` 的生产原语上）────────────────
	deps.KBSetCaseStatus = func(config map[string]any, caseID string, status string) (bool, error) {
		return kb.SetCaseStatus(harvestDeps, config, caseID, status)
	}
	deps.KBAddVote = func(config map[string]any, caseID string, delta int) (int, bool, error) {
		return kb.AddVote(harvestDeps, config, caseID, delta)
	}
	deps.KBDropDocs = func(config map[string]any, urlPattern string) (int, error) {
		return kb.DropDocs(harvestDeps, config, urlPattern)
	}
	deps.KBReindexState = func(config map[string]any) (bool, string, error) {
		store, err := kb.NewKnowledgeBase(kbDeps, config)
		if err != nil {
			return false, "", err
		}
		defer store.Close()
		return store.Vector != nil, store.VectorError, nil
	}
	deps.KBReindex = func(config map[string]any) (int, error) {
		store, err := kb.NewKnowledgeBase(kbDeps, config)
		if err != nil {
			return 0, err
		}
		defer store.Close()
		return store.Reindex()
	}
	deps.KBIngest = func(config map[string]any, repos []string, token string,
		maxIssues int) ([]kb.KBDoc, []string, error) {
		// `raw_dir` / `state_path` 与检索面**同一处**解析（`RootOf` 的唯一一份口径）。
		root := kb.RootOf(kbDeps, config)
		statePath := hostJoin(root, "fetch_state.db")
		docs, failed, err := kb.IngestGithub(ingestDeps, repos, root, statePath,
			token, maxIssues, nil, "")
		if err != nil {
			return nil, failed, err
		}
		// v0.56.155：顺手把 README 也收进同一个库（同一道出网闸门、同一张 `kb_seen`）。
		// issue 那条已经跑通，说明闸门是开的；这里再关说明中途被关，按"这次没做"收尾，
		// 不因为文档没抓到就把整轮判失败（issue 已经抓到手了）。
		readmes, readmeFailed, docsErr := kb.FetchRepoDocs(ingestDeps, repos)
		if docsErr != nil {
			if docsErr == kb.ErrNetworkGateClosed {
				return docs, failed, nil
			}
			return docs, append(failed, readmeFailed...), docsErr
		}
		chunks, _, err := kb.IngestDocs(ingestDeps, statePath, readmes, "")
		if err != nil {
			return docs, append(failed, readmeFailed...), err
		}
		return append(docs, chunks...), append(failed, readmeFailed...), nil
	}
	deps.KBIndexDocs = func(config map[string]any, docs []kb.KBDoc) (int, error) {
		return kb.IndexDocs(harvestDeps, config, docs)
	}
	deps.KBGithubToken = func(config map[string]any) string {
		kbConfig, _ := config["kb"].(map[string]any)
		if kbConfig != nil {
			if token := pyStr(kbConfig["github_token"]); token != "" {
				return token
			}
		}
		return ctx.Environ("GITHUB_TOKEN")
	}
}
