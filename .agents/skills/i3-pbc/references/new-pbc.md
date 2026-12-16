# 从零新建 PBC 项目

新工程请先读 [V5 增量开发](v5.md)。以下保留 V4 兼容操作，面向使用 Codex 和 Spec Kit 的研发团队。以下命令适用于 macOS、Linux 的 Bash 或 Zsh。代码块标注“对话”的内容发给 Codex，其他命令在终端执行。每一步成功后再继续。

**第一次使用**，按第 1、2、4、5 节跑通供应商名录。**正式立项**，在新建工作区执行第 3 节的提示词，再打开生成的项目做验收。**已有项目**，直接看第 6 节。

## 1. 选对工作区，安装一次即可

| 打开的目录 | 使用哪个入口 | 用途 |
|---|---|---|
| i3 Composer 仓库或专用新建工作区 | 带 scripts/generate.py 的 $i3-pbc | 从资料新建独立工程 |
| 已生成的 PBC 根目录 | 项目内的 $i3-pbc 和 $speckit-* | 增量开发、联调、验收 |
| 只有产品资料的空目录 | 先在新建工作区打开这些资料 | 无需先创建目标代码目录 |

**同名技能有两种用途。** 新建工作区包含生成器和模板。生成的项目内含 10 个 Spec Kit 技能和 8 个 PBC 技能，其中 $i3-pbc 负责增量开发，不包含新建脚本。不要把生成器复制到每一个业务仓库。

### 已经使用本仓库

在 i3-composer 根目录执行以下命令。如果能找到脚本并通过测试，就跳过独立安装。其他同事从远端拉取的仓库未必包含本机尚未提交的技能。

```sh
export SKILL_DIR="$PWD/.agents/skills/i3-pbc"
test -f "$SKILL_DIR/scripts/generate.py" && python3 -B "$SKILL_DIR/scripts/test_generate.py"
```

### 同事第一次独立安装

将分发包里的 i3-pbc-skills-v5.zip 复制到 Downloads。以下命令使用新的独立工作区，避免覆盖之前的技能。若目录已存在，检查原有版本或换一个目录名。生成器只需要 Python 3.9+ 和完整技能包。

```sh
export FACTORY="$HOME/work/i3-pbc-factory"
mkdir -p "$HOME/work"
mkdir "$FACTORY" && mkdir -p "$FACTORY/.agents/skills" &&
  unzip -q "$HOME/Downloads/i3-pbc-skills-v5.zip" -d "$FACTORY/.agents/skills"
cd "$FACTORY"
export SKILL_DIR="$PWD/.agents/skills/i3-pbc"
ls .agents/skills
python3 -B "$SKILL_DIR/scripts/test_generate.py"
```

预期为八个并列的 i3-pbc 技能目录和测试 OK。保留 i3-pbc 内的 assets、bundle、extensions、mybatis、incremental、examples、references、scripts。用 Codex 打开工作区根目录，新开对话，输入 $i3-pbc 确认技能可见。若使用现有生成器包且不含 suppliers.json，可使用手册随附的同名文件。

## 2. 第一次练习，用供应商名录生成工程

在上一步的工作区和同一个终端执行。练习会在工作区旁边生成独立项目 suppliers-lab。目标必须尚不存在。重新练习请换名字。

```sh
export OUTPUT="$(dirname "$PWD")/suppliers-lab"
export CONTRACT="$SKILL_DIR/examples/suppliers.json"
python3 -B "$SKILL_DIR/scripts/generate.py" "$CONTRACT" "$OUTPUT"
```

本例用两个角色覆盖全量查询、区域查询和新增。下面是可直接保存为 suppliers.json 的完整输入。

```json
{
  "story": "SUP-001",
  "title": "供应商名录",
  "entity": "Supplier",
  "slug": "suppliers",
  "fields": [["name","供应商名称","text"],["rating","评级","int"]],
  "ranges": {"rating":[1,5]},
  "roles": {"director":"all","buyer":"scope"},
  "writers": ["buyer"],
  "fixtures": [["A","east","东区样例商户",3],["B","west","西区样例商户",5]],
  "cases": [["AC1","director","hq",["A","B"]],["AC2","buyer","east",["A"]]]
}
```

