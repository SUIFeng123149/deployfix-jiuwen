package web

// 第 2 条（前后端分离两仓）：`POST /api/sessions/{id}/attach` 与组件清单的判据。
//
// 这一层是**真 IO**（真临时 home、真写 `attachments.json`、真配根集合）—— 判据落在
// "文件里有没有那一格"与"根集合有没有真的变宽"，不是"函数被调过"。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
)

type attachFixture struct {
	workers *Workers
	home    string
	root    string
	session *LiveSession
}

// newAttachFixture 造"一条已经接入完项目的活会话"（真目录 + 真根集合）。
func newAttachFixture(t *testing.T) *attachFixture {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, "projects", "app")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("建项目目录失败：%v", err)
	}
	workers := NewWorkers(home)
	workers.Stat = func(path string) (bool, bool) {
		info, err := os.Stat(path)
		if err != nil {
			return false, false
		}
		return true, info.IsDir()
	}
	workers.BaseDir = home
	workers.WriteFile = osWriteFile
	session := NewLiveSession("s0123456789", root, "bringup", pyjson.NewObjectFrom(),
		nil, map[string]any{})
	session.SetProjectRoot(root, tools.NewRootSet(root))
	workers.items[session.ID] = session
	return &attachFixture{workers: workers, home: home, root: root, session: session}
}

func (f *attachFixture) sessionDir() string { return f.workers.SessionDir(f.session.ID) }

// readAttachments 读盘上的组件清单（**判据看文件**，不看内存）。
func (f *attachFixture) readAttachments(t *testing.T) []any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.sessionDir(), ComponentsFile))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", ComponentsFile, err)
	}
	value, err := pyjson.Decode(raw)
	if err != nil {
		t.Fatalf("组件清单不是合法 JSON：%v", err)
	}
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("组件清单应当是一个数组：%#v", value)
	}
	return items
}

func fieldOf(t *testing.T, obj *pyjson.Object, key string) any {
	t.Helper()
	value, present := obj.Get(key)
	if !present {
		t.Fatalf("响应里没有 %q 这一格：%#v", key, obj.Fields())
	}
	return value
}

func TestAttachRepoURLClonesBesideTheProject(t *testing.T) {
	f := newAttachFixture(t)
	payload, err := f.workers.AttachComponent(f.session.ID,
		"https://github.com/x/yudao-ui-admin-vue3.git", "前端", nil, 1024)
	if err != nil {
		t.Fatalf("attach 出错：%v", err)
	}
	if ok, _ := payload.Get("ok"); ok != true {
		t.Errorf("ok 应当是 true：%#v", payload.Fields())
	}
	if already, _ := payload.Get("already_attached"); already != false {
		t.Errorf("第一次接入不该是 already_attached：%#v", already)
	}
	component, ok := fieldOf(t, payload, "component").(*pyjson.Object)
	if !ok {
		t.Fatalf("component 不是对象：%#v", fieldOf(t, payload, "component"))
	}
	wantRoot := hostpath.Concat(hostpath.Parent(hostpath.Resolve(f.root)), "yudao-ui-admin-vue3")
	if got, _ := component.Get("root"); got != wantRoot {
		t.Errorf("组件落位应当是主项目根的同级目录 %q，实际 %q", wantRoot, got)
	}
	if got, _ := component.Get("role"); got != RoleFrontend {
		t.Errorf("角色应当被折成 %q，实际 %q", RoleFrontend, got)
	}
	if got, _ := component.Get("port"); got != 1024 {
		t.Errorf("端口应当记成 1024，实际 %#v", got)
	}
	// ① 文件落点
	items := f.readAttachments(t)
	if len(items) != 1 {
		t.Fatalf("组件清单应当有 1 条，实际 %d 条：%#v", len(items), items)
	}
	// ② 根集合（安全面）：新根真的进了 cwd 白名单，主根没丢
	roots := f.session.rootSetHandle()
	if roots == nil || !roots.Contains(wantRoot) {
		t.Errorf("新组件的根没进根集合：%#v", roots)
	}
	if !roots.Contains(f.root) {
		t.Error("主项目的根被挤掉了")
	}
	if roots.Contains(filepath.Join(f.home, "elsewhere")) {
		t.Error("根集合里混进了没接入的目录")
	}
	// ③ 模型那条消息（会话进行中"继续输入项目地址"的落点）
	pending := f.session.TakeUserMessages()
	if len(pending) != 1 {
		t.Fatalf("应当正好给模型排 1 条消息，实际 %d 条", len(pending))
	}
	for _, anchor := range []string{
		"https://github.com/x/yudao-ui-admin-vue3.git",
		"根目录: " + wantRoot,
		"端口: 1024",
		"前端",
	} {
		if !strings.Contains(pending[0], anchor) {
			t.Errorf("那条消息里缺 %q：\n%s", anchor, pending[0])
		}
	}
	// ④ 抽干语义：再取一次就没了
	if again := f.session.TakeUserMessages(); len(again) != 0 {
		t.Errorf("消息应当是抽干语义，第二次取到 %d 条", len(again))
	}
	// ⑤ 响应里也带着那条回显文案（界面据此画气泡）
	if message, _ := payload.Get("message"); message != pending[0] {
		t.Errorf("响应里的 message 与喂给模型的那条不一致：\n%#v\n%q", message, pending[0])
	}
}

