package intake_test

import (
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
)

type rubyFS struct {
	files map[string]string

	dirs map[string]bool
}

func newRubyFS(files map[string]string, dirs []string) rubyFS {
	tree := rubyFS{files: files, dirs: map[string]bool{}}
	for _, dir := range dirs {
		tree.dirs[dir] = true
	}
	return tree
}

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

func TestRubyRackWithoutPortAlsoDoesNotGuess(t *testing.T) {
	steps, port := stepsOf(t, rackProject(nil), "/proj")
	if port != nil {
		t.Fatalf("没有端口约定时不猜，实际 %d", *port)
	}
	if steps[1] != "bundle exec rackup" {
		t.Fatalf("无端口时的 rackup 步骤应当就是 `bundle exec rackup`，实际 %q", steps[1])
	}
}

func TestRubyDotEnvWithoutPortIsStillNil(t *testing.T) {
	tree := rackProject(map[string]string{
		"/proj/.env": "RAILS_ENV=production\nSECRET_KEY_BASE=x\n",
	})
	_, port := stepsOf(t, tree, "/proj")
	if port != nil {
		t.Fatalf(".env 里没有 PORT 时不该有端口，实际 %d", *port)
	}
}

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
