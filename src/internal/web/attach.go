package web

// 第 2 条（前后端分离两仓）：一次会话里主项目之外的**组件**。
//
// # 这一层解决什么
//
// 用户原话：「前端是一个仓库，后端在另一个仓库，需要能在一个会话中继续输入项目地址进行部署，
// 且能在我的项目页面进行合并归纳，即启动的时候前后端一起启动，且前后端的端口能连通」。
//
// 落成三件（**都不动任何既有契约**）：
//  1. **接入面** `POST /api/sessions/{id}/attach` —— 会话进行中追加一个仓库（角色/地址/端口）；
//  2. **两个落点**：
//     - `<sessionDir>/attachments.json` —— 组件清单（会话结束后「我的项目」折叠时还要读它）；
//     - **本会话的根集合**（`tools.RootSet`）—— `exec_command` 的 cwd 白名单（安全面：
//       只放宽"有哪些根"，`cwd` 落在集合外**照样拒绝**）；
//  3. **喂给模型**：组件清单进首条上下文消息（`llm.BuildContextMessage` 的 `components` 段），
//     会话进行中后接的那几个走"用户消息"通道（`LiveSession.PushUserMessage` →
//     `agent.Context.ExtraMessages`，每轮抽干一次）。
//
// # 为什么组件目录落在**主项目根的同级**
//
// 仓库地址没有本地目录可用，必须 clone 到一个确定的地方。放主项目根**里面**（`<root>/components/…`）
// 看着省事，但 agent 常见的 `git clean -fdx` / 重建目录会把它连根清掉；放会话目录里则会随会话
// 删除而失效（`deployed.json` 里那条登记就指向一个不存在的目录）。所以取**同级目录**
// （`<主项目根的父目录>/<仓库名>`，重名依次 `-2`/`-3`），与主项目自己 clone 的位置同一层，
// 用户一眼能找到、也活得比会话久。
//
// # 与参考实现的关系
//
// 这是 **Go 版新增**的能力（Python 版没有 attach 这条路由），没有金标可对 —— 判据全在
// `internal/web/attach_test.go`（真临时目录 + 真写盘）与真机验收。

import (
	"os"
	"regexp"
	"strings"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

const (
	// RoleBackend / RoleFrontend 是两个**规范角色**（写进 `attachments.json` 与上下文消息）。
	RoleBackend  = "backend"
	RoleFrontend = "frontend"
	// ComponentsFile 会话目录里的组件清单文件名（`<sessionDir>/attachments.json`）。
	ComponentsFile = "attachments.json"
)

// 三个哨兵错误（与 `sessions.go` 里那一族同形状：带状态码 + 原样文案）。
var (
	// ErrSessionAttachNotReady 会话还没接入完项目（拿不到项目根）⇒ 409。
	ErrSessionAttachNotReady = &HTTPError{Status: 409,
		Message: "会话还在接入项目（还没拿到项目根），请稍后再接入组件"}
	// ErrComponentDir 本地目录组件给了不存在的目录 ⇒ 400（文案后面拼路径）。
	ErrComponentDir = &HTTPError{Status: 400, Message: "组件目录不存在"}
)

// canonicalRole 把用户写的角色折成规范值；**认不出就原样保留**（不拒绝 —— 用户可能写
// 「网关」「管理后台」这类词，翻译它反而改语义；提示词那边对认不出的角色也是原样回显）。
func canonicalRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "backend", "back", "server", "api", "服务端", "后端":
		return RoleBackend
	case "frontend", "front", "web", "ui", "前端":
		return RoleFrontend
	}
	return strings.TrimSpace(role)
}

// repoURLRE 判"这是要去 clone 的地址"：带 scheme（`https://` / `ssh://` / `git://` / `file://`）
// 或 scp 形状（`git@host:owner/repo`）。
var repoURLRE = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*://|git@)`)

// IsRepoURL 判 location 是不是仓库地址（导出给界面/单测对账用）。
func IsRepoURL(location string) bool { return repoURLRE.MatchString(strings.TrimSpace(location)) }

