package agent_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/install"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// 清单必须与 `agent.InjectionPointCount()`（19）逐项对账 —— 对不上就说明漏了一个。

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"Chat", system.Chat},
		{"Verdict", system.Verdict},
		{"UUID", system.UUID},
		{"Registry", system.Registry},
		{"Store", system.Store},
		{"Emit", system.Emit},
		{"EmitCtx", system.EmitCtx},
		{"Clock", system.Clock},
		{"FS", system.FS},
		{"ComposeHint", system.ComposeHint},
		{"RefreshFacts", system.RefreshFacts},
		{"HarvestCase", system.HarvestCase},
		{"HarvestIndex", system.HarvestIndex},
		{"FindCompose", system.FindCompose},
		{"ResolveCompose", system.ResolveCompose},
		{"WithFile", system.WithFile},
		{"RunSubprocess", system.RunSubprocess},
		{"ReadText", system.ReadText},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != agent.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), agent.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转（中转过的 nil 判不出来，这条守卫会退化成永远绿的摆设）。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *agent.Deps)
	}{
		{"Chat", func(d *agent.Deps) { d.Chat = nil }},
		{"Verdict", func(d *agent.Deps) { d.Verdict = nil }},
		{"UUID", func(d *agent.Deps) { d.UUID = nil }},
		{"Registry", func(d *agent.Deps) { d.Registry = nil }},
		{"Store", func(d *agent.Deps) { d.Store = nil }},
		{"Emit", func(d *agent.Deps) { d.Emit = nil }},
		{"EmitCtx", func(d *agent.Deps) { d.EmitCtx = nil }},
		{"Clock", func(d *agent.Deps) { d.Clock = nil }},
		{"FS", func(d *agent.Deps) { d.FS = nil }},
		{"ComposeHint", func(d *agent.Deps) { d.ComposeHint = nil }},
		{"RefreshFacts", func(d *agent.Deps) { d.RefreshFacts = nil }},
		{"HarvestCase", func(d *agent.Deps) { d.HarvestCase = nil }},
		{"HarvestIndex", func(d *agent.Deps) { d.HarvestIndex = nil }},
		{"FindCompose", func(d *agent.Deps) { d.FindCompose = nil }},
		{"ResolveCompose", func(d *agent.Deps) { d.ResolveCompose = nil }},
		{"WithFile", func(d *agent.Deps) { d.WithFile = nil }},
		{"RunSubprocess", func(d *agent.Deps) { d.RunSubprocess = nil }},
		{"ReadText", func(d *agent.Deps) { d.ReadText = nil }},
		{"GateEnv", func(d *agent.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != agent.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), agent.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// TestRollbackSystemHasEveryInjectionPoint 回滚那一层单独一张表（7 个注入点）。
func TestRollbackSystemHasEveryInjectionPoint(t *testing.T) {
	base := agent.RollbackSystem(agent.SystemOptions{}, nilSnapshot{})
	checks := []struct {
		name  string
		value any
	}{
		{"Snapshot", base.Snapshot},
		{"FindCompose", base.FindCompose},
		{"ResolveCompose", base.ResolveCompose},
		{"WithFile", base.WithFile},
		{"RunSubprocess", base.RunSubprocess},
		{"ReadText", base.ReadText},
		{"GateEnv", base.GateEnv},
	}
	if len(checks) != agent.RollbackInjectionPointCount() {
		t.Fatalf("回滚注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), agent.RollbackInjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("回滚生产装配漏了注入点：%s", check.name)
		}
	}
	drops := []struct {
		name string
		drop func(d *agent.RollbackDeps)
	}{
		{"Snapshot", func(d *agent.RollbackDeps) { d.Snapshot = nil }},
		{"FindCompose", func(d *agent.RollbackDeps) { d.FindCompose = nil }},
		{"ResolveCompose", func(d *agent.RollbackDeps) { d.ResolveCompose = nil }},
		{"WithFile", func(d *agent.RollbackDeps) { d.WithFile = nil }},
		{"RunSubprocess", func(d *agent.RollbackDeps) { d.RunSubprocess = nil }},
		{"ReadText", func(d *agent.RollbackDeps) { d.ReadText = nil }},
		{"GateEnv", func(d *agent.RollbackDeps) { d.GateEnv = nil }},
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("回滚 drop %s 之后 Require() 没有 panic", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("回滚 drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

type nilSnapshot struct{}

func (nilSnapshot) RollbackFiles() []string { return nil }

// assemblyProject / assemblyEnv：装配守卫只建 Deps、不碰机器，所以给最小的画像即可。
func assemblyProject() models.ProjectProfile {
	return models.ProjectProfile{Root: "/proj", Stack: "unknown", DeployMethod: "unknown"}
}

func assemblyEnv() models.EnvFingerprint { return models.NewEnvFingerprint() }

// TestSystemSmoke 走**生产的那一份**自检（`SystemSmoke`）—— 单测与真机验收共用它，
// 避免"测试自己列一张表"。
func TestSystemSmoke(t *testing.T) {
	if err := agent.SystemSmoke(); err != nil {
		t.Fatalf("生产装配自检失败：%v", err)
	}
}

// ── 闸门守卫（本层**新增了一道**写闸门；另两道沿用既有的名字）──────────────────

// TestGateConstantsAreByteIdentical 闸门名属于家族 / 与既有每一道都不同名。
//
// 撞名 = 两道闸门联动（用户开一道连带开了另一道），所以这里逐个对账：
// 出网那道**必须**与 llm 的逐字节相同（同一根原语）；子进程那道必须与 intake/engine
// 的逐字节相同（全树只有这一个名字）；写盘那道是**本层新增**，必须与其余写闸门都不同名。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	if agent.EnvAllowNetwork != llm.EnvAllowNetwork {
		t.Errorf("出网闸门名必须与 internal/llm 逐字节相同：%q vs %q",
			agent.EnvAllowNetwork, llm.EnvAllowNetwork)
	}
	if agent.EnvAllowSubprocess != intake.EnvAllowSubprocess {
		t.Errorf("子进程闸门名必须与 intake 逐字节相同：%q vs %q",
			agent.EnvAllowSubprocess, intake.EnvAllowSubprocess)
	}
	if agent.EnvAllowSubprocess != engine.EnvAllowSubprocess {
		t.Errorf("子进程闸门名必须与 engine 逐字节相同：%q vs %q",
			agent.EnvAllowSubprocess, engine.EnvAllowSubprocess)
	}
	for _, name := range []string{agent.EnvAllowNetwork, agent.EnvAllowSubprocess, agent.EnvAllowWrite} {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("闸门名不属于家族（DEPLOYFIX_*_ALLOW_*）：%q", name)
		}
	}
	for _, other := range []string{
		deps.EnvAllowWrite, selfcheck.EnvAllowWrite, packaging.EnvAllowWrite,
		engine.EnvAllowWrite, install.EnvAllowWrite, kb.EnvAllowWrite,
	} {
		if agent.EnvAllowWrite == other {
			t.Errorf("写闸门与既有写闸门撞名（会联动）：%q", other)
		}
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**零落痕**，且措辞是
// "未执行（闸门未开：…=1）"（不是"试过了但失败"）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	agent.ResetSentinels()
	deps := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	ctx := &agent.Context{
		ToolContext: tools.NewToolContext(assemblyProject(), assemblyEnv(), "/proj/sessions/s1"),
		Project:     assemblyProject(),
		EnvDict:     pyjson.NewObjectFrom(),
		Config:      map[string]any{},
		Events:      func(string, *pyjson.Object) {},
		SessionDir:  "/proj/sessions/s1",
	}
	instance := agent.New(deps, ctx, agent.Options{})
	_, err := instance.Run("s1")
	if err == nil {
		t.Fatal("闸门全关时 Run 必须如实报错（不许照跑）")
	}
	text := err.Error()
	if !strings.Contains(text, "未执行（闸门未开：") {
		t.Errorf("闸门关着的文案必须说「未执行（闸门未开：…=1）」：%q", text)
	}
	for _, name := range []string{agent.EnvAllowNetwork, agent.EnvAllowWrite} {
		if !strings.Contains(text, name) {
			t.Errorf("闸门关着的文案必须点名 %s：%q", name, text)
		}
	}
	if strings.Contains(text, "LLM 网关连续失败") {
		t.Errorf("闸门关着不许落进参考实现里「试过了但失败」的形状：%q", text)
	}
	rollback := agent.RollbackSystem(agent.SystemOptions{}, nilSnapshot{})
	if _, err := agent.PerformRollback(rollback, "/proj/sessions/s1", "/proj", "compose"); err == nil {
		t.Fatal("子进程闸门关着时回滚必须如实报错（不许静默不清服务）")
	} else if !strings.Contains(err.Error(), agent.EnvAllowSubprocess) {
		t.Errorf("回滚的闸门文案必须点名 %s：%q", agent.EnvAllowSubprocess, err.Error())
	}
	if external, network, writes := agent.ProbeWriteSentinels(); external != 0 || network != 0 || writes != 0 {
		t.Fatalf("闸门全关时落痕哨兵必须恒 0：external=%d network=%d write=%d",
			external, network, writes)
	}
}

// TestGateOpenUsesInjectedPrimitives 闸门**开着**时走的是注入的真原语
// （证明闸门不是写死的"永远关"）。
func TestGateOpenUsesInjectedPrimitives(t *testing.T) {
	agent.ResetSentinels()
	deps := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "1" }})
	reads := 0
	deps.ReadText = func(string) (string, error) { reads++; return "{}", nil }
	deps.RunSubprocess = func(argv []string, cwd string, timeoutSeconds int) (int, string) {
		return 0, ""
	}
	rollback := agent.RollbackSystem(agent.SystemOptions{}, nilSnapshot{})
	rollback.GateEnv = func(string) string { return "1" }
	rollback.ReadText = deps.ReadText
	rollback.RunSubprocess = deps.RunSubprocess
	rollback.FindCompose = func(string) *string { return nil }
	if _, err := agent.PerformRollback(rollback, "/proj/sessions/s1", "/proj", "local"); err != nil {
		t.Fatalf("闸门开着时回滚不该报闸门错：%v", err)
	}
	if reads == 0 {
		t.Fatal("闸门开着时 `bg_pids.json` 必须真的被读到（注入的原语没被调到 = 闸门是写死的）")
	}
}

// TestProductionPrimitivesOweTheGates 生产原语自己也要守闸门，且**哨兵在动作之前**。
//
// 为什么还要有这一条（业务层已经有 `TestGateClosedNeverTouchesPrimitives`）：业务层在
// **进门第一步**就拦住了，所以"原语的哨兵次序写反"（先落痕再看闸门）在业务层看不见 ——
// 而那一层一旦被人改松（少检一道闸门），它就成了"闸门关着也照写盘 / 照起进程"的假防护。
func TestProductionPrimitivesOweTheGates(t *testing.T) {
	agent.ResetSentinels()
	deps := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	if _, err := deps.FS.OpenAppend("/definitely/not/written"); err == nil {
		t.Error("写闸门关着时生产 FS 必须回错（不许真写盘）")
	}
	if code, stderr := deps.RunSubprocess([]string{"true"}, "", 1); code != -1 ||
		!strings.Contains(stderr, agent.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着时生产 RunSubprocess 必须如实回「未执行」：code=%d stderr=%q",
			code, stderr)
	}
	if external, network, writes := agent.ProbeWriteSentinels(); external != 0 || network != 0 || writes != 0 {
		t.Fatalf("闸门关着时生产原语一次都不许落痕：external=%d network=%d write=%d",
			external, network, writes)
	}
}

