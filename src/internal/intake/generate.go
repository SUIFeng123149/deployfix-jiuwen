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
	OutDir    string
	HasOutDir bool
	// Force 目录非空时覆盖。
	Force bool
	// Config 引擎配置（`[scaffold].workspace` / `[secrets].dir` 都从这里取）。
	Config map[string]any
}

func (d Deps) GenerateProject(tpl *Template, opts GenerateOptions) (*ScaffoldResult, error) {
	root := ""
	if opts.HasOutDir {
		root = filepath.Clean(d.ExpandUser(opts.OutDir))
	} else {
		root = filepath.Join(d.DefaultWorkspace(opts.Config), tpl.Key)
	}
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

func (d Deps) ComposeCmdText() string {
	argv, err := d.ComposeCmd()
	if err != nil {
		return DefaultCompose
	}
	return strings.Join(argv, " ")
}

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

func pathOrEmpty(path *string) string {
	if path == nil {
		return ""
	}
	return *path
}
