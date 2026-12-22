package web

// `/api/ask` 的**包内**守卫（`package web`）：需要摸非导出面，所以与 `web_test` 那几份分开。
//
// 只有一件事：`askGenerateDirNotEmpty` 那个"按已冻结文案分类"的判据必须**被真实现喂过**
// —— 不是"看起来像"，而是**真的触发一次** `internal/intake` 的 `FileExistsError`。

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

// TestAskGenerateNotEmptyClassifierMatchesIntake 用**真 `intake`** 触发那条错误，
// 再断言 `askGenerateDirNotEmpty` 认得它。
//
// 为什么必须这么钉：`internal/intake` 的那个错误类型**没有导出**（也没有导出的判定函数），
// 而本轮的边界不含 `internal/intake/**` ⇒ `/api/ask` 只能按**文案后缀**分类。文案是
// `templates` 域金标逐字冻住的契约，但"分类器还认不认得它"要有自己的判据
// —— 文案一改，这条守卫当场红（而不是等用户看到 500）。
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
	// 阴性对照：**别的**错误不许被当成它（否则 `/api/ask` 会把任何落盘失败都回成 409）。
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
