package intake

import (
	"path/filepath"
	"slices"
	"strings"

	"deployfix/src/internal/pyjson"
)

func DefaultParams(tpl *Template) *Params {
	out := NewParams()
	for _, param := range tpl.Params {
		out.Set(param.Key, param.Default)
	}
	return out
}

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

func portAny(port *int) any {
	if port == nil {
		return nil
	}
	return *port
}
