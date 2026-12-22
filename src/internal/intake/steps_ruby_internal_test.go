package intake_test

import (
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
)

// A7（docs/dev/deploy-coverage-plan.md §4.3）的判据：Ruby 本地面。
//
// 改动前 `DeriveLocalSteps` 对 kind=ruby **没有分支** ⇒ 步骤是空表，ruby 项目的构建启动
// 只能靠模型或人工（deploy-coverage-audit.md §6-A7）。这一组盯四件事，每条都**可反证**：
//
//	① rails 项目：`bundle install` → `bundle exec rails server -b 0.0.0.0 -p <port>`；
//	② rack 项目：`bundle install` → `bundle exec rackup -p <port>`；
//	③ 端口取不到**不猜**：不加 `-p`，且返回 nil 端口（验证侧据此走「无端口 ⇒ 进程验证」）；
//	④ 端口来源只有两处**有据可查**的约定：`config/puma.rb` 与 `.env` 的 `PORT`；
//	   两处都没有时**不许**回落 Rails 默认 3000（那是猜）。

// rubyFS 是 `intake.DetectFS` 的最小替身：只实现本组用到的那几个问法，
// 其余一律返回零值 —— 被调到就说明代码问了不该问的（本组没有断言 calls，够用）。
type rubyFS struct {
	files map[string]string // 路径 → 内容（内容为空也代表"文件存在"）

	dirs map[string]bool
}

func newRubyFS(files map[string]string, dirs []string) rubyFS {
	tree := rubyFS{files: files, dirs: map[string]bool{}}
	for _, dir := range dirs {
		tree.dirs[dir] = true
	}
	return tree
}

// norm 把路径归一成**正斜杠**再比对：`internal/intake` 这一层的路径是宿主语义
// （Windows 上是反斜杠），而用例里写的都是 `/proj/...` —— 不归一的话同一份用例会在两个
// 平台上走两条不同的分支（这正是 Windows 那批"路径分隔符金标失败"的同一个坑）。
func norm(p string) string { return filepath.ToSlash(p) }

func (f rubyFS) Exists(p string) bool {
	_, ok := f.files[norm(p)]
	return ok || f.dirs[norm(p)]
}
func (f rubyFS) IsFile(p string) bool          { _, ok := f.files[norm(p)]; return ok }
func (f rubyFS) IsDir(p string) bool           { return f.dirs[norm(p)] }
func (f rubyFS) ListDir(string) []string       { return nil }
func (f rubyFS) Glob(string, string) []string  { return nil }
func (f rubyFS) RGlob(string, string) []string { return nil }
func (f rubyFS) ReadText(p string) (string, error) {
	text, ok := f.files[norm(p)]
	if !ok {
		return "", errRubyMissing
	}
	return text, nil
}
func (f rubyFS) OpenText(p string) (string, error) { return f.ReadText(p) }
func (f rubyFS) Resolve(p string) string           { return p }

// errRubyMissing 是"这个文件不在"（与 `Path.read_text` 抛 OSError 同形）。
var errRubyMissing = errRubyMissingType{}

type errRubyMissingType struct{}

func (errRubyMissingType) Error() string { return "No such file or directory" }

// railsProject 一个最小 Rails 项目的树：Gemfile + config/application.rb。
func railsProject(extra map[string]string) rubyFS {
	files := map[string]string{
		"/proj/Gemfile":               "source 'https://rubygems.org'\n",
		"/proj/config/application.rb": "require 'rails/all'\n",
	}
	for key, value := range extra {
		files[key] = value
	}
	return newRubyFS(files, []string{"/proj", "/proj/config"})
}

// rackProject 一个最小 rack 项目的树：Gemfile + config.ru（**没有** config/application.rb）。
func rackProject(extra map[string]string) rubyFS {
	files := map[string]string{
		"/proj/Gemfile":   "source 'https://rubygems.org'\n",
		"/proj/config.ru": "run Rack::URLMap.new\n",
	}
	for key, value := range extra {
		files[key] = value
	}
	return newRubyFS(files, []string{"/proj"})
}

