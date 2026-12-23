package web

// 三件套修复的判据（用户 m14867 场景：先给 deployfix 一个后端仓库部署完，再给它一个前端
// 仓库，希望「我的项目」里**记成一个项目**、一键把前后端一起起）。
//
// 三个缺陷各对应一组用例：
//
//	① 接入一个仓库**不写 `deployed.json`** ⇒ 组件行要等用户真的部署一次才出现，甚至永不出现
//	   （`TestAttachRegistersTheComponentInDeployedTable` 等三条）；
//	② 续跑会话的 `mission` 丢成空串 ⇒ `run.go:451` 的回填开关永远合不上
//	   （`TestResumeMission*` 三条）；
//	③ 折叠键只认 `session_id` ⇒ 单独重新部署其中一个组件（新会话）时那一行裂成第二张卡
//	   （`TestAttachRecordsProjectGroupSidecar` 等五条 + 响应面那条）。
//
// 这一层是**真 IO**：真临时 home、真写登记表、真写分组侧车、真装配（`Build`）+ 真 handler。
// 判据落在"盘上有没有那一行/那一格"，不是"函数被调过"。

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// attachFrontend 在夹具上接一个本地前端目录（真目录 + 真端口）。
func attachFrontend(t *testing.T, f *attachFixture) string {
	t.Helper()
	front := filepath.Join(f.home, "frontend")
	if err := os.MkdirAll(front, 0o755); err != nil {
		t.Fatalf("建前端目录失败：%v", err)
	}
	if _, err := f.workers.AttachComponent(f.session.ID, front, "前端", nil, 5173); err != nil {
		t.Fatalf("接入前端仓库出错：%v", err)
	}
	return front
}

// ── ① 接入即登记 ────────────────────────────────────────────────────────────

// TestAttachRegistersTheComponentInDeployedTable：接进来一个仓库，「我的项目」的登记表里
// 当场就多一行 —— SessionID = **当前会话号**、Root = 组件根（不是主根、也不是仓库地址）。
func TestAttachRegistersTheComponentInDeployedTable(t *testing.T) {
	f := newAttachFixture(t)
	front := attachFrontend(t, f)

	rows, err := registry.Deployed.Load(f.home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("接入一个仓库应当在 deployed.json 里登记 1 行，实际 %d 行", len(rows))
	}
	row := rows[0]
	if got := row.Str("root"); !hostpath.Equal(got, front) {
		t.Errorf("登记行的 root 应当是组件根 %q，实际 %q", front, got)
	}
	if got := row.Str("session_id"); got != f.session.ID {
		t.Errorf("登记行的 session_id 应当是**当前会话号** %q（否则界面折叠不中），实际 %q", f.session.ID, got)
	}
	if got := row.Str("form"); got != "local" {
		t.Errorf("接进来的是本地源码目录，form 应当是 local，实际 %q", got)
	}
	if got := row.Str("source"); got != front {
		t.Errorf("登记行的 source 应当记来源位置 %q，实际 %q", front, got)
	}
	if got := row.Str("last_message"); got != "已接入，等待部署" {
		t.Errorf("登记行的 last_message 应当是「已接入，等待部署」，实际 %q", got)
	}
	// 还没部署过 ⇒ last_result 必须是空的（不能凭"接入"就说部署成功了）
	if got := row.Str("last_result"); got != "" {
		t.Errorf("只接入没部署，last_result 必须留空，实际 %q", got)
	}
	if got := row.Str("id"); got == "" {
		t.Error("登记行必须有自己的 id")
	}
}