// ── 两个写面的接线（P3 第十四块）：W6 重新探测 / W5 案例落库 ────────────────────

// TestRefreshFactsIsWiredToRealProbe W6：`System().RefreshFacts` **真的**重新探测
// （旧装配回的是 `NotMigratedError` ⇒ "clone 之后才看出是 compose"永远识别不回来）。
//
// **判别性**：同一格上拿"空壳/未迁移"那一份再走一遍，必须当场露馅
// （真实现回真值、空壳回错误/空画像）。
func TestRefreshFactsIsWiredToRealProbe(t *testing.T) {
	root := t.TempDir()
	compose := filepath.Join(root, "docker-compose.yml")
	body := "services:\n  web:\n    ports:\n      - \"7002:80\"\n"
	if err := os.WriteFile(compose, []byte(body), 0o644); err != nil {
		t.Fatalf("造 compose 样例失败：%v", err)
	}
	// 接入那一刻的画像：目录还不存在 / 什么都没有 ⇒ 三样全是 unknown（正是真机上那次 bug）。
	before := models.ProjectProfile{Root: root, Stack: "unknown", DeployMethod: "unknown",
		Warnings: []string{intake.WarnNoManifest, intake.WarnEmptyUnknown}}

	system := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	if err := refreshFactsContract(system, before); err != nil {
		t.Errorf("生产装配的 RefreshFacts 没有真的重新探测：%v", err)
	}

	// 判别性：把那一格换回"未迁移"的空壳 → 同一格必须红。
	shell := system
	shell.RefreshFacts = func(models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
		return models.ProjectProfile{}, nil, agent.NotMigratedError{
			Module: "intake/discover.py（refresh_facts / facts_of）",
			PyName: "ModuleNotFoundError",
			Detail: "重新探测项目形态这一步还没迁到 Go",
		}
	}
	if err := refreshFactsContract(shell, before); err == nil {
		t.Error("空壳/未迁移的装配在同一格上竟然过了 —— 这条判据拦不住它")
	}
	// 再一种空壳：不报错但原样回传入的画像（"静默什么都没做"）。
	idle := system
	idle.RefreshFacts = func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
		return project, pyjson.NewObject(), nil
	}
	if err := refreshFactsContract(idle, before); err == nil {
		t.Error("「原样回传入画像」的空壳在同一格上竟然过了")
	}
}