func stepsOf(t *testing.T, tree intake.DetectFS, root string) ([]string, *int) {
	t.Helper()
	deps := intake.Deps{DetectFS: tree}
	return deps.DeriveLocalSteps("ruby", root)
}

// ① Rails 项目 + config/puma.rb 里的字面量端口。
func TestRubyRailsStepsUsePumaPort(t *testing.T) {
	tree := railsProject(map[string]string{
		"/proj/config/puma.rb": "threads 1, 3\nport 4567\n",
	})
	steps, port := stepsOf(t, tree, "/proj")
	want := []string{"bundle install", "bundle exec rails server -b 0.0.0.0 -p 4567"}
	if strings.Join(steps, " | ") != strings.Join(want, " | ") {
		t.Fatalf("Rails 步骤不对\n  want %v\n  got  %v", want, steps)
	}
	if port == nil || *port != 4567 {
		t.Fatalf("端口应当来自 config/puma.rb 的 4567，实际 %v", port)
	}
}

// ① 的变体：puma.rb 用 `port ENV.fetch("PORT") { 3001 }`，默认值同样是项目写的约定。
func TestRubyRailsStepsUsePumaEnvFetchDefault(t *testing.T) {
	tree := railsProject(map[string]string{
		"/proj/config/puma.rb": "port ENV.fetch(\"PORT\") { 3001 }\n",
	})
	steps, port := stepsOf(t, tree, "/proj")
	if !strings.Contains(steps[1], "-p 3001") {
		t.Fatalf("ENV.fetch 的默认端口 3001 应当被认出来，实际步骤 %q", steps[1])
	}
	if port == nil || *port != 3001 {
		t.Fatalf("端口应当是 3001，实际 %v", port)
	}
}

// ④ 端口来源之 .env：项目没写 puma.rb 时看 .env 的 PORT。
func TestRubyPortFallsBackToDotEnv(t *testing.T) {
	tree := rackProject(map[string]string{
		"/proj/.env": "RAILS_ENV=production\nPORT=8081\n",
	})
	steps, port := stepsOf(t, tree, "/proj")
	if port == nil || *port != 8081 {
		t.Fatalf("端口应当来自 .env 的 8081，实际 %v", port)
	}
	if !strings.Contains(steps[1], "-p 8081") {
		t.Fatalf("rackup 步骤应当带上 .env 里的端口，实际 %q", steps[1])
	}
}

// ② rack 项目：没有 config/application.rb ⇒ 走 rackup（**不是** rails server）。
func TestRubyRackProjectUsesRackup(t *testing.T) {
	tree := rackProject(map[string]string{
		"/proj/config/puma.rb": "port 9292\n",
	})
	steps, port := stepsOf(t, tree, "/proj")
	if len(steps) != 2 || steps[0] != "bundle install" {
		t.Fatalf("应当先 bundle install，实际 %v", steps)
	}
	if !strings.HasPrefix(steps[1], "bundle exec rackup") {
		t.Fatalf("rack 项目应当用 rackup，实际 %q", steps[1])
	}
	if strings.Contains(steps[1], "rails") {
		t.Fatalf("rack 项目的步骤里不该出现 rails，实际 %q", steps[1])
	}
	if port == nil || *port != 9292 {
		t.Fatalf("端口应当是 9292，实际 %v", port)
	}
}

// ③ 本卡最要紧的一条：**端口取不到就不猜**。
//
// 反证方式：把 `RubyPort` 改成"没有约定就回 Rails 默认 3000"，这条立刻红
// （既会多出一个 -p 3000，也会让返回值非 nil）。
func TestRubyWithoutPortConventionDoesNotGuess(t *testing.T) {
	tree := railsProject(nil) // 没有 puma.rb、没有 .env
	steps, port := stepsOf(t, tree, "/proj")
	if port != nil {
		t.Fatalf("没有端口约定时**不许猜**，实际返回了 %d（Rails/rackup 的框架默认值不是项目约定）", *port)
	}
	if len(steps) != 2 {
		t.Fatalf("步骤条数不对：%v", steps)
	}
	if strings.Contains(steps[1], "-p") {
		t.Fatalf("没有端口约定时**不许**拼 -p，实际 %q", steps[1])
	}
	if steps[1] != "bundle exec rails server -b 0.0.0.0" {
		t.Fatalf("无端口时的 rails 步骤应当只到 -b 0.0.0.0，实际 %q", steps[1])
	}
}

