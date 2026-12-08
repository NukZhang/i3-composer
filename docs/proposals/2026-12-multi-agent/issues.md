# 改造 Issue 清单（可直接提交）

日期：2026-12-08 · 基线 `origin/main 164d122`
配套：`路线B-完整方案.md`（领域模型）、`对话界面设计.md`（独立对话页）、`界面微调清单.md`（现有页改动）、`prototype-workspace.html`（原型）

统一约束：
- 账本追加语义、哈希链、ETag CAS 不变；越权 403 且不留事实。
- 缺证据一律 `Unknown`，不得判绿。
- 样式只用 `web/src/styles/app.css` 已有 token 与组件类，详见 `README.md` 的样式约束。

---

## M0 会话与对话页基础

### ISS-01 Session 实体与转录外置
- 背景：现在 `agentexec.Exec.Execute` 是单次函数调用，无会话、不可追问，是所有协同能力的前提缺口。
- 改动：`internal/domain` 增 Session；`internal/store` 增 `session.appended`（只记指针与 digest）；转录正文存 artifacts。
- 验收：同一 Agent 可被追问第二轮且上下文不丢；重启服务后会话可恢复；账本不存转录全文。

### ISS-02 消息接口与结构化类型
- 改动：`POST /api/dispatches/{id}/messages`（`mode=steer|queue`，默认 queue）；`GET /api/sessions/{id}/events` 返回六类型 `text/tool/artifact/decision/progress/error`。
- 验收：queue 消息不进入当前轮；steer 进入当前轮；越权 403。

### ISS-03 对话工作台独立页面
- 改动：新增独立路由与布局，**不加入蓝图/构建/运营/配置模块导航**，不复用交付台项目树；左 Goal + SuperAgent 卡，中对话，右 Worker 只读面板与 git 基线。
- 约束：对话主体仅 SuperAgent；Worker 无输入框，只读转录，唯一动作"让 SuperAgent 调整"（预填进 composer）。
- 验收：页面上不存在对 Worker 的直接输入通道；深浅主题均正常；样式与现有系统一致。

### ISS-04 真实 CLI Agent 适配器
- 改动：`internal/agentexec` 增 adapter 接口，两条路径 `draft`（现有草稿）与 `cli`（真实作业）；先接一个 CLI，灰度一个单元。
- 验收：同一任务可在两种路径间切换；cli 路径有真实进程与输出。

## M1 作业与证据

### ISS-05 容器内 git worktree
- 改动：`internal/pipeline` 为每次作业建独立 worktree，记录 base SHA，结束回收；与制品树并存。
- 验收：两个并行作业目录互不可见；作业结束目录被回收；base SHA 落账。

### ISS-06 证据回传与门禁挂钩
- 改动：回传 diff、命令清单、worktree SHA、测试结果；`internal/domain/gates.go` 消费这些证据。
- 验收：页面可查看"改了哪些文件、跑了哪些命令"；任一证据缺失对应闸为 Unknown。

### ISS-07 阶段执行者与 `/api/live`
- 改动：run.stage 记录 `executor`（解决六步与五角色不对齐）；新增只读 `/api/live` 投影（活跃作业、当前阶段、executor、已耗时、等待对象）。
- 验收：任一阶段能回答"谁在干"；旧账本重放兼容；只读接口不落事实。

### ISS-08 交付台在跑面板
- 改动：`views/HomeView.vue` 平台员工卡改为在跑列表；`views/BuildView.vue` 增阶段作业进度区（只读 + "在对话台继续"）。
- 验收：数据来自 `/api/live`，无硬编码"进行中"；无真实 dispatch 时作业区不渲染。

## M2 协同与拍板

### ISS-09 Dispatch 模型与并行
- 改动：`Goal 1—N Dispatch`，完成权唯一；重试生成新 dispatch，`attemptOf` 指向旧 id。
- 验收：同 Goal 两个 dispatch 可并行；一个进入 waiting_input 不影响另一个。

### ISS-10 Decision 实体与拍板分级
- 改动：L0 自动 / L1 告知 / L2 拍板；L2 默认拒绝、超时不自动同意、必须带证据；`by` 取服务端会话，Agent 不可代填。
- 验收：无证据的拍板请求发不出；L2 超时保持等待；SuperAgent 无 resolve 权限。

### ISS-11 通知改为待办
- 改动：`views/NotifyView.vue` 分「等你拍板」（带动作与证据链接）与「知会你」；拍板完成后消失，其它入口同步。
- 验收：在对话页拍板后，此处对应项同时消失。

### ISS-12 Git 评审通过作为生产批次前置（可提前单独做）
- 背景：现在 `release.go` 开评审失败只写 `reviewError`，不阻塞发布。
- 改动：生产批次要求关联 PR/MR 评审通过；dev/test 可配置放宽。
- 验收：未评审的单元进不了生产批次；评审通过状态可从 Git 读回核对。

## M3 物化与触达

### ISS-13 对话物化为 backlog / issue
- 改动：复用 `admit` 与需求池入口，创建 item 并与 Goal、Dispatch 互链；意图不清只澄清建 Goal，不建单。
- 验收：对话发起后交付台可见进度；交付台可反跳对话；重复物化不产生重复单。

### ISS-14 飞书复用对话后台
- 改动：机器人回调映射到 Session 与 Decision；消息按六类型降级渲染；`progress` 不推送。
- 验收：飞书内可发起、可拍板；拍板后网页端同步；不新增飞书专属业务逻辑。

### ISS-15 薄 CLI 与 API token
- 改动：`i3 run start/watch/facts`，复用 HTTP 与会话签名，不新造协议。
- 验收：CLI 能完成发起、查看、拍板；权限与页面一致。

## M4 自我进化

### ISS-16 企业规则库与评审台
- 改动：规则四类（口径 / 环境约束 / 操作约束 / 反例），带出处 dispatch，版本化；人审后生效；`views/WorkersView.vue` 增经验卡。
- 验收：Agent 无法写入生效规则；规则变更进哈希链可回滚；prompt 记录规则版本。

### ISS-17 影子作业与对照度量
- 改动：新规则先跑影子 dispatch，复用既有 bucket/rollout；统计一次通过率、返工次数、Unknown 次数、人工干预次数、交付耗时。
- 验收：同一任务可出新旧两版对照；指标无改善时不允许放量。
