# 本机隔离对话演示

通过原生交付工作台进入「对话工作台」，在合成项目 `il1o7n-demo` 新建 Goal。协调 Dispatch 由现有 Session 流程接收消息，「本机 Docker 合成模型回复」由随仓库提供的固定回复模型产生。

## 启动

在仓库根目录运行。需要 Bash、项目所用的 Go、curl 和本机 Docker Compose 插件。Docker Engine 须为 28 或更新版本，且须支持回环发布与 `isolated` 网桥网关模式。[Docker 端口发布说明](https://docs.docker.com/engine/network/port-publishing/)

```sh
./deploy/conversation-demo/demo.sh build
./deploy/conversation-demo/demo.sh up
```

首次构建可能下载基础镜像和项目依赖。后续启动沿用本机镜像。切换检出或更新代码后，可重新执行 `build` 再 `up`。

1. 在浏览器隐私窗口打开 [http://127.0.0.1:18797/](http://127.0.0.1:18797/)。用用户名 `demo` 和启动命令显示的本机口令通过认证。
2. 等待交付台显示「本机合成对话演示」，点击「打开对话工作台」。页面照常向 BFF 取得 BA 签名会话。
3. 点击「新建 Goal」，输入一条合成需求并点击「发送」。看到合成回复后可刷新页面，或用地址栏的会话链接重新打开原转录。

隐私窗口可避免与同在 `127.0.0.1` 的其他工作台共用浏览器 Cookie。请使用合成资料。本入口覆盖 Goal 创建、消息排队和转录回读。项目从空的交付单元列表开始，模型使用固定文本回复。

工作台全局加载请求的 `GET /api/item-decisions` 由演示网关在通过口令和来源检查后直接返回 `204`。工作项决策聚合由常规部署提供。

在跑作业面板依赖常规部署的作业投影。演示首页该面板会显示读取失败，对话台仍可打开。

## 停止与清理

```sh
./deploy/conversation-demo/demo.sh status
./deploy/conversation-demo/demo.sh stop
./deploy/conversation-demo/demo.sh clean
```

- `stop` 关闭入口并移除演示容器、网络。再次 `up` 会复用该演示的六个命名卷，因此原口令及会话仍可使用。
- `clean` 同时删除演示卷、口令、会话账本和转录。下一次 `up` 从空账本生成新的口令和签名密钥。镜像可用于重建。
- 命令固定使用本机套接字、Compose 项目 `i3-il1o7n-conversation-demo`、账本前缀 `il1o7n-conversation-demo/` 和宿主端口 `127.0.0.1:18797`。一个 Docker 引擎上运行一套演示。三个专用网段记录在本目录的 Compose 文件。

升级已有演示时，先执行 `stop`，再执行 `up` 以重建网桥并保留演示卷。

## 接入边界

网关验证演示口令，只为部署时登记的一个合成主体映射 BA 角色，重建发送给 BFF 的身份头，并只转发演示页面和所需接口到固定的 `app:8080`。标准 `/api/role` 签发 Cookie。BFF 按原流程校验签名、可信网关凭据、项目及主体授权、会话归属和写入同源。网关和 BFF 分别持有演示秘密，私有转录放在独立卷。

只有网关加入入口桥并发布回环端口。BFF、Dapr 和 Redis 所在的后端桥使用 `internal` 和 `isolated`，Docker 因此省略宿主网桥的子网网关地址。模型只监听 BFF 网络命名空间的回环地址。运行时使用合成项目与模型，本机 Compose 从既有试点复用基础服务、启动脚本和合成回复夹具。启用此可信网关配置前，须由维护者独立评审身份映射、允许路由及回环接线。

验收步骤和脱敏结果见 [本机演示自测报告](../../docs/selftest-conversation-demo/自测报告.md)（历史截图与原始 JSON 抓包已从 Git 仓库瘦身清理，保留文字报告结论）。
