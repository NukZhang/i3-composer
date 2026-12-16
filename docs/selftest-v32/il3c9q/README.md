# V5 项目管理增量验收

[操作手册](../../../.agents/skills/i3-pbc/references/v5.md) · [浏览器截图](project.png) · [测试摘录](results.txt)

以 US-01 为基线，依次新增 US-02 名称编辑、US-03 成员名称、US-04 预算明细、US-07 预计完成日期。验收范围限上述字段和操作，不含删除、完整成员生命周期、预算审批或并发冲突自动合并。

1. 在 Composer 仓库执行 `go test ./internal/pipeline -run TestPBCV5 -count=1`。在已预热 Java、Vue、Python 的离线工具链设置 I3_TEST_V5_BUILD=1 可重复流水线的两次测试与构建。测试还核对保留手写代码、缺 AD 接口、重复 Story 和历史迁移漂移。
2. 在独立临时库分别跑新建 MyBatis-Plus 工程、从旧 V4 项目管理样板升级的 JDBC 工程。旧库升级前后均有 A 至 H，预算合计 7550 万元。初次运行时客户端使用默认主机名发现导致断网启动失败，改为显式分配主键后离线复测通过。
3. 按生成工程 RUN.md 装载 fixtures。使用同一轮新数据先执行 tests/e2e/verify.cjs，再从已安装 Playwright 的环境运行本目录 check.cjs。设置 BASE、PASS、CHROMIUM_PATH、SHOT。脚本会写入 PR-026，仅在独立样例工程运行。两个环境均核对过重新打开详情后的值。日期通过 input.value 读取。初版断言按首行定位，新增记录的 UUID 可能排在 A 前，最终按编号选定。
4. 在独立 Redis 用 XLEN 核对四个主题，MySQL 查询 pbc_outbox 记录数。测试没有外部订阅方，未验证消费者幂等。独立容器已清理。
5. 运行 scripts/schema.py 及 --check，校验两次空库重放的结构快照一致。验证生产 JAR 中的迁移摘要和测试资源隔离。

本轮通过 Go 流水线入口和独立应用浏览器验证，未在 8088 创建新工作项，未部署客户环境，未运行 Composer 全套 Playwright 回归。
