package deployed

// 本文件是 `deployed.py::register`（写面）的等价迁移 —— P3 第十一块补的那一块。
//
// **为什么它单独一个文件**：`internal/deployed` 原来只有**读面**（`registry.Deployed.Load`
// → `/api/v1/deployed` 列表 / 详情 / 端口冲突都跑得起来），**写面只被生命周期动作自己用**
// （`actions.go:177` 的 `saveDeployed`）。`web/app.py::ask` 第 8 步（app.py:2480–2496）要的
// 是"按 root 登记/合并一条「我的项目」"，那条面一直没迁 —— 于是本轮之前 `/api/ask`
// **无法整条链接上**：接上就会静默少一条登记（Python 的 `except` 只在*失败*时给 warning，
// 跳过根本不报），那正是"部分可用"。
//
// # 纪律（照抄参考实现，一条都不许"顺手统一"）
//
//   - **去重键 = `(expanduser(root), target)`**（注意：合并路径**不写** `target`，
//     只拿它当键 —— 参考实现就是这样）；
//   - `form` 无条件覆盖，其余字段一律 `新值 or 旧值`（显式传空 = 保留旧值）；
//   - `env_patches` **按 key 合并、新值优先**（整体替换会把上一次记的丢掉）；
//   - `save()` 写**整张表**（没被碰过的行原样落回，顺序不变，新行 append 在最后）；
//   - `load()` 读不到 / 文件坏了 → **空表**（管理页要能打开），不是报错；
//   - `root` 是仓库/网址 → **响亮报错**（调用方按"登记失败不影响部署"包着）。
//
// # 闸门账（第 176 / 193 条）
//
// **本层不新增闸门**：参考实现的 `register` 里没有任何"这一步没做"的闸门
// （它只读 `deployed.json` + 写 `deployed.json`）—— 没有原语可挂就不许造一道
// （凭空造一道 = 一条假的"已防护"证据）。写盘次数由注入点 `Save` 记账。

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
)

// RegisterInjectionPointCount 是 `RegisterDeps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
const RegisterInjectionPointCount = 6

// ExpandUserFn 复刻 `Path(text).expanduser()`（`~` 展开；HOME 属于跑测试那台机器 → 必须注入）。
type ExpandUserFn func(string) string

// RegisterDeps 是 `register` 这一条的注入面（生产用 `RegisterSystem(home)`）。
type RegisterDeps struct {
	// Home 数据目录（`deployed.json` 所在）。
	Home string
	// ExpandUser `~` 展开（`Path(...).expanduser()`）。
	ExpandUser ExpandUserFn
	// NewRowID `"d" + uuid.uuid4().hex[:10]`（金标里给固定串 → id 可复现）。
	NewRowID func() string
	// Now `_now()`（`time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())`，即 ISO-Z）。
	Now func() string
	// Load `deployed.load()`（读不到/坏了 → 空表；**不抛**）。
	Load func() ([]*registry.Item, error)
	// Save `deployed.save(rows)`（写整张表）。
	Save func(rows []*registry.Item) error
}

// RegisterSystem 生产用注入面。
//
// **自己调 `.Require()`**（第八批阶段 A / F 轨补上）：此前这里不调，本包也没有任何测试对
// `RegisterSystem()` 的产物调 `Require()` ⇒ 少接一项（缺 `Load`/`Save` 等于"登记一个字节
// 都不落"）不会有任何东西响。现在缺一块就**在装配的那一刻**点名 panic。
// 守这一条的是 `internal/assemblyguard` 的结构面守卫 R1。
func RegisterSystem(home string) RegisterDeps {
	return RegisterDeps{
		Home:       home,
		ExpandUser: defaultExpandUser,
		NewRowID:   newRowID,
		Now:        nowStamp,
		Load: func() ([]*registry.Item, error) {
			return registry.Deployed.Load(home)
		},
		Save: func(rows []*registry.Item) error {
			return registry.Deployed.Save(home, rows, nowStamp())
		},
	}.Require()
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 / 80 条）。
func (d RegisterDeps) Require() RegisterDeps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.ExpandUser == nil, "ExpandUser")
	add(d.NewRowID == nil, "NewRowID")
	add(d.Now == nil, "Now")
	add(d.Load == nil, "Load")
	add(d.Save == nil, "Save")
	add(d.Home == "", "Home")
	if len(missing) > 0 {
		panic("deployed: RegisterDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 ExpandUser 会把 `~` 当字面量写进登记表、缺 Load/Save 等于登记一个字节都不落、" +
			"缺 Now 会让 deployed_at 变成零值时间、缺 Home 会写到进程当前目录）")
	}
	return d
}