| 输入 | 编写方法 |
|---|---|
| story、title | 真实故事编号和页面标题。记录来源版本，保留原验收编号 |
| entity、slug | Java 类名前缀和资源名。slug 会影响 API 路径、表名、Dapr 应用 ID 和事件名 |
| fields | 按页面顺序填英文驼峰名、中文名、类型。基础生成器支持必填 text 和 int |
| roles、writers | all 表示全部，scope 表示登录人所属范围。writers 只控制新增。空数组生成只读模块 |
| fixtures | 每行依次为字符串 ID、所属范围、按 fields 排列的合成值。至少准备一条跨范围反例 |
| cases | 每行依次为验收编号、角色、登录范围、预期 ID 升序列表。覆盖每个角色，按原始需求确定预期 |
| 可选字段 | ranges 限制整数范围，summary 指定整数汇总，scopes 提供范围显示名 |

**预期效果**为 case1 能看到 A、B，不能新增。case2 只看到 A，可以新增，新增归 east。生成的接口是 /api/suppliers。没有 OA 表、回调和外部业务系统，仍有 MySQL、Dapr 缓存与消息依赖。

若要练习 OA，在新建工作区另选一个目标，用以下命令替代上述生成命令。这个样例显式启用了 integrationProfile，其他业务请勿照搬。

```sh
export OUTPUT="$(dirname "$PWD")/project-approval-lab"
python3 -B "$SKILL_DIR/scripts/generate.py" "$SKILL_DIR/examples/project-management.json" "$OUTPUT" --prototype "$SKILL_DIR/examples/project-prototype"
```

## 3. 正式项目，交给 AI 从业务资料生成

建议把产品资料和代码输出目录分开。以下以合同台账为例。将资料放在新建工作区的 inputs/contracts 下，不要提交真实账号、密钥或未脱敏的客户数据。

```text
i3-pbc-factory/
  .agents/skills/
  inputs/contracts/
    PRD.md                  业务对象、操作、状态和范围
    stories.md              Story、验收编号、正反例
    dictionary.xlsx         字段、单位、精度、唯一性、枚举
    permissions.md          角色、可见范围、写入权限
    AD.md                   架构及运行环境（如有）
    prototype/index.html    完整静态原型及本地资源（如有）
    external/               脱敏接口文档、事件和回调样例（如有）
contract-management/        生成后才出现，与工作区并列
```

资料可以合并在一份文档里。最少要能判断业务对象、哪些人能看和写、以及如何验收。给复杂查询补充关联粒度、排序、分页、合计与权限口径。无原型可先做功能，视觉还原标记为待验证。

### 对话一 · 先确认业务边界

```text
$i3-pbc
请从当前工作区 inputs/contracts/ 读取合同台账资料，先分析，不生成代码。
按原 Story 和验收编号列出字段、角色、可见与禁止的数据、写入条件、接口、事件及外部依赖。
指出 V4 生成器直接支持的部分、需要定制的部分和影响实现的待确认问题。
请以资料为准，不沿用项目管理样例中的角色、字段或 OA 流程。
```

重点核对金额精度、角色范围、状态变更、接口归属、重复请求和异常处理。不要为了套用 int 类型自行把金额取整。单模块生成器可处理清单、搜索、排序、分页、详情、整数汇总和可选新增。编辑、删除、复杂关联、真实身份、多轮审批需要单独实现。

### 对话二 · 生成并补齐业务实现

