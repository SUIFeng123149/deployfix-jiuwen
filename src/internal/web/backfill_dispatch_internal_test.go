package web

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// procRow 造一条 `procs.json` 形状的行（只填归属判据用得上的三格）。
func procRow(pid int, root, cwd string, argv []string, port int) *registry.Item {
	row := registry.NewItem(registry.Procs)
	row.Set("pid", pid)
	row.Set("root", root)
	row.Set("cwd", cwd)
	row.Set("argv", pyjson.AsList(argv))
	row.Set("port", port)
	return row
}

// componentRow 造一条组件清单项（`attachments.json` 的形状）。
func componentRow(root string) *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("role", "前端"), pyjson.F("root", root))
}

// dispatchOnly 只关心分派结果时用（`owners` 那条线由
// `TestDispatchOwnersMarkComponentProcesses` 单独钉）。
func dispatchOnly(components []*pyjson.Object, ordered []*registry.Item,
	mainRoot string) []componentDispatch {
	out, _ := componentDispatches(components, ordered, mainRoot)
	return out
}

func argvText(cmds [][]string) []string {
	out := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		text := ""
		for index, part := range cmd {
			if index > 0 {
				text += " "
			}
			text += part
		}
		out = append(out, text)
	}
	return out
}

func TestDispatchPicksComponentByCwd(t *testing.T) {
	main := t.TempDir()
	front := filepath.Join(main, "front")
	ordered := []*registry.Item{
		procRow(101, main, front, []string{"npm", "run", "dev"}, 5173),
		procRow(102, main, main, []string{"java", "-jar", "app.jar"}, 8080),
	}
	got := dispatchOnly([]*pyjson.Object{componentRow(front)}, ordered, main)
	if len(got) != 1 {
		t.Fatalf("应当只分派出 1 个组件，实际 %d 个：%+v", len(got), got)
	}
	if got[0].root != front {
		t.Errorf("组件的根应当是 %q，实际 %q", front, got[0].root)
	}
	if text := argvText(got[0].cmds); len(text) != 1 || text[0] != "npm run dev" {
		t.Errorf("组件只该拿到跑在它目录下的那条命令，实际 %v", text)
	}
	if got[0].cwd != front {
		t.Errorf("组件的 start_cwd 应当是 %q，实际 %q", front, got[0].cwd)
	}
	if got[0].port != 5173 || got[0].url != "http://localhost:5173" {
		t.Errorf("组件该带上自己的端口与访问地址，实际 port=%d url=%q",
			got[0].port, got[0].url)
	}
}

func TestDispatchSkipsComponentWithoutItsOwnProcess(t *testing.T) {
	main := t.TempDir()
	front := filepath.Join(main, "front")
	other := filepath.Join(main, "other")
	ordered := []*registry.Item{procRow(101, main, front, []string{"npm", "run", "dev"}, 5173)}
	got := dispatchOnly(
		[]*pyjson.Object{componentRow(front), componentRow(other)}, ordered, main)
	if len(got) != 1 {
		t.Fatalf("只有起过进程的那个组件该被分派，实际 %d 个：%+v", len(got), got)
	}
	if got[0].root != front {
		t.Errorf("被分派的应当是 %q，实际 %q", front, got[0].root)
	}
}

func TestDispatchUsesDeepestRootForNestedComponents(t *testing.T) {
	main := t.TempDir()
	outer := filepath.Join(main, "outer")
	inner := filepath.Join(outer, "inner")
	ordered := []*registry.Item{
		procRow(201, main, inner, []string{"npm", "run", "dev"}, 3000),
		procRow(202, main, outer, []string{"npm", "run", "build"}, 0),
	}
	got := dispatchOnly(
		[]*pyjson.Object{componentRow(outer), componentRow(inner)}, ordered, main)
	if len(got) != 2 {
		t.Fatalf("两个组件各有一条命令，实际分派出 %d 个：%+v", len(got), got)
	}
	// 输出顺序 = 组件清单顺序（接入顺序），不是 map 顺序。
	if got[0].root != outer || got[1].root != inner {
		t.Fatalf("分派顺序应当跟着组件清单走，实际 %q / %q", got[0].root, got[1].root)
	}
	if text := argvText(got[1].cmds); len(text) != 1 || text[0] != "npm run dev" {
		t.Errorf("内层组件该拿到跑在 inner 里的那条命令，实际 %v", text)
	}
	if text := argvText(got[0].cmds); len(text) != 1 || text[0] != "npm run build" {
		t.Errorf("外层组件该只拿到跑在 outer 里的那条命令，实际 %v", text)
	}
}

