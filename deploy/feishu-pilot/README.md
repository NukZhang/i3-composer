# IL1BYT 受管飞书试点

同一套 Session 和 Decision 继续处理飞书和网页。网关只接受获准测试应用、租户、Open ID 和私聊组成的单一绑定。它使用飞书官方 Go SDK `v3.14.0` 的出站长连接接收 `im.message.receive_v1` 和 `card.action.trigger`。飞书发送目标固定为该绑定。部署常驻服务之前，由维护者审核下述身份签发和私有接线。

## 制品与部署边界

- Linux amd64，专用目录 `/srv/i3-il1byt-pilot`，Compose 项目 `i3-il1byt-pilot`。将候选 checkout 或归档放在该目录的独立发布子目录，保留 `deploy/feishu-pilot/` 与 `components/subscription.yaml` 的相对位置。环境文件、秘密目录和各命名卷在发布目录外。
- `private` 是后端网，仅 app、Dapr、Redis、placement 和 scheduler 加入。`application` 内网连接 app 与授权代理。`bridge-private` 内网连接桥接与授权代理。桥接另外接入飞书出站网，唯一 i3 入口为 `proxy:8081`。没有宿主机映射端口。网页走获准的私有可信入口。
- 专用卷由 Compose 以项目名加前缀创建，分别为 `redis-data`、`scheduler-data`、`transcripts`、`artifacts` 与 `bridge-data`。账本前缀 `il1byt-managed-pilot/`，工作流 `delivery_il1byt_managed_pilot`，单实例运行。飞书重连和服务重启使用原卷。
- `pilot.env` 记录六个本机镜像 ID `PILOT_APP_IMAGE`、`PILOT_BRIDGE_IMAGE`、`PILOT_DAPRD_IMAGE`、`PILOT_PLACEMENT_IMAGE`、`PILOT_SCHEDULER_IMAGE`、`PILOT_REDIS_IMAGE`，用 `docker image inspect --format '{{.Id}}' <已审核镜像>` 取得。锁定 amd64 镜像后将 `sha256:…` 写入配置。可用签收过散列的归档 `docker load -i` 导入。构建 app 用仓库 `Dockerfile` 的 `app` target，构建网关用 `bridge/Dockerfile`；分别记录源 SHA 和镜像 ID。Dapr 三个服务使用同版 1.19.0。
- 环境文件另记录 `PILOT_I3_SECRETS_DIR`、`PILOT_BRIDGE_SECRETS_DIR` 和 `PILOT_PROXY_SECRETS_DIR` 三个互不重叠的绝对路径，以及获批 `PILOT_DRAFT_REVISION`、`PILOT_MODEL_URL`、`PILOT_MODEL`。模型由已批准的私有模型接线提供，需从 BFF 内网可达，使用 HTTPS 或 BFF 同网络命名空间的回环服务。模型接线与私有网页入口按部署现场另行审核。源归档不含模型访问密钥、网页入口或飞书凭据。

## 身份与启用

1. 运行负责人通过现有项目操作登记单个试点项目。BFF 的受管文件目录由运行 UID 65532 可读，文件仅授予所需权限。`session-key` 专用于本试点 BFF 签名，`ingress-sha256` 为信任通道凭据的摘要，`model-key` 由模型接线负责人交付，`project.json` 按现有 Session 项目授权格式设置单个项目和获准稳定主体。项目授权在 BFF 启动时读取。网页入口沿用可信网关身份与同源规则，见 [Agent Sessions](../../docs/AGENT-SESSIONS.md)。
2. 飞书管理员核对已验收应用、试点企业、唯一账号和私聊。桥接目录只放 `app-secret` 和 `scope.json`。授权代理单独读取 `ingress-key`、`scope.json` 和 `grant.json`。`scope.json` 两份内容一致，字段为 `app_id`、`tenant_key`、`open_id`、`chat_id`、`project_id`、`principal`、`role`。角色来自既有项目和签发授权，须为 BA 或 PA。普通文件由运行 UID 65532 读取，权限为 `0600` 或经审核的 `0640`。迁移时使用全新的桥接密钥目录与专用入口凭据，保留原会话和卷。
3. 由已批准的 i3 签发人或可信入口完成服务端签发。受管秘密机制原子写入代理目录下的 `grant.json`，包含与 `scope.json` 完全相同的 `scope`，UTC `issued_at`、`expires_at` 和签发方提供的 `i3_sess`，最长 15 分钟。代理逐次校验授予、固定操作者与角色，按原 Goal 幂等键约束同一会话，仅允许已审核的 Goal 创建、会话事件、消息、Decision 列表与结论接口。代理重新构造带既有签名和入口凭据的 BFF 请求。删除授予文件使新的业务调用和飞书投递检查失败，已进入上游的请求由 BFF 幂等规则对账。BFF 继续校验签名、角色、项目、会话归属和同源。签发、续期、撤销及网页入口须先通过独立评审。
4. 在专用节点运行以下命令，使用已审核候选与环境文件。`check` 检查镜像、网络、端口和机密目录隔离。解析符号链接后拒绝根目录、相同目录和相互包含的目录。`up` 只启动基础服务。`bridge-check` 分别读回代理健康、租约、BFF 授权及运行中桥接的连接状态。`bridge-on` 等代理健康，再按获准角色和主体请求同一项目的原生 Goal 只读接口。BFF 验证实际签名、入口凭据和项目范围，空 Goal 列表即可通过。通过后才启动长连接。私有模型、网页入口及签发均就绪后才启用。出站约束按飞书官方 API 和 SDK 长连实际端点配置。

