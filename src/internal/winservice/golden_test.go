package winservice_test

import (
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/winservice"
)

func TestGoldenWinservice(t *testing.T) {
	const wantCases = 108

	cases, expected, err := golden.Load("winservice")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceWinserviceHome(cases)
	allowed, err := golden.LoadAllowed("winservice")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runWinserviceCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenWinservice(wantCanon, 1600), shortenWinservice(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenWinservice(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

func replaceWinserviceHome(cases *pyjson.Object) *pyjson.Object {
	return replaceWinserviceObject(cases, 0)
}

func replaceWinserviceText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceWinserviceObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceWinserviceText(field.Key),
			replaceWinserviceAny(field.Value, depth+1))
	}
	return out
}

func replaceWinserviceAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceWinserviceText(typed)
	case *pyjson.Object:
		return replaceWinserviceObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceWinserviceAny(item, depth+1))
		}
		return out
	}
	return value
}

type winserviceRunSpec struct {
	code   int
	output string
}

type winserviceFake struct {
	files    map[string]string
	dirs     map[string]bool
	environ  map[string]string
	cwd      string
	pathHome string
	which    map[string]string
	runs     map[string]winserviceRunSpec
	runRaise map[string]string

	serviceState map[string]*pyjson.Object
	tokenKnown   bool
	tokenValue   bool

	writeRaise  map[string]string
	unlinkRaise map[string]string
	mkdirRaise  map[string]string

	calls []*pyjson.Object
}

