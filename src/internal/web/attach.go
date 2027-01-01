package web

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
	RoleBackend  = "backend"
	RoleFrontend = "frontend"
	// ComponentsFile 会话目录里的组件清单文件名（`<sessionDir>/attachments.json`）。
	ComponentsFile = "attachments.json"
)

// 三个哨兵错误（与 `sessions.go` 里那一族同形状：带状态码 + 原样文案）。
var (
	ErrSessionAttachNotReady = &HTTPError{Status: 409,
		Message: "会话还在接入项目（还没拿到项目根），请稍后再接入组件"}
	ErrComponentDir = &HTTPError{Status: 400, Message: "组件目录不存在"}
)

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

func (w *Workers) writeFileOf() func(path string, text string) error {
	if w.WriteFile != nil {
		return w.WriteFile
	}
	return osWriteFile
}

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

func rootTaken(taken []string, candidate string) bool {
	resolved := hostpath.Resolve(candidate)
	for _, root := range taken {
		if hostpath.Equal(hostpath.Resolve(root), resolved) {
			return true
		}
	}
	return false
}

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
	for _, item := range session.Components() {
		if pyStrOr(objectField(item, "location")) == trimmed {
			return w.attachPayload(sessionID, item, true), nil
		}
	}
	if session.Done() {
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
	w.registerAttachedComponent(sessionID, component, projectRoot)
	session.PushUserMessage(text)
	return w.attachPayload(sessionID, component, false), nil
}

func (w *Workers) registerAttachedComponent(sessionID string, component *pyjson.Object,
	projectRoot string) {
	root := pyStrOr(objectField(component, "root"))
	if root == "" {
		return
	}
	w.rememberGroup(root, projectRoot)
	w.rememberGroup(projectRoot, projectRoot)

	if w.componentRowExists(root) {
		return
	}
	_, _ = deployed.Register(deployed.RegisterSystem(w.Home), deployed.RegisterOptions{
		Root:        root,
		Form:        "local", // 接进来的组件是源码仓/本地目录，不是编排形态
		Source:      pyStrOr(objectField(component, "location")),
		SessionID:   sessionID,
		LastMessage: "已接入，等待部署",
	})
}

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

func (w *Workers) attachResumed(finished *LiveSession, sessionID string, location string,
	role string, options *pyjson.Object) (*pyjson.Object, error) {
	projectRoot := finished.ProjectRoot()
	if projectRoot == "" {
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

func componentList(session *LiveSession) []any {
	items := session.Components()
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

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
