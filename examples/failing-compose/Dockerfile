# 演示用：COPY 一个不存在的文件 → docker compose build 必然失败（确定性故障）
FROM busybox:1.36
COPY ./missing-file.txt /tmp/
CMD ["sleep", "3600"]
