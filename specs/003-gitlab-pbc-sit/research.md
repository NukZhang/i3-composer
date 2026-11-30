# 设计依据 · PBC 远端 SIT

## 从 i3 已验收提交选取源码

- **决定** 按锁定提交对应的 CODE 制品版本导出完整源码树，保持每个文件的字节和相对路径。受信 CI 资料位于源码边界之外。
- **依据** `internal/bff/release.go` 现有批次锁定 tag、i3 提交和 digest。 `internal/wf/activities.go` 的 `codeFiles` 从指定提交查找 CODE 制品。构建摘要可追溯原构建，源码身份由冻结 CODE 版本与导出文件共同证明。
- **取舍** 当前工作区、最新 CODE 草稿和重新生成的文件都会使外部发布脱离打 tag 时验收的交付物。

## 管理提交、流水线和回执

- **决定** 使用预置私有项目和操作专属 ref，通过 GitLab API 记录 SHA、流水线 ID 及作业证据。按操作 ref 和预期 SHA 恢复缺少触发响应的执行，优先用已持久化 ID 继续查询。
- **依据** GitLab Commits API 可以在创建分支引用时写入多文件，Pipelines API 用 ref 启动并按 ref、SHA 或 ID 查询，Job Artifacts API 可按作业 ID 读取实际回执。 [Commits API](https://docs.gitlab.com/api/commits/)、[Pipelines API](https://docs.gitlab.com/api/pipelines/)、[Job Artifacts API](https://docs.gitlab.com/api/job_artifacts/)。
- **取舍** 同一可写分支的最新流水线和 job 最新制品会被后续发布覆盖。操作专属 ref 加核对 SHA，能将某一回执绑定到单个批次。遇见响应未知与竞态时先查询并核对，不凭空登记成功。

## 通过可信部署作业交付 Docker 镜像

- **决定** Runner 执行真实 Go 测试和编译，部署作业只取对应成功构建的二进制和元数据。目标机使用只读部署定义构建镜像，通过受限 SSH 接入，由目标侧核对操作和文件摘要后执行 Docker 切换。
- **依据** 当前未启用 GitLab Container Registry。GitLab 作业制品支持跨阶段交付，部署作业可对同一个资源串行。 [GitLab 作业制品](https://docs.gitlab.com/ci/jobs/job_artifacts/)、[GitLab 资源组](https://docs.gitlab.com/ci/resource_groups/)。
- **取舍** 目标构建镜像不依赖新增 Registry 服务。分离租用测试计算与持有部署凭证的作业，确保 PBC 源码的测试/构建环境无法取得部署凭证。

## 固定入口和历史批次

- **决定** 为远端目标配置固定公网入口。先证明候选健康，切换后再次校对实际运行版本和镜像身份。以历史成功批次的镜像与来源发起新的回滚批次，并沿用兼容数据卷。
- **依据** 在固定地址执行普通存活检查只证明有服务。批次在线必须核对当前运行与锁定身份。
- **取舍** 候选应和现行实例隔离试运行，再验证真实入口。回滚需要精确历史运行身份和目标兼容证据，仅停止当前实例不能恢复上一成功版本。