func (f *winserviceFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

// ── `Deps` 的十个注入点 ─────────────────────────────────────────────────────

func (f *winserviceFake) platform() string {
	value := f.environ["__sys_platform__"]
	if value == "" {
		return "linux"
	}
	return value
}

func (f *winserviceFake) whichLookup(name string) string {
	f.record(pyjson.F("which", name))
	return f.which[name]
}

func (f *winserviceFake) environLookup(name string) string { return f.environ[name] }

func (f *winserviceFake) getcwd() string { return f.cwd }

func (f *winserviceFake) homeDir() string { return f.pathHome }

func (f *winserviceFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	_, present := f.files[path]
	return present
}

func (f *winserviceFake) MkdirAll(path string) error {
	f.record(pyjson.F("mkdir", []any{path, true, true}))
	if message, present := f.mkdirRaise[path]; present {
		return &winserviceOSError{message: message}
	}
	f.dirs[path] = true
	return nil
}

func (f *winserviceFake) WriteText(path string, text string, newline string) error {
	f.record(pyjson.F("write_text", []any{path, text, newline}))
	if message, present := f.writeRaise[path]; present {
		return &winserviceOSError{message: message}
	}
	f.files[path] = text
	return nil
}

func (f *winserviceFake) Unlink(path string) error {
	f.record(pyjson.F("unlink", path))
	if message, present := f.unlinkRaise[path]; present {
		return &winserviceOSError{message: message}
	}
	delete(f.files, path)
	return nil
}

func (f *winserviceFake) procRun(argv []string, timeoutSeconds int) (int, string) {
	f.record(pyjson.F("run_text", []any{winserviceStrings(argv), timeoutSeconds}))
	key := strings.Join(argv, " ")
	if message, present := f.runRaise[key]; present {
		return 1, message
	}
	spec := f.runs[key]
	return spec.code, spec.output
}

func (f *winserviceFake) serviceStateLookup(name string) winservice.ScState {
	f.record(pyjson.F("service_state", name))
	spec := f.serviceState[name]
	if spec == nil {
		return winservice.ScState{}
	}
	state := winservice.ScState{}
	state.Exists = golden.Bool(spec, "exists")
	state.State = golden.Str(spec, "state")
	state.RawState = golden.Str(spec, "raw_state")
	return state
}

func (f *winserviceFake) tokenElevation() (bool, bool) {
	if !f.tokenKnown {
		return false, false
	}
	return f.tokenValue, true
}

func (f *winserviceFake) deps() winservice.Deps {
	return winservice.Deps{
		Platform:       f.platform,
		Which:          f.whichLookup,
		Environ:        f.environLookup,
		Getcwd:         f.getcwd,
		HomeDir:        f.homeDir,
		FS:             f,
		Run:            f.procRun,
		ServiceState:   f.serviceStateLookup,
		TokenElevation: f.tokenElevation,
		GateEnv:        func(string) string { return "1" },
	}
}

type winserviceOSError struct{ message string }

func (e *winserviceOSError) Error() string { return e.message }

func winserviceStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func (f *winserviceFake) runner() winservice.Runner {
	return func(argv []string) (int, string) {
		f.record(pyjson.F("run", winserviceStrings(argv)))
		key := strings.Join(argv, " ")
		if message, present := f.runRaise[key]; present {
			return 1, message
		}
		spec := f.runs[key]
		return spec.code, spec.output
	}
}

func (f *winserviceFake) writer() winservice.WriteFileFunc {
	return func(path string, content string) error {
		f.record(pyjson.F("write_file", []any{path, content}))
		return nil
	}
}

func cval(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	return golden.Value(obj, key)
}

func carr(obj *pyjson.Object, key string) []any {
	if obj == nil {
		return nil
	}
	return golden.Arr(obj, key)
}

func cstr(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	return golden.Str(obj, key)
}

func cbool(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	return golden.Bool(obj, key)
}

func chas(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	return golden.Has(obj, key)
}

func clist(obj *pyjson.Object, key string) []string {
	if obj == nil {
		return nil
	}
	return golden.StrList(obj, key)
}

func cint(obj *pyjson.Object, key string) int64 {
	if obj == nil {
		return 0
	}
	return golden.Int(obj, key)
}

func runWinserviceCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newWinserviceFake(t, c)
	deps := fake.deps()

	switch fn := cstr(c, "fn"); fn {
	case "constants":
		return pyjson.NewObjectFrom(
			pyjson.F("result", winservice.Constants()),
			pyjson.F("calls", []any{}))

	case "is_windows":
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", winservice.IsWindows(deps, cstr(c, "platform")))))

	case "is_elevated":
		value, known := winservice.IsElevated(deps)
		var result any
		if known {
			result = value
		}
		return fake.wrap(pyjson.NewObjectFrom(pyjson.F("result", result)))

	case "name_helpers":
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("task", winservice.TaskName(cstr(c, "name"))),
			pyjson.F("unit", winservice.UnitName(cstr(c, "name")))))

	case "paths":
		name := cstr(c, "name")
		home, xdg, appdata := cstr(c, "home"), cstr(c, "xdg_config"), cstr(c, "appdata")
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("startup_dir", winservice.StartupDir(deps, appdata)),
			pyjson.F("startup_entry", winservice.StartupEntryPath(deps, name, appdata)),
			pyjson.F("autostart_dir", winservice.AutostartDir(deps, home, xdg)),
			pyjson.F("autostart_entry", winservice.AutostartEntryPath(deps, name, home, xdg)),
			pyjson.F("user_unit", winservice.UserUnitPath(deps, name, home))))

	case "texts":
		name, command := cstr(c, "name"), cstr(c, "command")
		workdir, description := cstr(c, "workdir"), cstr(c, "description")
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("script", winservice.StartupEntryScript(name, command, workdir)),
			pyjson.F("desktop", winservice.DesktopEntry(name, command, workdir, description)),
			pyjson.F("unit", winservice.SystemdUserUnit(name, command, workdir, description))))

	case "join":
		argv := clist(c, "argv")
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", winservice.Join(argv))))

	case "nssm_available":
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", winservice.NSSMAvailable(deps))))

	case "choose_mechanism":
		mechanism, reason := winservice.ChooseMechanism(deps, cstr(c, "platform"),
			elevatedPtr(c), cstr(c, "prefer"))
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("mechanism", mechanism), pyjson.F("reason", reason)))

	case "split_first":
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", winserviceStrings(winservice.SplitFirst(cstr(c, "command"))))))

	case "plan_install":
		plan := winservice.PlanInstall(deps, cstr(c, "name"), cstr(c, "command"),
			winservice.PlanInstallOptions{
				Workdir:      cstr(c, "workdir"),
				PlatformName: cstr(c, "platform"),
				Elevated:     elevatedPtr(c),
				Prefer:       cstr(c, "prefer"),
				Description:  cstr(c, "description"),
			})
		return fake.wrap(planObject(plan))

	case "plan_uninstall":
		plan := winservice.PlanUninstall(deps, cstr(c, "name"),
			winservice.PlanUninstallOptions{
				PlatformName: cstr(c, "platform"),
				Mechanism:    cstr(c, "mechanism"),
			})
		return fake.wrap(planObject(plan))

	case "apply_plan":
		plan := planFromCase(c)
		var runner winservice.Runner
		if cstr(c, "runner") != "default" {
			runner = fake.runner()
		}
		var writer winservice.WriteFileFunc
		if cstr(c, "write_file") == "fake" {
			writer = fake.writer()
		}
		result := winservice.ApplyPlan(deps, plan, runner, writer, cbool(c, "dry_run"))
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", result.ToDict()),
			pyjson.F("display", result.Display())))

	case "status":
		var runner winservice.Runner
		if cstr(c, "runner") != "default" {
			runner = fake.runner()
		}
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", winservice.Status(deps, cstr(c, "name"),
				cstr(c, "platform"), runner))))

	case "describe":
		return fake.wrap(pyjson.NewObjectFrom(
			pyjson.F("result", winservice.Describe(deps, cstr(c, "platform")))))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func planObject(plan winservice.ServicePlan) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("plan", plan.ToDict()),
		pyjson.F("display", plan.Display()),
		pyjson.F("ok", plan.OK()),
		pyjson.F("requires_elevation", plan.RequiresElevation()))
}

