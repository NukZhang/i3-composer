# i3 多 Agent 改造方案包

日期：2026-12-08 · 基线 `origin/main 164d122`

## 用法

按 `issues.md` 逐条提 issue 即可。每条含改动位置、验收标准与期次；设计依据在下面三份文档里。

| 文件 | 内容 | 何时看 |
| --- | --- | --- |
| `issues.md` | 17 条可提交 issue，M0–M4 | 提 issue、排期 |
| `路线B-完整方案.md` | Goal / Dispatch / Session / Message / Decision / Artifact 领域模型、账本事实、拍板分级、风险 | 评审后端模型 |
| `对话界面设计.md` | 独立对话工作台、SuperAgent 唯一对话主体、Worker 只读、两工作台互通 | 评审对话页 |
| `界面微调清单.md` | 现有页面 7 处调整，含文件与行号 | 改交付台 |
| `prototype-workspace.html` | 对话工作台可点原型，深浅主题 | 对齐交互与样式 |

## 已确认的决策

1. 总理念：能 AI 自动执行的绝不阻塞等人，人只在代码评审（Git PR/MR）与部署（生产批次）上决策。
2. 走路线 B：新增 Goal / Dispatch / Session 等一等实体；Unit 六步保留但降级为 Artifact 的交付闸；tag、批次、回滚、哈希链不动。
3. 拍板必须存在但分级：L0 自动、L1 告知、L2 拍板（不可逆 / 判不了 / 越权）。代码评审外包给 Git，不在 i3 重造。
4. 对话工作台是**独立页面**，不进模块导航，只继承样式；对话主体只有 **SuperAgent**，Worker 对人只读、由 SuperAgent 调度。
5. 飞书复用对话台后台，不做独立原型与业务逻辑。
6. 自我进化落在人可审的规则资产上，Agent 不得自写生效规则；新规则先影子对照再放量。

## 样式约束（改造必须遵守）

**只用 `web/src/styles/app.css` 里已有的 token 与组件类，不引入新配色、新字体、新组件库。**

- 主题：默认深色，`body.light` 为浅色。新页面两套都要正常，原型已带切换。
- 主色：`--accent` / `--accent-deep2`（橙），主按钮用 `.btn.primary` 的渐变写法。
- 语义色：成功 `--ok`、警告 `--warn`、错误 `--err`、信息 `--info`，软底色用 `--bg-*-soft*` 系列。
- 文本层级：`--tx-0` 正文、`--tx-7` 次要（`.muted`）、`--tx-10` 更弱。
- 组件：卡片 `.card`（圆角 10、`--bg-card`、`--line-c`）、标题行 `.ch`、标签 `.tag` + `.t-ok/.t-warn/.t-info/.t-gray`、侧栏行 `.trow`、按钮 `.btn`。
- 字体：`13px/1.55 -apple-system, "PingFang SC", "Microsoft YaHei"`；等宽用 `"SF Mono", Menlo, Consolas`。
- 原型中的色值就是从 `app.css` 抄的，可直接对照。

## 落地顺序

M0（ISS-01~04）先做会话与对话页 → M1（ISS-05~08）作业与证据 → M2（ISS-09~12）协同与拍板 → M3（ISS-13~15）物化与飞书 → M4（ISS-16~17）进化。

**ISS-12（生产批次须评审通过）与路线 B 无依赖，可立即单独做。**

M0 是硬前提：没有可持续会话，后面的协同与界面都会退化成流程图换皮。
