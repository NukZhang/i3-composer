---
name: i3-pbc-integration
description: 为 PBC 接入企业 OA、ERP、身份、组织、第三方 API、事件和回调，分析依赖、编写适配器、契约、环境绑定和联调测试。
---
1. 从 pbc.yaml、integrations.yaml 和当前规格定位依赖。先确定提供方、方向、数据归属、权限、必需性、失败影响和责任人。对照该客户实际接口文档，未知状态码、金额单位或签名规则写入待澄清项。禁止凭厂商名猜测协议。
2. 在 contracts/external 或 events、webhooks 维护版本化契约、脱敏样例与字段映射。模块 port 使用业务语义，integrations/<能力>/<提供方> 处理认证、协议和状态转换。模块不可引用厂商类。外部写入在本地事务外发起，先持久化幂等键。验证超时后重试、重复及冲突回调、错误凭据和越权。
3. 维护 integrations.yaml 和 deploy/bindings 下的环境绑定，凭据只存引用。配置发布前验证必选依赖，客户环境禁止模拟地址。使用 python3 scripts/validate-integrations.py 检查清单，执行契约、Mock 和真实联调并分开记录。
4. 在 docs/integrations 记录客户、环境、契约版本、提交、证据和未完成项。无证据标 Unknown，禁止由模拟成功推断生产可用。涉及供应商替换时列出不兼容字段及迁移、补偿方案。