func TestAttachLocalDirectoryIsUsedInPlace(t *testing.T) {
	f := newAttachFixture(t)
	front := filepath.Join(f.home, "front")
	if err := os.MkdirAll(front, 0o755); err != nil {
		t.Fatalf("建前端目录失败：%v", err)
	}
	payload, err := f.workers.AttachComponent(f.session.ID, front, "frontend", nil, nil)
	if err != nil {
		t.Fatalf("attach 本地目录出错：%v", err)
	}
	component, _ := fieldOf(t, payload, "component").(*pyjson.Object)
	if got, _ := component.Get("root"); got != hostpath.Resolve(front) {
		t.Errorf("本地目录组件的根应当是它自己（%q），实际 %q", hostpath.Resolve(front), got)
	}
	if _, present := component.Get("port"); present {
		t.Error("没给端口时不该凭空写一格 port")
	}
	if !f.session.rootSetHandle().Contains(front) {
		t.Error("本地目录组件没进根集合")
	}
}

func TestAttachRejectsBadInputs(t *testing.T) {
	f := newAttachFixture(t)
	cases := []struct {
		name     string
		session  string
		location string
		port     any
		status   int
	}{
		{"会话不存在", "snope", "/tmp", nil, 404},
		{"location 空", f.session.ID, "   ", nil, 400},
		{"本地目录不存在", f.session.ID, filepath.Join(f.home, "nope"), nil, 400},
		{"端口越界", f.session.ID, f.root, 99999, 400},
	}
	for _, item := range cases {
		_, err := f.workers.AttachComponent(item.session, item.location, "", nil, item.port)
		if err == nil {
			t.Errorf("%s：应当报错，实际成功", item.name)
			continue
		}
		// 两个来源都算数：`*HTTPError`（本层自己判的）与 `*intake.OptionsError`
		// （部署要求那一套现成的判据，端口越界就是它）—— 它们都带 `HTTPStatus()`。
		withStatus, ok := err.(interface{ HTTPStatus() int })
		if !ok {
			t.Errorf("%s：错误应当带 HTTPStatus()，实际 %T：%v", item.name, err, err)
			continue
		}
		if got := withStatus.HTTPStatus(); got != item.status {
			t.Errorf("%s：状态码应当是 %d，实际 %d（%v）",
				item.name, item.status, got, err)
		}
	}
	// 反证：以上四次失败**都不许**留下半个组件。
	if _, err := os.Stat(filepath.Join(f.sessionDir(), ComponentsFile)); !os.IsNotExist(err) {
		t.Errorf("失败的接入不该写组件清单：err=%v", err)
	}
	if len(f.session.Components()) != 0 {
		t.Errorf("失败的接入不该动内存里的组件清单：%#v", f.session.Components())
	}
}

