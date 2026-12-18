# AD 授权账本：版本、授权、CAS 与回退（P6）

对应 Gitee `#IL48ZS` T6。本阶段只做**授权的账本语义**：授权事实、授权闸、编辑即清授权、
回退、ETag/CAS 与构建锁定授权快照。工作台界面（P8）、架构师 Skill（P9）、评测（P10）
都不在这里。工作台只读这几个接口，不做页面。

代码位置：

| 件 | 位置 |
|---|---|
| 授权事实、授权判定、回退、撤销判定（纯函数） | `internal/domain/ad_authorization.go` |
| 授权事实的重放 | `internal/store/ad_authorizations.go` |
| 授权 / 撤销 / 回退接口与 ETag/CAS | `internal/bff/ad_structure.go` |
| 构建输入读授权版本 | `internal/wf/activities.go`（`generationInput`）、`internal/wf/types.go` |
| 追溯链带授权信息 | `internal/domain/ddd_generation.go`（`ContractRef`） |

## 1. 授权是独立事实，不是 `Confirmed` 上的旗子

`ADContract.Confirmed` 只回答「人确认过这份设计」。它回答不了「这一版、这一份内容、
这个范围，能不能拿去生成代码」。合成一个布尔之后，撤销授权就只能改写已确认状态，
那等于把「人确认过」这件事本身抹掉。

所以授权落成两条**只追加**的事实，写在单元自己的账本上（与 AD 版本线同一本账）：

| 事实 | 载荷 | 说明 |
|---|---|---|
| `ad.authorization.granted` | `domain.ADAuthorization` | 单元、AD 版本、内容摘要、范围、人、时间、模型、规范版本、`grantId` |
| `ad.authorization.revoked` | `domain.ADAuthorizationRevocation` | `grantId`、版本、摘要、who/when/reason、`auto`（是否因编辑/回退自动撤销） |

`GrantID` 形如 `ADG-<unit>-<n>`，`n` 取该单元已有授权事实数 + 1：重放确定、不读时钟；
撤销之后再授权自然换号。

**重放确定**：`store.ProjectADAuthorizations` 按账本顺序收集两条事实，
`domain.EffectiveADAuthorization` 取**最后一条未被撤销**的授权。撤销按 `GrantID` 匹配，
不改写原授权。审计视图 `ADAuthorizationHistory` 把被撤销的授权也留着，带标记与原因。

**旧账本不变**：`View` 的形状一个字段都没加（授权投影是非导出字段 `adAuth`，
随 `Project` 一起算、不进 JSON），既有的 golden 用例（`ad_structure_test.go`、
`ad_design_model_test.go`）原样通过。

## 2. 授权闸：只有授权的版本能当构建输入

`domain.ADAuthorizationOf(unit, versions, grants, revocations)` 读出「当前有效授权」，
判定顺序每一步都有稳定 code：

| 结论 | code | 含义 |
|---|---|---|
| 未授权 | `AD_AUTHORIZATION_REQUIRED` | 严格口径下没有有效授权（从未授权或最后一条被撤销） |
| 版本缺失 | `AD_AUTHORIZATION_VERSION_MISSING` | 授权指向的 AD 版本在账本里不存在 / 没有结构 |
| 内容变更 | `AD_AUTHORIZATION_CONTENT_CHANGED` | 授权记的摘要与当前结构对不上（原因文案「授权内容已变更」） |
| 闸不放行 | `AD_AUTHORIZATION_GATE_BLOCKED` | 被授权的结构按**今天的**规则过不了 `authorize` 闸 |
| 未确认 | `AD_AUTHORIZATION_NOT_CONFIRMED` | 授权目标结构未确认（确认与授权是两步） |
| 记录不全 | `AD_AUTHORIZATION_INCOMPLETE` | 授权/撤销缺 who/when/digest/grantId/reason |
| 撤销对不上 | `AD_AUTHORIZATION_GRANT_UNKNOWN` | 撤销指向的 GrantID 不是任何一条授权（只提示） |
| 范围非法 | `AD_AUTHORIZATION_SCOPE_INVALID` | `scope` 只认 `pbc:<id>` |

`domain.WithADAuthorization(resolution, state)` 把结论挂到「以谁为准」上：已确认但
**未授权**的结构不再当权威——它移进 `Draft`、权威回退 Markdown，`Reason` 写明是哪种
未授权。`ADResolution.Authorization`（omitempty）是页面与生成侧共用的那一份结论。

摘要校验是这里的硬要求：授权记的是**内容摘要**（`domain.ADStructureDigest`），
读取时重算**这一版结构快照**的摘要再比对。只比版本号不够——历史账本里有同号条目，
同一版本号下的内容也可能被改过。

摘要口径：先 `Normalize` 再渲染，并**排除盖章与来源版本**（整份的
`confirmed/confirmedBy/confirmedAt`、对象级 `confirmedBy/confirmedAt`、`extractedFrom`）。
理由：盖章回答「谁在什么时候确认的」，不是设计内容；把它们算进摘要会让「确认之后按
同一份正文重新抽取」也判成内容变更并误撤销。`decisionStatus` 仍算内容（它表达对象级
设计决策）。

