# IL2GM8 Java/Vue Story 生成专项

本轮基于 main 的 7532f79。原始输入和准入拆分版均从隔离账本调用 GenArtifacts。仓库仅保留合成数据、测试脚本与脱敏结果。

## 实测结论

- [原始材料](evidence/original.log)和[拆分五条条件](evidence/split.log)均无专用 JSON，分别通过 6/6 真实 Maven 测试并打出可运行的离线 JAR。没有调用外部模型。
- [原件生成的应用](evidence/original-browser.log)使用 MySQL 8.4.13 专属临时库，手动应用生成的迁移，注入 6 条合成记录。Chromium 核对登录、身份、请求、六列 DOM 与数据库夹具。R-02 和 R-03 可读全部，R-01 登录成功后读清单被拒，匿名 401。切换角色清除原有数据。见[正常](evidence/original-R-02.png)、[拒绝](evidence/original-R-01.png)、[空表](evidence/original-R-03-empty.png)。
- [普通资产、供应商故事](evidence/plain.log)各自按业务生成，资产范围从团队改为区域，同步更换断言。三次分别为 4/4。另见[跨域和存量场景](evidence/browser.log)与[故意写错权限期望后 5/6 的负例](evidence/offline.log)。
- [工作项事实](evidence/gate.log)覆盖材料漂移、错模板以及真实测试通过后评审拒绝。错误模板没有写源码或测试结果。评审使用固定拒绝结论，两种阻断均无构建和标签。ItemView 读取 item.blocked 展示原因，本轮未从线上工作台点单。
- [工作台签名预览对照](evidence/preview.log)使用合成业务 JAR。应用同源入口可查。工作台预览换票成功，现有代理过滤应用凭据，身份、清单返回 401。未放宽代理隔离。签名及登录态仅在进程及当前页面内有效。
- 只覆盖阶段只读清单。清单表承载已发起记录，未接入外部事件或草稿写入。本轮未执行客户环境发布、线上模型评审或整套产品验收。13 项保留待验，不能由本轮测试数推导。

## 生成入口和材料

开发页普通 Story 的直通执行从 `internal/wf/activities.go` 进入。生成期按发起游标回放所选 Story、验收条件、PRD、AD、原型导入记录及 AT。提交的业务源码随附 `docs/story-inputs/` 中的版本、输入摘要、文件摘要和用例名。人工维护的源码遵循既有保护规则。

`internal/pipeline/java_story.go` 先读 AT 中与该 Story 对应的 `i3-java-list` JSON 代码块。未提供专用块时，先按冻结字段、原型字面绑定、角色和 AT 结果生成，不执行原型脚本。材料无法直接解析时，原有 `x-fe` 模型也可把冻结材料整理成同样的数据契约，角色和用例需附原文证据。支持关系库中按会话限定范围的只读清单。更广的业务动作、缺失材料、无法核对的路由和表、迁移冲突或规划失败会显示受阻原因。原型提供标题和表头，Vue 页面经同源 GET 读取真实业务数据。视觉比对沿用「判不了」。

`internal/bff/ai_rework.go` 中受控 Java 夹具的整改使用同一生成器，预跑业务用例后按账本游标提交草稿，再走现有交付与评审入口。存量模板治理依据历史生成事实、已交付状态和文件字节。清理候选存在依赖、用户改动或已有交付证据时保留，新增清单可通过附加页面接入。历史 SQL 脚本保留原字节，结构变化使用下一版迁移。新 PBC 的 Java 根包优先读 AD，缺省根包使用 PBC 标识和稳定摘要。

## 合成输入

| 输入 | 来源 | 内容 |
| --- | --- | --- |
| 项目清单 | `internal/pipeline/java_story_test.go` 的 `syntheticJavaList(false, false)` | `9.PBC-A`，`project`，`GET /api/pbc02/projects`，六列页面，管理员、协调员、查看员 |
| 仪器清单 | 同一测试的 `syntheticJavaList(true, false)` | `9 PBC A`，`lab_instrument`，`GET /api/lab/instruments`，独立字段及校准日期 |
| 角色变更 | `syntheticJavaList(false, true)` | 同一 PBC 与 Story，协调员过滤列从 `team` 改为 `region`，账号范围 `A` 的独立预期由 P1 改为 P2 |
| 同单元新增 Story | 测试中的 `addition` | 同一项目 PBC 新增仪器清单，保留手写投资控制器及 `V003__approved_capital.sql`，新增 V004 |
| 同输入修前修后 | `internal/codegen/java_story_legacy_test.go` | 同一档案需求、AD、原型和验收条件，分别生成旧模板和新版内容。验证纯模板清理、AD 根包 `org.qa.archives`、存量代码和历史迁移保留 |
| 评审及版本漂移 | `internal/wf/story_generation_test.go` | 标本只读清单，真实 Java 测试，独立 HTTP 账本夹具与替身评审结论 |