func TestAttachRefusesSessionWithoutProjectRoot(t *testing.T) {
	f := newAttachFixture(t)
	unready := NewLiveSession("sunready01", "https://github.com/x/y", "bringup",
		pyjson.NewObjectFrom(), nil, map[string]any{})
	f.workers.items[unready.ID] = unready
	_, err := f.workers.AttachComponent(unready.ID, "https://github.com/x/z.git", "", nil, nil)
	httpErr, ok := err.(*HTTPError)
	if !ok || httpErr.Status != 409 {
		t.Fatalf("还没接入完项目的会话应当回 409，实际 %T：%v", err, err)
	}
	if len(unready.Components()) != 0 {
		t.Error("被拒的接入不该在会话上留下组件")
	}
}

func TestAttachIsIdempotentPerLocation(t *testing.T) {
	f := newAttachFixture(t)
	const location = "https://github.com/x/repo.git"
	if _, err := f.workers.AttachComponent(f.session.ID, location, "frontend", nil, nil); err != nil {
		t.Fatalf("第一次 attach 失败：%v", err)
	}
	payload, err := f.workers.AttachComponent(f.session.ID, location, "frontend", nil, nil)
	if err != nil {
		t.Fatalf("第二次 attach 失败：%v", err)
	}
	if already, _ := payload.Get("already_attached"); already != true {
		t.Errorf("同一个地址再接一次应当是 already_attached：%#v", already)
	}
	if items := f.readAttachments(t); len(items) != 1 {
		t.Errorf("同一个地址不该重复登记，实际 %d 条", len(items))
	}
	if got := len(f.session.TakeUserMessages()); got != 1 {
		t.Errorf("同一个地址不该重复喂消息，实际 %d 条", got)
	}
}

func TestAttachDifferentReposWithSameNameGetDistinctRoots(t *testing.T) {
	f := newAttachFixture(t)
	if _, err := f.workers.AttachComponent(f.session.ID,
		"https://github.com/x/repo.git", "backend", nil, nil); err != nil {
		t.Fatalf("attach 第一个失败：%v", err)
	}
	payload, err := f.workers.AttachComponent(f.session.ID,
		"https://github.com/y/repo.git", "frontend", nil, nil)
	if err != nil {
		t.Fatalf("attach 第二个失败：%v", err)
	}
	component, _ := fieldOf(t, payload, "component").(*pyjson.Object)
	root, _ := component.Get("root")
	if got, want := root, hostpath.Concat(
		hostpath.Parent(hostpath.Resolve(f.root)), "repo-2"); got != want {
		t.Errorf("同名的第二个组件应当落到 %q，实际 %q", want, got)
	}
	if items := f.readAttachments(t); len(items) != 2 {
		t.Errorf("两个不同地址应当登记两条，实际 %d 条", len(items))
	}
}

