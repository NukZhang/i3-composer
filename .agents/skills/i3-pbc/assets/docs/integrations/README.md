# 企业依赖入口
先看 [依赖清单](../../integrations.yaml)，再从对应条目进入 port、adapter、contract、mapping、callback 和 verification。infrastructure 列出数据库、状态和消息组件。dependencies 只描述外部业务系统。依赖为空表示本次输入未声明企业系统。

[本地绑定](../../deploy/bindings/local/integrations.yaml) 记录环境、提供方、地址、密钥引用和超时。清单与绑定使用 JSON 兼容 YAML。执行 python3 scripts/validate-integrations.py 校验格式和引用。客户绑定独立保管，用 --binding 传文件路径并用 --environment 指定 test、staging 或 production。该检查不探测网络或认证。部署由 Compose 或 Kubernetes 注入，绑定清单不会自行下发。

状态 planned、contract-ready、implemented、blocked、unknown 描述开发阶段。验证单独记录客户、环境、版本、日期、提交、操作和证据，分别标为 mock-verified、integration-verified 或 production-verified，缺失时标 Unknown。禁止把一个客户的结果复制给其他客户。