// TestAttachDoesNotOverwriteAnExistingRow：组件根**本来就有一条已登记项目**时，
// 「接入」不许把它覆盖掉 —— `deployed.Register` 的合并路径会**无条件**覆盖
// `last_result` / `last_message` / `form`，那是拿"接入"当"部署"用。
func TestAttachDoesNotOverwriteAnExistingRow(t *testing.T) {
	f := newAttachFixture(t)
	front := filepath.Join(f.home, "frontend")
	if err := os.MkdirAll(front, 0o755); err != nil {
		t.Fatalf("建前端目录失败：%v", err)
	}
	existing := registry.NewItem(registry.Deployed)
	existing.Set("id", "keep00000001")
	existing.Set("form", "local")
	existing.Set("root", front)
	existing.Set("last_result", "ok")
	existing.Set("last_message", "部署成功，服务在 http://localhost:5173")
	existing.Set("session_id", "s0000000000")
	if err := registry.Deployed.Save(f.home, []*registry.Item{existing}, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写登记表失败：%v", err)
	}

	if _, err := f.workers.AttachComponent(f.session.ID, front, "前端", nil, 5173); err != nil {
		t.Fatalf("接入前端仓库出错：%v", err)
	}

	rows, err := registry.Deployed.Load(f.home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("已有登记行时不该多出一行，实际 %d 行", len(rows))
	}
	row := rows[0]
	if got := row.Str("last_result"); got != "ok" {
		t.Errorf("已有行的 last_result 不许被「接入」抹掉，实际 %q", got)
	}
	if got := row.Str("last_message"); !strings.Contains(got, "部署成功") {
		t.Errorf("已有行的 last_message 不许被「接入」改写，实际 %q", got)
	}
	if got := row.Str("session_id"); got != "s0000000000" {
		t.Errorf("已有行的 session_id 不许被抢走，实际 %q", got)
	}
	// 但**分组仍要记**：界面按行查 group，跟"登记表里本来有没有那一行"无关
	if got := groupOfRoot(f.home, front); !hostpath.Equal(got, f.root) {
		t.Errorf("已有登记行时也要把分组记上，实际 group=%q", got)
	}
}

// TestAttachToFinishedSessionRegistersUnderTheNewSessionID：会话已结束 ⇒ 走续跑（新 session_id），
// 登记行必须记**新**号 —— 记旧号的话那一行会跟着旧会话走，前端照样裂成第二张卡。
func TestAttachToFinishedSessionRegistersUnderTheNewSessionID(t *testing.T) {
	f := newFinishedFixture(t)
	front := filepath.Join(f.home, "frontend")
	if err := os.MkdirAll(front, 0o755); err != nil {
		t.Fatalf("建前端目录失败：%v", err)
	}
	payload, err := f.workers.AttachComponent(f.session.ID, front, "前端", nil, 5173)
	if err != nil {
		t.Fatalf("对已结束的会话 attach 出错：%v", err)
	}
	newIDValue, _ := payload.Get("session_id")
	newID, _ := newIDValue.(string)
	if newID == "" || newID == f.session.ID {
		t.Fatalf("前提不成立：续跑应当给一个新 session_id，实际 %#v", newIDValue)
	}

	rows, err := registry.Deployed.Load(f.home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("续跑接入应当登记 1 行，实际 %d 行", len(rows))
	}
	if got := rows[0].Str("session_id"); got != newID {
		t.Errorf("续跑登记行的 session_id 应当是**新**会话号 %q，实际 %q", newID, got)
	}
	if got := rows[0].Str("root"); !hostpath.Equal(got, front) {
		t.Errorf("续跑登记行的 root 应当是组件根 %q，实际 %q", front, got)
	}
}

// ── ③ 项目级分组侧车 ────────────────────────────────────────────────────────