// refreshFactsContract 是那一格的判据：真探测必须把 `unknown` 变成 compose，
// 并且 `facts_of` 里带着同一份结论（**空画像 / 原样返回**都过不了）。
func refreshFactsContract(deps agent.Deps, before models.ProjectProfile) error {
	updated, facts, err := deps.RefreshFacts(before)
	if err != nil {
		return err
	}
	if updated.DeployMethod != "compose" {
		return errors.New("重新探测之后 deploy_method 仍是 " + updated.DeployMethod + "（没识别回来）")
	}
	if updated.ComposeFile == nil || !strings.HasSuffix(*updated.ComposeFile, "docker-compose.yml") {
		return errors.New("重新探测没有带回 compose_file")
	}
	if len(updated.HealthTargets) == 0 {
		return errors.New("重新探测没有带回健康目标")
	}
	if facts == nil || facts.Len() == 0 {
		return errors.New("facts_of 回了空对象")
	}
	value, present := facts.Get("deploy_method")
	if !present || value != "compose" {
		return fmt.Errorf("facts_of 里的 deploy_method 不是 compose：%v", value)
	}
	if updated.Root != before.Root {
		return errors.New("重新探测把 root 也改掉了（参考实现只覆盖探测得来的字段）")
	}
	return nil
}

// TestHarvestWiringWritesRealKBCase W5：`System().HarvestCase` / `HarvestIndex`
// **真的**把案例写进 `kb.db`（旧装配回 `NotMigratedError` ⇒ 用户看到"案例沉淀失败"、
// 知识库永远不增长）。
//
// 真原语：真 sqlite 临时库 + 生产只读面读回 + 真 FTS5 检索。
// **判别性**：把这两格换回"未迁移空壳"，同一份判据必须红。
func TestHarvestWiringWritesRealKBCase(t *testing.T) {
	root := filepath.Join(t.TempDir(), "kb")
	dbPath := filepath.Join(root, "kb.db")
	config := map[string]any{"kb": map[string]any{"path": root}}
	// 只开 **kb 的写闸门**：agent 自己的写闸门（transcript）保持关着 —— 两道的独立性也在这一条里。
	getenv := func(name string) string {
		if name == kb.EnvAllowWrite {
			return "1"
		}
		return ""
	}
	system := agent.System(agent.SystemOptions{GateEnv: getenv, Config: config})
	input := agent.HarvestInput{
		SessionID: "s1", ProjectRoot: "/proj", DeployMethod: "compose", Stack: "node",
		Commands: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("argv", []any{"docker", "compose", "up", "-d"}),
			pyjson.F("exit_code", 0), pyjson.F("tier", 1))},
		Summary:       "compose 起不来：端口被占",
		FailingOutput: "Error response from daemon: port is already allocated",
		EnvSnapshot:   pyjson.NewObjectFrom(pyjson.F("hostname", "box")),
	}
	if err := harvestContract(system, input, dbPath); err != nil {
		t.Errorf("生产装配的 HarvestCase/HarvestIndex 没有真的落案例：%v", err)
	}

	// 判别性 ①：未迁移空壳（旧 `NotMigratedError` 的形状）。
	shell := system
	shell.HarvestCase = func(agent.HarvestInput) (*pyjson.Object, error) {
		return nil, agent.NotMigratedError{Module: "kb/harvest.py（harvest_session）",
			PyName: "ModuleNotFoundError", Detail: "成功案例沉淀这一步还没迁到 Go"}
	}
	if err := harvestContract(shell, input, filepath.Join(t.TempDir(), "kb", "kb.db")); err == nil {
		t.Error("未迁移空壳的 HarvestCase 在同一格上竟然过了")
	}
	// 判别性 ②：只发事件、**什么都没写**的空壳（"静默假成功"最危险的那一种）。
	idle := system
	idle.HarvestCase = func(input agent.HarvestInput) (*pyjson.Object, error) {
		return pyjson.NewObjectFrom(pyjson.F("id", "c0123456789"),
			pyjson.F("sig_hash", "deadbeef00")), nil
	}
	idle.HarvestIndex = func(*pyjson.Object) error { return nil }
	if err := harvestContract(idle, input, filepath.Join(t.TempDir(), "kb", "kb.db")); err == nil {
		t.Error("「只回 id 但库里什么都没有」的空壳在同一格上竟然过了")
	}
}