func TestDispatchSkipsMainRootAndKeepsCommandOrder(t *testing.T) {
	main := t.TempDir()
	front := filepath.Join(main, "front")
	ordered := []*registry.Item{
		procRow(301, main, front, []string{"npm", "install"}, 0),
		procRow(302, main, front, []string{"npm", "run", "dev"}, 5173),
		procRow(303, main, main, []string{"java", "-jar", "app.jar"}, 8080),
	}
	got := dispatchOnly(
		[]*pyjson.Object{componentRow(main), componentRow(front)}, ordered, main)
	if len(got) != 1 {
		t.Fatalf("主根不该被当成组件，实际分派出 %d 个：%+v", len(got), got)
	}
	text := argvText(got[0].cmds)
	if len(text) != 2 || text[0] != "npm install" || text[1] != "npm run dev" {
		t.Errorf("同一组件内的命令要按真实启动顺序，实际 %v", text)
	}
	if got[0].port != 5173 {
		t.Errorf("端口应当取该组件第一条带端口的命令，实际 %d", got[0].port)
	}
}

func TestDispatchIsEmptyWithoutComponents(t *testing.T) {
	main := t.TempDir()
	ordered := []*registry.Item{procRow(401, main, main, []string{"npm", "run", "dev"}, 5173)}
	if got := dispatchOnly(nil, ordered, main); len(got) != 0 {
		t.Errorf("没有组件清单时不该分派出任何东西，实际 %+v", got)
	}
	if got := dispatchOnly([]*pyjson.Object{}, ordered, main); len(got) != 0 {
		t.Errorf("空清单时不该分派出任何东西，实际 %+v", got)
	}
}

func TestDispatchOwnersMarkComponentProcesses(t *testing.T) {
	main := t.TempDir()
	front := filepath.Join(main, "front")
	ordered := []*registry.Item{
		procRow(601, main, front, []string{"npm", "run", "dev"}, 5173),
		procRow(602, main, main, []string{"java", "-jar", "app.jar"}, 8080),
	}
	got, owners := componentDispatches([]*pyjson.Object{componentRow(front)}, ordered, main)
	if len(owners) != len(ordered) {
		t.Fatalf("owners 必须与 ordered 逐下标对齐，实际 %d / %d", len(owners), len(ordered))
	}
	if owners[0] != 0 {
		t.Errorf("跑在组件目录下的进程该归给组件（owners[0]=0），实际 %d", owners[0])
	}
	if owners[1] != -1 {
		t.Errorf("跑在主根下的进程该留在主根那一行（owners[1]=-1），实际 %d", owners[1])
	}
	if len(got) != 1 {
		t.Fatalf("应当只分派出 1 个组件，实际 %d 个", len(got))
	}
}

func TestDispatchOwnersAreNilWithoutComponents(t *testing.T) {
	main := t.TempDir()
	ordered := []*registry.Item{procRow(701, main, main, []string{"npm", "run", "dev"}, 5173)}
	got, owners := componentDispatches(nil, ordered, main)
	if got != nil || owners != nil {
		t.Errorf("没有组件时两个返回值都该是 nil，实际 %+v / %v", got, owners)
	}
	// 清单里只有主根自己（`attach` 不会这么写，但契约要挡住）：同样回到 nil。
	got, owners = componentDispatches([]*pyjson.Object{componentRow(main)}, ordered, main)
	if got != nil || owners != nil {
		t.Errorf("清单里只有主根时两个返回值都该是 nil，实际 %+v / %v", got, owners)
	}
	// 清单里有组件、但一条进程都没归它：也回到 nil（不许拿空 start_cmds 去写那一行）。
	other := filepath.Join(main, "other")
	got, owners = componentDispatches([]*pyjson.Object{componentRow(other)}, ordered, main)
	if got != nil || owners != nil {
		t.Errorf("组件一条进程都没分到时两个返回值都该是 nil，实际 %+v / %v", got, owners)
	}
}

func TestDispatchIgnoresComponentWithoutRoot(t *testing.T) {
	main := t.TempDir()
	front := filepath.Join(main, "front")
	ordered := []*registry.Item{procRow(501, main, front, []string{"npm", "run", "dev"}, 5173)}
	blank := pyjson.NewObjectFrom(pyjson.F("role", "前端"))
	got := dispatchOnly([]*pyjson.Object{blank}, ordered, main)
	if len(got) != 0 {
		t.Errorf("缺 root 的清单项该被跳过，实际 %+v", got)
	}
}
