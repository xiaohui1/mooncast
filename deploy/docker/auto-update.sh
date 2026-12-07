#!/usr/bin/env bash
set -euo pipefail
echo "[mooncast] 正在拉取最新镜像..."
docker compose pull
echo "[mooncast] 正在重启容器..."
docker compose up -d
echo "[mooncast] 等待服务健康检查..."
for i in $(seq 1 20); do
  if curl -fsS http://127.0.0.1:5220/api/v1/health >/dev/null 2>&1; then
    echo "[mooncast] 服务更新并启动成功:"
    curl -fsS http://127.0.0.1:5220/api/v1/health && echo ""
    exit 0
  fi
  sleep 1
done
echo "[mooncast] 健康检查超时，请查看 docker compose logs"
exit 1