// TestAttachRecordsProjectGroupSidecar：接入之后，组件根与主根都在 `deployed_groups.json` 里
// 归到**主根**名下 —— 组键跟着**目录**走，不跟着会话号走。
func TestAttachRecordsProjectGroupSidecar(t *testing.T) {
	f := newAttachFixture(t)
	front := attachFrontend(t, f)

	// 组件根 → 主根
	if got := groupOfRoot(f.home, front); !hostpath.Equal(got, f.root) {
		t.Errorf("组件根 %q 应当归到主根 %q，实际 %q", front, f.root, got)
	}
	// 主根 → 自己：界面按**每一行**查 group，主项目那一行也得查得到
	if got := groupOfRoot(f.home, f.root); !hostpath.Equal(got, f.root) {
		t.Errorf("主根自己也要记一条（%q），实际 %q", f.root, got)
	}
	// 响应面用的那一个入口
	if got := deployedRowGroup(f.home, map[string]any{"root": front}); !hostpath.Equal(got, f.root) {
		t.Errorf("deployedRowGroup 应当回主根 %q，实际 %q", f.root, got)
	}
	// 侧车真的在盘上、是保序对象
	raw, err := os.ReadFile(DeployedGroupsPath(f.home))
	if err != nil {
		t.Fatalf("读分组侧车失败：%v", err)
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		t.Fatalf("分组侧车不是合法 JSON：%v", err)
	}
	if _, ok := decoded.(*pyjson.Object); !ok {
		t.Fatalf("分组侧车应当是一个对象：%#v", decoded)
	}
}

// TestRememberGroupKeepsTheFirstProject：**先到先得** —— 后来的会话（另一个主根）不许把
// 已经归好的组件根抢走，否则"单独重新部署其中一个组件"就又裂卡了。
func TestRememberGroupKeepsTheFirstProject(t *testing.T) {
	f := newAttachFixture(t)
	front := filepath.Join(f.home, "frontend")
	other := filepath.Join(f.home, "another-project")

	f.workers.rememberGroup(front, f.root)
	f.workers.rememberGroup(front, other)

	if got := groupOfRoot(f.home, front); !hostpath.Equal(got, f.root) {
		t.Errorf("先记的那一组必须保住，实际 %q", got)
	}
}

// TestGroupKeyFoldsEquivalentSpellings：同一个目录的另一种写法必须查到同一组
// （表键不归一就"分组不中"，而 `deployed.Register` 判重名用的是同一族原语）。
func TestGroupKeyFoldsEquivalentSpellings(t *testing.T) {
	f := newAttachFixture(t)
	front := filepath.Join(f.home, "frontend")
	f.workers.rememberGroup(front, f.root)

	spellings := []string{
		front,
		front + string(os.PathSeparator),
		front + string(os.PathSeparator) + ".",
		filepath.Join(front, "..", "frontend"),
	}
	for _, spelling := range spellings {
		if got := groupOfRoot(f.home, spelling); !hostpath.Equal(got, f.root) {
			t.Errorf("写法 %q 应当查到同一组 %q，实际 %q", spelling, f.root, got)
		}
	}
	// 空根 / 空 home 都回空串（调用方据此回落 session_id 折叠）
	if got := groupOfRoot(f.home, ""); got != "" {
		t.Errorf("空根应当回空串，实际 %q", got)
	}
	if got := groupOfRoot("", front); got != "" {
		t.Errorf("空 home 应当回空串，实际 %q", got)
	}
}

// TestRememberGroupIgnoresEmptyInputs：空根 / 空组是"没有线索"，不该写出一个空侧车文件。
func TestRememberGroupIgnoresEmptyInputs(t *testing.T) {
	f := newAttachFixture(t)
	f.workers.rememberGroup("", f.root)
	f.workers.rememberGroup(filepath.Join(f.home, "frontend"), "")

	if _, err := os.Stat(DeployedGroupsPath(f.home)); err == nil {
		t.Error("空根 / 空组不该写出分组侧车")
	}
}