// harvestContract 是那一格的判据：落库 → 只读读回 → 真 FTS5 检索命中。
func harvestContract(deps agent.Deps, input agent.HarvestInput, dbPath string) error {
	harvested, err := deps.HarvestCase(input)
	if err != nil {
		return errors.New("HarvestCase 失败：" + err.Error())
	}
	caseID := objectStr(harvested, "id")
	if caseID == "" {
		return errors.New("HarvestCase 没有回案例 id")
	}
	if err := deps.HarvestIndex(harvested); err != nil {
		return errors.New("HarvestIndex 失败：" + err.Error())
	}
	readDeps := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	store, err := kb.NewKBStore(readDeps, dbPath)
	if err != nil {
		return errors.New("只读打开真库失败（案例根本没落库？）：" + err.Error())
	}
	defer store.Close()
	stored, err := store.GetCase(caseID)
	if err != nil {
		return err
	}
	if stored == nil {
		return errors.New("案例没有落进 cases 表（静默假成功）")
	}
	if stored.SigHash == "" || stored.SessionID != input.SessionID {
		return errors.New("落库的字段不对：" + stored.SigHash)
	}
	index, err := kb.NewBM25Index(readDeps, dbPath)
	if err != nil {
		return err
	}
	defer index.Close()
	hits, err := index.Search("compose 端口 占用", 10)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		return errors.New("案例没有写进检索索引（write-through 断了）")
	}
	return nil
}

