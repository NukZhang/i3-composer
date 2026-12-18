#!/usr/bin/env zsh
# 拉起隔离 sidecar（convr2-daprd）与应用二进制，复现本轮环境。
#
# 两个坑（上一轮踩过，这里固定下来）：
#   1. 组件目录不能放 /tmp：macOS 的 Docker 只共享 ~/tmp，容器里看不到 /tmp 下的文件，
#      sidecar 会以「找不到 statestore」退出，应用启动自检报「workflow 名跑不起来」。
#      所以组件配置放在本目录 ../components（仓库内，容器实测可见）。
#   2. --app-channel-address=host.docker.internal 需要 --add-host 指到宿主 LAN IP：
#      默认解析到的容器网关不通宿主 18150，probe 失败。
# 另外应用端口必须与 --app-port 一致，否则 /api/health 的 pubsub 自检不过。
set -euo pipefail

COMPONENTS=${COMPONENTS:-$(cd "$(dirname "$0")/../components" && pwd)}
HOST_IP=${HOST_IP:-$(ipconfig getifaddr en0)}
BIN=${BIN:-/tmp/convr2/bin/i3-composer-bin}

docker rm -f convr2-daprd >/dev/null 2>&1 || true
docker run -d --name convr2-daprd --network i3net \
  --add-host "host.docker.internal:${HOST_IP}" \
  -v "${COMPONENTS}:/components" \
  -p 3535:3500 -p 50055:50001 \
  i3-dapr:dev ./daprd \
  --app-id=convr2 --app-port=18150 \
  --app-channel-address=host.docker.internal \
  --dapr-http-port=3500 --dapr-grpc-port=50001 \
  --placement-host-address=i3-placement:50005 \
  --scheduler-host-address=i3-scheduler:50006 \
  --resources-path=/components

# 应用前台跑（SIGTERM 可回收子进程）；环境变量见同目录 app-env.sh。
source "$(dirname "$0")/app-env.sh"
exec "$BIN"
