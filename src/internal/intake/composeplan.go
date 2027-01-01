package intake

import (
	"deployfix/src/internal/compose"
)

type ComposePlan = compose.Project

// ComposeProfileGroup 是一个 profile 与它声明归属的服务。
type ComposeProfileGroup = compose.ProfileGroup

var ComposeOverrideNames = compose.OverrideNames

type composeProjectFS struct{ detectFS DetectFS }

// IsFile = `Path(p).is_file()`。
func (f composeProjectFS) IsFile(path string) bool { return f.detectFS.IsFile(path) }

// ReadText = `Path(p).read_text(encoding="utf-8", errors="ignore")`。
func (f composeProjectFS) ReadText(path string) (string, error) { return f.detectFS.ReadText(path) }

func (d Deps) composePlanFS() compose.ProjectFS {
	if d.DetectFS == nil {
		return nil
	}
	return composeProjectFS{detectFS: d.DetectFS}
}

func (d Deps) ReadComposePlan(root string) ComposePlan {
	primary := d.FindCompose(root)
	if primary == nil {
		return ComposePlan{}
	}
	return d.ReadComposeFilePlan(*primary)
}

func (d Deps) ReadComposeFilePlan(primary string) ComposePlan {
	return compose.Discover(d.composePlanFS(), compose.YAMLLoader(d.YAML), primary)
}

func (d Deps) ComposeFiles(root string) []string {
	primary := d.FindCompose(root)
	if primary == nil {
		return []string{}
	}
	return d.ComposeFilesOf(*primary)
}

// ComposeFilesOf 返回"指定主文件所在的工程由哪几份文件组成"（主文件 + 同目录下确实存在的
// compose 覆盖文件）。
func (d Deps) ComposeFilesOf(primary string) []string {
	return compose.FilesOf(d.composePlanFS(), primary)
}
