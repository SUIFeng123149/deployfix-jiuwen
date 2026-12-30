package checker

import (
	"deployfix/src/internal/pyjson"
)

// `deployfix check` 的**命令体**（参考实现 `cli/main.py::check`，第 1264–1291 行）。
//
// 参考实现那一层做四件事：① `prepare_project(location)` 拿画像；
// ② `--init` 生成清单（`--ci` 再生成 CI 模板）后**直接返回**；
// ③ 否则 `run_check(profile.root)` 逐行打印；④ 结论行 + 失败回退出码 1。
//
// **颜色不进契约**：参考实现用 `rich` 的 `[green]` / `[red]` / `[dim]` 标记，
// 这里产出的是**去掉标记之后的纯文本**（真机验收与单测断言的也是它）——
// 与 `internal/setupwizard` / `internal/selfcheck` 的命令体同一口径。

// CommandOptions 是 `deployfix check` 的命令行入参。
type CommandOptions struct {
	// Location 项目目录（`typer.Argument(..., help="项目目录")`）。
	Location string
	// Init 生成 `deployfix-check.yml` 检查清单。
	Init bool
	// CI （配合 `--init`）同时生成 GitHub Actions 回归模板。
	CI bool
	// Port 用户声明的对外端口（`up --port`；0 = 没声明）。
	//
	// 只对 `--init` 有意义：项目自己推不出端口（纯静态站 / 端口写在启动脚本外的服务）
	// 时，它就是唯一一条能写进清单的观测目标。0 表示"这次没有额外声明"，
	// 清单照画像推导 —— 与不给 `--port` 逐字节相同。
	Port int
}

// CommandResult 一次 `deployfix check` 的结论（**保序**进 `ToObject()`）。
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
	CheckOK bool
	// Lines `run_check` 的逐条结论（**顺序 = 探针顺序**，是契约）。
	Lines []string
	// ExitCode 进程退出码（参考实现：检查未通过 = 1；`--init` 档 = 0）。
	ExitCode int
}

// RunCommand 复刻 `cli/main.py::check` 的命令体。
//
// 与参考实现的一处**如实差异**：参考实现没有闸门概念，所以在"写盘被闸门挡住"时它会
// （在 Go 里不可能发生的那条路上）直接写；Go 侧把原语错误**原样交回调用方**
// （`ErrWriteGateClosed` 的文本已经点名 `DEPLOYFIX_CHECKER_ALLOW_WRITE`），
// 由调用方响亮报错并回退出码 1 —— **绝不**返回一个"看起来生成了"的路径。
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

// ToObject 折成**保序**对象（HTTP 响应体 / 客户端壳 / LLM 消息都会读它）。
//
// 键序是契约，单测 `TestCommandResultKeyOrder` 现算钉住。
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
