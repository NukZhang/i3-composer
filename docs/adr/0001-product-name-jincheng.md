# ADR-0001 产品命名：锦程（智能应用工厂），代码标识暂不改

- 状态：已接受（2026-12-15）
- 决策人：周会（产品 + 研发共同确认）
- 关联：[术语表](../glossary.md) · Gitee #IL2RJI · [README](../../README.md) · [白皮书](../whitepaper.md)

> 本仓库此前没有 ADR 目录。这条按轻量 ADR 模板立下（背景 / 决策 / 理由 / 边界 / 后果 / 后续），
> 以后同类「一次决定、长期生效」的记录沿用 `docs/adr/NNNN-<slug>.md` 编号。

---

## 1. 背景

产品的正式名称此前没有定过，界面、README、白皮书各写一套：

- 顶栏写「i3 构建工作台 · 编辑 → 提交 → 构建 → 交付」（`web/src/App.vue` 顶栏品牌），页面标题写「i3 构建工作台 · 交付治理」（`web/index.html`），对话台写「i3 对话工作台」（`web/src/views/ConversationWorkspace.vue` 的 `document.title`）。以上均指本次改动前的原文。
- 仓库、Go 模块（`github.com/zhangkun/i3-composer`）、二进制（`cmd/i3-composer`）、workflow 名（`i3-delivery`）、交付分支前缀（`i3/<unit>/<commit>`）、会话 Cookie（`i3_sess`）全是 `i3-*`。
- 对外没有一句话能说清「这是什么产品、对标谁」。

周会确定：正式名称「**锦程**」，可称「**智能应用工厂**」或「**智能应用管理平台**」；定位对标 ServiceNow，覆盖应用从规划到运营的全生命周期。

## 2. 决策

1. **产品名统一为「锦程」**，对外说法「智能应用工厂」（需要强调治理时用「智能应用管理平台」）。界面与文档标题一律用「锦程 · 智能应用工厂」，旧名「i3 构建工作台」从界面文案里彻底移除。
2. **代码标识本次一律不改**：Go 模块路径、二进制名、目录名、账本与数据库格式、既有 API 路径保持原样。
3. 术语口径沉淀到 [`docs/glossary.md`](../glossary.md)，界面用词与术语表一致。
4. 代码标识改名**单独开单**评估，不在本次改动里混做。

## 3. 为什么叫「锦程」

- **「锦」是交付物**：企业真正想要的是拿得出手、经得起验收的东西，「锦」对应制品、验收与签字，而不是演示。
- **「程」是过程**：一份 BRD → 交付单元 → 方案/原型/构建/验证 → 打 tag → 批次发布 → 可回滚，这条链本身就是产品。名字里带「程」，等于把「过程可回放」写进品牌。
- **合起来是「前程」的谐音**：客户听到的是「前程」，团队记住的是「交付过程」——同一句话，两个听众各取所需。
- 不含 `i3` / `composer` 这类内部代号，对外不需要解释代号来源；也不与既有开源项目撞名。

曾考虑的替代：「i3 Composer」（= 现状，只是把内部代号翻成英文）、「智能应用工厂」单用（更像能力描述，做产品名太泛）、「交付云」（与真实形态不符，本产品不是 SaaS 云）。都被否掉：要么还是内部代号，要么说不清「交付治理」这层差异。

## 4. 与 ServiceNow 对标的边界

对标的是**定位**（应用全生命周期有治理结构），不是**功能清单**。做与不做写清楚，避免「对标 ServiceNow」被理解成「要造一个 ServiceNow」。

### 做

| 能力 | 本产品的落点 |
|---|---|
| 应用全生命周期的凭据 | 交付单元 + tag + 批次；一次 tag 锁一组制品，批次锁 tag 与 digest |
| 变更可回退 | 批次级整批回滚，不允许只回一半（`store.ReleaseBatch`，`internal/store/releases.go:76`） |
| 验收有签字 | 真人验收台：清单按提交绑定，验过才放行打 tag（`domain.CheckBlock`，`internal/domain/verify.go:77`） |
| 判不了就说判不了 | 门禁三态，能力未接入时输出 `Unknown`，不画绿勾（`domain.Gate.Unknown`，`internal/domain/gates.go:14`） |
| 可审计的事实流 | 只追加、哈希链、可重放的事实账本（`store.Fact`，`internal/store/facts.go:218`） |
| AI 参与生产但不代替签字 | 平台员工执行，人只在代码评审与生产发布上拍板 |