```text
$i3-pbc
按已经确认的合同台账需求，在当前工作区旁边的新目录 ../contract-management 创建独立 PBC。
将匹配首个业务模块的输入契约保存到 inputs/contracts/pbc.json，再运行 V4 生成器。
如有完整原型，归档后按 $i3-pbc-prototype 转换为 Vue 组件，绑定服务端 API。
将原始需求和验收编号映射到 docs 与 specs。检查项目宪法、规格、计划及任务。
对生成器未覆盖的需求，按 Spec Kit 拆解并完成相应代码和测试。
有外部依赖时用 $i3-pbc-integration 更新清单、契约、绑定、适配器和验证。
不要覆盖已有目录。输出工程绝对路径、已完成项、待确认项、实际测试证据和未联调项。
```

若当前工作区只能写入内部目录，可先在另一个可写的新目录生成，再把完整目录连同隐藏文件放入独立仓库。已有 Git 仓库即使只有 .git 也不能直接作为输出目录，应在旁边生成后审查差异、合入所需文件。

### 可选 · 手动复现生成步骤

仅在尚未生成时执行。脚本读取已准备好的 JSON，不直接解析 PRD。原型目录需含 index.html 和本地静态资源，不能包含符号链接。没有原型就省略 --prototype 及其参数。

```sh
export OUTPUT="$(dirname "$PWD")/contract-management"
python3 -B "$SKILL_DIR/scripts/generate.py" "$PWD/inputs/contracts/pbc.json" "$OUTPUT" --prototype "$PWD/inputs/contracts/prototype"
```

原型选项会归档文件并建立映射初稿。后续核对 docs/prototype/mapping.json，完成真实 Vue 组件、状态、权限及接口绑定，不能用原型数组代替服务端数据。多个业务模块共用一套应用入口、认证和迁移历史。第二个模块在现有项目中增量实现。

## 4. 切换到新项目，核对首次交付

在 Codex **重新打开生成的项目根目录**。在终端进入实际输出路径。如果刚刚由 AI 生成，请将 OUTPUT 设置为它返回的绝对路径。新终端不会继承之前的变量。

```sh
cd "${OUTPUT:?请先设置生成项目的绝对路径}"
pwd
ls -a
find .agents/skills -name SKILL.md | wc -l
.specify/scripts/bash/check-prerequisites.sh --paths-only --json
python3 scripts/validate-integrations.py
python3 tests/integration/check_catalog.py
python3 tests/integration/check_guards.py
```

预期技能数量为 18。核对 FEATURE_DIR 和对应 spec.md 标题。供应商示例为 specs/001-supplier，OA 样例默认是 specs/002-project-approval。

| 优先查看 | 要核对的问题 |
|---|---|
| AGENTS.md、.specify/memory/constitution.md | AI 是否遵循本项目的权限、数据和工程约定 |
| pbc.yaml、pbc.json | 模块、资源名、字段和角色是否匹配。pbc.json 只保留初始输入 |
| specs/、docs/acceptance/traceability.md | 每条业务验收能否对应账号、数据、操作及反例 |
| contracts/openapi/api.json、database/migrations/common | 页面、接口、字段、表结构和授权是否一致 |
| integrations.yaml、deploy/bindings/ | 哪些系统必须接入，方向、协议、契约、代码、凭据引用和失败策略是否明确 |

清单校验只检查格式与工程引用。真实身份系统、第三方 API 和客户网络的接通情况需要分别实测。把整个业务项目纳入版本管理时保留 .agents、.specify 和 specs，排除 .env、客户秘密和本地构建目录。

## 5. 本地启动、登录和验收

以下步骤在生成的 PBC 根目录、同一终端完成。具体项目以生成的 RUN.md 为准。仅运行生成器不需要 Maven，编译时需要 JDK 21、Maven 3.9、Node 22+、npm。本地联调还需 Docker Compose v2、OpenSSL、curl 和可用的镜像及依赖下载源。Dapr 由 Compose 启动。

### 构建

```sh
python3 --version
java -version
mvn -version
node -v
npm -v
docker compose version
docker info --format '{{.ServerVersion}}'
sh scripts/build.sh
```

