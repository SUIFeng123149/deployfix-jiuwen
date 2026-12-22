package demo_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/demo"
)

// fakeFS 是内存文件系统：这一层只负责「把样例放到数据目录里」，不需要真磁盘。
// 但要能回答两件事 —— 写没写、模式对不对；以及**已存在的文件不许被覆盖**。
type fakeFS struct {
	files map[string][]byte
	modes map[string]os.FileMode
	dirs  []string
}

func newFakeFS() *fakeFS {
	return &fakeFS{files: map[string][]byte{}, modes: map[string]os.FileMode{}}
}

func (f *fakeFS) deps(home string) demo.Deps {
	return demo.Deps{
		MkdirAll: func(path string, mode os.FileMode) error {
			f.dirs = append(f.dirs, path)
			return nil
		},
		WriteFile: func(path string, data []byte, mode os.FileMode) error {
			f.files[path] = data
			f.modes[path] = mode
			return nil
		},
		Exists: func(path string) bool {
			if _, ok := f.files[path]; ok {
				return true
			}
			for _, dir := range f.dirs {
				if path == dir {
					return true
				}
			}
			return false
		},
		Home: func() (string, error) { return home, nil },
	}
}

func TestMaterializeWritesTheSampleUnderTheDataDir(t *testing.T) {
	fake := newFakeFS()
	root, err := demo.Materialize(fake.deps("/home/tester"))
	if err != nil {
		t.Fatalf("落地样例失败：%v", err)
	}
	want := filepath.Join("/home/tester", "demo", demo.SampleName)
	if root != want {
		t.Fatalf("样例该落在 %q，实际 %q", want, root)
	}
	for _, name := range []string{"README.md", "start.sh", "app.py"} {
		body, ok := fake.files[filepath.Join(root, name)]
		if !ok {
			t.Fatalf("%s 没写出来：%v", name, fake.files)
		}
		if len(body) == 0 {
			t.Fatalf("%s 是空文件", name)
		}
	}
	if mode := fake.modes[filepath.Join(root, "start.sh")]; mode != 0o755 {
		t.Fatalf("start.sh 得可执行（0755），实际 %o —— 不可执行的话 `sh start.sh` 之外都得先 chmod", mode)
	}
	if mode := fake.modes[filepath.Join(root, "app.py")]; mode != 0o644 {
		t.Fatalf("app.py 该是 0644，实际 %o", mode)
	}
}

func TestResolveOnlyAnswersToTheKeyword(t *testing.T) {
	fake := newFakeFS()
	deps := fake.deps("/home/tester")
	for _, location := range []string{"", "/srv/app", "./demo2"} {
		got, err := demo.Resolve(deps, location)
		if err != nil || got != "" {
			t.Fatalf("%q 不是样例关键词，应该原样当路径处理，实际 %q / %v", location, got, err)
		}
	}
	if len(fake.files) != 0 {
		t.Fatalf("不是关键词也写了文件：%v", fake.files)
	}
}

func TestResolvePrefersARealDirectoryNamedDemo(t *testing.T) {
	fake := newFakeFS()
	// 当前目录里真有一个叫 demo 的东西 —— 那是用户自己的项目，不许被样例顶掉。
	fake.files["demo"] = []byte("这是用户自己的 demo")
	deps := fake.deps("/home/tester")
	got, err := demo.Resolve(deps, "demo")
	if err != nil || got != "" {
		t.Fatalf("当前目录里真有 demo/ 时不许抢，实际 %q / %v", got, err)
	}
	if len(fake.files) != 1 {
		t.Fatalf("不该往用户目录塞样例，实际写了 %d 个文件", len(fake.files))
	}
}

func TestMaterializeNeverOverwritesWork(t *testing.T) {
	fake := newFakeFS()
	deps := fake.deps("/home/tester")
	root := filepath.Join("/home/tester", "demo", demo.SampleName)
	fake.files[filepath.Join(root, "app.py")] = []byte("# 我修好了，别动\n")
	if _, err := demo.Materialize(deps); err != nil {
		t.Fatalf("第二次落地失败：%v", err)
	}
	if got := string(fake.files[filepath.Join(root, "app.py")]); got != "# 我修好了，别动\n" {
		t.Fatalf("用户改过的 app.py 被覆盖了：%q", got)
	}
	if _, ok := fake.files[filepath.Join(root, "start.sh")]; !ok {
		t.Fatalf("缺的文件该补上")
	}
}

// 样例必须**保持是坏的**：它存在的意义就是让首次 `up demo` 真的失败一次、
// 由排障链路把它修好。哪天有人「顺手修好」样例，演示就变成了空跑 —— 这条钉住它。
func TestSampleStaysBrokenOnPurpose(t *testing.T) {
	fake := newFakeFS()
	root, err := demo.Materialize(fake.deps("/home/tester"))
	if err != nil {
		t.Fatalf("落地样例失败：%v", err)
	}
	app := string(fake.files[filepath.Join(root, "app.py")])
	if !strings.Contains(app, "class Handler(SimpleHTTPRequestHandler)") {
		t.Fatalf("样例的缺陷不见了（Handler 不再继承 SimpleHTTPRequestHandler）：\n%s", app)
	}
	for _, line := range strings.Split(app, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "from http.server import") && strings.Contains(line, "SimpleHTTPRequestHandler") {
			t.Fatalf("样例已经被修好了（import 里带上了 SimpleHTTPRequestHandler）—— 演示会变成空跑")
		}
	}
	start := string(fake.files[filepath.Join(root, "start.sh")])
	if !strings.Contains(start, "python3 app.py --port 18099") {
		t.Fatalf("start.sh 该把端口写死成 %d：\n%s", demo.SamplePort, start)
	}
}
