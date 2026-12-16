# 预算增量整改实测

输入为 8088 项目管理 V5 的 US-04 提交 1.0.5。原版测试 12/12，但评审发现缺少契约错误码和稳定控件定位。在原提交的文件映射上重放同一冻结契约，升级 Controller、Vue、OpenAPI、测试及变更记录，保留原迁移。离线 Java 测试 12/12，独立 MySQL 和 Redis 均为本轮新建的临时容器。

按样板 RUN.md 初始化 fixtures 后，在已安装 Playwright 的环境配置 BASE、PASS、CHROMIUM_PATH 和可选 SHOT，执行 [amount.cjs](amount.cjs)。此脚本只用于干净的本机样板，会向 A 录入两笔明细。负数、小数、整数溢出、数字字符串、null、缺失字段和空请求均返回 400 与 INVALID_ALLOCATION_VALUE。两笔合法输入 100、42，重新打开页面核对合计 142，项目主表预算仍为 1280。见[截图](amount.png)和[日志](results.txt)。

另用 TestPBCV5 在断网工具链中运行全部五条 Story，验证 JDBC 和 MyBatis-Plus，含日期格式错误、无效日期和数组输入。未验证远端客户部署。
