# 演示：Dockerfile 构建失败（M4 验收场景 2）
FROM busybox:1.36
COPY . /app
RUN ls /app/required.txt        # ← 缺 required.txt 时构建必然失败
CMD ["sleep", "3600"]
