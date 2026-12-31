# Ginloop WorkBuddy Skill 套件

本目录包含 **5 个**面向业务、产品、交互与测试同学的 WorkBuddy 专职 Skill，配合 Ginloop（原 i3 / 锦程）平台级 MCP 连接器（共 14 个工具），实现零 ID、纯自然语言的 **BRD / PRD / AT / 交互原型校验推送与整项目设计目录批量同步**：

- `i3-brd-composer`（v2.1.2）：项目级标准 BRD 整理、1.1.1 业务域规模门禁、零告警体检与草稿推送
- `i3-prd-composer`（v1.1.0）：交付单元（PBC）级 PRD 整理、5 节规范体检与草稿推送，回执附 PBC 详细 AD 直达入口
- `i3-at-composer`（v1.1.0）：交付单元（PBC）级 AT 验收标准整理、自动规避三大解析陷阱并推送，回执附 PBC 详细 AD 直达入口
- `i3-proto-composer`（v1.0.1）：交付单元（PBC）级 HTML/图片/PDF 原型离线预检（含本地相对静态资源只读内联与提醒）、上传交付与原型页/详细 AD 直达回执
- `i3-project-sync`（v1.0.0）：整项目设计目录只读扫描、本地文件 ↔ 项目/PBC 映射确认表（确认前 0 写入）与按两段式 AD 顺序分步批量导入编排器

---

## 1 分钟上手

### 第 1 步：在 WorkBuddy 配置 Ginloop MCP 连接器
1. 打开 Ginloop 工作台 **「配置 → MCP 接入」**，选择环境并点击 **「生成令牌」**，复制配置片段。
2. 将配置写入本机 `~/.workbuddy/mcp.json`（示例；存量已配置 `"jincheng"` 连接器的用户无需修改，继续完全兼容）：
   ```json
   {
     "mcpServers": {
       "ginloop": {
         "type": "http",
         "url": "http://127.0.0.1:8080/mcp",
         "headers": {
           "Authorization": "Bearer <你的 MCP 访问令牌>"
         }
       }
     }
   }
   ```
3. 在 WorkBuddy **「连接器 → 自定义连接器 → MCP 服务管理」** 找到 `ginloop`（存量配置为 `jincheng`）并点击 **「信任」** 启用（载入全部 14 个工具）。

### 第 2 步：一键安装 Skill 套件
解压从 Ginloop「配置 → MCP 接入 → 下载 Skill 套件」获得的 `i3-workbuddy-skills.zip`（或直接进入本目录），执行：

```bash
chmod +x install.sh
./install.sh
```

脚本仅幂等安装/更新上述 **5 个** Ginloop 官方 Skill 到 `~/.workbuddy/skills/`，不会触碰你已有的其他 Skill。

### 第 3 步：在 WorkBuddy 一句话开用
- **整目录扫描同步**：`扫描 /path/to/设计目录，列出映射到「智慧园区」项目的清单并等我确认后再导入`
- **推项目 BRD**：`把当前目录的业务方案整理成标准 BRD，按设备与物联域、能碳管理域划分并推到「智慧园区」项目`
- **推单元 PRD**：`把这份文档整理成 PRD 推到「智慧园区」的「设备与物联域」`
- **推单元 AT**：`把这份测试用例表整理成 Ginloop AT 并推到「智慧园区」的「设备与物联域」`
- **推单元原型**：`把这个 HTML 原型校验并推到「智慧园区」的「能碳管理域」`
- **沿用上次目标**：首次确认项目和交付单元后，后续可直接说 `帮我更新一下这份原型并推送到 Ginloop`

> 所有推送操作均只生成**草稿版本 / 交付原型草稿**，不会自动新建项目/单元，也不会代人确认或接受；推送完成后按回执中的完整 `http(s)://...` 链接打开 Ginloop 页面复核确认，再前往生成或更新 PBC 详细 AD。