## 离线复跑

在目标提交的干净检出中运行。需要 Go 1.26、能运行 Linux ARM64 容器的本机 Docker、Python 3、Bash 与预装镜像。Java 镜像提供 JDK 21、Maven、`/app/toolchains/m2` 和 `/app/toolchains/vue3`。浏览器镜像提供 Chromium 和 `/tmp/regression/node_modules/playwright`。以下 ID 来自验收机器的本地镜像，命令使用 `--pull=never`。

| 镜像 | 验收使用的 ID |
| --- | --- |
| `i3-ci-repo-exact:app` | `sha256:f7b03bc75c7b1a537d3e22411cd1e51a0a573a0ae65eb3d47e7eebbc6f73bcc8` |
| `i3-ci-repo-local:e2e` | `sha256:b0c57061dffb9691ce887cdd73f5fd6e09249f9ccfc95b293ca60e583504c522` |
| `mysql:8.4.13` | `sha256:32e5836cf9530d670b55a27114f647c7d6bca27efacb87b47f83b41e7362c378` |

```bash
root=$(mktemp -d /tmp/il2gm8-qa.XXXXXXXX)
mkdir -p "$root/legacy" "$root/out"
export IL2GM8_JAVA_IMAGE=sha256:f7b03bc75c7b1a537d3e22411cd1e51a0a573a0ae65eb3d47e7eebbc6f73bcc8
export IL2GM8_BROWSER_IMAGE=sha256:b0c57061dffb9691ce887cdd73f5fd6e09249f9ccfc95b293ca60e583504c522
export IL2GM8_MYSQL_IMAGE=sha256:32e5836cf9530d670b55a27114f647c7d6bca27efacb87b47f83b41e7362c378

go vet ./...
go test ./...
npm --prefix web ci --offline
npm --prefix web run build
go test ./internal/bff -run 'TestIL2GM8ProxyKeepsApplicationSessionIsolated|TestAIReworkMultiVersionMigrationCompatibility' -v
IL2GM8_LEGACY_OUTPUT="$root/legacy" go test ./internal/codegen -run '^TestIL2GM8LegacyRework$' -count=1 -v
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$root/wf.test" ./internal/wf
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$root/pipeline.test" ./internal/pipeline

docker run --rm --pull=never --network none --entrypoint /bin/sh \
  -e IL2GM8_OUTPUT=/evidence/out -e IL2GM8_LEGACY_OUTPUT=/evidence/legacy \
  -v "$root:/evidence" "$IL2GM8_JAVA_IMAGE" -ec \
  '/evidence/wf.test -test.run ^TestIL2GM8FrozenStoryAndReviewGate$ -test.v -test.timeout 2m && /evidence/pipeline.test -test.run ^TestIL2GM8 -test.v -test.timeout 5m' \
  > "$root/out/offline.log" 2>&1
bash docs/selftest-v32/il2gm8/runtime.sh "$root/out"
```

浏览器脚本通过本次专属 Docker 内网运行，使用数据库里的合成账号，校验真实 HTTP 响应和 DOM，截图落到输出目录。MySQL 有四个独立库，历史工程使用各自的本地 H2。截图默认使用 macOS 的系统中文字体，也可通过 IL2GM8_CJK_FONT 指定本机已有字体。运行后检查 runtime-residue.txt 和 signed-preview-residue.txt 为空。签名预览对照另执行以下命令。

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$root/bff.test" ./internal/bff
bash docs/selftest-v32/il2gm8/signed-preview.sh "$root"
```

## 授权原件复跑

只在本地断网容器将授权目录只读挂到 /original。目录结构见 internal/wf/story_signed_source_test.go。传入 IL2GM8_ORIGINAL_DIR=/original 和 IL2GM8_OUTPUT=/evidence/out，使用上述 wf.test 单独运行 TestIL2GM8OriginalSignedScope。可额外传入 IL2GM8_SPLIT=1 使用拆分后的 Backlog、AT 和准入条件，输出目录应与原版分开。原件、凭据、生成项目和 JAR 不入库。

原版构建后执行 `IL2GM8_ORIGINAL=1 bash docs/selftest-v32/il2gm8/signed-preview.sh "$root"`。该脚本只对本轮创建的临时库写入或清空合成数据。