// objectStr 取保序对象里的字符串字段（读不到 → 空串）。
func objectStr(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, present := object.Get(key)
	if !present {
		return ""
	}
	text, _ := value.(string)
	return text
}

// TestSystemSourceWiresThreeSlots 结构面：`internal/agent` 的生产装配里
// **两个写面 + 一处刷新**是**真的接上了**（不是靠注释说的），而且这一层**不再构造**
// `NotMigratedError` —— 那是"两个槽位不再是未迁移"的可断言形式（§10.4 第 215 条：
// 类型名/登记会变成假账，所以负向断言要单独钉一条）。
//
// 正面用的是 **AST**（不是字符串匹配）：`System()` 函数体里必须出现这几个**被调用**的
// 选择器链 —— `kb.HarvestSession` / `kb.HarvestIndexCase` / `kb.CaseFromObject` /
// `intakeDeps.RefreshFacts` / `intake.FactsOf`。
// 行为面与判别性由 `TestRefreshFactsIsWiredToRealProbe` / `TestHarvestWiringWritesRealKBCase`
// 负责（真原语 + 空壳露馅），真机面由 `acceptance/48` ①/③/④ 复跑。
func TestSystemSourceWiresThreeSlots(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "system.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 system.go 失败：%v", err)
	}
	called := map[string]bool{}
	var systemBody *ast.BlockStmt
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil || fn.Name.Name != "System" || fn.Recv != nil {
			continue
		}
		systemBody = fn.Body
	}
	if systemBody == nil {
		t.Fatal("system.go 里没有顶层 func System(...)")
	}
	ast.Inspect(systemBody, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, ok := selectorChain(call.Fun); ok {
			called[name] = true
		}
		return true
	})
	for _, want := range []string{"kb.HarvestSession", "kb.HarvestIndexCase", "kb.CaseFromObject",
		"intakeDeps.RefreshFacts", "intake.FactsOf"} {
		if !called[want] {
			t.Errorf("生产装配没有调用 %s（这一格还是空的）", want)
		}
	}

	// 负向：**非测试源码**里不再有 `NotMigratedError` 的复合字面量。
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("列源码失败：%v", err)
	}
	offenders := []string{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", path, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if ident, ok := literal.Type.(*ast.Ident); ok && ident.Name == "NotMigratedError" {
				offenders = append(offenders, path)
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Errorf("生产源码里还有 NotMigratedError 的构造（两个槽位不再是未迁移）：%v", offenders)
	}
}