### 迁移口径（旧单元不被一刀切死）

没有任何授权/撤销事实的单元，按「已确认即视为已授权（`source=legacy`）」处理；
生成输入同时带 `legacyAuthorization: true`。一旦该单元出现过**任意一条**授权或撤销事实，
就严格按新口径。

这条口径的理由与代价都写在用例里：

- 旧账本重放字节不变，既有单元继续能生成（`TestGenerationInputLegacyAuthorization`）；
- 迁移口径不是永久的：内容一旦被改（或回退），服务端追加一条撤销事实，指向合成的
  `ADG-<unit>-legacy`，这个单元从此进入严格口径，必须重新授权
  （`ADRevocationForContentChange`）。

## 3. 编辑即清授权（不改历史）

`PUT /api/artifacts/ad-structure` 的 `extract` / `confirm` 落出一版结构后：

- 若当前有效授权的摘要与新结构摘要不同 → 同一笔写入里追加一条
  `ad.authorization.revoked`（`reason=content-changed`、`by=操作人`、`auto=true`）；
- 撤销事实与新版结构**共用一次 head CAS**（`AppendCondition.Before`）：读者要么看到
  旧结构 + 旧授权，要么看到新结构 + 已撤销授权，不会读到「新内容还挂着旧授权」；
- **不清除任何历史**：旧授权事实照旧可读、可比较；被撤销的授权带原因留在审计视图里。

内容没变（例如只改正文散文、重新抽取得到同一份结构）时不撤销。

## 4. 回退产生新版本并要求重新授权

`POST /api/artifacts/ad-structure/rollback`，请求体 `{"from": "<历史版本>", "expected": ...}`：

- 把目标历史版本的结构**复制成一版新版本**（新的 `V`，`Note` 默认「回退自 AD <from>」）；
  历史版本一个字节都不改；
- 回退出来的新版本**必然未授权**：不继承被回退版本的授权；若当前还有有效授权，同一笔
  写入里追加撤销（`reason=rollback`）；响应里 `authorized: false`；
- 回退也要过闸：目标历史版本的结构按**今天的**规则过 `authorize` 闸，过不了就 400 并
  给出 `code @ path`；「当时能过、现在就能过」是错的。

## 5. ETag / CAS 与并发冲突

三个写接口（`/authorize`、`/authorize/revoke`、`/rollback`）与既有的
`PUT /ad-structure` 都做两道前置条件：

1. **前置条件**：`If-Match` 头或 `expected` 字段，两者都认。
   - `If-Match` 是标准 HTTP 写法（接受带引号的 ETag；`*` 表示不校验）；
   - `expected` 是仓库既有写接口的写法；
   - 两者都给时以 `If-Match` 为准；
   - 值可以是**完整 ETag**，也可以是**只给版本号**（旧客户端：授权写不改变版本线，
     不该被判成冲突）。
2. **账本 CAS**：`store.AppendCondition{AfterSeq: v.Seq}`。前置条件通过之后再有人插队，
   账本 CAS 兜底。

ETag 形如 `1.0.3@<结构摘要前 12 位>#<授权写次数>`：

- 版本号：这一版 AD；
- 结构摘要：这一版结构的**内容**（同 `ADStructureDigest`）；
- 授权写次数（授权 + 撤销事实数）：授权不产生新 AD 版本，只靠前两段区分不了
  「授权前 / 授权后」。

读接口（`GET /ad-structure`、`GET /ad-structure/version`）返回 `etag`。冲突统一回 409：

```json
{
  "code": "AD_STRUCTURE_CONFLICT",
  "error": "AD 已更新到 1.0.3@ab12cd34ef56#2（你看到的是 1.0.3@ab12cd34ef56#1），请刷新后重试",
  "expected": "1.0.3@ab12cd34ef56#2",
  "version": "1.0.3",
  "retryable": true
}
```

两个并发写只有一个成功；失败方**不留下半份状态**——授权/撤销/回退都是单条
`Append`（回退时结构与撤销共用一次 CAS），没有「写了一半」的中间态
（`TestADAuthorizeConcurrentWritesOnlyOneWins`、`TestADWriteRequiresCAS`）。

## 6. 构建锁定授权快照

`generationInput`（`internal/wf/activities.go`）不再从 `vs[len(vs)-1]` 取最新 AD，而是：

1. 用 `ADAuthorizationOf` 读出当前有效授权；
2. 取授权指向的**那一版**（不是最新版）；
3. 把 `ADVersion`、`ADAuthorization`（含 `grantId`/`digest`/`scope`）带进
   `GenerationInput`；迁移口径时带 `legacyAuthorization: true`；
4. `ContractRef.GrantID` / `Digest` / `Scope` / `Legacy` 记进代码版本的追溯引用。

于是「授权之后又编辑出一版未授权的 AD」时，生成仍然读被授权那一版
（`TestGenerationInputUsesAuthorizedVersionNotLatest`；旧行为会读最新版，拿到未授权内容）。

### 未授权时构建的行为