确认 Maven 使用 Java 21。构建过程先校验依赖清单和迁移，再生成前端并打进 Spring Boot JAR，最后检查正式 JAR 的 SQL 清单。本机缺少 Maven 时，可以先执行 npm 构建，再用标准 Maven 容器编译。以下为本地 Docker 备用命令，首次需要下载依赖，最后一行按实际资源名和版本调整。

```sh
python3 scripts/validate-integrations.py
python3 scripts/migrations.py check
(cd frontend && npm ci && npm run build)
docker run --rm -u "$(id -u):$(id -g)" -e MAVEN_CONFIG=/tmp/maven -v "$PWD:/src" -w /src/backend maven:3.9-eclipse-temurin-21 mvn -Dmaven.repo.local=/tmp/m2 clean package
python3 scripts/migrations.py check --jar backend/target/suppliers-0.1.0.jar
```

### 启动独立环境

```sh
export PBC_DATA_MODE=fixtures
export COMPOSE_PROJECT_NAME="pbc-$PBC_DATA_MODE-$(openssl rand -hex 5)"
export PBC_DB_PASSWORD=$(openssl rand -hex 24)
export PBC_SEED_PASSWORD=$(openssl rand -hex 20)
export PBC_PORT=18080
export BASE="http://127.0.0.1:$PBC_PORT"
if [ -f tests/mocks/oa.py ]; then export OA_TOKEN=$(openssl rand -hex 32); fi
docker compose up -d
curl --retry 30 --retry-all-errors --retry-delay 1 -fsS "$BASE/healthz"
```

返回 {"status":"ok"} 表示应用能访问数据库。此时还没有测试账号。开发演示改用 demo 模式并重新创建独立项目。测试和演示均不要连接客户库。

### 显式装载合成数据

```sh
PASS=$(python3 scripts/seed.py "$PBC_DATA_MODE") && export PASS
```

打开 http://127.0.0.1:18080 ，在私密终端用 `printf '%s\n' "$PASS"` 查看临时口令。不要把口令粘贴到对话、工单或验收记录中。账号为 case1、case2 等，逐个对应 cases。每个实例只装载一次。自动验收前不要手工新增或提交审批，以免改变数据基准。

### 浏览器验收

使用新建的 fixtures 实例。已有 Playwright 与 Chromium 时可直接设置 NODE_PATH 和 CHROMIUM_PATH，并跳过下面前四行。

```sh
export PW_DIR=$(mktemp -d)
npm install --prefix "$PW_DIR" playwright
export NODE_PATH="$PW_DIR/node_modules"
"$PW_DIR/node_modules/.bin/playwright" install chromium
if [ -f docs/prototype/manifest.json ]; then node tests/visual/compare.cjs; fi
node tests/e2e/verify.cjs
if [ -f tests/contracts/approval.py ]; then python3 tests/contracts/approval.py; fi
if [ -f tests/contracts/approval.cjs ]; then node tests/contracts/approval.cjs; fi
```

先检查视觉再执行会写入数据的测试。视觉结果在 visual-results。无原型时该项为“判不了”。供应商示例应显示 AC1、AC2 通过和新增记录 ID。等待几秒后核对消息 data.id 和新增 ID，待发数应归零。以下命令仅针对可写的供应商示例。

```sh
docker compose exec -T redis redis-cli XRANGE suppliers.created - +
docker compose exec -T mysql sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql -upbc pbc -e "SELECT id,created_at FROM biz_suppliers; SELECT COUNT(*) FROM pbc_outbox"'
```

OA 示例从项目详情提交一次审批，约两秒后刷新。测试脚本会操作 A 和 C，可选另一条记录手动体验。模拟成功与客户 OA 的真实联调要分别记录。

### 回收临时环境

仅对本次新建的临时环境执行。临时数据库和 Redis 数据会丢失，先保存必要的脱敏验收证据。

```sh
docker compose down
unset PASS OA_TOKEN PBC_DB_PASSWORD PBC_SEED_PASSWORD COMPOSE_PROJECT_NAME PBC_DATA_MODE BASE PBC_PORT
```