// selectorChain 把 `a.b.c` 形状的选择器链折成文本（只认标识符链；其它形状返回 false）。
func selectorChain(expr ast.Expr) (string, bool) {
	switch typed := expr.(type) {
	case *ast.Ident:
		return typed.Name, true
	case *ast.SelectorExpr:
		base, ok := selectorChain(typed.X)
		if !ok {
			return "", false
		}
		return base + "." + typed.Sel.Name, true
	}
	return "", false
}

// ── 键序（`CanonicalString` 会抹平键序，所以这几条必须单独钉）──────────────────

// TestBudgetStateKeepsKeyOrder `budget_state()` 的键序进 SSE 帧与前端卡片。
func TestBudgetStateKeepsKeyOrder(t *testing.T) {
	want := []string{"used_tokens", "budget_tokens", "used_pct", "iterations",
		"max_iterations", "continuations_used", "max_continuations", "continuation_rounds",
		"located_root_cause", "located_by", "stage", "tool_calls"}
	got := keysOf(agent.BudgetStateForTest())
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("budget_state 键序变了：\n  want %v\n  got  %v", want, got)
	}
}

// TestControlToolSchemasKeepKeyOrder 控制类工具的 schema 直接进 LLM 的函数表。
func TestControlToolSchemasKeepKeyOrder(t *testing.T) {
	schemas := agent.ControlToolSchemas()
	// v0.56.190：加上 ask_user（用户在部署过程中能回答模型的问题）⇒ 3 → 4。
	//
	// 这条断言的意义不是"数字"，而是"schema 直接进 LLM 的函数表，多一个就等于给模型
	// 多一种行动方式" —— 所以它必须跟着 `ControlToolNames` 一起变，不许静默增减。
	if len(schemas) != 4 {
		t.Fatalf("控制类工具必须是 4 个：%d", len(schemas))
	}
	for _, raw := range schemas {
		obj, ok := raw.(*pyjson.Object)
		if !ok {
			t.Fatalf("schema 必须是保序对象：%T", raw)
		}
		if got := strings.Join(keysOf(obj), ","); got != "type,function" {
			t.Errorf("schema 键序变了：%s", got)
		}
		function := goldenObj(obj, "function")
		if got := strings.Join(keysOf(function), ","); got != "name,description,parameters" {
			t.Errorf("function 键序变了：%s", got)
		}
	}
}

// TestMessagesValidRejectsOrphanTool 协议自检：孤立 tool / 未配对 tool_calls 都不合法
// （不合法就放弃压缩 —— 否则会把坏消息喂给 LLM 导致 400 连环失败）。
func TestMessagesValidRejectsOrphanTool(t *testing.T) {
	orphan := []any{pyjson.NewObjectFrom(
		pyjson.F("role", "user"), pyjson.F("content", "hi")),
		pyjson.NewObjectFrom(pyjson.F("role", "tool"), pyjson.F("content", "out"))}
	if agent.MessagesValid(orphan) {
		t.Fatal("孤立 tool 消息必须判不合法")
	}
	unanswered := []any{
		pyjson.NewObjectFrom(pyjson.F("role", "user"), pyjson.F("content", "hi")),
		pyjson.NewObjectFrom(pyjson.F("role", "assistant"), pyjson.F("content", nil),
			pyjson.F("tool_calls", []any{pyjson.NewObjectFrom(pyjson.F("id", "c1"))})),
	}
	if agent.MessagesValid(unanswered) {
		t.Fatal("assistant(tool_calls) 后没有 tool 响应必须判不合法")
	}
	paired := append(append([]any{}, unanswered...),
		pyjson.NewObjectFrom(pyjson.F("role", "tool"), pyjson.F("content", "out")))
	if !agent.MessagesValid(paired) {
		t.Fatal("配对完整的消息必须判合法")
	}
}

func keysOf(obj *pyjson.Object) []string {
	out := []string{}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func goldenObj(obj *pyjson.Object, key string) *pyjson.Object {
	value, _ := obj.Get(key)
	result, _ := value.(*pyjson.Object)
	return result
}
