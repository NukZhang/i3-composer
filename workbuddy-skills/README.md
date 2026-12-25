# 锦程 WorkBuddy Skill 套件

本目录包含 3 个面向业务、产品与测试同学的 WorkBuddy 专职 Skill，配合锦程（i3 Composer）平台级 MCP 连接器，实现零 ID、纯自然语言的 **BRD / PRD / AT 规范整理、自动体检与草稿推送**：

- `i3-brd-composer`（v2.1.2）：项目级标准 BRD 整理、1.1.1 业务域规模门禁、零告警体检与推送
- `i3-prd-composer`（v1.1.0）：交付单元（PBC）级 PRD 整理、5 节规范体检与草稿推送，回执附 PBC 详细 AD 直达入口
- `i3-at-composer`（v1.1.0）：交付单元（PBC）级 AT 验收标准整理、自动规避三大解析陷阱并推送，回执附 PBC 详细 AD 直达入口

---

## 1 分钟上手

### 第 1 步：在 WorkBuddy 配置锦程 MCP 连接器
1. 打开锦程工作台 **「配置 → MCP 接入」**，选择环境并点击 **「生成令牌」**，复制配置片段。
2. 将配置写入本机 `~/.workbuddy/mcp.json`（示例）：
   ```json
   {
     "mcpServers": {
       "jincheng": {
         "type": "http",
         "url": "http://127.0.0.1:8080/mcp",
         "headers": {
           "Authorization": "Bearer <你的 MCP 访问令牌>"
         }
       }
     }
   }
   ```
3. 在 WorkBuddy **「连接器 → 自定义连接器 → MCP 服务管理」** 找到 `jincheng` 并点击 **「信任」** 启用。

### 第 2 步：一键安装 Skill 套件
解压从锦程「配置 → MCP 接入 → 下载 Skill 套件」获得的 `i3-workbuddy-skills.zip`（或直接进入本目录），执行：

```bash
chmod +x install.sh
./install.sh
```

脚本仅幂等安装/更新 `i3-brd-composer`、`i3-prd-composer`、`i3-at-composer` 到 `~/.workbuddy/skills/`，不会触碰你已有的其他 Skill。

### 第 3 步：在 WorkBuddy 一句话开用
- **推项目 BRD**：`把当前目录的业务方案整理成标准 BRD，按设备与物联域、能碳管理域划分并推到「智慧园区」项目`
- **推单元 PRD**：`把这份文档整理成 PRD 推到「智慧园区」的「设备与物联域」`
- **推单元 AT**：`把这份测试用例表整理成锦程 AT 并推到「智慧园区」的「设备与物联域」`
- **沿用上次目标**：首次确认项目和交付单元后，后续可直接说 `帮我更新一下这份 PRD 草稿并推送到锦程`

> 所有推送操作均只生成**草稿版本**，不会自动新建项目/单元，也不会代人确认或接受；推送完成后按回执链接打开锦程页面点击「提交确认 / 接受此草稿」，再继续前往生成 PBC 详细 AD。