// TestBrokenGroupSidecarFallsBackToSessionFolding：坏侧车**不许**把「我的项目」整页打崩 ——
// 一律回空表，界面据此回落老口径（按 `session_id` 折叠）。
func TestBrokenGroupSidecarFallsBackToSessionFolding(t *testing.T) {
	f := newAttachFixture(t)
	if err := os.WriteFile(DeployedGroupsPath(f.home), []byte("{ 这不是 JSON"), 0o644); err != nil {
		t.Fatalf("写坏侧车失败：%v", err)
	}
	front := filepath.Join(f.home, "frontend")
	if got := groupOfRoot(f.home, front); got != "" {
		t.Errorf("坏侧车应当回空串（界面回落 session_id），实际 %q", got)
	}
	if got := deployedRowGroup(f.home, map[string]any{"root": front}); got != "" {
		t.Errorf("坏侧车时响应那一格也不该挂，实际 %q", got)
	}
}

// TestDeployedListCarriesTheProjectGroup：响应面的判据 —— 侧车里记过的根，
// `GET /api/v1/deployed` 的那一行要带 `group`；没记过的根**整格不出现**（老登记形状不变）。
//
// 走**生产写面**记分组（`rememberGroup`），再走真装配（`Build`）+ 真 handler 读回来。
func TestDeployedListCarriesTheProjectGroup(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "projects", "app")
	front := filepath.Join(home, "projects", "frontend")
	other := filepath.Join(home, "projects", "elsewhere")
	for _, dir := range []string{projectRoot, front, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("建目录 %s 失败：%v", dir, err)
		}
	}
	specs := []struct{ id, root string }{
		{"dgroup000001", projectRoot},
		{"dgroup000002", front},
		{"dgroup000003", other},
	}
	items := make([]*registry.Item, 0, len(specs))
	for _, spec := range specs {
		row := registry.NewItem(registry.Deployed)
		row.Set("id", spec.id)
		row.Set("root", spec.root)
		row.Set("form", "local")
		items = append(items, row)
	}
	if err := registry.Deployed.Save(home, items, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写登记表失败：%v", err)
	}

	workers := NewWorkers(home)
	workers.rememberGroup(front, projectRoot)
	workers.rememberGroup(projectRoot, projectRoot)

	sessions, err := OpenSessions(home)
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	t.Cleanup(func() { _ = sessions.Close() })
	system := Build(SystemOptions{
		Version:    "0.0.0-test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Token:      func() string { return "tok" },
		GateEnv:    func(string) string { return "" },
		Sessions:   sessions,
	})

	request := httptest.NewRequest("GET", "/api/v1/deployed", nil)
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	system.Handler().ServeHTTP(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("状态码应当是 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Deployed []map[string]any `json:"deployed"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是合法 JSON：%v", err)
	}
	if len(payload.Deployed) != len(items) {
		t.Fatalf("行数对账：登记表 %d 行，响应 %d 行", len(items), len(payload.Deployed))
	}
	byID := map[string]map[string]any{}
	for _, row := range payload.Deployed {
		id, _ := row["id"].(string)
		byID[id] = row
	}
	if got, _ := byID["dgroup000002"]["group"].(string); !hostpath.Equal(got, projectRoot) {
		t.Errorf("组件行应当带 group=%q，实际 %#v", projectRoot, byID["dgroup000002"]["group"])
	}
	if got, _ := byID["dgroup000001"]["group"].(string); !hostpath.Equal(got, projectRoot) {
		t.Errorf("主项目行也该带 group=%q（界面按每一行查），实际 %#v", projectRoot, byID["dgroup000001"]["group"])
	}
	if _, present := byID["dgroup000003"]["group"]; present {
		t.Error("侧车里没记过的根**不该**挂 group 这一格（老登记形状逐字节不变）")
	}
}

// ── ② 续跑会话继承 mission ──────────────────────────────────────────────────

// TestResumeMissionInheritsFromLiveSession：用户 m14867 的真实路径 —— 旧会话还活在内存里
// （`attachResumed` 拿到的就是它），续跑会话必须继承 `bringup`，否则 `run.go:451` 的回填开关
// 永远合不上（部署完「我的项目」里还是不出现组件行）。
func TestResumeMissionInheritsFromLiveSession(t *testing.T) {
	f := newAttachFixture(t)
	if got := resumeMission(f.workers, f.session.ID, nil); got != "bringup" {
		t.Errorf("续跑应当继承活会话的 mission（bringup），实际 %q", got)
	}
}

