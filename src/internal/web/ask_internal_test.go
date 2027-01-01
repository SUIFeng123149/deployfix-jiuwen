package web

import (
	"testing"

	"deployfix/src/internal/intake"
)

// askIntakeFS 只服务这一条测试：目录存在、有一个子项。
type askIntakeFS struct{ children []string }

func (f askIntakeFS) Exists(path string) bool               { return true }
func (f askIntakeFS) IsDir(path string) bool                { return true }
func (f askIntakeFS) ListDir(path string) ([]string, error) { return f.children, nil }
func (f askIntakeFS) MkdirAll(path string) error            { return nil }
func (f askIntakeFS) WriteText(path, content string) error  { return nil }
func (f askIntakeFS) ReadText(path string) (string, error)  { return "", nil }
func (f askIntakeFS) RemoveAll(path string) error           { return nil }

func TestAskGenerateNotEmptyClassifierMatchesIntake(t *testing.T) {
	tpl := intake.NewTemplate("probe", "探针", nil, nil, "", "")
	deps := intake.Deps{
		FS:         askIntakeFS{children: []string{"docker-compose.yml"}},
		ExpandUser: func(path string) string { return path },
	}
	_, err := deps.GenerateProject(tpl, intake.GenerateOptions{
		OutDir: "/srv/demo", HasOutDir: true})
	if err == nil {
		t.Fatal("目录非空且 force=false 时 `GenerateProject` 必须报错（判据废了）")
	}
	if !askGenerateDirNotEmpty(err) {
		t.Errorf("分类器没认出「目录已存在且非空」：%v（文案后缀变了？）", err)
	}
	if askGenerateDirNotEmpty(errorsNewAsk("磁盘满了：/srv/demo 写不进去")) {
		t.Error("别的错误被误判成「目录已存在且非空」——409 会把真因盖住")
	}
	if askGenerateDirNotEmpty(nil) {
		t.Error("nil 不许为真")
	}
}

type askTextError string

func (e askTextError) Error() string { return string(e) }

func errorsNewAsk(text string) error { return askTextError(text) }