### 不做

| 不做 | 为什么 |
|---|---|
| ITSM / 工单 / 事件管理 / CMDB | ServiceNow 的主战场，与本产品的「应用交付」只共享词汇，不共享数据模型 |
| 自研模型与 harness | L1 模型、L2 harness 接进来复用，只自研 L3 编排与 L4 工作台（见 `web/src/views/TechView.vue` 的分层说明） |
| 在仓库内重造代码评审 | 代码评审外包给 Git 平台的 PR/MR，本产品只读回结论 |
| 多租户 SaaS、计费、市场 | 当前是单实例交付工具；商业化形态另议 |
| 视觉比对之外的人工评审平台 | 视觉比对接入前，原型还原一律判「判不了」，不造替代流程 |

## 5. 为什么代码标识本次不改

代码标识是**契约**，不是**品牌**。改名会同时触碰下面这些不能在一个文案 PR 里验证的东西：

| 标识 | 位置 | 改名的连带影响 |
|---|---|---|
| Go 模块 `github.com/zhangkun/i3-composer` | `go.mod:1`，全仓 import | 所有 `internal/*` 与 `deploy/*` 的 import 全要改；外部引用方无法平滑过渡 |
| 二进制 `cmd/i3-composer` | `cmd/i3-composer/` | 部署脚本、镜像名（`deploy/ssh-sit`、`deploy/feishu-pilot/start-app.sh`）、运维文档同时失效 |
| Dapr 应用 ID `i3-composer` 与状态键前缀 | `docker-compose.yml:34`（`--app-id=i3-composer`）、`components/statestore.yaml:21`（`keyPrefix`） | 改名等于换 actor 类型与状态键前缀，历史 workflow 状态读不回来 |
| workflow 名 `i3-delivery` | `internal/wf/types.go:139`（`NameDelivery`），`WORKFLOW_NAME` 默认值 | 改名后旧实例无法续跑，进行中的交付会卡死 |
| 交付分支 `i3/<unit>/<commit>` | `web/src/storyDag.js:261` 等 | 已推到 Git 的交付分支与 PR/MR 链接全部指向旧前缀 |
| 会话 Cookie `i3_sess` | `internal/bff/session.go:105` | 改名会让所有已签发会话立即失效 |
| 账本键前缀 `dapr.internal.default.i3-composer.*` | Redis | 换前缀 = 找不到历史账本 |
| API 路径 `/api/*` | `internal/bff` | 虽不含品牌名，但同时改动会扩大回归面 |

结论：**先改人说得出的话（界面、文档），后改机器认得的名字（标识）。** 两类改动混在一个 PR 里，出了问题无法判断是文案还是契约导致的。

## 6. 后果

- 正面：界面、README、术语表口径一致；对外能用一句话说清产品是什么、不是什么；后续接运营/蓝图模块时有统一用词。
- 负面：**「锦程」与 `i3-composer` 会长期并存**。新同事看到仓库名与界面名不一致会困惑，因此 README 开头与术语表都显式说明了两者关系。
- 风险：如果只改界面不改代码，搜索「i3」仍会命中大量标识——这是预期的，不是遗漏。

## 7. 后续（单独开单，不在本 ADR 实施）

1. **模块路径与二进制改名**：评估 `github.com/<org>/jincheng` + `cmd/jincheng`，需要一次全仓 import 重写、镜像与部署脚本同步、以及外部引用方的迁移窗口。
2. **Dapr 应用 ID / workflow 名 / 账本前缀迁移**：需要「双写 + 回放校验」方案，保证在途 workflow 与历史账本能读回；在此之前不改。
3. **交付分支前缀**：`i3/<unit>/<commit>` → 新前缀必须同时保留旧前缀的读取路径，否则历史评审链接失效。
4. **Cookie 名**：`i3_sess` 改名需要一次性重签所有会话，安排在低峰期。
5. **对照表**：改名落地前，术语表补一张「旧标识 → 新标识」映射，供运维与外部对接方核对。

## 8. 本次改动的验证

- `web/test/productName.test.mjs`：断言页面标题含「锦程」、顶栏品牌为「锦程」、源码里不再出现「i3 构建工作台」。
- `go vet ./...`、`go test ./...`、`npm --prefix web test`、`npm --prefix web run build` 全部通过（结果见 PR 描述）。