// RegisterOptions 是 `deployed.register(...)` 的全部关键字参数（**字段名照抄**）。
//
// 指针字段用来区分"没给"与"给了空"：参考实现是 `str | None = None` 与 `list | None = None`
// 两档语义不同（`images or row.images` 对 `[]` 与 `None` 都是"保留旧值"，但
// `start_cmds` 的 `if start_cmds:` 对 `[]` 是假值 —— 两处都照抄成裸值即可，用不着指针，
// 唯一需要指针的是 `EnvPatches`：`[]` 与 `nil` 在 `if not patches` 下同档）。
type RegisterOptions struct {
	Root      string
	Name      string
	Form      string // 缺省 `"compose"`（**调用方填**：Go 的零值不是 Python 的默认值）
	Entry     string
	Port      int
	URL       string
	Images    []string
	Source    string
	Commit    string
	SessionID string
	Target    string
	// LastResult `ok` / `failed` / `partial`（v0.56.99 新增第三档：交付对账没到齐）。
	// **空 = 这一趟没有新结论** —— 合并既有行时不覆盖旧值（`ask.go` 的"刚确认、还没部署"
	// 走的就是这一档），新增行则按空串落库。
	LastResult  string
	LastMessage string
	StartCmd    []string
	StartCwd    string
	LogHint     string
	StartCmds   [][]string
	Ports       []int
	EnvPatches  []any
}

// Register 复刻 `deployed.register`：同一 `(root, target)` → **更新而不是新增**。
//
// 返回登记行（新增或更新后的那一行；`ask` 的调用方不用它的返回值，与参考实现一致）。
func Register(deps RegisterDeps, opts RegisterOptions) (*registry.Item, error) {
	deps = deps.Require()
	if LooksLikeURL(opts.Root) {
		return nil, errors.New("root 必须是本机目录，不能是仓库/网址：" + opts.Root +
			"（git 地址是**来源**，请放进 source=）")
	}
	rootText := hostpath.Str(deps.ExpandUser(opts.Root))
	rows, err := deps.Load()
	if err != nil {
		return nil, err
	}
	name := opts.Name
	if name == "" {
		name = hostpath.Name(rootText)
	}
	if name == "" {
		name = slug(rootText)
	}
	for _, row := range rows {
		if !hostpath.Equal(hostpath.Str(deps.ExpandUser(itemStr(row, "root"))),
			hostpath.Str(deps.ExpandUser(rootText))) ||
			itemStr(row, "target") != opts.Target {
			continue
		}
		// ── 合并路径（**字段口径逐条照抄**）────────────────────────────────
		if name != "" {
			row.Set("name", name)
		}
		row.Set("form", opts.Form)
		if opts.Entry != "" {
			row.Set("entry", opts.Entry)
		}
		if opts.Port != 0 {
			row.Set("port", opts.Port)
		}
		if opts.URL != "" {
			row.Set("url", opts.URL)
		}
		if len(opts.Images) > 0 {
			row.Set("images", stringsToAnyList(opts.Images))
		}
		if opts.Source != "" {
			row.Set("source", opts.Source)
		}
		if opts.Commit != "" {
			row.Set("commit", opts.Commit)
		}
		if opts.SessionID != "" {
			row.Set("session_id", opts.SessionID)
		}
		applyStarts(row, opts)
		applyPorts(row, opts.Port, opts.Ports)
		applyEnvPatches(row, opts.EnvPatches)
		if opts.LogHint != "" {
			row.Set("log_hint", opts.LogHint)
		}
		// v0.56.99（P0-③）：`last_result` **空则不覆盖**（与上面每一格同一个口径）。
		//
		// 改前是无条件 `row.Set("last_result", opts.LastResult)`：`ask.go` 那条
		// "刚确认、还没部署"（`last_result=""`）会把上一轮真跑出来的 `ok` / `failed`
		// 顺手抹掉 ⇒ 用户重走一次确认流程，反而**丢掉**了上次的结论。
		// 交付方（`web` 收尾回填 / `attach`）该报什么就报什么，空 = "这一趟没有新结论"。
		if opts.LastResult != "" {
			row.Set("last_result", opts.LastResult)
		}
		row.Set("last_message", opts.LastMessage)
		row.Set("deployed_at", deps.Now())
		if err := deps.Save(rows); err != nil {
			return nil, err
		}
		return row, nil
	}
	// ── 新增路径 ────────────────────────────────────────────────────────────
	row := registry.NewItem(registry.Deployed)
	row.Set("id", deps.NewRowID())
	row.Set("name", name)
	row.Set("form", opts.Form)
	row.Set("root", rootText)
	row.Set("entry", opts.Entry)
	row.Set("port", opts.Port)
	row.Set("url", opts.URL)
	row.Set("images", stringsToAnyList(opts.Images))
	row.Set("source", opts.Source)
	row.Set("commit", opts.Commit)
	row.Set("deployed_at", deps.Now())
	row.Set("last_result", opts.LastResult)
	row.Set("last_message", opts.LastMessage)
	row.Set("session_id", opts.SessionID)
	row.Set("target", opts.Target)
	row.Set("start_cmd", stringsToAnyList(opts.StartCmd))
	row.Set("start_cwd", opts.StartCwd)
	row.Set("log_hint", opts.LogHint)
	applyStarts(row, opts)
	applyPorts(row, opts.Port, opts.Ports)
	applyEnvPatches(row, opts.EnvPatches)
	rows = append(rows, row)
	if err := deps.Save(rows); err != nil {
		return nil, err
	}
	return row, nil
}