func TestSessionComponentsReadsFromDiskForFinishedSessions(t *testing.T) {
	f := newAttachFixture(t)
	// 历史会话（不在活会话表里）：只有盘上那份清单。
	finished := "sfinished01"
	if err := f.workers.saveComponents(finished, []*pyjson.Object{pyjson.NewObjectFrom(
		pyjson.F("role", RoleBackend),
		pyjson.F("location", "/proj/back"),
		pyjson.F("root", "/proj/back"),
	)}); err != nil {
		t.Fatalf("写历史会话的组件清单失败：%v", err)
	}
	payload, err := f.workers.SessionComponents(finished)
	if err != nil {
		t.Fatalf("SessionComponents 出错：%v", err)
	}
	values, _ := payload.Get("components")
	items, ok := values.([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("历史会话应当读出 1 个组件，实际 %#v", values)
	}
	item, _ := items[0].(*pyjson.Object)
	if role, _ := item.Get("role"); role != RoleBackend {
		t.Errorf("角色没读出来：%#v", item.Fields())
	}
	// 拼错的 id 要响亮（404），而不是静默回空列表。
	if _, err := f.workers.SessionComponents("snope"); err == nil {
		t.Error("不存在的会话应当回 404")
	} else if httpErr, ok := err.(*HTTPError); !ok || httpErr.Status != 404 {
		t.Errorf("应当是 404 *HTTPError，实际 %T：%v", err, err)
	}
	// 空清单也是"合法的历史会话"（接入过、没加组件）。
	if err := f.workers.saveComponents("sempty01", nil); err != nil {
		t.Fatalf("写空清单失败：%v", err)
	}
	empty, err := f.workers.SessionComponents("sempty01")
	if err != nil {
		t.Fatalf("空清单会话不该报错：%v", err)
	}
	if values, _ := empty.Get("components"); values == nil {
		t.Error("空清单会话的组件那一格应当是空数组（不是缺键）")
	}
}

// ── v0.56.69（用户第 3 条）：**已结束的会话不许静默空转** + 续跑要继承组件 ──────────
//
// 缺陷 B1 的原状：`attach` 完全不看 `Done()` —— 部署完成后点它，接口回 200 + 乐观提示，
// 但 agent 的 `for {}` 早已 break，那条"用户消息"永久留在 `extraMsgs` 里：**只有
// `attachments.json` 落盘**，用户以为接上了，其实什么都没发生。
// 现在的口径（方案 §5 Q9）：**续跑原会话**（新 session_id + `resume_of`），组件一起继承。

// newFinishedFixture 造"一条已接入完项目、**已经结束**的活会话"（真目录 + 真根集合 + 真库行）。
func newFinishedFixture(t *testing.T) *attachFixture {
	t.Helper()
	f := newAttachFixture(t)
	db, err := store.Open(f.workers.DBPath())
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Create(f.session.ID, f.root, "local", pyjson.NewObjectFrom()); err != nil {
		t.Fatalf("写库行失败：%v", err)
	}
	f.session.Finish(pyjson.NewObjectFrom(pyjson.F("state", "HARVEST")))
	if !f.session.Done() {
		t.Fatal("前提不成立：这条会话应当是已结束的")
	}
	return f
}

// readAttachmentsAt 读**指定会话目录**里的组件清单（判据看盘，不看内存）。
func readAttachmentsAt(t *testing.T, dir string) []any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ComponentsFile))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", ComponentsFile, err)
	}
	value, err := pyjson.Decode(raw)
	if err != nil {
		t.Fatalf("组件清单不是合法 JSON：%v", err)
	}
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("组件清单应当是一个数组：%#v", value)
	}
	return items
}

func TestAttachToFinishedSessionResumesInsteadOfSilentNoop(t *testing.T) {
	f := newFinishedFixture(t)
	front := filepath.Join(f.home, "frontend")
	if err := os.MkdirAll(front, 0o755); err != nil {
		t.Fatalf("建前端目录失败：%v", err)
	}
	payload, err := f.workers.AttachComponent(f.session.ID, front, "前端", nil, 5173)
	if err != nil {
		t.Fatalf("对已结束的会话 attach 出错：%v", err)
	}
	// ① 不再拿旧 id 回报：这是**续跑**出来的新会话
	resumed, _ := payload.Get("resumed")
	if resumed != true {
		t.Errorf("已结束的会话必须走续跑（resumed=true），实际 %#v", payload.Fields())
	}
	resumeOf, _ := payload.Get("resume_of")
	if resumeOf != f.session.ID {
		t.Errorf("resume_of 应当是旧会话 id，实际 %#v", resumeOf)
	}
	newIDValue, _ := payload.Get("session_id")
	newID, _ := newIDValue.(string)
	if newID == "" || newID == f.session.ID {
		t.Fatalf("续跑必须给一个**新** session_id，实际 %#v", newIDValue)
	}
	// ② 新会话真的在活会话表里，而且带上了这个组件（不再是"消息永久留在 extraMsgs"）
	session, present := f.workers.Get(newID)
	if !present {
		t.Fatal("续跑出来的会话不在活会话表里")
	}
	items := session.Components()
	if len(items) != 1 {
		t.Fatalf("续跑出来的会话应当带 1 个组件，实际 %d 个", len(items))
	}
	if root, _ := items[0].Get("root"); root != front {
		t.Errorf("组件落位应当是本地目录自己 %q，实际 %#v", front, root)
	}
	if port, _ := items[0].Get("port"); port != 5173 {
		t.Errorf("端口 5173 应当被记下来，实际 %#v", port)
	}
	// ③ 新会话目录里的 attachments.json 真落盘（引擎重启后「我的项目」还要读它）
	if got := readAttachmentsAt(t, f.workers.SessionDir(newID)); len(got) != 1 {
		t.Errorf("新会话目录应当落 1 条组件，实际 %d 条", len(got))
	}
	// ④ 根集合：新会话跑起来（`SetProjectRoot`）之后，**两个根**都在 cwd 白名单里
	session.SetProjectRoot(f.root, tools.NewRootSet(f.root))
	roots := session.rootSetHandle()
	if roots == nil || !roots.Contains(front) {
		t.Errorf("继承/预置来的组件根没进白名单：%#v", roots)
	}
	if !roots.Contains(f.root) {
		t.Error("主项目的根被挤掉了")
	}
	// ⑤ 那条固定文案进了待喂队列（新会话第一轮就会看到"还有一个仓库要一起部署"）
	taken := session.TakeUserMessages()
	if len(taken) != 1 || !strings.Contains(taken[0], "又接入了一个仓库") {
		t.Errorf("接入口那条文案应当进待喂队列，实际 %#v", taken)
	}
	// ⑥ 旧会话那边**不许**被改写（它已经结束了）
	if _, err := os.Stat(filepath.Join(f.workers.SessionDir(f.session.ID), ComponentsFile)); err == nil {
		t.Error("已结束的旧会话目录里不该被写出组件清单")
	}
}