// ③ 的另一半：rails 与 rack 两档在"无端口"时**都不许**拼 -p。
func TestRubyRackWithoutPortAlsoDoesNotGuess(t *testing.T) {
	steps, port := stepsOf(t, rackProject(nil), "/proj")
	if port != nil {
		t.Fatalf("没有端口约定时不猜，实际 %d", *port)
	}
	if steps[1] != "bundle exec rackup" {
		t.Fatalf("无端口时的 rackup 步骤应当就是 `bundle exec rackup`，实际 %q", steps[1])
	}
}

// ④ 端口来源的**边界**：.env 里没有 PORT（只有别的变量）同样算"取不到"。
func TestRubyDotEnvWithoutPortIsStillNil(t *testing.T) {
	tree := rackProject(map[string]string{
		"/proj/.env": "RAILS_ENV=production\nSECRET_KEY_BASE=x\n",
	})
	_, port := stepsOf(t, tree, "/proj")
	if port != nil {
		t.Fatalf(".env 里没有 PORT 时不该有端口，实际 %d", *port)
	}
}

// 反证守卫的**另一半**：kind 不是 ruby 时这条分支不许被误触发。
//
// 挖空方式：把 `case "ruby"` 写成 `case "ruby", "go"`（或把 ruby 分支提到 switch 前面
// 无条件执行）→ 这条立刻红。
func TestRubyBranchOnlyAppliesToRubyKind(t *testing.T) {
	deps := intake.Deps{DetectFS: railsProject(map[string]string{
		"/proj/config/puma.rb": "port 3000\n",
	})}
	for _, kind := range []string{"go", "node", "maven", "python", "make", "weird"} {
		steps, _ := deps.DeriveLocalSteps(kind, "/proj")
		for _, step := range steps {
			if strings.Contains(step, "bundle ") || strings.Contains(step, "rackup") {
				t.Fatalf("kind=%s 的步骤里不该出现 Ruby 命令：%q", kind, step)
			}
		}
	}
}

// 端口推断本身也单独测一次（`RubyPort` 是导出方法，界面/验证侧会直接用）。
func TestRubyPortReadsOnlyDocumentedConventions(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  *int
	}{
		{"puma literal", map[string]string{"/proj/config/puma.rb": "port 3000\n"}, intPtr(3000)},
		{"puma quoted", map[string]string{"/proj/config/puma.rb": "port \"5000\"\n"}, intPtr(5000)},
		{"dotenv", map[string]string{"/proj/.env": "PORT=6000\n"}, intPtr(6000)},
		{"nothing", map[string]string{"/proj/Gemfile": "x\n"}, nil},
		{"puma without port", map[string]string{"/proj/config/puma.rb": "threads 1, 3\n"}, nil},
	}
	for _, item := range cases {
		item := item
		t.Run(item.name, func(t *testing.T) {
			deps := intake.Deps{DetectFS: newRubyFS(item.files, []string{"/proj", "/proj/config"})}
			port := deps.RubyPort("/proj")
			switch {
			case item.want == nil && port != nil:
				t.Fatalf("应当取不到端口，实际 %d", *port)
			case item.want != nil && port == nil:
				t.Fatalf("应当取到 %d，实际 nil", *item.want)
			case item.want != nil && *port != *item.want:
				t.Fatalf("端口应当是 %d，实际 %d", *item.want, *port)
			}
		})
	}
}

// 编译期确认 `rubyFS` 真的实现了那 9 个问法（少一个会在本文件里就编译失败，
// 不会拖到生产装配才发现）。
var _ intake.DetectFS = rubyFS{}
