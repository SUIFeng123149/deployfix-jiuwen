package intake

import (
	"path/filepath"
	"slices"
	"strings"

	"deployfix/src/internal/pyjson"
)

// DefaultParams 复刻 `default_params`：`{p.key: p.default}`（**声明顺序**）。
func DefaultParams(tpl *Template) *Params {
	out := NewParams()
	for _, param := range tpl.Params {
		out.Set(param.Key, param.Default)
	}
	return out
}

// mergedParams 复刻 `{**default_params(tpl), **dict(values or {})}`。
func mergedParams(tpl *Template, values *Params) *Params {
	merged := DefaultParams(tpl)
	if values == nil {
		return merged
	}
	for _, key := range values.Keys() {
		merged.Set(key, values.Get(key))
	}
	return merged
}

// ValidateParams 复刻 `validate_params`：校验用户填的模板参数（必填 / 选项合法性）；
// 返回错误列表（空 = 通过）。
//
// 两条文案逐字照抄（用户看得见的）：`<label>（<key>）必填`、`<label>（<key>）只能是：a/b`。
func ValidateParams(tpl *Template, values *Params) []string {
	errors := []string{}
	merged := mergedParams(tpl, values)
	for _, param := range tpl.Params {
		value := orStr(merged.Get(param.Key), "")
		if param.Required && strings.TrimSpace(value) == "" {
			errors = append(errors, param.Label+"（"+param.Key+"）必填")
		}
		if len(param.Choices) > 0 && value != "" && !slices.Contains(param.Choices, value) {
			errors = append(errors, param.Label+"（"+param.Key+"）只能是："+
				strings.Join(param.Choices, "/"))
		}
	}
	return errors
}

// SplitParams 复刻 `split_params`：把用户参数拆成（可写进工程的公开值, 只进敏感目录的密值）。
//
// 密值在渲染时被替换成 `${ENV}` 引用（`env` 未配则用大写下划线形式），于是
// compose / README / 会话里都不会出现明文。
func SplitParams(tpl *Template, values *Params) (*Params, *Params) {
	merged := mergedParams(tpl, values)
	public := NewParams()
	secrets := NewParams()
	for _, param := range tpl.Params {
		if !param.Secret {
			public.Set(param.Key, orStr(merged.Get(param.Key), ""))
			continue
		}
		variable := orStr(param.Env, strings.ToUpper(param.Key))
		secrets.Set(variable, orStr(merged.Get(param.Key), ""))
		public.Set(param.Key, "${"+variable+"}") // 工程里只留引用，不留明文
	}
	return public, secrets
}

// DefaultWorkspace 复刻 `default_workspace`：`[scaffold].workspace` 或 `~/deployfix-workspace`，
// 再过一次 `Path(...).expanduser()`（**注入**：HOME 属于跑测试那台机器）。
func (d Deps) DefaultWorkspace(config map[string]any) string {
	return d.ExpandUser(workspaceRaw(config))
}

// workspaceRaw 取配置里的原始工作区字符串（未展开）。
func workspaceRaw(config map[string]any) string {
	scaffold, _ := dictOf(config["scaffold"])
	if raw := pyOrStr(scaffold["workspace"], ""); raw != "" {
		return raw
	}
	return DefaultWorkspace
}

// Catalog 复刻 `template_catalog`：组件模板清单（CLI `deployfix templates` 与
// Web `/api/templates`、`/api/meta` 的 `templates` 段共用）。
//
// **直接渲染默认参数**，保证"清单里显示的镜像/端口"与"实际生成的"一致。
//
// 每行的键序 = 参考实现 dict 字面量的顺序：key / title / category / description /
// aliases / port / images / params / secret_params（`/api/meta` 响应体是契约）。
func (r *Registry) Catalog() ([]any, error) {
	rows := make([]any, 0, len(r.templates))
	for _, tpl := range r.templates {
		rendered, err := tpl.Build(DefaultParams(tpl))
		if err != nil {
			return nil, err
		}
		params := make([]any, 0, len(tpl.Params))
		for _, param := range tpl.Params {
			params = append(params, param.Public())
		}
		secretParams := []any{}
		for _, param := range tpl.Params {
			if param.Secret {
				secretParams = append(secretParams, param.Key)
			}
		}
		rows = append(rows, pyjson.NewObjectFrom(
			pyjson.F("key", tpl.Key),
			pyjson.F("title", tpl.Title),
			pyjson.F("category", tpl.Category),
			pyjson.F("description", tpl.Description),
			pyjson.F("aliases", pyjson.AsList(tpl.Aliases)),
			pyjson.F("port", portAny(rendered.Port)),
			pyjson.F("images", pyjson.AsList(rendered.Images)),
			pyjson.F("params", params),
			pyjson.F("secret_params", secretParams),
		))
	}
	return rows, nil
}

// TemplateRows 复刻 `/api/templates`：模板目录 + 每行的 `default_root`
// （= 默认工作区 / 模板名，前端拿它预填"部署到哪个目录"，用户可改 —— v0.56.17 用户问的）。
//
// `row.setdefault("default_root", …)`：键已存在就不动（我们的行本来没有它）。
func (d Deps) TemplateRows(config map[string]any) ([]any, error) {
	rows, err := d.Templates.Catalog()
	if err != nil {
		return nil, err
	}
	workspace := d.DefaultWorkspace(config)
	for _, raw := range rows {
		row, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		if _, has := row.Get("default_root"); has {
			continue
		}
		key, _ := row.Get("key")
		row.Set("default_root", filepath.Join(workspace, pyStr(key)))
	}
	return rows, nil
}

// Preview 复刻 `/api/templates/{key}/preview`：按默认参数**只渲染不落盘**。
//
// 模板不存在 → `*ErrTemplateNotFound`（HTTP 层折成 404 + 原样文案 `模板不存在：<key>`）。
// 响应体的键序 = app.py 里那个 dict 字面量：key / title / files / images / port /
// health_url / mem_mb / disk_gb / notes。
func (d Deps) Preview(key string) (any, error) {
	tpl := d.Templates.Get(key)
	if tpl == nil {
		return nil, &ErrTemplateNotFound{Key: key}
	}
	rendered, err := tpl.Build(DefaultParams(tpl))
	if err != nil {
		return nil, err
	}
	return pyjson.NewObjectFrom(
		pyjson.F("key", tpl.Key),
		pyjson.F("title", tpl.Title),
		pyjson.F("files", rendered.Files),
		pyjson.F("images", pyjson.AsList(rendered.Images)),
		pyjson.F("port", portAny(rendered.Port)),
		pyjson.F("health_url", rendered.HealthURL),
		pyjson.F("mem_mb", rendered.MemMB),
		pyjson.F("disk_gb", rendered.DiskGB),
		pyjson.F("notes", pyjson.AsList(rendered.Notes)),
	), nil
}

// portAny 把 `*int` 折成 JSON 值（nil → null）。
func portAny(port *int) any {
	if port == nil {
		return nil
	}
	return *port
}