// TestResumeCarriesMissionIntoTheNewSession：**接线判据** —— 光验 `resumeMission` 算得对
// 还不够：`ResumeWithComponents` 必须真把它传进 `NewLiveSession`。少接这一根线，函数再对
// 也是死代码（`run.go:451` 看的是**新会话**的 `Mission`）。
func TestResumeCarriesMissionIntoTheNewSession(t *testing.T) {
	f := newFinishedFixture(t)
	payload, err := f.workers.ResumeWithComponents(f.session.ID, nil, nil)
	if err != nil {
		t.Fatalf("续跑出错：%v", err)
	}
	newIDValue, _ := payload.Get("session_id")
	newID, _ := newIDValue.(string)
	if newID == "" || newID == f.session.ID {
		t.Fatalf("前提不成立：续跑应当给一个新 session_id，实际 %#v", newIDValue)
	}
	resumed, present := f.workers.Get(newID)
	if !present {
		t.Fatal("续跑出来的会话不在活会话表里")
	}
	if resumed.Mission != "bringup" {
		t.Errorf("续跑会话必须继承 mission（bringup，回填开关靠它），实际 %q", resumed.Mission)
	}
}

// TestResumeMissionFallsBackToStoredFacts：引擎重启过、旧会话不在内存里时，从会话库
// `payload.facts.mission` 读回来。
//
// ⚠ 现状（如实记录，别当成已兜住的底）：生产路径上**没有任何地方把 mission 写进 payload** ——
// `agent.go:275` 的 `Create` 只写 `{stack, env}`，`SetProjectFacts` 写的是 `FactsOf` 的项目事实
// （`intake/discover.go` 的 `factsFields` 里没有 mission）。`run.go:631` 那个
// `pyjson.F("mission", …)` 在 `project_ready` **事件**里，不落库。
// 所以这一条只覆盖"库里真有 mission 时读得回来"这个读口径；**引擎重启后的续跑仍会丢 mission**，
// 那是一条已登记的残留缺口（`docs/dev/golden-snapshots.md` §5.3）。
func TestResumeMissionFallsBackToStoredFacts(t *testing.T) {
	f := newAttachFixture(t)
	record := pyjson.NewObjectFrom(pyjson.F("facts",
		pyjson.NewObjectFrom(pyjson.F("mission", "bringup"))))
	if got := resumeMission(f.workers, "s0000000000", record); got != "bringup" {
		t.Errorf("库里记着 mission 时应当读回来，实际 %q", got)
	}
}

// TestResumeMissionIsEmptyWhenNothingKnowsIt：两条路都取不到 ⇒ 回空串（= 老行为），
// 不许凭空编一个 mission 出来。
func TestResumeMissionIsEmptyWhenNothingKnowsIt(t *testing.T) {
	f := newAttachFixture(t)
	if got := resumeMission(f.workers, "s0000000000", pyjson.NewObjectFrom()); got != "" {
		t.Errorf("库里没有 mission 时应当回空串，实际 %q", got)
	}
	if got := resumeMission(f.workers, "s0000000000", nil); got != "" {
		t.Errorf("record 为空时应当回空串，实际 %q", got)
	}
	// 活会话的 mission 是空串时，也不该被"继承"成一个空串以外的值
	blank := NewLiveSession("s0000000001", f.root, "", pyjson.NewObjectFrom(), nil, map[string]any{})
	f.workers.items[blank.ID] = blank
	if got := resumeMission(f.workers, blank.ID, nil); got != "" {
		t.Errorf("活会话 mission 为空时应当回空串，实际 %q", got)
	}
}