## 6. 第二个需求开始，使用 Spec Kit 增量开发

在生成的业务项目根目录新开对话。先让 AI 核对已有规格与新需求。已有同一故事时直接继续相应任务，不重新生成项目。新故事可分次发送以下提示词，每步检查产物后再继续。

```text
$speckit-specify
为供应商名录新增停用功能。采购员只能停用本区供应商，主管可查询所有记录。
停用后保留历史信息，重复操作不得重复发事件。请整理正反验收用例。
```

| 下一步对话 | 应检查的结果 |
|---|---|
| $speckit-clarify | 有歧义时确认可见性、恢复规则、审计字段和事件语义 |
| $speckit-plan | 说明前端、API、权限、增量 SQL、外部依赖、兼容性及测试方案 |
| $speckit-tasks | 每个故事有可执行任务、文件定位和验证步骤 |
| $speckit-analyze | 检查遗漏、冲突与不能验收的需求 |
| $speckit-implement | 按已确认的方案和任务修改已有代码，并运行测试 |
| $i3-pbc-acceptance | 按原编号提供证据，区分本地、模拟、真实联调和未验证项 |

定位已有规格时先核实完整目录。例如回看供应商首个故事，可运行以下只读命令。

```sh
SPECIFY_FEATURE_DIRECTORY=specs/001-supplier .specify/scripts/bash/check-prerequisites.sh --paths-only --json
```

### 按任务使用专项技能

| 任务 | 对话入口 | 关键产物 |
|---|---|---|
| 业务查询、权限、写入 | $i3-pbc-backend | controller、service、repository、DTO、模块测试 |
| 表结构变化 | $i3-pbc-database | 新增 Flyway 脚本、迁移锁和升级验证 |
| HTML 还原 | $i3-pbc-prototype | 原型存档、字段映射、视觉基准 |
| 页面与真实数据 | $i3-pbc-frontend | Vue 组件、API、状态与异常交互 |
| 外部系统 | $i3-pbc-integration | 清单、端口、适配器、契约、绑定和测试 |
| 跨层验收 | $i3-pbc-acceptance | 每项结果、证据及遗留缺口 |

**数据库变更**在业务仓库根目录执行。运行第一行后编辑新 SQL 并评审，再运行登记和校验。不要直接修改历史脚本或手工覆盖迁移锁。

```sh
python3 scripts/migrations.py new SUP002_add_disabled
# 在此暂停，写好并核对新 SQL，再继续
python3 scripts/migrations.py record
python3 scripts/migrations.py check
```

已有可信集成提交且其中包含 database/migrations.lock.json 时，使用 `sh scripts/ci.sh <目标提交SHA>` 对照历史。首次建库没有该基线时使用构建和独立测试。生产发布前另外验证存量数据升级和备份恢复。正式环境按 deploy/ENVIRONMENTS.md 由独立作业迁移，禁止装载 demo 或 fixtures。

**集成任务对话示例**

```text
$i3-pbc-integration
请依据本项目 docs/external/erp/ 下已确认的供应商接口资料接入 ERP。
先核对数据所有权、方向、认证、字段、幂等、超时与失败补偿。
更新 integrations.yaml、contracts/external、模块 port、适配器及环境绑定。
补充 Mock 和契约测试，未拿到真实环境时将客户联调标为 Unknown。
```

先核实上述资料路径。绑定文件采用 JSON 兼容 YAML，按客户和环境单独维护，只记录凭据引用。例命令为 `python3 scripts/validate-integrations.py --binding /实际路径/integrations.yaml --environment staging`。客户环境还要独立注入配置并进行网络、认证和业务联调。

## 7. 常见问题与交付检查

