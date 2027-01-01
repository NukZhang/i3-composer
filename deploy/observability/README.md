# Ginloop 监控栈

每个项目、环境只选择一种运行形态和一种管理模式。托管模式部署社区组件，接管模式保留客户的存储、权限和保留策略。控制面按配置写入本地挂载目录或调用监控 API。Kubernetes 清单由运维通过 GitOps 应用和清理。

## 发布联动

本地、SSH 和联合发布或整批回滚成功后，控制面异步重读当前生效批次。监控故障只影响回执。以下接口均位于 `/api/projects/{id}/observability` 下，读取需 ActView，手工同步需 SA 管理权限。

- `GET /targets?env=SIT` 和 `GET /dashboards?env=SIT` 返回目标或面板键及最近回执。向 `/discovery/sync` 或 `/dashboards/sync` POST `{"env":"SIT"}` 可重试，面板可另传 `keys` 数组。以回执的 `ok` 判断结果。
- Compose 将 `prometheus.fileSdDir` 设为 BFF 可写、与 Prometheus 共享的绝对目录。托管模式有 `reloadEndpoint` 时触发重载，否则检查就绪状态。带认证的重载地址须为原端点下的 `/-/reload`。应用清单可设置 `observability.metricsPath` 和 `metricsPort`，未设置时使用发布端口以及 JAR 的 `/actuator/prometheus` 或其他产物的 `/metrics`。
- Kubernetes 可从同一目录或 `GET /targets?env=SIT&format=yaml` 获取 ServiceMonitor 与 Probe。按环境设置 `namespace` 及 `prometheus.blackboxProber`，例如 `ginloop-obs-blackbox.monitoring.svc:9115`。由 Prometheus Operator 选择这些资源，GitOps 需开启清理已移除对象。联合 Compose 需将采集器和探针接入发布共享网络。
- 中间件默认使用 exporter 所在主机和数据库或消息服务的标准端口。独立部署时在 `middleware` 内用 `postgresAddress`、`redisAddress`、`emqxAddress`、`tsdbAddress` 指定真实的 `host:port`。
- 托管模式优先使用 `grafana.provisioningDir` 指向共享面板绝对目录。未配置目录时，有凭据的端点只向项目专属 `GinLoop-<项目>` 文件夹写入。也可用 `GET /dashboards/{key}/json?env=SIT` 导入。按现场设置 `grafana.datasourceUid`（默认 `prometheus`）。供热写入面板依赖采集端提供 `timescaledb_points_written_total` 或 `tdengine_points_written_total` 累计点数，热层默认挂载点为 `/`。

## 配置与探针

以已签名且具有 ActConfig 的 SA 身份向 `/api/projects/{id}/observability/profiles/SIT` 发起 PUT，项目和环境以路径为准。先为 BFF 配置 32 字节的 `I3_SECRET_KEY`。下面的示例适用于可信内网中无需认证的现有栈。

```json
{
  "mode": "takeover",
  "runtimeMode": "compose",
  "prometheus": {"enabled":true,"baseUrl":"http://prometheus:9090","fileSdDir":"/etc/prometheus/targets.d","reloadEndpoint":"http://prometheus:9090/-/reload"},
  "grafana": {"enabled":true,"baseUrl":"http://grafana:3000","dashboardFolder":"Ginloop"},
  "loki": {"enabled":true,"baseUrl":"http://loki:3100","tenantHeader":"heating"},
  "middleware": {"emqxMetricsUrl":"http://emqx:18083/api/v5/prometheus/stats","tsdbType":"timescaledb","hotTierMount":"/var/lib/postgresql/data","hotTierRedlinePct":80}
}
```

- 接管需要三个端点均启用。新建托管可先提交 `{"mode":"managed","runtimeMode":"k8s"}`，部署后补填 BFF 可达地址。停用已有环境可提交 `{"mode":"disabled"}`。PUT 替换整份配置，停用不卸载服务。
- 凭据通过 HTTPS 请求体提供。端点的 `authType=bearer` 搭配只写字段 `token`，`basic` 搭配 `username` 和只写字段 `password`。沿用原端点时可略去密钥，改地址、认证、租户或 TLS 校验设置后须重填。生产环境保持 TLS 校验。禁止在地址、标签、目录等元数据中夹带密钥。限制 BFF 出站访问至批准的监控服务。
- 可选 `middleware.postgresDsn` 整串加密。更新时保留原 `postgresCredentialId` 才沿用该 DSN。账本只存凭据引用与掩码。导出不分发密钥，采集器使用现场 Secret。供热点位默认 26200，热层红线默认 80%，范围 50～95%。
- GET 上级 `profiles` 返回环境列表。POST 同一环境路径的 `/test` 返回 `results` 下的三个组件，每项含 `ok`、`latencyMs`、`version` 及失败时的 `error`。健康接口和补查共用 5 秒预算，版本不可得时为空。响应正文及认证头不进事实。保存或测试遇到并发冲突时先读回再重试。
- GET `/render?format=compose` 或 `/render?format=helm` 分别保存为 `.env` 或 `site.yaml`。读取需 ActView。私有项目沿用工作空间访问边界。

## Compose 托管

