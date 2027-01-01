package deployed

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

type ExpandUserFn func(string) string

// RegisterDeps 是 `register` 这一条的注入面（生产用 `RegisterSystem(home)`）。
type RegisterDeps struct {
	// Home 数据目录（`deployed.json` 所在）。
	Home string
	// ExpandUser `~` 展开（`Path(...).expanduser()`）。
	ExpandUser ExpandUserFn
	NewRowID   func() string
	// Now `_now()`（`time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())`，即 ISO-Z）。
	Now  func() string
	Load func() ([]*registry.Item, error)
	// Save `deployed.save(rows)`（写整张表）。
	Save func(rows []*registry.Item) error
}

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

type RegisterOptions struct {
	Root        string
	Name        string
	Form        string
	Entry       string
	Port        int
	URL         string
	Images      []string
	Source      string
	Commit      string
	SessionID   string
	Target      string
	LastResult  string
	LastMessage string
	StartCmd    []string
	StartCwd    string
	LogHint     string
	StartCmds   [][]string
	Ports       []int
	EnvPatches  []any
}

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

func applyStarts(row *registry.Item, opts RegisterOptions) {
	if len(opts.StartCmds) > 0 {
		cmds := make([]any, 0, len(opts.StartCmds))
		for _, cmd := range opts.StartCmds {
			if len(cmd) == 0 {
				continue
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

func newRowID() string {
	buffer := make([]byte, 5)
	if _, err := rand.Read(buffer); err != nil {
		return "d" + strings.Repeat("0", 10)
	}
	return "d" + hex.EncodeToString(buffer)
}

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
