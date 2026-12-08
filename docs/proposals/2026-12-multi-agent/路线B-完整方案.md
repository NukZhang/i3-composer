# i3 路线 B 完整方案：SuperAgent + WorkerAgent 的交付班组

日期：2026-12-08 · 基线 `origin/main 164d122`

## 0. 为什么必须改核心模型

i3 现在的轴是**阶段**：生成制品→收敛→提交→测试→构建→打 tag，角色只是落在阶段上的执行标记。`agentexec.Exec.Execute(ctx, agent, input)` 进一个函数、走一遍编排图、返回结果，没有会话、不能插话、不能追问。

多 Agent 协同的轴是**主体**：一群有会话、有工作区的 Agent 同时推进一个目标，阶段只是产物要过的闸。

轴不同，界面怎么画都是流程图。所以本方案动的是领域模型，不是页面。

## 1. 目标与非目标

**目标**：一个意图可以被 SuperAgent 拆给多个 WorkerAgent 并行推进；每个 Agent 有持续会话与独立工作区；人能被叫醒插话；每次作业产出可审计证据；最终仍走既有的门禁、打 tag、发布批次。

**非目标**：不做桌面 IDE、不做分布式 daemon、不取消人工判定、不把治理模型换成 issue 看板。

**三条底线**：账本追加语义与哈希链不变；Unknown（判不了）语义不变；tag 与评审/发布失败解耦不变。

## 2. 领域模型

| 实体 | 职责 | 关键字段 |
| --- | --- | --- |
| Goal | 一个意图，允许尚未拆完 | id、projectId、title、brief、owner、state、budget |
| Dispatch | 一次 Agent 作业，完成权唯一来源 | id、goalId、unitId、stage、agentId、sessionId、worktree、state、dependsOn、attemptOf |
| Session | Agent 的持续会话，可插话可追问 | id、agentId、goalId、transcriptRef、createdAt、lastActiveAt |
| Message | 主体之间、人与主体之间的通信 | id、goalId、dispatchId、kind、body、refs、createdAt |
| Decision | 一次待拍板，含判据与后果 | id、dispatchId、level、question、options、evidence、resolvedBy、resolvedAt、resolution |
| Artifact | Dispatch 的产出 | id、dispatchId、kind、digest、worktreeSHA、diffRef |
| Unit（保留） | 交付单元，降级为 Artifact 的归属与打包单位 | 现有字段不变 |
| Gate（保留） | 判定 Artifact 能否进入交付，不再挂在"流程第几步"上 | 现有四闸 + Unknown |

关系：`Goal 1—N Dispatch`，`Dispatch 1—1 Session`，`Dispatch 1—N Artifact`，`Dispatch 0—N Decision`，`Unit 1—N Artifact`，`Unit → tag → Release` 不变。

SuperAgent 不是新实体，是一个持有 `coordinator` 角色的 Agent：它能创建 Dispatch、读所有 Message、不能自己拍板。

## 3. 账本事实定义

沿用现有 `Store.Append` / `AppendOp`、ETag CAS、哈希链。Goal 与 Dispatch 各一本账，键空间与单元账分离。

```
goal.created            {id, projectId, title, brief, owner}
goal.brief.updated      {id, revision, by}                 // 需求澄清留痕
goal.state.changed      {id, from, to, reason}

dispatch.requested      {id, goalId, unitId, stage, agentId, dependsOn}
dispatch.claimed        {id, sessionId, worktree, baseSHA}
dispatch.progressed     {id, note, artifacts?}             // 心跳式，不写全文
dispatch.completed      {id, outcome, artifacts[], summary}
dispatch.failed         {id, reason, retryable}
dispatch.cancelled      {id, by, reason}

session.appended        {id, dispatchId, seq, kind, ref}   // 转录外置，账本只记指针
message.posted          {id, goalId, dispatchId, kind, body}

decision.requested      {id, dispatchId, level, question, evidence}
decision.resolved       {id, resolution, by, reason}
decision.expired        {id, policy}                       // 仅允许可逆项自动继续

artifact.recorded       {id, dispatchId, kind, digest, worktreeSHA, diffRef}
unit.gate.evaluated     {unitId, artifactId, gates[]}      // Unknown 语义不变
```

