package intake

import (
	"deployfix/src/internal/models"
)

// 本文件是 `intake/deploy_detect.py` 的**健康目标推导面**（`derive_health_targets`）：
// 从 compose 文件的 `healthcheck` / `ports` / `expose` 启发式推导验证引擎消费的目标。
//
// 三处"照抄"：
//
//   - **解析失败静默返回空**（接入不阻塞）：打开失败、YAML 解析失败、`services` 不是表 ——
//     参考实现全都吞掉给 `[]`（不是报错）；
//   - `ports` 优先于 `expose`（前者是宿主端口，后者只是镜像内部端口）；
//   - 每个 service 一条目标（**保序**：compose 里的声明顺序就是结果顺序）。
//
// 一处**有意差异**（登记在 docs §12.15）：`data`（YAML 顶层）不是表时，参考实现会在
// `(data or {}).get("services")` 上抛 `AttributeError`（**冒泡**，不吞）；Go 侧按"没有 services"
// 处理给空表 —— 真 compose 的顶层永远是表。

// DeriveHealthTargets 从 compose 文件推导健康目标：healthcheck 标记 + ports/expose 里的宿主端口。
//
// `composeFile` 为 nil 时**一次机器都不读**（参考实现第一条就是 `if compose_file is None: return []`）。
// `stack` 参数保留是为了与参考实现同签名 —— 它在那边的函数体里**从头到尾没被用过**。
//
// **解析失败静默返回空**（接入不阻塞）：打开失败、YAML 解析失败、`services` 不是表 ——
// 参考实现全都吞掉给 `[]`。P2 第十八块之前 `YAML` 是"响亮登记的未迁移"，那条 error 会
// 原样交回调用方；现在它是真实现（`internal/pyyaml`），于是这里只剩参考实现那一条既有分支。
// 返回 error 仍然留在签名里，是为将来"装载点真的会失败"留通道（当前恒为 nil）。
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
		return targets, nil // YAML 坏了也是"这一份不算数"（参考实现的既有分支）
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

// servicesOf 复刻 `(data or {}).get("services") or {}`（拿不到表 → nil）。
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