「读被授权那一版」只解决「有授权时读哪一版」。没授权时**必须拒绝生成**，不能把
`ADContract` 置空、回退到 AD 正文继续跑——那样撤销/编辑之后构建照跑，读的还是最新
未授权内容，「只有授权的版本才能作为构建输入」就是一句空话（PR !233 复核缺陷二）。

口径按口径类别分开：

| 口径 | 判据 | 生成行为 |
|---|---|---|
| 严格口径 | 该单元**出现过**任意一条授权/撤销事实 | 当前未授权 → **拒绝**，`code` 原样带出（`AD_AUTHORIZATION_REQUIRED` / `AD_AUTHORIZATION_CONTENT_CHANGED` / `AD_AUTHORIZATION_GATE_BLOCKED` 等）；回退 AD 正文不是选项 |
| 迁移口径 | 一条授权/撤销事实都没有 | 照旧允许；有可用结构时带 `legacyAuthorization: true`，没有结构时按 AD 正文生成 |

拒绝落在两处，任何一处都足以拦住：

- `GenerationInput.AuthorizationBlock`（`domain.ADGenerationBlock`）：`GenArtifacts` 与
  `Converge` 两个 Activity 拿到它直接回 `OK=false`，一个制品都不产出；
- 执行侧自检 `authorizationRefusal`：`pipeline.Code` / `Doc` / `JavaStoryCode` 自己拒绝，
  不依赖上游记得先看一眼。

判据由 `ADAuthorizationState.Migration` 区分（「账本里一条授权/撤销事实都没有」），
不用 `Legacy`：旧单元即使没有可用的结构化契约（`Legacy=false`）也仍按 AD 正文生成，
这是既有路径，不能被授权闸拦死。

用例：`TestGenArtifactsRefusesWhenAuthorizationRevoked`、
`TestGenArtifactsRefusesWhenAuthorizationContentChanged`、
`TestGenArtifactsAllowsLegacyUnitWithoutAuthorizationFacts`、
`TestCodeAndDocRefuseUnauthorizedAD`。

## 7. 授权取代与撤销语义

**只有最近一条授权算数。** 同一版可以被连续授权多次（接口不拦），后一次授权天然取代
前一次：

- `EffectiveADAuthorization` 只取账本里**最后一条**授权；它被撤销就返回未授权，
  **不再往前扫**；
- 撤销按 `GrantID` 匹配，不改写原授权事实；
- 审计视图（`grants`）里更早的授权标 `superseded`（`supersededBy` 记被哪条取代），
  被撤的那条标 `revoked`（带原因与 who/when），历史一条不删；顺序按账本序号
  （`ADG-x-9` 在 `ADG-x-10` 之前），不按字典序。

为什么不是「最后一条未被撤销的」：那会让最常见的路径——授权、发现不对再授一次、
然后撤销——失效。撤销的是 `ADG-x-2`，循环回头把 `ADG-x-1` 当成仍然有效，单元依旧
「已授权」，可以直接构建（PR !233 复核缺陷一）。

用例：`TestADAuthorizationLastGrantOnly`、
`TestADRevokeAfterSecondGrantLeavesUnitUnauthorized`。反证：把
`EffectiveADAuthorization` 改回「继续往前找」→ 两条都红。

## 8. 接口一览

| 方法 | 路径 | 作用 |
|---|---|---|
| `GET` | `/api/artifacts/ad-structure` | 结构视图：`resolution`、`authorization`、`grants`（审计历史）、`etag` |
| `GET` | `/api/artifacts/ad-structure/version?v=` | 某一版的结构与**按版本**的授权结论 |
| `PUT` | `/api/artifacts/ad-structure` | 抽取 / 确认；内容变了自动撤销授权 |
| `POST` | `/api/artifacts/ad-structure/authorize` | 授权（`adVersion` 默认最新版，`scope` 只认 `pbc:<id>`） |
| `POST` | `/api/artifacts/ad-structure/authorize/revoke` | 撤销（可点名 `grantId`，默认当前有效授权） |
| `POST` | `/api/artifacts/ad-structure/rollback` | 回退复制成新版本 |

`GET /ad-structure` 的 `authorization` 以**最新一版**为对象（和构建输入同一条判据：
最新版没被授权就是没被授权）；`activeAuthorization` 是「当前有效授权指向哪一版」
（构建实际读的那一版）。两者不同时，页面能同时说清「构建读的是 1.0.1」与「你看的
1.0.2 未授权」。`GET /ad-structure/version` 的 `authorization` 以**点开的那一版**
为对象（`ADAuthorizationFor`）。

## 与 P5 的边界

- 四道闸的筛选语义**一个字没改**，只调用：
  `ValidateADDesignForGate` / `GateBlockingIssues` 原样复用；
- 授权闸的阻断项用 `domain.ADAuthorizationBlocking` 取——`GateBlockingIssues` 按
  `Blocks` 判，再补 `severity=block`，因此「阻止授权的待确认问题」同样拦住授权；
- 不改 `internal/wf/design.go` 的编排；不做页面、Skill 与评测。