```sh
./deploy/feishu-pilot/pilot.sh /srv/i3-il1byt-pilot/pilot.env check
./deploy/feishu-pilot/pilot.sh /srv/i3-il1byt-pilot/pilot.env up
./deploy/feishu-pilot/pilot.sh /srv/i3-il1byt-pilot/pilot.env status
./deploy/feishu-pilot/pilot.sh /srv/i3-il1byt-pilot/pilot.env bridge-check
./deploy/feishu-pilot/pilot.sh /srv/i3-il1byt-pilot/pilot.env bridge-on
```

正式试点用获准账号发送 `/start` 和一条合成消息。在已建试点会话通过现有 i3 流程发起有证据的 L2 决策。飞书 `/decision` 从同一授权会话读取 i3 当前待拍板的 L2。卡片绑定实际决策和已确认的飞书消息。填写理由并提交后，适配器重验当前授权、卡片和决策状态。网页对话台与通知中心应显示同一结论及待办消除，带相同理由与结论复点应保持同一落账。使用 `restart` 重启 BFF，确认 Pub/Sub 健康及原结论仍可读。保留脱敏事实计数和前后证据。跨租户、主体或项目等拒绝用合成测试验证。本机用 SDK 回调的内部预算为 2350 毫秒。正在原子落盘时若到期返回待确认，随后可用原理由复点并对账。消息改值、草稿版变化和项目停用由 BFF 返回冲突，机器人提示未入账。

真实飞书现场应分别对同一会话的两个获准 L2 执行批准和驳回，填写理由并复点。记录两张真实表单、同私聊回执送达、网页结论和通知消除，并对账为每项恰好一条结论。烟测使用 SDK 合成注入，客户端表单和真实出站状态单列为 `Unknown`。

需要暂停时，先删除代理目录的 `grant.json`，再执行 `bridge-off`。回滚保留项目名、命名卷和账本前缀，旧候选仅用于关闭桥接的恢复。桥接对状态卷使用进程级排他锁。`failed` 记录平台确认拒绝或明确未发送，`unknown` 记录可能抵达的平台请求。两者均保留独立回执。平台确认限流未发送时，以原幂等 ID 在 2 秒、4 秒两次退避后截至第三次尝试，重启保留进度。后续 `/decision` 优先未发过卡的 L2，其次按距离上次尝试最久的顺序重领。已确认卡片在平台的 14 天交互期内核验原消息 ID 与原决策，旧存档无时间证据时允许重新领卡。原生决策事件按同会话回读确定批准或驳回。事件页收到拒绝或其他非暂时性失败时保留队列和游标。仅在事件页返回 503 且原生 Decision 读取确认同一 Session 授权后，继续按卡片状态和发送前的租约投递。投递在途保留一个待发名额，已退休回执不占待发容量。

## 本机隔离验收

`smoke/` 下的模型、项目、角色和浏览器代理只用于专用 Compose 烟测。`bridge/docker_test.go` 将合成事件交给官方 SDK 分发器，再通过真实 BFF 运行发起、回复、拍板、重放和拒绝。`smoke/facts.go` 读专用事实流，`smoke/browser.cjs` 断言现有对话台及通知同步。验收结束保留脱敏证据并删除本次专用 Compose 资源。真实飞书联通与本机合成验收分别记录。烟测还核对空项目的原生只读预检、合成无效签名、错误入口凭据、未授权主体、根目录和规整后相互包含的目录。

```sh
go -C deploy/feishu-pilot/bridge vet ./...
go -C deploy/feishu-pilot/bridge test -race -count=1 ./...
deploy/feishu-pilot/smoke/run.sh /path/to/local-image-ids.env golang:1.26-alpine i3-composer-e2e:local
```

烟测脚本只读取环境文件里的六个镜像 ID。Go 和 `e2e` 镜像应与本机 BFF 镜像平台一致。`e2e` 使用仓库 Dockerfile 的 `e2e` target。脚本生成全新的身份、密钥、Compose 项目和数据卷，返回日志所在路径。`remaining-resources.txt` 应为空，重启前后的事实摘要应相同。镜像由运行人保留或按归属删除。

本机浏览器镜像缺少中文字体时，可设置 `PILOT_SMOKE_CJK_FONT` 为已有的本机中文字体绝对路径。仅烟测浏览器只读挂载该字体，截图裁剪到拍板区和待办区。