约束：
- 转录不整段入账，账本只记指针与 digest，避免账本膨胀。
- `dispatch.completed` 必须带 artifacts；缺证据的 Gate 记 Unknown。
- `decision.resolved` 的 `by` 来自服务端会话，Agent 不能代填。
- 所有重试都是新 Dispatch，`attemptOf` 指向旧 id，旧记录不覆盖。

## 4. 状态机

**Dispatch**：`queued → claimed → running → (waiting_input → running) → succeeded / failed / cancelled`
- `waiting_input` 只挂起本 Dispatch，不阻塞同 Goal 其它 Dispatch。
- 超时策略按 Decision.level 决定：可逆项可自动继续，不可逆项保持等待。

**Goal**：`open → in_progress → blocked / delivering → done`
- `blocked` 表示存在未解决的 L2 Decision；`delivering` 表示 Artifact 进入门禁与发布。

**Unit**：沿用六步，但语义改为"Artifact 的交付闸进度"，不再表示"谁在干活"。

## 5. 与现有模型的兼容

- `BacklogRun` 保留：它是**交付执行**记录；Dispatch 是**主体作业**记录。一个 Dispatch 可以触发一次 BacklogRun，二者用 id 互链。
- 现有单元的六步、打 tag、发布批次、回滚全部不变；变化只是"制品来源"从 codegen 单一路径，扩展为 codegen 与 Dispatch 两条路径。
- 老账本重放：没有 Dispatch 的单元按现有投影走，不回填虚拟 Dispatch。
- 角色权限沿用服务端会话 Cookie 与 Act 集合，越权 403 且不留事实。

## 6. 拍板分级（核心）

| 级别 | 含义 | 默认动作 | 例子 |
| --- | --- | --- | --- |
| L0 自动 | 有客观判据 | 不问，结果入账 | 编译、测试、digest、引用闭合 |
| L1 告知 | 可逆且影响面小 | 先做，事后进通知 | 生成草稿、跑影子 run、建 worktree |
| L2 拍板 | 不可逆 / 判不了 / 越权 | 停下等人，超时不自动继续 | 打 tag、上生产、口径取舍、视觉差异、提权 |

- L2 是**默认拒绝**：没人批就不动，不允许"超时自动同意"。
- L1 可配置为"超时自动继续"，但必须留下 `decision.expired` 事实。
- SuperAgent 可以代 Worker 回答**事实性问题**（如"这个字段在哪张表"），不能代答 L2。
- 每次 L2 必须带证据：差异截图、diff、影响面、可选项。没有证据的提问不允许发出——防止 Agent 把判断成本转嫁给人。

### 6.1 与 Git 评审的分工（不要在 i3 里重造评审）

i3 已有 `unit_review`（打 tag → 推 PR/MR → 读回评审结论），代码改动的正确性评审应继续外包给 Git，**不新增拍板点，也不做应用内 diff 批注**。因此 L2 拆成两半：

| 类别 | 覆盖 | 拍板在哪 |
| --- | --- | --- |
| L2-Git | 代码改动对不对 | Git PR/MR，i3 只读回结论作证据 |
| L2-i3 | 这批产物能不能上、判不了的怎么定、越权能不能批 | i3 内，落 `decision.resolved` |

Git 管不了的三件事：发布判定（批次锁 tag+digest、部署 URL、健康检查、整批回滚）、Unknown 确认（视觉差异、口径取舍需要有人把"判不了"落成"已知"）、权限与凭据（会话角色、gitcred）。

