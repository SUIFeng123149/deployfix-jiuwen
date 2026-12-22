# 演示：部署失败场景（M2 验收用）

`docker compose build` 会失败：Dockerfile 里 `COPY ./missing-file.txt` 指向不存在的文件。

正确的修复：在项目根创建 `missing-file.txt`，然后 `docker compose up -d` 验证。

## 两种打开方式

```bash
cd /mnt/d/.new_project/deployfix

# ① 部署托底：直接从"部署失败"开始，Agent 会修好并让它跑起来（推荐）
uv run deployfix up examples/failing-compose

# ② 排障演示：复现 → 定位 → 审批修复 → 验证
uv run deployfix diagnose examples/failing-compose
```

## 重置演示（跑过一次后变"已修复"态）

```bash
docker compose -f examples/failing-compose/docker-compose.yml down
rm -f examples/failing-compose/missing-file.txt   # 该文件被 .gitignore 保护，只存在于工作区
```

预期 Agent 行为链：
1. 复现/读取 Dockerfile 与 compose 配置（read_file / logs_fetch）
2. 定位根因：COPY 源文件缺失
3. 提交计划（新建 missing-file.txt 并重建）→ 你审批
4. fs_patch 创建文件（审批）→ exec_command 重建（T1 审批/confirm-once）
5. verify_probe → 服务运行 → 修复汇报