func TestResumeInheritsComponentsFromOldSession(t *testing.T) {
	f := newFinishedFixture(t)
	old := []*pyjson.Object{pyjson.NewObjectFrom(
		pyjson.F("role", RoleBackend),
		pyjson.F("location", "/proj/back"),
		pyjson.F("root", "/proj/back"),
	)}
	if err := f.workers.saveComponents(f.session.ID, old); err != nil {
		t.Fatalf("写旧会话组件清单失败：%v", err)
	}
	payload, err := f.workers.Resume(f.session.ID)
	if err != nil {
		t.Fatalf("续诊出错：%v", err)
	}
	inherited, _ := payload.Get("inherited_components")
	if inherited != 1 {
		t.Errorf("续诊应当继承 1 个组件，实际 %#v", inherited)
	}
	newIDValue, _ := payload.Get("session_id")
	newID, _ := newIDValue.(string)
	session, present := f.workers.Get(newID)
	if !present {
		t.Fatal("续诊出来的会话不在活会话表里")
	}
	items := session.Components()
	if len(items) != 1 {
		t.Fatalf("续诊出来的会话应当带 1 个组件，实际 %d 个", len(items))
	}
	if role, _ := items[0].Get("role"); role != RoleBackend {
		t.Errorf("继承来的角色应当是 %q，实际 %#v", RoleBackend, role)
	}
	session.SetProjectRoot(f.root, tools.NewRootSet(f.root))
	if roots := session.rootSetHandle(); roots == nil || !roots.Contains("/proj/back") {
		t.Errorf("继承来的组件根没进白名单：%#v", roots)
	}
	if got := readAttachmentsAt(t, f.workers.SessionDir(newID)); len(got) != 1 {
		t.Errorf("新会话目录应当落 1 条组件，实际 %d 条", len(got))
	}
	// 反证：旧会话目录里那份清单删掉之后，续诊就**继承不到**任何组件
	// （说明这一步真的在读盘，而不是凭空造了一条）。
	if err := os.Remove(filepath.Join(f.workers.SessionDir(f.session.ID), ComponentsFile)); err != nil {
		t.Fatalf("删旧清单失败：%v", err)
	}
	second, err := f.workers.Resume(f.session.ID)
	if err != nil {
		t.Fatalf("第二次续诊出错：%v", err)
	}
	if inherited, _ := second.Get("inherited_components"); inherited != 0 {
		t.Errorf("清单删掉之后不该再继承到组件，实际 %#v", inherited)
	}
}

func TestCanonicalRoleTable(t *testing.T) {
	cases := map[string]string{
		"backend": RoleBackend, "back": RoleBackend, "server": RoleBackend,
		"API": RoleBackend, "后端": RoleBackend, " 后端 ": RoleBackend,
		"frontend": RoleFrontend, "Front": RoleFrontend, "ui": RoleFrontend,
		"前端": RoleFrontend,
		"":   "",
		"网关": "网关", // 认不出的原样保留（不拒绝、不翻译）
	}
	for input, want := range cases {
		if got := canonicalRole(input); got != want {
			t.Errorf("canonicalRole(%q) = %q，期望 %q", input, got, want)
		}
	}
}
