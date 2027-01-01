package intake

import (
	"deployfix/src/internal/models"
)

func (d Deps) DeriveHealthTargets(composeFile *string, stack string) ([]models.HealthTarget, error) {
	targets := []models.HealthTarget{}
	if composeFile == nil {
		return targets, nil
	}
	text, err := d.DetectFS.OpenText(*composeFile)
	if err != nil { // 解析失败静默返回空（接入不阻塞）
		return targets, nil
	}
	data, err := d.YAML(text)
	if err != nil {
		return targets, nil
	}
	services := servicesOf(data)
	if services == nil {
		return targets, nil
	}
	for _, name := range dictKeys(services) {
		cfg, ok := dictOf(getField(services, name))
		if !ok {
			continue
		}
		service := name
		target := models.HealthTarget{ComposeService: &service}
		if truthyOf(cfg["healthcheck"]) {
			target.UseHealthcheck = true
		}
		var port *int
		origin := ""
		for _, spec := range listOf(cfg["ports"]) { // 宿主端口优先
			if parsed := ParseComposePort(spec); parsed != nil {
				port = parsed
				origin = "ports"
				break
			}
		}
		if port == nil {
			for _, spec := range listOf(cfg["expose"]) {
				if parsed := ParseComposePort(spec); parsed != nil {
					port = parsed
					origin = "expose"
					break
				}
			}
		}
		target.Port = port
		target.Origin = origin
		targets = append(targets, target)
	}
	return targets, nil
}

func servicesOf(data any) any {
	if !truthyOf(data) {
		return nil
	}
	value := getField(data, "services")
	if !truthyOf(value) {
		return nil
	}
	if _, ok := dictOf(value); !ok {
		return nil
	}
	return value
}
