package checker

import (
	"deployfix/src/internal/pyjson"
)

// CommandOptions 是 `deployfix check` 的命令行入参。
type CommandOptions struct {
	// Location 项目目录（`typer.Argument(..., help="项目目录")`）。
	Location string
	// Init 生成 `deployfix-check.yml` 检查清单。
	Init bool
	// CI （配合 `--init`）同时生成 GitHub Actions 回归模板。
	CI   bool
	Port int
}

type CommandResult struct {
	// Mode `init`（生成清单）或 `run`（执行检查）。
	Mode string
	// Messages 按顺序要打印给用户的行（`console.print` 的纯文本形态）。
	Messages []string
	// InitPath 生成的清单路径（非 `--init` 时为空串）。
	InitPath string
	// CIPath 生成的 CI 模板路径（没生成时为空串）。
	CIPath string
	// CheckOK 检查是否全部通过（只在 `run` 档有意义）。
	CheckOK  bool
	Lines    []string
	ExitCode int
}

func RunCommand(d Deps, opts CommandOptions) (CommandResult, error) {
	d.Require()
	result := CommandResult{}
	profile, err := d.PrepareProject(opts.Location, nil)
	if err != nil {
		return result, err
	}
	if opts.Init {
		result.Mode = "init"
		path, err := InitCheckWithPort(d, profile, opts.Port)
		if err != nil {
			return result, err
		}
		result.InitPath = path
		result.Messages = append(result.Messages, MarkOK+" 已生成 "+path)
		if opts.CI {
			ciPath, err := WriteCIWorkflow(d, profile.Root)
			if err != nil {
				return result, err
			}
			result.CIPath = ciPath
			result.Messages = append(result.Messages,
				MarkOK+" 已生成 CI 模板 "+ciPath+"（按部署方式改写启动步骤）")
		} else {
			result.Messages = append(result.Messages,
				"生成 CI 模板：`deployfix check <项目> --init --ci`")
		}
		result.Messages = append(result.Messages,
			"在 CI 中：部署后运行 `deployfix check <项目>` 即可做健康回归。")
		return result, nil
	}
	result.Mode = "run"
	if opts.CI {
		result.Messages = append(result.Messages, "--ci 需与 --init 配合（先生成模板再在 CI 中执行 check）")
	}
	ok, lines, err := runCheck(d, profile.Root, profile.DeployMethod)
	if err != nil {
		return result, err
	}
	result.CheckOK = ok
	result.Lines = lines
	result.Messages = append(result.Messages, lines...)
	if ok {
		result.Messages = append(result.Messages, "\n"+MarkOK+" 检查通过")
	} else {
		result.Messages = append(result.Messages, "\n"+MarkBad+" 检查未通过")
		result.ExitCode = 1
	}
	return result, nil
}

func (r CommandResult) ToObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("mode", r.Mode),
		pyjson.F("exit_code", r.ExitCode),
		pyjson.F("check_ok", r.CheckOK),
		pyjson.F("init_path", r.InitPath),
		pyjson.F("ci_path", r.CIPath),
		pyjson.F("lines", pyjson.AsList(r.Lines)),
		pyjson.F("messages", pyjson.AsList(r.Messages)),
	)
}