**顺序差异必须认清**：Multica 是"先审后进"（work lands in review, not in main），i3 是"先打 tag 后开评审"，且 `release.go` 里开评审失败只写 `reviewError`、不阻塞发布。所以今天"没评审也能发"。

**由此得到一个优先级很高的小改动**：把"Git 评审通过"作为进入生产批次的前置证据——dev/test 环境可放宽，生产必须。这是把 Git 的拍板真正接进 i3 闸门，而不是另起一套评审。

**为什么不能取消**：i3 的拍板把"谁决定"和"谁负责"绑在一条可审计事实上。取消它，Unknown 只能被当成通过或失败，两者都是撒谎；不可逆动作则变成无人担责。

## 7. 页面

1. **对话工作台（独立页面）**：左栏 Goal 列表与 SuperAgent 卡片，中栏与 SuperAgent 的对话（Worker 动态汇入），右栏 Worker 只读作业面板与 git 基线。页面形态与权限约束见 `对话界面设计.md`。
2. **交付工作台（现有）**：首页在跑面板、构建页阶段作业区（只读 + 跳转对话台）、通知页待拍板；改动点见 `界面微调清单.md`。
3. **交付闸**：单元页六步保留，语义为"这些产物离能交付还差什么"。
4. **经验台**：规则候选、出处 Dispatch、对照指标、批准与回滚。

原则：没有真实 Dispatch 就不显示"协同中"，禁止用动画伪造并行。

## 8. 自我进化接入点

- 每个完成的 Dispatch 产生一条结构化复盘：目标是否达成、返工原因、人工介入点。
- 复盘 Agent 只能产出**规则候选**（口径 / 环境约束 / 操作约束 / 反例），必须带出处 Dispatch。
- 规则生效需人批准（属 L2）；注入时按项目/单元/角色/环境检索，prompt 记规则版本。
- 新规则先跑影子 Dispatch，与老版本对照五个指标：一次通过率、返工次数、Unknown 次数、人工干预次数、交付耗时。
- 红线：Agent 不得自写生效规则；规则变更进哈希链；同版本可复现。

## 9. 分期

| 期 | 内容 | 验收 |
| --- | --- | --- |
| M0 会话与对话页 | Session 实体 + 转录外置 + 独立对话工作台 + 一个真实 CLI Agent 接入 | 能对同一 SuperAgent 追问第二轮，上下文不丢；页面上没有给 Worker 的输入通道 |
| M1 作业与证据 | 容器内 worktree、证据回传、`/api/live`、交付台在跑面板 | 一次交付能给出 diff、命令、worktree SHA |
| M2 协同与拍板 | 同阶段 2~3 个 Dispatch 并行 + Decision 分级 + 通知待办 + 生产批次须评审通过 | 一个提问只挂起自己，其它照常推进 |
| M3 物化与触达 | 对话物化为 backlog/issue、飞书入站出站、薄 CLI | 对话发起的交付项在交付台可见，飞书里能拍板 |
| M4 进化 | 复盘、规则库、影子对照 | 五个指标持续改善，规则可审可回滚 |

期次与 `issues.md` 的 ISS-01 ~ ISS-17 对应。

M0 是硬前提：没有会话，后面全是流程图换皮。

## 10. 风险

- **丢掉确定性**：引入非确定性作业后，闸门必须更严而不是更松；证据缺失一律 Unknown。
- **账本膨胀**：转录外置，只存指针与 digest。
- **拍板疲劳**：L2 只允许三类事，其余降 L1；拍板必须带证据。
- **SuperAgent 越权**：它能拆工不能拍板，权限用现有 Act 集合显式授予。
- **伪协同**：界面状态必须能回溯到 Dispatch 事实，无事实不显示。

## 11. 明确不做

- 不做把执行迁回用户机器的 daemon（服务端执行为的是可复现证据）。
- 不做应用内 diff 批注（评审已在 Git 上）。
- 不做"每步都要人批"的审批流。
- 不做 Agent 自动修改自身提示词。
