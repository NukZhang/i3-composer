# PBC V4 新建项目

> **版本提示**：新版研发文档已发布，请优先阅读 [《i3-pbc V5 代码模板 Skill 套件研发使用手册》](../I3_PBC_V5_GUIDE.md)（V5 包含 8 个并列 Skill 目录，新增 `i3-pbc-incremental`，分发打包请使用 V5 手册中的 8 目录命令）。

- [在线阅读操作手册](../../.agents/skills/i3-pbc/references/new-pbc.md) · [离线 HTML](guide.html) · [打印版 PDF](guide.pdf)
- [技能入口](../../.agents/skills/i3-pbc/SKILL.md) · [供应商练习契约](../../.agents/skills/i3-pbc/examples/suppliers.json) · [输入约定](../../.agents/skills/i3-pbc/references/contract.md)

在本仓库根目录打开 Codex 即可使用 `$i3-pbc`。建议先用供应商名录练习。生成的项目包含自己的 Spec Kit、宪法与增量开发技能。已有业务项目请从该项目的规格继续开发。

## 给同事分发

从仓库根目录执行以下命令，将当前提交的七个技能打包到新的临时目录。归档内保留隐藏目录和脚本执行位。把安装包及手册一同交给使用者，按手册第一节安装。

```sh
dest=$(mktemp -d)
git archive --format=zip -o "$dest/i3-pbc-skills-v4.zip" HEAD:.agents/skills \
  i3-pbc i3-pbc-backend i3-pbc-frontend i3-pbc-database \
  i3-pbc-prototype i3-pbc-integration i3-pbc-acceptance
printf '%s\n' "$dest/i3-pbc-skills-v4.zip"
```

维护时以技能目录中的 Markdown 手册为源，同步更新离线阅读版。安装包从已提交源码生成，无需在仓库中维护第二份模板。
