# i3 薄 CLI（ISS-15 / Gitee #IL1BYU）

`i3` 不另起协议：每条命令都打在既有的 `/api/*`，会话就是页面的 `i3_sess` Cookie。
因此命令行的权限与页面完全同口径——同一个 `reqCtx`、同一份 `workbenchActs` / `guestActs`。

```sh
go build -o /tmp/i3 ./cmd/i3
```

## 会话从哪来

服务端的签名是 `HMAC-SHA256(SESSION_KEY, base64(role))`，密钥只在服务端（没配时还会
退化成进程内随机密钥）。命令行**不重新实现签名**，只有两种来源：

| 参数 | 环境变量 | 说明 |
|---|---|---|
| `--cookie` | `I3_SESSION_COOKIE` | 已有的 `i3_sess` 值（只传值或整条 `i3_sess=…` 都可以） |
| `--role` | `I3_SESSION_ROLE` | 没有 Cookie 时用 `POST /api/role` 让服务端现签，与页面切角色同一条接口 |
| `--base` | `I3_BASE_URL` | 服务地址，默认 `http://127.0.0.1:8080` |

两者都不给时按访客走：只有 `guestActs`（没有 `ActDecide` 等），需要签名会话的接口会像
页面一样回 403，命令行不会自己补一个身份。

## 命令与后端接口

| 命令 | 后端接口 | 说明 |
|---|---|---|
| `i3 run start --project P --unit U --generation G` | `POST …/backlog-generations/{gen}/run-plan` → `POST …/runs` | 先用 run-plan 读到确认版本，再发起；`--plan` 只预览，`--environment` 只收 `dev`/`test` |
| `i3 run watch [--project P] [--follow 2s]` | `GET /api/live` | ISS-07 在跑投影：阶段、执行者、已耗时、等待对象；执行者未知写「判不了」 |
| `i3 run facts --unit U [--limit N]` | `GET /api/facts?pbc=` | 账本事实投影（seq / at / type / actor） |
| `i3 run decide --dispatch super-<会话>` | `GET /api/dispatches/{id}/decisions` | 只列待拍板项；`OPTIONS` 列给出多选项卡的可选 key |
| `i3 run decide … --decision D --resolution approved --reason 理由 [--option key]` | `POST …/decisions/{D}/resolve` | 落人工结论；`by` 只取服务端会话，命令行不传。有选项的卡批准时必须带 `--option`，没有选项的卡不能带 |

`--json` 打印服务端原始 JSON。退出码：`2` 参数写错，`1` 服务端拒绝或连不上，`0` 成功。

## 权限一致的证据

`i3 run decide` 的 `--base` 指向[可信身份网关](AGENT-SESSIONS.md#部署边界)。网关验证调用者并向服务端注入受信主体。角色签名、项目授权和会话归属都匹配时，BA、PA、DA、SA 均可提交本人会话的结论。

`internal/bff/cli_test.go` 使用真实 Handler 验证 CLI 与网页走同一授权入口。访客和绕开网关的签名会话收到 403，账本保持原样。可信网关认证的合成 `SA` 所有者收到 200，账本只追加一条 actor 为 `SA` 的 `decision.resolved`。