// componentSlug 从地址里取一个**安全**的目录名（只留 `[A-Za-z0-9._-]`，去掉 `.git`）。
func componentSlug(location string) string {
	text := strings.TrimRight(strings.TrimSpace(location), `/\`)
	if index := strings.LastIndexAny(text, `/\`); index >= 0 {
		text = text[index+1:]
	}
	// `git@github.com:owner/repo` 这种：冒号后面才是仓库名。
	if index := strings.LastIndex(text, ":"); index >= 0 && !strings.Contains(text, "://") {
		text = text[index+1:]
	}
	text = strings.TrimSuffix(text, ".git")
	var builder strings.Builder
	for _, item := range text {
		switch {
		case item >= 'a' && item <= 'z', item >= 'A' && item <= 'Z',
			item >= '0' && item <= '9', item == '-', item == '_', item == '.':
			builder.WriteRune(item)
		}
	}
	slug := strings.Trim(builder.String(), ".")
	if slug == "" {
		slug = "component"
	}
	return slug
}

// ComponentsPath 是会话目录里的组件清单路径。
func ComponentsPath(sessionDir string) string {
	return hostpath.Concat(sessionDir, ComponentsFile)
}

// ReadComponents 读组件清单（文件不在 / 读坏了 → 空列表，**不报错**：这是"锦上添花"的
// 折叠线索，不该因为一个坏文件把「我的项目」整页打崩）。
func ReadComponents(sessionDir string) []any {
	if sessionDir == "" {
		return []any{}
	}
	raw, err := os.ReadFile(ComponentsPath(sessionDir))
	if err != nil {
		return []any{}
	}
	value, err := pyjson.Decode(raw)
	if err != nil {
		return []any{}
	}
	items, ok := value.([]any)
	if !ok {
		return []any{}
	}
	return items
}

// statOf 取 Stat 原语（没装 → `os.Stat`）。
func (w *Workers) statOf() StatFunc {
	if w.Stat != nil {
		return w.Stat
	}
	return func(path string) (bool, bool) {
		info, err := os.Stat(path)
		if err != nil {
			return false, false
		}
		return true, info.IsDir()
	}
}

// writeFileOf 取写盘原语（没装 → 与 `SystemOptions.WriteFile` 默认那条同形）。
func (w *Workers) writeFileOf() func(path string, text string) error {
	if w.WriteFile != nil {
		return w.WriteFile
	}
	return osWriteFile
}

// componentRoot 算组件落位（仓库地址 → 主项目根的同级目录；本地目录 → 它自己）。
//
// `taken` 是**本会话已经登记过的组件根**：仓库要等 agent clone 才落盘，所以只查文件系统
// 会漏掉"同一个会话里刚接入、还没 clone 的两个同名仓库"（它们会撞到同一个目录）。
func (w *Workers) componentRoot(location string, projectRoot string, taken []string) (string, error) {
	stat := w.statOf()
	if !IsRepoURL(location) {
		root := hostpath.Resolve(hostpath.ExpandUser(strings.TrimSpace(location), w.ExpandHome))
		exists, isDir := stat(root)
		if !exists || !isDir {
			return "", &HTTPError{Status: ErrComponentDir.Status,
				Message: ErrComponentDir.Message + "：" + root}
		}
		return root, nil
	}
	parent := hostpath.Parent(hostpath.Resolve(projectRoot))
	slug := componentSlug(location)
	for index := 1; index <= 50; index++ {
		name := slug
		if index > 1 {
			name = slug + "-" + itoa(index)
		}
		candidate := hostpath.Concat(parent, name)
		if exists, _ := stat(candidate); exists || rootTaken(taken, candidate) {
			continue
		}
		return candidate, nil
	}
	return "", &HTTPError{Status: 409, Message: "同名组件目录太多了（" + slug + "），请先整理：" + parent}
}

// rootTaken 判某个候选根是否已经被本会话的组件占住（大小写口径与 `hostpath.Equal` 一致）。
func rootTaken(taken []string, candidate string) bool {
	resolved := hostpath.Resolve(candidate)
	for _, root := range taken {
		if hostpath.Equal(hostpath.Resolve(root), resolved) {
			return true
		}
	}
	return false
}

// AttachComponent 是 `POST /api/sessions/{session_id}/attach` 的判据层。
//
// 四档结果：
//   - 会话不在 → `*HTTPError` 404「会话不存在」；
//   - `location` 空 → 400「location 不能为空」；本地目录不存在 → 400；
//   - 会话还没拿到项目根（正在接入/clone）→ 409（让用户稍后再点，而不是静默放进一个空落点）；
//   - **会话已经结束** → v0.56.69（用户第 3 条 · 修缺陷 B1）**不再静默空转**：改走 `attachResumed`
//     —— 以旧会话为种子**续跑一轮**，组件一起继承（口径见方案 §5 Q9）。
//
// **幂等**：同一个 location 再接一次 → 返回已有的那一格（`already_attached=true`），
// 不重复 clone、不重复写文件、不重复喂消息。
func (w *Workers) AttachComponent(sessionID string, location string, role string,
	deployDir any, port any) (*pyjson.Object, error) {
	session, present := w.Get(sessionID)
	if !present {
		return nil, ErrSessionNotFound
	}
	trimmed := strings.TrimSpace(location)
	if trimmed == "" {
		return nil, ErrSessionEmptyLocation
	}
	options, err := w.NormalizeDeployOptions(deployDir, port)
	if err != nil {
		return nil, optionsStatusError(err)
	}
	// 同一个地址再接一次 ⇒ 回报"已接入"。这一步放在**判断会话是否结束之前**：
	// 已结束的会话也该认得"这个仓库接过了"，而不是白续跑一轮。
	for _, item := range session.Components() {
		if pyStrOr(objectField(item, "location")) == trimmed {
			return w.attachPayload(sessionID, item, true), nil
		}
	}
	if session.Done() {
		// v0.56.69（B1 的修法）：**已结束的会话不许静默空转** —— 续跑原会话（§5 Q9）。
		return w.attachResumed(session, sessionID, trimmed, role, options)
	}
	projectRoot := session.ProjectRoot()
	if projectRoot == "" {
		return nil, ErrSessionAttachNotReady
	}
	root, err := w.componentRoot(trimmed, projectRoot, sessionComponentRoots(session))
	if err != nil {
		return nil, err
	}
	component := buildComponent(role, trimmed, root, options)
	if !session.AddComponent(component, root) {
		return nil, ErrSessionAttachNotReady
	}
	text := AttachMessage(component)
	if err := w.saveComponents(sessionID, session.Components()); err != nil {
		return nil, err
	}
	// v0.56.95（用户 m14867 场景 · 缺陷①③）：接进来的组件也要在 `deployed.json` 里**有自己的行**
	// —— 否则「我的项目」折叠卡（触发条件 = 同一组 ≥2 行）根本不画，"一键启动"永远没有触发条件。
	w.registerAttachedComponent(sessionID, component, projectRoot)
	session.PushUserMessage(text)
	return w.attachPayload(sessionID, component, false), nil
}

// registerAttachedComponent 把一个刚接进来的组件登记成 `deployed.json` 的一行，
// 并把"这个根属于哪一组"记进分组侧车（v0.56.95，用户 m14867 场景 · 缺陷①③）。
//
// # 为什么必须登记
//
// 界面「我的项目」的折叠 + 一键启动，触发条件是**同一组里存在 ≥2 行**
// （`index.html::renderDeployed` 的 `if (group.rows.length < 2) … continue;`）。
// v0.56.95 之前，接进来的组件只落 `attachments.json` 与根集合、**一个登记行都不写**
// （本文件此前 grep `Register` 零命中）⇒ 折叠卡不画、`startClusterComponents` 永远不触发
// —— `sessions.go:139` 的注释自己就承认过这个形状（"前后端会裂成两张卡"）。
//
// # 两条纪律
//
//  1. **已经有行就不动它**（按 root 判重）：组件根很可能本来就是一条已登记的项目
//     （用户先前单独部署过前端），此时再去 `deployed.Register` 会把它的
//     `last_result` / `last_message` 无条件覆盖成空 —— 那是拿"接入"当"部署"，会冤枉用户。
//     真正的补全（启动命令 / 端口 / 入口）在收尾回填那一步做（`backfill.go` 的组件分派）。
//  2. **失败不报错**：接入本身（写清单 + 扩根 + 喂消息）已经成了，登记行只是给「我的项目」
//     用的加法线索 —— 与 `rememberGroup` 同一个失败口径。
func (w *Workers) registerAttachedComponent(sessionID string, component *pyjson.Object,
	projectRoot string) {
	root := pyStrOr(objectField(component, "root"))
	if root == "" {
		return
	}
	// ③ 分组侧车：**组件根与主根都记到"主根"名下**。
	// ⚠ 主根自己也必须记：界面是按**行**查 `group` 的（`deployedRowGroup`），
	// 主行查不到就折不到一起 —— 只记组件根等于白记。
	w.rememberGroup(root, projectRoot)
	w.rememberGroup(projectRoot, projectRoot)

	if w.componentRowExists(root) {
		return
	}
	_, _ = deployed.Register(deployed.RegisterSystem(w.Home), deployed.RegisterOptions{
		Root:      root,
		Form:      "local", // 接进来的组件是源码仓/本地目录，不是编排形态
		Source:    pyStrOr(objectField(component, "location")),
		SessionID: sessionID,
		// ⚠ `last_result` 刻意留空：这一行是"接进来了、还没部署"，不是"部署成功"。
		LastMessage: "已接入，等待部署",
	})
}

// componentRowExists 判一个根是不是已经在登记表里（归一后按主机侧大小写口径比）。
func (w *Workers) componentRowExists(root string) bool {
	rows, err := registry.Deployed.Load(w.Home)
	if err != nil {
		return false
	}
	want := hostpath.Resolve(hostpath.Str(root))
	for _, row := range rows {
		if hostpath.Equal(hostpath.Resolve(hostpath.Str(row.Str("root"))), want) {
			return true
		}
	}
	return false
}

// buildComponent 拼一条组件记录（活会话那条路与"完成后接入"那条路共用一份形状）。
func buildComponent(role string, location string, root string, options *pyjson.Object) *pyjson.Object {
	fields := []pyjson.Field{
		pyjson.F("role", canonicalRole(role)),
		pyjson.F("location", location),
		pyjson.F("root", root),
	}
	if value, ok := options.Get("port"); ok && value != nil {
		fields = append(fields, pyjson.F("port", value))
	}
	if value, ok := options.Get("deploy_dir"); ok && pyStrOr(value) != "" {
		fields = append(fields, pyjson.F("deploy_dir", value))
	}
	return pyjson.NewObjectFrom(fields...)
}

// attachResumed 是"会话**已经结束**还来接入"那条路（缺陷 B1 的修法；口径 §5 Q9：**续跑原会话**）。
//
// 为什么续跑而不是新建会话：`deployed.json` 的登记行带 `session_id`，「我的项目」按它折叠成
// 一张卡（`index.html::groupDeployedRows`）。新建会话会让前后端**裂成两张卡**，要一起做
// "跨会话分组"（`deployed` 域加键且该域无豁免）⇒ 性价比差。
//
// 落法：① 用**旧会话的项目根**算组件落位（新会话的项目根与它相同 —— `Resume` 就是从库里那条
// `project_root` 起来的）；② `ResumeWithComponents` 一次把"续跑 + 继承旧组件 + 预置这个新组件"
// 做完（组件的根会随 `SetProjectRoot` 进 cwd 白名单）；③ 把 `AttachMessage` 那条固定文案喂进新
// 会话的待喂队列 —— 它第一轮就会看到"还有一个仓库要一起部署"。
func (w *Workers) attachResumed(finished *LiveSession, sessionID string, location string,
	role string, options *pyjson.Object) (*pyjson.Object, error) {
	projectRoot := finished.ProjectRoot()
	if projectRoot == "" {
		// 极端情况：会话是"被自检挡住"结束的（没有项目根）⇒ 用会话的 location 兜底。
		projectRoot = finished.Location
	}
	root, err := w.componentRoot(location, projectRoot, sessionComponentRoots(finished))
	if err != nil {
		return nil, err
	}
	component := buildComponent(role, location, root, options)
	resumed, err := w.ResumeWithComponents(sessionID, []*pyjson.Object{component},
		[]string{AttachMessage(component)})
	if err != nil {
		return nil, err
	}
	newID := pyStrOr(objectField(resumed, "session_id"))
	// v0.56.95（缺陷①③）：续跑那条路同样要登记组件行 + 记分组 —— 组键跟**目录**走，
	// 所以这里用的是新会话号（那一行本来就该挂在新会话下）。
	w.registerAttachedComponent(newID, component, projectRoot)
	return pyjson.NewObjectFrom(
		pyjson.F("ok", true),
		pyjson.F("session_id", newID),
		pyjson.F("resume_of", sessionID),
		pyjson.F("resumed", true),
		pyjson.F("already_attached", false),
		pyjson.F("inherited_components", objectField(resumed, "inherited_components")),
		pyjson.F("component", component),
		pyjson.F("message", AttachMessage(component)),
	), nil
}

// attachPayload 拼响应（键序是这一层自己的契约，Go-only 端点，没有 Python 侧要对）。
func (w *Workers) attachPayload(sessionID string, component *pyjson.Object,
	already bool) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("ok", true),
		pyjson.F("session_id", sessionID),
		pyjson.F("already_attached", already),
		pyjson.F("component", component),
		pyjson.F("message", AttachMessage(component)),
	)
}

// saveComponents 把组件清单写进会话目录（**整份重写**：清单小、顺序即语义）。
func (w *Workers) saveComponents(sessionID string, components []*pyjson.Object) error {
	items := make([]any, 0, len(components))
	for _, item := range components {
		items = append(items, item)
	}
	// 空清单也写一个 `[]`（"这条会话没有组件"是个事实，比"文件不在"好读）。
	text, err := pyjson.Indent(items, "  ")
	if err != nil {
		return err
	}
	return w.writeFileOf()(ComponentsPath(w.SessionDir(sessionID)), text)
}

// SessionComponents 是 `GET /api/sessions/{session_id}/components` 的判据层。
//
// 活会话取内存那一份；历史会话读 `attachments.json`；两者都没有 → 空列表。
// **会话目录也不在** → 404（拼错的 id 要响亮）。
func (w *Workers) SessionComponents(sessionID string) (*pyjson.Object, error) {
	components := []any{}
	if session, present := w.Get(sessionID); present {
		for _, item := range session.Components() {
			components = append(components, item)
		}
	} else {
		dir := w.SessionDir(sessionID)
		stat := w.statOf()
		if exists, _ := stat(dir); !exists {
			return nil, ErrSessionNotFound
		}
		components = ReadComponents(dir)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", sessionID),
		pyjson.F("components", components),
	), nil
}

// AttachScopeUnits 是「勾选即接进来」的落点（v0.56.193，用户 m04088 的方案 B）。
//
// # 它补的是哪个缺口
//
// v0.56.60 的接入口是输入框下面那个「＋ 接入仓库」按钮，走 `AttachComponent`：解析地址 →
// 算落位 → `session.AddComponent`（**把根加进 cwd 白名单**）→ 落 `attachments.json` →
// 登记一行 + 记分组 → 推一条消息告诉模型。那条路一个字都不改。
//
// 缺口在**另一条路**上：会话进行中探测到「本工程还有 N 个交付单元」（`scope` 卡），用户勾了
// 一批，`scopewatch.go` 只推一条「本次部署范围」消息 —— **根没加、清单没落、登记没有**。
// 于是模型勾完去 clone，接下来的每条命令都被「cwd 越界」挡住（`tools.RootSet` 只认主根）。
// 用户看到的形状是「勾了也白勾」。
//
// # 判据
//
//   - **只有带 `source` 的单元**能接（`source` = 仓库地址；`missing_path` 那种是「编排里指着
//     一个本地不存在的路径」，没有地址可 clone ⇒ 跳过，让模型照旧在消息里读到它）；
//   - **幂等**：同一个地址已经在组件清单里就不重复接（与 `AttachComponent` 同一口径）；
//   - **失败不打断会话**：任何一个单元接不上都只跳过它，接着处理下一个（用户勾的是范围，
//     不是「要么全成要么全不成」）；
//   - 已结束的会话不接（那条路的语义是「续跑」，不在这条链上）。
//
// 返回值是接进来的组件清单（保序）—— 调用方拿它拼那句告诉模型的话。
func (w *Workers) AttachScopeUnits(sessionID string, selected []string,
	units []*pyjson.Object, projectRoot string) []*pyjson.Object {
	session, present := w.Get(sessionID)
	if !present || session == nil || session.Done() || len(selected) == 0 {
		return nil
	}
	if projectRoot == "" {
		projectRoot = session.ProjectRoot()
	}
	if projectRoot == "" {
		// 还没接入完项目 ⇒ 算不出同级目录，接了也是个悬空根。让模型照旧按消息办事。
		return nil
	}
	wanted := map[string]bool{}
	for _, label := range selected {
		wanted[label] = true
	}
	already := map[string]bool{}
	for _, item := range session.Components() {
		already[pyStrOr(objectField(item, "location"))] = true
	}
	attached := []*pyjson.Object{}
	for _, unit := range units {
		if !wanted[scopeUnitTitle(unit)] {
			continue
		}
		location := pyStrOr(objectField(unit, "source"))
		if location == "" || already[location] {
			continue
		}
		root, err := w.componentRoot(location, projectRoot, sessionComponentRoots(session))
		if err != nil {
			continue
		}
		component := buildComponent(pyStrOr(objectField(unit, "kind")), location, root,
			pyjson.NewObject())
		if !session.AddComponent(component, root) {
			continue
		}
		if err := w.saveComponents(sessionID, session.Components()); err != nil {
			continue
		}
		w.registerAttachedComponent(sessionID, component, projectRoot)
		already[location] = true
		attached = append(attached, component)
	}
	return attached
}

// scopeAttachMessage 把「刚接进来哪些」写成一条喂给模型的消息。
//
// 措辞的三条硬要求（与 `scopeDiscoveredMessage` 同一族）：**逐条点名**、写明**根在哪**
// （模型要 clone 到那里，不然它自己挑一个位置又会撞「cwd 越界」）、写明**接下来干什么**。
func scopeAttachMessage(components []*pyjson.Object) string {
	if len(components) == 0 {
		return ""
	}
	lines := []string{"（系统）用户勾选的交付单元**已经接进来了**" +
		"（根目录已加进本次会话的可写范围，命令不会再被「cwd 越界」挡住）："}
	for _, item := range components {
		location := pyStrOr(objectField(item, "location"))
		root := pyStrOr(objectField(item, "root"))
		lines = append(lines, "  • "+location+" → "+root)
	}
	lines = append(lines, "请把这些仓库 clone 到上面那个根（**不要另挑位置**），"+
		"再与主项目一起构建、启动，并在终局报告里列出来。")
	return strings.Join(lines, "\n")
}

// sessionComponentRoots 取本会话已登记组件的根（算落位时用来避重名）。
func sessionComponentRoots(session *LiveSession) []string {
	items := session.Components()
	out := make([]string, 0, len(items))
	for _, item := range items {
		if root := pyStrOr(objectField(item, "root")); root != "" {
			out = append(out, root)
		}
	}
	return out
}

// componentList 把会话的组件折成 `[]any`（喂 `agent.Context.Components`）。//
// **取的是快照**（`agent.New` 之前那一次）：之后接进来的组件走"用户消息"通道，不回头改
// 首条上下文消息 —— 会话的消息列表从第 0 轮起就该是稳定的（改它等于改历史）。
func componentList(session *LiveSession) []any {
	items := session.Components()
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// objectField 是"从保序对象里取一格"的安全读法（缺失 / 不是对象 → nil）。
func objectField(value any, key string) any {
	switch item := value.(type) {
	case *pyjson.Object:
		field, _ := item.Get(key)
		return field
	case map[string]any:
		return item[key]
	}
	return nil
}

// AttachMessage 拼"追加了一个组件"那条**用户消息**（会话进行中走 `ExtraMessages` 通道）。
//
// 为什么是一条用户消息而不是新事件：参考实现的对话里没有"中途插话"这种事件种类，
// 事件种类表是前后端两面对账的契约 —— 不为一句话去加一格；而模型**必须**看见它，
// 走消息列表是最短的一条路（也是用户那句话的字面意思："在同一个会话中继续输入项目地址"）。
func AttachMessage(component *pyjson.Object) string {
	label, roleText := llm.ComponentRolePair(pyStrOr(objectField(component, "role")))
	lines := []string{
		"（用户在本会话又接入了一个仓库，请**在本会话里把它也部署起来**）",
		"- 角色: " + label + "（" + roleText + "）",
	}
	if value := pyStrOr(objectField(component, "location")); value != "" {
		lines = append(lines, "- 地址: "+value)
	}
	if value := pyStrOr(objectField(component, "root")); value != "" {
		lines = append(lines, "- 根目录: "+value)
	}
	if value := pyStrOr(objectField(component, "port")); value != "" {
		lines = append(lines, "- 端口: "+value)
	}
	if value := pyStrOr(objectField(component, "deploy_dir")); value != "" {
		lines = append(lines, "- 部署目录: "+value)
	}
	lines = append(lines,
		"要求（用户最在意「能正常运行起来」）：",
		"1. 先把这个仓库落位：地址是仓库就 clone 到上面的根目录（父目录不存在先建），"+
			"地址是本地目录就直接用它；",
		"2. 与主项目**一起**构建、一起启动；前端要指向后端**实际**监听的端口"+
			"（vite `server.proxy` / `VUE_APP_BASE_API` / `.env*` / axios baseURL 等），"+
			"别留模板默认值；改配置走审批写；",
		"3. 起完**两个端口都要验证**：前端的页面能访问，且**经前端代理**访问后端的接口也能通；",
		"4. 收尾时按组件列：角色 / 根目录 / 端口 / 访问地址 / 状态，并写明「前后端是否已连通」。")
	return strings.Join(lines, "\n")
}