func elevatedPtr(c *pyjson.Object) *bool {
	if !chas(c, "elevated") {
		return nil
	}
	value := cbool(c, "elevated")
	return &value
}

func planFromCase(c *pyjson.Object) winservice.ServicePlan {
	plan := winservice.ServicePlan{
		Name:      cstrPresent(c, "plan_name", "web"),
		Command:   cstrPresent(c, "plan_command", "cmd /c run.cmd"),
		Mechanism: cstrPresent(c, "mechanism", "startup-folder"),
		Reason:    cstrPresent(c, "reason", "（用例给定）"),
		Workdir:   cstr(c, "workdir"),
		Manual:    cstr(c, "manual"),
	}
	plan.Steps = argvTable(carr(c, "steps"))
	plan.ElevatedSteps = argvTable(carr(c, "elevated_steps"))
	plan.Removals = clist(c, "removals")
	if files := golden.Obj(cval(c, "files")); files != nil {
		plan.Files = pyjson.NewObject()
		for _, field := range files.Fields() {
			plan.Files.Set(field.Key, field.Value)
		}
	}
	return plan
}

func orDefaultString(value string, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func cstrPresent(obj *pyjson.Object, key string, fallback string) string {
	if !chas(obj, key) {
		return fallback
	}
	return cstr(obj, key)
}

func argvTable(rows []any) [][]string {
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		items := []string{}
		if list, ok := row.([]any); ok {
			for _, item := range list {
				items = append(items, str(item))
			}
		}
		out = append(out, items)
	}
	return out
}

func str(value any) string {
	text, _ := value.(string)
	return text
}

func (f *winserviceFake) wrap(result *pyjson.Object) *pyjson.Object {
	calls := make([]any, 0, len(f.calls))
	for _, call := range f.calls {
		calls = append(calls, call)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result), pyjson.F("calls", calls))
}

func newWinserviceFake(t *testing.T, c *pyjson.Object) *winserviceFake {
	t.Helper()
	fake := &winserviceFake{
		files:        map[string]string{},
		dirs:         map[string]bool{},
		environ:      map[string]string{},
		cwd:          orDefaultString(cstr(c, "cwd"), "/work"),
		pathHome:     orDefaultString(cstr(c, "path_home"), "/home/tester"),
		which:        map[string]string{},
		runs:         map[string]winserviceRunSpec{},
		runRaise:     map[string]string{},
		serviceState: map[string]*pyjson.Object{},
		writeRaise:   map[string]string{},
		unlinkRaise:  map[string]string{},
		mkdirRaise:   map[string]string{},
	}
	if fs := golden.Obj(cval(c, "fs")); fs != nil {
		if files := golden.Obj(cval(fs, "files")); files != nil {
			for _, field := range files.Fields() {
				fake.files[field.Key] = str(field.Value)
			}
		}
		for _, item := range carr(fs, "dirs") {
			fake.dirs[str(item)] = true
		}
	}
	if environ := golden.Obj(cval(c, "environ")); environ != nil {
		for _, field := range environ.Fields() {
			fake.environ[field.Key] = str(field.Value)
		}
	}
	fake.environ["__sys_platform__"] = orDefaultString(cstr(c, "sys_platform"), "linux")
	if which := golden.Obj(cval(c, "which")); which != nil {
		for _, field := range which.Fields() {
			fake.which[field.Key] = str(field.Value)
		}
	}
	if runs := golden.Obj(cval(c, "runs")); runs != nil {
		for _, field := range runs.Fields() {
			spec := golden.Obj(field.Value)
			fake.runs[field.Key] = winserviceRunSpec{
				code:   int(cint(spec, "rc")),
				output: cstr(spec, "out"),
			}
		}
	}
	if raises := golden.Obj(cval(c, "run_raise")); raises != nil {
		for _, field := range raises.Fields() {
			fake.runRaise[field.Key] = str(field.Value)
		}
	}
	if states := golden.Obj(cval(c, "service_state")); states != nil {
		for _, field := range states.Fields() {
			fake.serviceState[field.Key] = golden.Obj(field.Value)
		}
	}
	for source, target := range map[string]map[string]string{
		"write_raise": fake.writeRaise, "unlink_raise": fake.unlinkRaise,
		"mkdir_raise": fake.mkdirRaise,
	} {
		if raises := golden.Obj(cval(c, source)); raises != nil {
			for _, field := range raises.Fields() {
				target[field.Key] = str(field.Value)
			}
		}
	}
	if token := golden.Obj(cval(c, "token")); token != nil {
		openFails := golden.Bool(token, "open_fails")
		infoFails := golden.Bool(token, "info_fails")
		fake.tokenKnown = !openFails && !infoFails
		fake.tokenValue = golden.Bool(token, "elevated")
	}
	return fake
}
