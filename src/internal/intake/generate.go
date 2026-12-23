package intake

import (
	"path/filepath"
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// GenerateOptions 一次工程生成的入参。
type GenerateOptions struct {
	// Params 用户填的模板参数（nil = 全用默认值）。
	Params *Params
	// OutDir 目标目录（`HasOutDir=false` 时用「默认工作区 / 模板 key」）。
	OutDir string
	// HasOutDir 区分"没给"与"给了空串"（参考实现是 `out_dir=None` 那个判据）。
	HasOutDir bool
	// Force 目录非空时覆盖。
	Force bool
	// Config 引擎配置（`[scaffold].workspace` / `[secrets].dir` 都从这里取）。
	Config map[string]any
}

// GenerateProject 复刻 `generate_project`：渲染模板并落盘；目录非空且未 force 时抛
// `FileExistsError`（文案逐字：`<root> 已存在且非空（--force 覆盖，或换个目录）`）。
//
// # 密值这条路（v0.49.0，用户明令）
//
// 密码类参数**不进工程** —— 渲染时只放 `${ENV}` 引用，真值写进敏感目录；留空的密值 =
// 沿用敏感目录里已存的那份（长期记忆）。存下来之后工程里多三个文件：
// `start.sh` / `start.ps1`（用 `--env-file` 指到敏感目录）与 `SECRETS.md`，README 追加一段说明。
//
// # 落盘的调用序列是契约
//
// 金标冻住了每一次 `mkdir` / `write`（**顺序、次数、路径**）：`root.mkdir` 一次、每个文件
// 之前 `path.parent.mkdir` 一次、meta 文件**不** mkdir（它在 root 下）。
func (d Deps) GenerateProject(tpl *Template, opts GenerateOptions) (*ScaffoldResult, error) {
	root := ""
	if opts.HasOutDir {
		root = filepath.Clean(d.ExpandUser(opts.OutDir))
	} else {
		root = filepath.Join(d.DefaultWorkspace(opts.Config), tpl.Key)
	}
	// **短路顺序也是契约**：Python 的 `root.exists() and any(iter(root.iterdir())) and not force`
	// 是**从左到右**求值的 —— `--force` 为真时 `iterdir()` **照样被调用**（金标
	// `generate_root_not_empty_force` 的 calls 里就有那一条）。别"顺手优化"成
	// `!force && exists`，那样 calls 会少一条。
	if d.FS.Exists(root) {
		children, err := d.FS.ListDir(root)
		if err == nil && len(children) > 0 && !opts.Force {
			return nil, &directoryNotEmptyError{root: root}
		}
	}

	public, secretValues := SplitParams(tpl, opts.Params)
	slug := secrets.SlugFor(root, tpl.Key)
	existing := d.Secrets.Load(slug)

	// 留空的密值 = 沿用敏感目录里已存的那份（长期记忆）；都没有则用默认值（多为空）
	toSave := NewParams()
	for _, variable := range secretValues.Keys() {
		value := secretValues.Get(variable)
		if value == "" {
			value = existing[variable]
		}
		toSave.Set(variable, value)
	}
	var secretsPath *string
	if anyNonEmpty(toSave) {
		saved, err := d.Secrets.Save(slug, toSave.AsStringMap())
		if err != nil {
			return nil, err
		}
		secretsPath = &saved
		// 渲染时用"存下来的那份"（用户留空也一致）
		for _, param := range tpl.Params {
			if param.Secret {
				public.Set(param.Key, "${"+orStr(param.Env, strings.ToUpper(param.Key))+"}")
			}
		}
	}

	rendered, err := tpl.Build(public)
	if err != nil {
		return nil, err
	}
	files := pyjson.NewObject()
	for _, field := range rendered.Files.Fields() {
		files.Set(field.Key, field.Value)
	}
	secretVars := []string{}
	for _, variable := range toSave.Keys() {
		if toSave.Get(variable) != "" {
			secretVars = append(secretVars, variable)
		}
	}
	sort.Strings(secretVars)

	startHint := ""
	saveHint := ""
	if secretsPath != nil {
		files.Set("start.sh", d.startScript("sh", *secretsPath))
		files.Set("start.ps1", d.startScript("ps1", *secretsPath))
		note := "**敏感数据**（密码/密钥）不在本工程里：已保存到 " + *secretsPath +
			"（请自行备份，丢失需重新填写）；详见 SECRETS.md。\n" +
			"启动：`sh start.sh`（Windows: `powershell -File start.ps1`），" +
			"等价于 `docker compose --env-file <上面的路径> up -d`。"
		files.Set("SECRETS.md", "# 敏感数据\n\n"+note+"\n")
		current, _ := files.Get("README.md")
		files.Set("README.md", pyOrStr(current, "")+"\n"+note+"\n")
		startHint = "sh start.sh  （或 docker compose --env-file " + *secretsPath + " up -d）"
		saveHint = "这份密码请自行妥善保存（例如放进密码管理器）；本机只留一份在 " +
			*secretsPath + "，丢了要重新填。"
	}

	if err := d.FS.MkdirAll(root); err != nil {
		return nil, err
	}
	written := []string{}
	for _, field := range files.Fields() {
		rel := field.Key
		path := filepath.Join(root, rel)
		// newline="\n"：脚本挂进 Linux 容器前就保证 LF（CRLF 会报 no such file or directory）
		if err := d.FS.MkdirAll(filepath.Dir(path)); err != nil {
			return nil, err
		}
		if err := d.FS.WriteText(path, pyOrStr(field.Value, "")); err != nil {
			return nil, err
		}
		written = append(written, rel)
	}
	meta := rendered.Meta(tpl.Key)
	meta.Set("params", public.Object())
	meta.Set("secret_vars", pyjson.AsList(secretVars))
	meta.Set("secrets_path", pathOrEmpty(secretsPath))
	text, err := pyjson.Indent(meta, "  ")
	if err != nil {
		return nil, err
	}
	if err := d.FS.WriteText(filepath.Join(root, META_NAME), text+"\n"); err != nil {
		return nil, err
	}
	written = append(written, META_NAME)

	return &ScaffoldResult{
		Root: root, Project: rendered, Files: written,
		SecretsPath: secretsPath, SecretVars: secretVars,
		StartHint: startHint, SaveHint: saveHint,
	}, nil
}

// startScript 复刻 `_start_script`：把敏感目录里的 env 文件喂给 compose（工程内不留明文）。
//
// `tpl_key` 在参考实现里是**没被用到**的参数（照抄签名上的这一项；Go 侧干脆不传）。
func (d Deps) startScript(kind, secretsPath string) string {
	compose := d.ComposeCmdText()
	if kind == "ps1" {
		return "# 由 DeployFix 生成：密码在敏感目录里，不放进工程（v0.49.0）\n" +
			"$ErrorActionPreference = 'Stop'\n" +
			"$envFile = '" + secretsPath + "'\n" +
			"if (-not (Test-Path $envFile)) { Write-Error \"找不到敏感数据文件: $envFile\"; exit 1 }\n" +
			compose + " --env-file $envFile up -d\n"
	}
	return "#!/bin/sh\n" +
		"# 由 DeployFix 生成：密码在敏感目录里，不放进工程（v0.49.0）\n" +
		"set -eu\n" +
		"ENV_FILE=\"" + secretsPath + "\"\n" +
		"if [ ! -f \"$ENV_FILE\" ]; then echo \"找不到敏感数据文件: $ENV_FILE\" >&2; exit 1; fi\n" +
		compose + " --env-file \"$ENV_FILE\" up -d\n"
}

// ComposeCmdText 复刻 `_compose_cmd_text`：本机可用的 compose 命令。
//
// 真机教训（v0.49.1）：脚本里硬编码 `docker compose` 在没有 compose 插件的机器上直接 rc=125
// 起不来 —— 而这台机器正是"只有 standalone docker-compose"。所以探测失败时**照参考实现**
// 回落到 `docker compose`（那条 `except Exception` 分支），而不是把错误抛给用户。
func (d Deps) ComposeCmdText() string {
	argv, err := d.ComposeCmd()
	if err != nil {
		return DefaultCompose
	}
	return strings.Join(argv, " ")
}

// ReadMeta 复刻 `read_meta`：读取生成工程随附的元数据（不存在/损坏 → 空对象）。
//
// **只有** `OSError` / `ValueError` 会被吞；不是 dict 的顶层也算"读不到"。
func (d Deps) ReadMeta(projectRoot string) *pyjson.Object {
	path := filepath.Join(projectRoot, META_NAME)
	text, err := d.FS.ReadText(path)
	if err != nil {
		return pyjson.NewObject()
	}
	obj, err := pyjson.DecodeObject([]byte(text))
	if err != nil {
		return pyjson.NewObject()
	}
	return obj
}

// directoryNotEmptyError 复刻 `FileExistsError(f"{root} 已存在且非空（--force 覆盖，或换个目录）")`。
type directoryNotEmptyError struct{ root string }

func (e *directoryNotEmptyError) Error() string {
	return e.root + " 已存在且非空（--force 覆盖，或换个目录）"
}

// anyNonEmpty 判断有序参数表里有没有非空值（`any(to_save.values())`）。
func anyNonEmpty(params *Params) bool {
	if params == nil {
		return false
	}
	for _, key := range params.Keys() {
		if params.Get(key) != "" {
			return true
		}
	}
	return false
}

// pathOrEmpty 复刻 `str(secrets_path) if secrets_path else ""`。
func pathOrEmpty(path *string) string {
	if path == nil {
		return ""
	}
	return *path
}
