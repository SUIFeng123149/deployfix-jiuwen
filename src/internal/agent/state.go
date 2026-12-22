package agent

import (
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 状态机（`core/state_machine.py` 58 行）—— **转移表逐条照抄**。
//
// 这一层回答的是「Agent 现在走到哪一步、下一步允许去哪里」—— 但它是**阶段时间线**，
// **不是护栏骨架**：没有任何工具、审批、提示词、预算按 state 放行或拒绝（全仓库只有 5 个
// 读点，见 `docs/dev/onboarding.md` §5.2）。真正拦动作的是审批层（T1/T2/T3）与五道闸门。
//
// v0.56.125（架构审查 R3）：主循环**不再**每轮把状态压回 DIAGNOSE。直连边不存在时由
// `actions.go::goState` 经 DIAGNOSE 中转（两步都发 `state_changed`），于是 PLAN / VERIFY
// 能活过一轮，「没发生转移」也不再被记成一次跳转。
//
// **非法转移只告警不崩**（参考实现如此）：`StateFlow.Go` 捕获 `ValueError` 之后
// 只发一条 `state_warning`，状态**原地不动** —— 于是"某个模型乱跳状态"不会让会话崩，
// 但会在事件流里留痕（真实失败模式靠它复盘）。

// State 是 Agent 的 11 个状态（`State(str, Enum)`）。
type State string

// 11 个状态的**声明序**（`State` 枚举的成员序 —— 它进 `constants` 契约）。
const (
	StateIntake      State = "INTAKE"
	StateFingerprint State = "FINGERPRINT"
	StateDiagnose    State = "DIAGNOSE"
	StatePlan        State = "PLAN"
	StateApprove     State = "APPROVE"
	StateExecute     State = "EXECUTE"
	StateObserve     State = "OBSERVE"
	StateVerify      State = "VERIFY"
	StateSuccess     State = "SUCCESS"
	StateHarvest     State = "HARVEST"
	StateEscalate    State = "ESCALATE"
)

// statesInOrder 是枚举声明序（`[s.value for s in State]`）。
var statesInOrder = []State{
	StateIntake, StateFingerprint, StateDiagnose, StatePlan, StateApprove,
	StateExecute, StateObserve, StateVerify, StateSuccess, StateHarvest, StateEscalate,
}

// States 返回 11 个状态的声明序（`constants` 与装配守卫用）。
func States() []State {
	out := make([]State, len(statesInOrder))
	copy(out, statesInOrder)
	return out
}

// AllowedTransitions 是**只允许显式声明的边**（`ALLOWED_TRANSITIONS`）。
//
// 逐条照抄 `core/state_machine.py`（含两处"v0.8.4 补边"与注释里的理由）：
// `PLAN → DIAGNOSE`（计划被拒/空计划回诊断）、`APPROVE → PLAN/VERIFY`
// （获批后仍可修订计划或跳过执行直接验证）。
var AllowedTransitions = map[State][]State{
	StateIntake:      {StateFingerprint},
	StateFingerprint: {StateDiagnose},
	StateDiagnose:    {StatePlan, StateExecute, StateVerify, StateEscalate},
	StatePlan:        {StateApprove, StateEscalate, StateDiagnose},
	StateApprove:     {StateExecute, StateDiagnose, StateEscalate, StateVerify, StatePlan},
	StateExecute:     {StateObserve, StateVerify, StateDiagnose, StatePlan, StateEscalate},
	StateObserve:     {StateDiagnose, StateVerify, StateEscalate},
	StateVerify:      {StateSuccess, StateDiagnose, StateEscalate},
	StateSuccess:     {StateHarvest},
	StateHarvest:     {},
	StateEscalate:    {StateDiagnose},
}

// TerminalStates 是终止态（`TERMINAL_STATES = frozenset({State.HARVEST})`）。
var TerminalStates = []State{StateHarvest}

// TransitionError 是"非法状态转移"（`class TransitionError(ValueError)`）。
//
// 文案逐字照抄：`非法状态转移: <SRC> → <DST>`（`→` 是 U+2192）。
type TransitionError struct {
	Src State
	Dst State
}

func (e TransitionError) Error() string {
	return "非法状态转移: " + string(e.Src) + " → " + string(e.Dst)
}

// CanTransition 复刻 `can_transition`：目标是否在源状态的放行集里。
//
// 注意参考实现是 `dst in ALLOWED_TRANSITIONS.get(src, frozenset())` —— **未知源状态**
// 走空集（放行集为空 ⇒ 一律不放行），而不是抛错。
func CanTransition(src State, dst State) bool {
	for _, item := range AllowedTransitions[src] {
		if item == dst {
			return true
		}
	}
	return false
}

// AssertTransition 复刻 `assert_transition`：不合法 → `TransitionError`。
func AssertTransition(src State, dst State) error {
	if !CanTransition(src, dst) {
		return TransitionError{Src: src, Dst: dst}
	}
	return nil
}

// StateRow 是"某个源状态 × 每一个目标状态"的去向（金标 `state_row` 用）。
//
// 返回**声明序**的 11 格布尔表 —— 于是"每个状态 × 每个事件的去向"是逐格冻住的
// （金标侧 `jsonable` 会把 set 排序，这里也按声明序给，两侧一致）。
func StateRow(src State) *pyjson.Object {
	out := pyjson.NewObjectFrom()
	for _, dst := range statesInOrder {
		out.Set(string(dst), CanTransition(src, dst))
	}
	return out
}

// SortedTargets 返回某个源状态的放行目标（**排序后的字符串**）——
// 参考实现里那个值是个 `frozenset`，`jsonable` 会按 `str()` 排序。
func SortedTargets(src State) []any {
	items := make([]string, 0, len(AllowedTransitions[src]))
	for _, dst := range AllowedTransitions[src] {
		items = append(items, string(dst))
	}
	sort.Strings(items)
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// StateFlow 是状态机封装（`_StateFlow`）：非法转移**只告警不崩溃**。
type StateFlow struct {
	State State
	Store Store
	Emit  EmitFunc
}

// NewStateFlow 建一个从 `initial` 起步的流程封装。
func NewStateFlow(initial State, store Store, emit EmitFunc) *StateFlow {
	return &StateFlow{State: initial, Store: store, Emit: emit}
}

// Go 复刻 `_StateFlow.go`：同态直接返回；合法则落库 + 发 `state_changed`；
// 非法则发 `state_warning`（**状态原地不动**）。
//
// # v0.56.109 订正：`from` 现在是**真的来源态**
//
// 参考实现里这一句是在赋值**之后**读 `self.state`，于是 `from` 恒等于 `state`
// （永远等于目标态）—— 迁移时按"bug 兼容"照抄了。架构审查把它列为缺陷：`state_changed`
// 是**唯一**记录"从哪来到哪去"的事件，`from` 退化成副本之后，这条事件就只剩一个状态名，
// 时间线上看不出任何跳转关系。
//
// 现在改为赋值**之前**取来源态。这是一处**有意的契约变更**（不是修 bug 顺手改形状）：
// `agent` 域本来就登记在 `_scratch/verify_remote.sh` 的 `REGEN_DRIFT_REGISTERED` 里
// （参考实现 D52 冻结，regen 会把它改回去），变更记录见
// `docs/dev/golden-snapshots.md` §10。
func (f *StateFlow) Go(target State, sessionID string, iteration *int) {
	if target == f.State {
		return
	}
	if err := AssertTransition(f.State, target); err != nil {
		f.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message", err.Error())))
		return
	}
	// 来源态必须在赋值**之前**取（v0.56.109 订正，见上）。
	from := f.State
	f.State = target
	if f.Store != nil {
		f.Store.SetState(sessionID, string(target), iteration)
	}
	f.Emit("state_changed", pyjson.NewObjectFrom(
		pyjson.F("state", string(target)),
		pyjson.F("from", string(from)),
	))
}

// stateList 把状态切片折成 `[]any`（金标里 set/list 的通用形状）。
func stateList(items []State) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, string(item))
	}
	return out
}

// joinStates 是给人看的紧凑形式（诊断/文档）。
func joinStates(items []State) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, string(item))
	}
	return strings.Join(parts, "、")
}
