package intake

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// flinkTemplateCompose 是 Flink 模板的 compose 正文（`{image}` / `{port}` 两个占位）。
//
// **逐字照抄** `scaffold.py::_build_flink` 的 f-string（缩进、空行、`|` 块标量都不能动）。
const flinkTemplateCompose = `# Apache Flink Session 集群（由 deployfix 生成）
services:
  jobmanager:
    image: {image}
    command: jobmanager
    ports:
      - "{port}:8081"
    environment:
      - |
        FLINK_PROPERTIES=
        jobmanager.rpc.address: jobmanager
        jobmanager.memory.process.size: 1600m
    volumes:
      - ./usrlib:/opt/flink/usrlib
      - flink-checkpoints:/opt/flink/checkpoints
    restart: unless-stopped

  taskmanager:
    image: {image}
    command: taskmanager
    depends_on:
      - jobmanager
    environment:
      - |
        FLINK_PROPERTIES=
        jobmanager.rpc.address: jobmanager
        taskmanager.memory.process.size: 2048m
        taskmanager.numberOfTaskSlots: 4
    volumes:
      - ./usrlib:/opt/flink/usrlib
      - flink-checkpoints:/opt/flink/checkpoints
    restart: unless-stopped

volumes:
  flink-checkpoints:
`

// flinkTemplateReadme 是 Flink 模板的 README 正文（`{version}` / `{port}` / `{note}` 三个占位）。
const flinkTemplateReadme = `# Flink {version}（Docker / Session 集群）

- 启动：` + "`docker compose up -d`" + `
- Web UI：http://localhost:{port}
- 提交作业：` + "`docker compose exec jobmanager ./bin/flink run /opt/flink/usrlib/<job>.jar`" + `
- 作业 jar 放 ` + "`./usrlib/`" + `（已挂载到容器 ` + "`/opt/flink/usrlib`" + `）
- checkpoint 落在命名卷 ` + "`flink-checkpoints`" + `（避免 Windows 盘挂载 IO 慢）

版本说明：{note}。
`

// flinkTemplateDeploy 是 Flink 模板的 deploy.sh 正文（逐字，含 `${JOB_JAR:-}`）。
const flinkTemplateDeploy = `#!/usr/bin/env bash
# 部署后自动提交作业（把 <job>.jar 放进 usrlib/ 即可）
set -euo pipefail
cd "$(dirname "$0")"
docker compose up -d
docker compose exec -T jobmanager ./bin/flink run /opt/flink/usrlib/"${JOB_JAR:-}"
`

// flinkImage 复刻 `_flink_image`：2.x 只出 Java 17 镜像；1.x 用默认（java11）镜像。
func flinkImage(version string) string {
	suffix := ""
	if strings.HasPrefix(version, "2") {
		suffix = "-java17"
	}
	return "flink:" + version + "-scala_2.12" + suffix
}

// buildFlink 复刻 `_build_flink`（`HOOKS["flink"]`）。
//
// 为什么它必须是 Python 钩子而不是声明式模板：镜像 tag 随版本变（2.x 要 `-java17`），
// 而且 README 里那句"版本说明"也是按版本二选一的**用户可见文案**。
func buildFlink(params *Params) (*RenderedProject, error) {
	version := orStr(params.Get("version"), "1.20.5")
	port := 8081
	if raw := params.Get("ui_port"); raw != "" {
		// 参考实现是 `int(p.get("ui_port") or 8081)`：**非法值会抛**（ValueError 冒泡），
		// 不做兜底 —— 照抄，给出同一条 Python 报错文案。
		number, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, intLiteralError(raw)
		}
		port = number
	}
	image := flinkImage(version)
	portText := strconv.Itoa(port)
	compose := strings.NewReplacer("{image}", image, "{port}", portText).
		Replace(flinkTemplateCompose)
	note := "1.20 为 LTS 线，推荐生产"
	if strings.HasPrefix(version, "2") {
		note = "2.x 需要 Java 17（镜像已带）"
	}
	readme := strings.NewReplacer("{version}", version, "{port}", portText, "{note}", note).
		Replace(flinkTemplateReadme)
	return NewRendered([]pyjson.Field{
		pyjson.F("docker-compose.yml", compose),
		pyjson.F("README.md", readme),
		pyjson.F("deploy.sh", flinkTemplateDeploy),
	}, []string{image}, &port, "http://localhost:"+portText+"/overview", 4096, 2.0,
		[]string{"首次启动需拉取镜像（数百 MB）",
			"TaskManager 默认 2048m，内存不足会 OOMKilled"}), nil
}