在 Linux Docker 主机上进入 `compose/`。复用运行态外部网络，先确认它已存在。创建 `secrets/` 并限制目录访问，放入可由对应容器用户读取的 `postgres_password` 和 `grafana_password` 单行密码文件，以及 Redis Exporter 的 `redis_password` JSON 文件（地址到密码的映射，键与 REDIS_ADDR 一致）。不要提交这些文件。cAdvisor 需要特权，节点采集与 Promtail 需要宿主机只读挂载和 Docker socket，限可信主机及隔离网络。Prometheus 生命周期接口和单机 Loki 没有内置访问控制。

```sh
mkdir -p targets.d/http targets.d/tcp grafana/dashboards
docker compose -f docker-compose.observability.yml config -q
docker compose -f docker-compose.observability.yml up -d
docker compose -f docker-compose.observability.yml ps -a
```

一次性 render 容器成功退出后 Prometheus 开始抓取。宿主机仅在回环地址开放 9090、3000、3100。Grafana 自动装配 Prometheus 和 Loki，将看板 JSON 放入 `grafana/dashboards/`。Promtail 只收集带 `com.i3.project` 的容器，用 `com.i3.project/env/unit` 对应的三个标签生成 `ginloop_project`、`ginloop_env`、`ginloop_unit`。

| 变量 | 使用说明 |
|---|---|
| GINLOOP_OBS_NETWORK | 已有共享网络，默认 ginloop-net |
| GINLOOP_PROJECT、GINLOOP_ENV | Prometheus 外部标签，默认 ginloop、SIT |
| GINLOOP_OBS_MODE、PROMETHEUS_URL、GRAFANA_URL、LOKI_URL | 导出的模式与控制面地址，接管时供对接核对，不执行 up |
| FILE_SD_DIR | 宿主机目标目录，默认 ./targets.d |
| POSTGRES_URI、POSTGRES_USER | 默认 postgres:5432/postgres?sslmode=require 和 postgres_exporter |
| REDIS_ADDR | 默认 redis://redis:6379 |
| POSTGRES_EXPORTER_URL、REDIS_EXPORTER_URL | 默认内部 exporter 的 9187、9121 端口和 /metrics |
| EMQX_METRICS_URL、TSDB_EXPORTER_URL | 默认跳过，可填 EMQX 的 /api/v5/prometheus/stats 和 TimescaleDB 或 TDengine Exporter URL |

采集地址使用 HTTP(S)、DNS 名或 IPv4，可带端口和简单路径。将形如 `[{"targets":["app:8080"]}]` 的 JSON 放在目标目录。HTTP 探测将完整健康 URL 放在 `http/*.json`，TCP 探测将 host:port 放在 `tcp/*.json`。每 15 秒刷新。**Compose 接管时跳过整套 up 命令**，仅在已有 Prometheus 中合并需要的 file_sd 与探测任务，并按客户路径和已有 Blackbox 地址调整配置。

## Helm

默认需要 Prometheus Operator 的 ServiceMonitor 和 Probe CRD。托管的独立 Prometheus 通过 DNS 抓取各节点和 Exporter，并直接探测目标。Operator 另外通过 CR 发现本命名空间中带项目、环境标签且端口名为 metrics 的 Service。没有 Operator 时，托管可设置 `prometheus.serviceMonitor.enabled=false,probe.enabled=false`。节点采集需要允许特权和 hostPath，Promtail 使用命名空间级 Pod 发现权限。

托管前在目标命名空间创建 Secret `ginloop-observability`，包含 `postgres-dsn`、`redis-addr`、`redis-password` 和 `grafana-password`。镜像内置单机配置使用容器本地存储，Pod 重建会丢失历史。生产持久化需要现场按存储类挂载数据卷，或接管现有高可用栈。

```sh
chart=helm/ginloop-observability
helm lint "$chart"
helm template ginloop-obs "$chart" --set mode=takeover
helm upgrade --install ginloop-obs "$chart" -n heating -f site.yaml
```

接管时使用独立的新 release，不要覆盖已有托管 release。设置 `mode=takeover` 后只输出 ServiceMonitor、Probe 和看板 ConfigMap。按现场调整 `prometheus.serviceMonitor.additionalLabels.release`、`probe.prober`（默认 blackbox-exporter:9115）、`probe.module`、`probe.targets` 及 `grafana.dashboardConfigMap.label/labelValue`，确认 Operator 与 Grafana Sidecar 监听该命名空间。默认探测 prometheus-operated 的健康路径。无现有 Blackbox 时关闭 Probe 或由客户另行部署。接管始终不会创建工作负载、Secret 或 RBAC。

## 离线镜像

Compose 与 Chart 共用下表，只有模板渲染工具限 Compose。按目标 CPU 架构预拉取并转存至私有仓库，Helm 用 images 覆盖，Compose 可用 override 文件映射。

| 组件 | 镜像 |
|---|---|
| 模板渲染 | busybox:1.37.0 |
| Prometheus | prom/prometheus:v3.5.0 |
| Node | prom/node-exporter:v1.9.1 |
| 容器 | gcr.io/cadvisor/cadvisor:v0.52.1 |
| Blackbox | prom/blackbox-exporter:v0.26.0 |
| PostgreSQL | prometheuscommunity/postgres-exporter:v0.17.1 |
| Redis | oliver006/redis_exporter:v1.72.0 |
| Loki、Promtail | grafana/loki:3.5.0、grafana/promtail:3.5.0 |
| Grafana | grafana/grafana:12.0.1 |