| 现象 | 排查方式 |
|---|---|
| 找不到 $i3-pbc | 确认打开的根目录含 .agents/skills/i3-pbc/SKILL.md，检查是否多解压了一层，再新开对话 |
| 找不到 generate.py | 当前很可能是已生成的业务工程。回到新建工作区，重新设置 SKILL_DIR |
| 提示缺少技能或 bundle | 重新在空目录解压完整技能包，检查八个兄弟目录和隐藏目录 |
| 输出目录已存在 | 换空路径，在旁边生成后审查差异。不要删除已有项目重试 |
| 契约校验失败 | 对照 references/contract.md，检查未知键、字段类型、角色、范围及预期 ID 的顺序 |
| 页面为空或不能登录 | 核对健康检查、装载结果、账号范围和当前终端 PASS。不要向生产环境导入测试数据 |
| seed.py 拒绝执行 | 核对本机 Unix socket、Docker 默认上下文、项目名和模式。远程 Docker 不适用，不要绕过检查 |
| 端口被占用 | 启动前更换 PBC_PORT，重新设置 BASE，浏览器也使用新端口 |
| 原型比对失败 | 核对入口、资源、字段映射、视口和数据是否被修改。没有客户基准不能声称已还原 |
| 当前规格不对 | 查看 .specify/feature.json，以完整的 SPECIFY_FEATURE_DIRECTORY 只读核对目录及标题 |
| OA 回调或外部依赖失败 | 对照清单、原请求号、服务日志及绑定。排查时避免输出令牌。模拟通过不代表真实系统可用 |

**交付前逐项确认**

- [ ] 原始故事编号和验收项均可追溯，未混入其他项目的角色、页面、表或示例集成。
- [ ] 新工程可从干净目录构建。前端调用真实接口，服务端验证权限，正反用例均有证据。
- [ ] 迁移清单与 JAR 匹配，正式制品不含演示数据，增量变更验证过存量升级。
- [ ] 集成清单已核对，区分本地模拟、客户联调和生产验证。未验证项保留原因。
- [ ] 提交前检查隐藏目录、敏感配置、临时文件。按团队流程评审、合并和发布。

创建工程不会自动接入 i3 Composer 直通流水线、创建远端仓库、提交代码或发布客户环境。

## 在 Composer 中走 V4 直通

可复制仓库中的[项目管理六份输入](../../../../docs/selftest-v32/il37ah/input/)。先在新项目创建 PBC，选择 Java 21、Spring Boot 3、Vue 3 和 MySQL。仅做本地演示时先核对默认建仓和 SIT 设置，避免向外部写入。

1. 导入 BRD、PRD、自包含的单页 HTML、AD、AT 和 Backlog。将纸面验收和原型交给 `$i3-pbc` 整理契约。PRD 和原型都要包含契约中各列的显示名称。
2. 在 AD 写入 `i3-pbc-v4` 和独立的接口行，如 `GET /api/projects`，可新增时还需 `POST /api/projects`。同步核对已确认的 API 契约。Backlog 数据范围包含 `biz_projects`，按 slug 将连字符替换为下划线并加 `biz_` 前缀。
3. 在 AT 中为当前工作项写一个以三反引号和 `i3-pbc-v4` 开头的 JSON 代码块。完整示例见 [at.md](../../../../docs/selftest-v32/il37ah/input/at.md)。story 必须与工作项 ID 完全一致。多条 Story 可分块，当前生成器只处理选中项。此例没有 OA，省略 integrationProfile。
4. 在工作项详情选择立即发起执行、直通。核对生成源码中的 `pbc.json`、`docs/story-inputs/i3-pbc-v4.json`、模块、迁移和测试。评审被跳过时需复审。下载源码后按工程 RUN.md 做真实数据库和浏览器验收，再由验收人决定是否打 tag。

没有 V4 标记和契约的项目沿用原入口。已选 V4 时缺失、重复或错配契约会阻断生成。首版只支持空基线、同一 Story 的未编辑 V4 工程重跑，以及为已有字段首次追加 unique。其他增量、手写改动和跨 Story 合并需要单独设计，流水线会保留原工程并报错。