// ── 三个 `_apply_*`（**逐字照抄**）────────────────────────────────────────────

// applyStarts 复刻 `_apply_starts`：`start_cmds` 是全量，`start_cmd` 始终等于第一条。
//
// 短路顺序也是契约：`start_cmds` 为真值就**不再看** `start_cmd`（`elif`）。
func applyStarts(row *registry.Item, opts RegisterOptions) {
	if len(opts.StartCmds) > 0 {
		cmds := make([]any, 0, len(opts.StartCmds))
		for _, cmd := range opts.StartCmds {
			if len(cmd) == 0 {
				continue // `if cmd` —— 空命令丢掉
			}
			cmds = append(cmds, stringsToAnyList(cmd))
		}
		if len(cmds) > 0 {
			row.Set("start_cmds", cmds)
			first, _ := cmds[0].([]any)
			row.Set("start_cmd", first)
		}
	} else if len(opts.StartCmd) > 0 {
		first := stringsToAnyList(opts.StartCmd)
		row.Set("start_cmd", first)
		row.Set("start_cmds", []any{first})
	}
	if opts.StartCwd != "" {
		row.Set("start_cwd", opts.StartCwd)
	}
}

// applyEnvPatches 复刻 `_apply_env_patches`：**按 key 合并、新值优先**；空输入 = 不动。
//
// 渲染本体走**已迁移的** `internal/reuse.MergeEnvPatches`（单一事实来源，不重造一份）。
func applyEnvPatches(row *registry.Item, patches []any) {
	if len(patches) == 0 {
		return
	}
	existing, _ := row.Get("env_patches")
	existingList, _ := existing.([]any)
	merged := reuse.MergeEnvPatches(patches, existingList)
	if len(merged) == 0 {
		return
	}
	out := make([]any, 0, len(merged))
	for _, patch := range merged {
		out = append(out, patch)
	}
	row.Set("env_patches", out)
}

// applyPorts 复刻 `_apply_ports`：`port` 始终等于 `known[0]`；非法值 / 重复值丢掉。
//
// `int(raw or 0)` 那一档走 `registry.AsInt`（能解析字符串与浮点），与 Python 一致。
func applyPorts(row *registry.Item, port int, ports []int) {
	known := []int{}
	candidates := make([]any, 0, len(ports)+1)
	candidates = append(candidates, port)
	for _, item := range ports {
		candidates = append(candidates, item)
	}
	for _, raw := range candidates {
		value, ok := registry.AsInt(raw)
		if !ok {
			continue
		}
		if value > 0 && value < 65536 && !slices.Contains(known, value) {
			known = append(known, value)
		}
	}
	if len(known) == 0 {
		return
	}
	row.Set("ports", pyjson.AsList(known))
	row.Set("port", known[0])
}

// ── 小的生产助手 ─────────────────────────────────────────────────────────────

// slug 直接用本包既有的那一份（`lifecycle.go` 的 `slugRe` 实现，与 Python `_slug` 一字不差）
// —— **不在这里写第二份**。

// newRowID = `"d" + uuid.uuid4().hex[:10]`（小写 hex，**前 10 个字符**）。
func newRowID() string {
	buffer := make([]byte, 5)
	if _, err := rand.Read(buffer); err != nil {
		return "d" + strings.Repeat("0", 10)
	}
	return "d" + hex.EncodeToString(buffer)
}

// defaultExpandUser 复刻 `Path(text).expanduser()`（只有前导 `~` 那两档；其余原样）。
func defaultExpandUser(text string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return text
	}
	if text == "~" {
		return home
	}
	if strings.HasPrefix(text, "~/") || strings.HasPrefix(text, `~\`) {
		return home + text[1:]
	}
	return text
}

func itemStr(row *registry.Item, key string) string {
	value, _ := row.Get(key)
	text, _ := value.(string)
	return text
}

// stringsToAnyList 是 `stringsToAny` 的别名（本文件里语义更直白：`list(...)`）。
func stringsToAnyList(items []string) []any { return pyjson.AsList(items) }
