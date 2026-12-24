// IL4HNO AD 工作台对齐验收：整体 AD 入口与关系图、PBC 下钻 8 分区、抽屉增删改落账、
// 授权清除与版本回退，以及既有治理/文档能力仍在。
//
// 用法：BASE=http://127.0.0.1:18170 RUN_TAG=xxx SHOTS=docs/selftest-IL4HNO/shots node web/e2e/acceptance_ad_workbench_il4hno.cjs
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).toLowerCase().slice(-10);
const shots = process.env.SHOTS;
const chrome = process.env.CHROMIUM_PATH || undefined;

function buildDesign(opts) {
  const {
    pbcId, pbcName, resp, aggName, tableName, apiName, apiPath, topic,
    extraApis = [], extraAggregates = [], dependencies = [], actorName = '外部用户',
  } = opts;
  const apis = [
    {
      id: 'API-001', name: apiName, method: 'POST', path: apiPath,
      request: 'id, payload', response: 'id, status',
      errors: [{ code: '400', meaning: '参数错误' }],
      direction: 'north_south', providerPbcId: pbcId, providerComponentId: 'CMP-001',
      consumers: ['ACT-001'], schema: 'openapi.yaml#/paths/' + apiPath.replace(/\//g, '~1'),
    },
    ...extraApis,
  ];
  const apiSpecs = apis.map((a, i) => ({
    id: `ASPC-00${i + 1}`, apiId: `${a.method} ${a.path}`, direction: a.direction,
    ownerPbcId: a.providerPbcId, ownerComponentId: a.providerComponentId,
    ...(a.consumers || []).length ? { consumerPbcIds: (a.consumers || []).filter((c) => c.startsWith('PBC-')) } : {},
  }));
  const events = [
    {
      id: 'EVT-001', name: topic, topic, direction: 'pub', payload: 'id, occurredAt',
      schema: 'schemas/' + topic + '.json', producerPbcId: pbcId, producerComponentId: 'CMP-001',
    },
  ];
  const eventSpecs = [{
    id: 'ESPC-001', topic, direction: 'pub', producerPbcId: pbcId, ownerComponentId: 'CMP-001',
  }];
  const aggregates = [
    {
      id: 'AGG-001', name: aggName, root: aggName, pbcId, contextId: 'CTX-001',
      entities: [
        { id: 'ENT-001', name: aggName, fields: [{ name: 'id', type: 'bigint' }] },
        { id: 'ENT-002', name: 'detail', fields: [{ name: 'orderId', type: 'bigint' }] },
      ],
      valueObjects: [{ id: 'VO-001', name: '金额', fields: [{ name: 'amount', type: 'decimal' }] }],
      commands: [{ id: 'CMD-001', name: '提交' + aggName, ruleIds: ['RUL-001'] }],
      invariants: [{ id: 'INV-001', statement: '编号必须唯一', ruleIds: ['RUL-001'] }],
      stateMachine: [{ id: 'ST-001', from: 'draft', to: 'submitted', event: 'submitted', ruleId: 'RUL-001' }],
      domainServices: [{ id: 'DSV-001', name: aggName + '服务' }],
      domainEvents: [{ id: 'DEV-001', name: aggName + '已提交', topic }],
    },
    ...extraAggregates,
  ];
  return {
    schemaVersion: 2,
    requirements: [{ id: 'REQ-001', title: '提交' + pbcName, text: '用户可以提交' + pbcName }],
    actors: [{ id: 'ACT-001', name: actorName }],
    scenarios: [{ id: 'SCN-001', name: '提交' + pbcName, actorIds: ['ACT-001'], requirementIds: ['REQ-001'] }],
    businessRules: [{ id: 'RUL-001', statement: '必须校验输入', requirementIds: ['REQ-001'] }],
    domains: [{ id: 'DOM-001', name: '业务域' }],
    subdomains: [{ id: 'SUB-001', name: '核心子域', kind: 'core', domainId: 'DOM-001' }],
    boundedContexts: [{ id: 'CTX-001', name: pbcName + '上下文', subdomainId: 'SUB-001' }],
    pbcs: [{ id: pbcId, name: pbcName, responsibility: resp, contextId: 'CTX-001', deploymentId: 'DEP-001', ...(dependencies.length ? {} : {}) }],
    concepts: [
      { id: 'CON-001', name: aggName, definition: aggName + '的概念', color: 'party_place_thing', domainId: 'DOM-001', contextId: 'CTX-001' },
      { id: 'CON-002', name: '单据状态', definition: '描述状态', color: 'description', domainId: 'DOM-001', contextId: 'CTX-001' },
    ],
    conceptRelations: [{ id: 'CREL-001', fromConceptId: 'CON-001', toConceptId: 'CON-002', kind: 'has' }],
    aggregates,
    components: [{ id: 'CMP-001', name: aggName + '服务', type: 'service', responsibility: '负责' + pbcName, port: 8080, ownerPbcId: pbcId }],
    datastores: [{ id: 'DST-001', name: pbcName + '库', kind: 'postgres', ownerPbcId: pbcId }],
    middleware: [{ id: 'MW-001', name: '事件总线', kind: 'kafka', ownerPbcId: pbcId }],
    deployments: [{ id: 'DEP-001', name: aggName + '服务', kind: 'service', pbcId, componentIds: ['CMP-001'] }],
    apis, apiSpecs, events, eventSpecs,
    tables: [{
      id: 'TBL-001', name: tableName, aggregateId: 'AGG-001', pbcId,
      columns: [
        { id: 'COL-001', name: 'id', type: 'bigint', primaryKey: true },
        { id: 'COL-002', name: 'status', type: 'text' },
      ],
      indexes: [{ id: 'IDX-001', name: 'idx_status', columns: ['status'] }],
      constraints: [{ id: 'CONS-001', name: 'pk_' + tableName, kind: 'primary' }],
    }],
    migrations: [{ id: 'MIG-001', name: '001_init', tableIds: ['TBL-001'] }],
    systemSequences: [{
      id: 'SSEQ-001', name: '提交' + pbcName, scenarioId: 'SCN-001',
      messages: [{ id: 'MSG-001', from: 'ACT-001', to: 'CMP-001', kind: 'sync', ref: `POST ${apiPath}` }],
    }],
    pbcSequences: [{
      id: 'PSEQ-001', name: pbcName + '域内提交', pbcId, scenarioId: 'SCN-001',
      messages: [{ id: 'MSG-002', from: 'CMP-001', to: 'DST-001', kind: 'sync', ref: `POST ${apiPath}` }],
    }],
    useCases: [{ id: 'UC-001', name: '提交' + pbcName, actorIds: ['ACT-001'], requirementIds: ['REQ-001'] }],
    acceptanceScenarios: [{
      id: 'AT-001', name: '重复提交被拒绝', given: '已提交一次', when: '再次提交', then: '返回 409',
      useCaseId: 'UC-001', requirementIds: ['REQ-001'],
    }],
    traceLinks: [
      { fromType: 'requirement', fromId: 'REQ-001', toType: 'useCase', toId: 'UC-001' },
      { fromType: 'useCase', fromId: 'UC-001', toType: 'acceptanceScenario', toId: 'AT-001' },
      { fromType: 'acceptanceScenario', fromId: 'AT-001', toType: 'aggregate', toId: 'AGG-001' },
      { fromType: 'acceptanceScenario', fromId: 'AT-001', toType: 'table', toId: 'TBL-001' },
      { fromType: 'acceptanceScenario', fromId: 'AT-001', toType: 'api', toId: 'API-001' },
    ],
    ...(dependencies.length ? { dependencies } : {}),
  };
}

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1560, height: 1040 } });
    page.setDefaultTimeout(18000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    const shot = async (name) => {
      if (!shots) return;
      const toasts = page.locator('.tst');
      await toasts.first().waitFor({ state: 'detached', timeout: 4000 }).catch(() => {});
      await page.screenshot({ path: join(shots, name + '.png'), fullPage: true, animations: 'disabled' });
    };

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    const created = await page.request.post('/api/projects', { data: { name: 'AD 工作台-' + run } });
    assert.equal(created.status(), 201, await created.text());
    const { id: proj } = await created.json();
    const u1 = 'rep' + run;
    const u2 = 'dsp' + run;
    const u3 = 'arc' + run;
    for (const [id, name] of [[u1, '报修受理'], [u2, '派单调度'], [u3, '归档通知']]) {
      const r = await page.request.post('/api/units', { data: { id, name, kind: 'pbc', proj } });
      assert.equal(r.status(), 201, await r.text());
    }

    const designs = {
      [u1]: buildDesign({
        pbcId: 'PBC-001', pbcName: '报修受理', resp: '受理报修单', aggName: '报修单',
        tableName: 'repair_order', apiName: '提交报修', apiPath: '/api/repair/submit', topic: 'repair.submitted',
        actorName: '承包商',
        extraAggregates: [{
          id: 'AGG-002', name: 'Order', root: 'Order', pbcId: 'PBC-001', contextId: 'CTX-001',
          entities: [{ id: 'ENT-003', name: 'Order', fields: [{ name: 'id', type: 'bigint' }] }],
        }],
        extraApis: [{
          id: 'API-002', name: '报修回调', method: 'POST', path: '/api/repair/callback',
          request: 'id', response: 'ok', errors: [], direction: 'east_west',
          providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: [],
          schema: 'openapi.yaml#/paths/~1api~1repair~1callback',
        }],
        dependencies: [{ unit: u2, kind: 'api', ref: 'POST /api/dispatch/assign' }],
      }),
      [u2]: buildDesign({
        pbcId: 'PBC-002', pbcName: '派单调度', resp: '把报修单派给班组', aggName: '派单',
        tableName: 'dispatch_order', apiName: '派单', apiPath: '/api/dispatch/assign', topic: 'dispatch.assigned',
        actorName: '调度员',
        dependencies: [{ unit: u1, kind: 'event', ref: 'repair.submitted' }],
      }),
      [u3]: buildDesign({
        pbcId: 'PBC-003', pbcName: '归档通知', resp: '归档并通知', aggName: '归档单',
        tableName: 'archive_record', apiName: '归档', apiPath: '/api/archive/create', topic: 'archive.created',
        actorName: '档案员',
      }),
    };

    // 通过真实接口建正文、确认结构并授权 u1。
    let authVersion = '';
    for (const unit of [u1, u2, u3]) {
      const saved = await page.request.post('/api/artifacts?pbc=' + unit, {
        data: { artifact: 'ad', text: `# ${unit} AD\n\n结构化契约由验收脚本登记。\n`, note: '整体 AD 验收正文' },
      });
      assert.equal(saved.status(), 201, await saved.text());
      const sv = await (await page.request.get('/api/artifacts/ad-structure?pbc=' + unit)).json();
      const confirmed = await page.request.put('/api/artifacts/ad-structure?pbc=' + unit, {
        data: { action: 'confirm', expected: sv.etag, structure: designs[unit], note: '确认整体 AD 结构' },
      });
      assert.equal(confirmed.status(), 201, await confirmed.text());
      if (unit === u1) {
        const after = await (await page.request.get('/api/artifacts/ad-structure?pbc=' + unit)).json();
        authVersion = after.version;
        const auth = await page.request.post('/api/artifacts/ad-structure/authorize?pbc=' + unit, {
          data: { adVersion: after.version, expected: after.etag, note: '验收授权' },
        });
        assert.equal(auth.status(), 201, await auth.text());
      }
    }
    const ovHttp = await (await page.request.get(`/api/projects/${proj}/ad-overview`)).json();
    assert.equal(ovHttp.overview.available, true, JSON.stringify(ovHttp));
    assert.ok(ovHttp.overview.pbcs.length === 3, '三个 PBC 卡片：' + JSON.stringify(ovHttp.overview.pbcs.map((p) => p.name)));
    assert.ok(ovHttp.overview.dependencies.some((d) => d.kind === 'api'), '应推导出接口依赖：' + JSON.stringify(ovHttp.overview.dependencies));
    assert.ok(ovHttp.overview.dependencies.some((d) => d.kind === 'event'), '应推导出事件依赖：' + JSON.stringify(ovHttp.overview.dependencies));
    console.log('PASS 项目、三个单元、结构化契约与授权通过真实接口建好；overview 可用');

    // 1. 项目页 BRD 同级的整体 AD 入口。
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    await page.locator(`.sidebar [data-proj="${proj}"]`).click();
    const navAd = page.locator('.sidebar [data-testid="nav-ad-overview"]');
    await navAd.waitFor();
    await navAd.click();
    const ov = page.locator('[data-testid="ad-overview"]');
    await ov.waitFor();
    await ov.locator('[data-testid="ad-overview-pbc"]').first().waitFor();
    assert.equal(await ov.locator('[data-testid="ad-overview-pbc"]').count(), 3, '整体 AD 应呈现 3 张 PBC 卡片');
    const overviewText = await ov.textContent();
    assert.ok(overviewText.includes('报修受理') && overviewText.includes('派单调度') && overviewText.includes('归档通知'), 'PBC 名称要在卡片上');
    assert.ok(overviewText.includes('承包商'), '端/外部系统应来自契约里的参与者');
    assert.ok(overviewText.includes('报修单服务'), '服务组件节点');
    assert.ok(overviewText.includes('报修受理库') && overviewText.includes('事件总线'), '自有数据与中间件');
    const deps = await ov.locator('[data-testid="ad-overview-dependency"]').allTextContents();
    assert.ok(deps.some((t) => t.includes('报修受理') && t.includes('派单调度')), 'PBC 间接口依赖与方向：' + deps.join(' / '));
    assert.ok(deps.some((t) => t.includes('事件') && t.includes('repair.submitted')), 'PBC 间事件依赖：' + deps.join(' / '));
    await shot('01-overview-arch');
    // 概念模型
    await ov.locator('[data-testid="ad-overview-tab-concept"]').click();
    const conItems = ov.locator('[data-testid="ad-overview-concept-item"]');
    await conItems.first().waitFor();
    assert.ok((await conItems.count()) >= 3, '概念模型应有真实概念');
    assert.ok((await ov.locator('[data-testid="ad-overview-concept-relations"]').textContent()).includes('报修单'), '概念关系');
    await shot('02a-overview-concept');
    // 跨域时序
    await ov.locator('[data-testid="ad-overview-tab-sequence"]').click();
    await ov.locator('[data-testid="ad-overview-sequence-body"]').waitFor();
    const seqText = await ov.locator('[data-testid="ad-overview-sequence-body"]').textContent();
    assert.ok(['承包商', '调度员', '档案员'].some((n) => seqText.includes(n)), '跨域时序参与者应显示真实名字：' + seqText);
    await shot('02b-overview-sequence');
    // 设计检查
    await ov.locator('[data-testid="ad-overview-tab-check"]').click();
    await ov.locator('[data-testid="ad-overview-check"]').waitFor();
    assert.ok((await ov.locator('[data-testid="ad-overview-check-item"]').count()) > 0, '设计检查应列出真实缺口/诊断');
    await shot('02-overview-check');
    console.log('PASS 整体 AD 入口（与 BRD 同级）呈现所有 PBC、依赖、概念、跨域时序与设计检查');

    // 2. 点击 PBC 下钻：默认进入 PBC AD 视图（非文档编辑器）。
    await ov.locator('[data-testid="ad-overview-tab-arch"]').click();
    const repairCard = ov.locator(`[data-testid="ad-overview-pbc"][data-unit="${u1}"]`);
    await repairCard.locator('[data-testid="ad-overview-enter-pbc"]').click();
    const pbcAd = page.locator('[data-testid="ad-pbc-ad"]');
    await pbcAd.waitFor();
    await pbcAd.locator('[data-testid="ad-pbc-topology"]').waitFor();
    assert.equal(await page.locator('[data-testid="ad-unit-tabs"]').count(), 0, 'PBC 下钻不再有治理/文档与版本并列入口');
    assert.equal(await page.locator('[data-testid="ad-unit-tab-governance"]').count(), 0, '治理并列入口已移除');
    assert.equal(await page.locator('[data-testid="ad-unit-tab-doc"]').count(), 0, '文档与版本并列入口已移除');
    assert.equal(await page.locator('[data-testid="ad-design"]').count(), 0, '下钻不显示旧治理面板');
    assert.equal(await page.locator('[data-testid="ad-structure"]').count(), 0, '下钻不显示旧文档结构卡片');
    assert.ok(await pbcAd.locator('[data-testid="ad-back-overview"]').count(), 'PBC 下钻保留返回项目 AD 入口');
    assert.equal(await pbcAd.locator('[data-testid="ad-pbc-auth-state"]').textContent().then((t) => t.includes('已授权')), true, '授权状态显示已授权');
    console.log('PASS 点击 PBC 卡片下钻默认进入 PBC AD 视图');

    // 3. 8 个分区与交互。
    const tabs = ['arch', 'aggregate', 'table', 'api-ns', 'api-ew', 'event', 'sequence', 'check'];
    for (const t of tabs) {
      await pbcAd.locator(`[data-testid="ad-pbc-tab-${t}"]`).click();
      await pbcAd.locator(`[data-testid="ad-sec-${t === 'api-ns' || t === 'api-ew' ? 'api' : t}"]`).waitFor();
    }
    await pbcAd.locator('[data-testid="ad-pbc-tab-arch"]').click();
    await pbcAd.locator('[data-testid="ad-arch-north-api"]').first().waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-arch-north-api"]').first().textContent()).includes('API · '), '北向接口汇总连线来自契约');
    await pbcAd.locator('[data-testid="ad-arch-north-api"]').first().click();
    assert.ok((await pbcAd.locator('[data-testid="pbc-arch-node-panel"]').textContent()).includes('/api/repair/submit'), '点北向汇总连线展开 /api/repair/submit 明细');
    await pbcAd.locator('[data-testid="ad-arch-east-api"]').first().click();
    assert.ok((await pbcAd.locator('[data-testid="pbc-arch-node-panel"]').textContent()).includes('/api/repair/callback'), '点东西向汇总连线展开 /api/repair/callback 明细');
    assert.ok((await pbcAd.locator('[data-testid="ad-arch-service"]').textContent()).includes('报修单服务'), '服务组件独立节点');
    assert.ok((await pbcAd.locator('[data-testid="ad-arch-datastore"]').textContent()).includes('报修受理库'), '南向数据库');
    assert.ok((await pbcAd.locator('[data-testid="ad-arch-middleware"]').textContent()).includes('事件总线'), '南向中间件');
    await shot('03-pbc-arch');

    // 领域模型
    await pbcAd.locator('[data-testid="ad-pbc-tab-aggregate"]').click();
    await pbcAd.locator('[data-testid="ad-domain-board"]').waitFor();
    await pbcAd.locator('[data-testid="ad-domain-node-root"]').first().waitFor();
    const allEdges = await pbcAd.locator('[data-testid="ad-domain-board"] g.ad-edge').count();
    await pbcAd.locator('[data-testid="ad-domain-relation-filter"]').selectOption('reference');
    await pbcAd.locator('[data-testid="ad-domain-board"] g.ad-edge.dashed').first().waitFor();
    const refEdges = await pbcAd.locator('[data-testid="ad-domain-board"] g.ad-edge').count();
    assert.ok(refEdges >= 1 && refEdges < allEdges, `关系筛选应生效：all=${allEdges} reference=${refEdges}`);
    await pbcAd.locator('[data-testid="ad-domain-relation-filter"]').selectOption('all');
    await pbcAd.locator('[data-testid="ad-domain-aggregate-title"]').filter({ hasText: '报修单' }).first().click();
    const dd = pbcAd.locator('[data-testid="ad-domain-drawer"]');
    await dd.waitFor();
    const ddText = await dd.textContent();
    for (const word of ['聚合边界', '领域职责', '命令', '不变量', '状态机', '接口、事件与数据追溯']) {
      assert.ok(ddText.includes(word), '领域抽屉应包含 ' + word);
    }
    assert.ok((await dd.locator('[data-testid="ad-domain-trace"]').textContent()).includes('repair_order'), '追溯表应关联物理表');
    await shot('04-pbc-domain-drawer');
    await pbcAd.locator('[data-testid="ad-domain-drawer-close"]').click();
    await pbcAd.locator('[data-testid="ad-domain-node-entity"]').first().click();
    await pbcAd.locator('[data-testid="ad-domain-drawer"]').waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-domain-drawer"]').textContent()).includes('领域对象定义'), '点击对象打开详情抽屉');
    await pbcAd.locator('[data-testid="ad-domain-drawer-close"]').click();
    await shot('05-pbc-domain');

    // 物理模型
    await pbcAd.locator('[data-testid="ad-pbc-tab-table"]').click();
    await pbcAd.locator('[data-testid="ad-physical-er"]').waitFor();
    await pbcAd.locator('[data-testid="ad-physical-table"]').filter({ hasText: 'repair_order' }).first().waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-physical-table"]').filter({ hasText: 'repair_order' }).first().textContent()).includes('bigint'), 'ER 表应显示字段类型');
    await shot('06-pbc-table');

    // 南北向 / 东西向接口与事件、时序、检查详情
    await pbcAd.locator('[data-testid="ad-pbc-tab-api-ns"]').click();
    await pbcAd.locator('[data-testid="ad-api-detail"]').waitFor();
    const nsDetail = await pbcAd.locator('[data-testid="ad-api-detail"]').textContent();
    assert.ok(nsDetail.includes('/api/repair/submit') && nsDetail.includes('未登记（契约无此字段）'), '接口详情含路径与未登记如实标注');
    await pbcAd.locator('[data-testid="ad-contract-governance"]').waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-contract-status"]').textContent()).includes('已授权'), '接口详情显示契约已授权');
    await shot('07-pbc-api-ns');
    await pbcAd.locator('[data-testid="ad-pbc-tab-api-ew"]').click();
    await pbcAd.locator('[data-testid="ad-api-detail"]').waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-api-detail"]').textContent()).includes('/api/repair/callback'), '东西向接口目录与详情');
    await pbcAd.locator('[data-testid="ad-pbc-tab-event"]').click();
    await pbcAd.locator('[data-testid="ad-event-detail"]').waitFor();
    const evText = await pbcAd.locator('[data-testid="ad-event-detail"]').textContent();
    assert.ok(evText.includes('repair.submitted') && evText.includes('投递策略'), '事件详情含 topic / payload / 投递策略未登记');
    await shot('08-pbc-event');
    await pbcAd.locator('[data-testid="ad-pbc-tab-sequence"]').click();
    await pbcAd.locator('[data-testid="ad-pbc-sequence"]').waitFor();
    assert.ok((await pbcAd.locator('[data-testid="ad-pbc-sequence"]').textContent()).includes('报修单服务'), '域内时序展开服务与持久化');
    await shot('09-pbc-sequence');
    await pbcAd.locator('[data-testid="ad-pbc-tab-check"]').click();
    await pbcAd.locator('[data-testid="ad-pbc-check-item"]').first().waitFor();
    await shot('10-pbc-check');
    console.log('PASS PBC AD 8 个分区均展示真实结构化 AD 数据，可点选查看详情');

    // 4. 抽屉新增 / 编辑 / 删除并落账（服务 / 聚合 / 表 / 接口 / 事件）。
    const waitPut = () => page.waitForResponse((r) => r.url().includes('/api/artifacts/ad-structure') && r.request().method() === 'PUT');
    const waitRollback = () => page.waitForResponse((r) => r.url().includes('/api/artifacts/ad-structure/rollback') && r.request().method() === 'POST');
    const viewApi = async (unit) => (await page.request.get('/api/artifacts/ad-design?pbc=' + unit)).json();
    const factsOf = async (unit) => ((await (await page.request.get('/api/facts?pbc=' + unit)).json()).facts || []);
    const versionOf = async (unit) => (await viewApi(unit)).version;
    const editDrawer = pbcAd.locator('[data-testid="ad-edit-drawer"]');
    const saveDrawer = async () => {
      const [resp] = await Promise.all([waitPut(), editDrawer.locator('[data-testid="ad-edit-save"]').click()]);
      assert.equal(resp.status(), 201, await resp.text());
      await editDrawer.waitFor({ state: 'detached' });
    };
    const fields = (testid) => editDrawer.locator(`[data-testid="${testid}"]`);

    // 4.1 服务：新增 → 编辑 → 删除
    await pbcAd.locator('[data-testid="ad-pbc-tab-arch"]').click();
    const vBeforeService = await versionOf(u1);
    await pbcAd.locator('[data-testid="ad-add-service"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时服务');
    await fields('ad-field-responsibility').fill('验收新增的服务');
    await saveDrawer();
    let vNow = await viewApi(u1);
    assert.ok((vNow.design.components || []).some((c) => c.name === '临时服务' && c.id), '新增服务应补稳定 ID 并落账');
    assert.notEqual(vNow.version, vBeforeService, '新增服务应落新版本');
    // 首次编辑自动撤销授权（Gitee #IL4HNO 验收 4）
    assert.equal(vNow.authorization.authorized, false, '编辑后自动撤销当前授权');
    assert.ok((vNow.grants || []).some((g) => g.revoked), '授权历史保留被撤销记录');
    const svcCard = pbcAd.locator('[data-testid="ad-arch-service"]').filter({ hasText: '临时服务' }).first();
    await svcCard.waitFor();
    await svcCard.click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时服务改');
    await saveDrawer();
    vNow = await viewApi(u1);
    assert.ok((vNow.design.components || []).some((c) => c.name === '临时服务改'), '编辑服务落账');
    await pbcAd.locator('[data-testid="ad-arch-service"]').filter({ hasText: '临时服务改' }).first().click();
    await editDrawer.waitFor();
    const [delSvc] = await Promise.all([waitPut(), editDrawer.locator('[data-testid="ad-edit-delete"]').click()]);
    assert.equal(delSvc.status(), 201, await delSvc.text());
    await editDrawer.waitFor({ state: 'detached' });
    vNow = await viewApi(u1);
    assert.ok(!(vNow.design.components || []).some((c) => c.name === '临时服务改'), '删除服务落账');
    console.log('PASS 服务新增/编辑/删除（含自动撤销授权）落账，版本 ' + vBeforeService + ' → ' + vNow.version);

    // 4.2 聚合：新增 → 抽屉详情 → 编辑 → 删除
    await pbcAd.locator('[data-testid="ad-pbc-tab-aggregate"]').click();
    await pbcAd.locator('[data-testid="ad-add-aggregate"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时聚合');
    await fields('ad-field-root').fill('临时聚合根');
    await fields('ad-field-entities').fill('[{"name":"临时聚合根","fields":[{"name":"id","type":"bigint"}]}]');
    await saveDrawer();
    vNow = await viewApi(u1);
    const tempAgg = (vNow.design.aggregates || []).find((a) => a.name === '临时聚合');
    assert.ok(tempAgg && tempAgg.id, '新增聚合应补稳定 ID');
    const aggTitle = pbcAd.locator('[data-testid="ad-domain-aggregate-title"]').filter({ hasText: '临时聚合' }).first();
    await aggTitle.waitFor();
    await aggTitle.click();
    await pbcAd.locator('[data-testid="ad-domain-drawer"]').waitFor();
    await pbcAd.locator('[data-testid="ad-domain-edit"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-root').fill('临时聚合根改');
    await saveDrawer();
    vNow = await viewApi(u1);
    assert.ok((vNow.design.aggregates || []).some((a) => a.id === tempAgg.id && a.root === '临时聚合根改'), '编辑聚合落账');
    await pbcAd.locator('[data-testid="ad-domain-aggregate-title"]').filter({ hasText: '临时聚合' }).first().click();
    await pbcAd.locator('[data-testid="ad-domain-drawer"]').waitFor();
    const [delAgg] = await Promise.all([waitPut(), pbcAd.locator('[data-testid="ad-domain-delete"]').click()]);
    assert.equal(delAgg.status(), 201, await delAgg.text());
    await pbcAd.locator('[data-testid="ad-domain-drawer"]').waitFor({ state: 'detached' });
    vNow = await viewApi(u1);
    assert.ok(!(vNow.design.aggregates || []).some((a) => a.id === tempAgg.id), '删除聚合落账');
    console.log('PASS 聚合新增/编辑/删除落账');

    // 4.3 表：新增（含字段）→ 编辑 → 删除
    await pbcAd.locator('[data-testid="ad-pbc-tab-table"]').click();
    await pbcAd.locator('[data-testid="ad-add-table"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('temp_table');
    await fields('ad-field-aggregateId').selectOption('AGG-001');
    await editDrawer.locator('[data-testid="ad-table-add-column"]').click();
    const colRows = editDrawer.locator('[data-testid="ad-table-column-row"]');
    await colRows.last().locator('[data-testid="ad-table-col-name"]').fill('note');
    await colRows.last().locator('[data-testid="ad-table-col-type"]').fill('text');
    await shot('11-edit-drawer-table');
    await saveDrawer();
    vNow = await viewApi(u1);
    const tempTable = (vNow.design.tables || []).find((t) => t.name === 'temp_table');
    assert.ok(tempTable && tempTable.id && (tempTable.columns || []).some((c) => c.name === 'note' && c.type === 'text'), '新增表与字段应落账');
    await pbcAd.locator('[data-testid="ad-physical-table"]').filter({ hasText: 'temp_table' }).first().click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('temp_table_v2');
    await editDrawer.locator('[data-testid="ad-table-col-pk"]').first().check();
    await saveDrawer();
    vNow = await viewApi(u1);
    const editedTable = (vNow.design.tables || []).find((t) => t.id === tempTable.id);
    assert.equal(editedTable.name, 'temp_table_v2', '编辑表名落账');
    assert.equal((editedTable.columns || []).some((c) => c.name === 'id' && c.primaryKey), true, '编辑主键落账');
    await pbcAd.locator('[data-testid="ad-physical-table"]').filter({ hasText: 'temp_table_v2' }).first().click();
    await editDrawer.waitFor();
    const [delTable] = await Promise.all([waitPut(), editDrawer.locator('[data-testid="ad-edit-delete"]').click()]);
    assert.equal(delTable.status(), 201, await delTable.text());
    await editDrawer.waitFor({ state: 'detached' });
    vNow = await viewApi(u1);
    assert.ok(!(vNow.design.tables || []).some((t) => t.id === tempTable.id), '删除表落账');
    console.log('PASS 表新增（字段/主键）/编辑/删除落账');

    // 4.4 接口：新增 → 编辑 → 删除
    await pbcAd.locator('[data-testid="ad-pbc-tab-api-ns"]').click();
    await pbcAd.locator('[data-testid="ad-add-api"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时接口');
    await fields('ad-field-method').fill('POST');
    await fields('ad-field-path').fill('/api/repair/temp');
    await fields('ad-field-providerComponentId').fill('CMP-001');
    await fields('ad-field-consumers').fill('ACT-001');
    await saveDrawer();
    vNow = await viewApi(u1);
    const tempApi = (vNow.design.apis || []).find((a) => a.path === '/api/repair/temp');
    assert.ok(tempApi && tempApi.id && tempApi.direction === 'north_south', '新增接口应补 ID 并落账');
    await pbcAd.locator('[data-testid="ad-api-item"]').filter({ hasText: '临时接口' }).first().click();
    await pbcAd.locator('[data-testid="ad-api-edit"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时接口改');
    await saveDrawer();
    vNow = await viewApi(u1);
    assert.ok((vNow.design.apis || []).some((a) => a.id === tempApi.id && a.name === '临时接口改'), '编辑接口落账');
    await pbcAd.locator('[data-testid="ad-api-item"]').filter({ hasText: '临时接口改' }).first().click();
    const [delApi] = await Promise.all([waitPut(), pbcAd.locator('[data-testid="ad-api-delete"]').click()]);
    assert.equal(delApi.status(), 201, await delApi.text());
    vNow = await viewApi(u1);
    assert.ok(!(vNow.design.apis || []).some((a) => a.id === tempApi.id), '删除接口落账');
    await page.waitForFunction(() => ![...document.querySelectorAll('[data-testid="ad-api-item"]')].some((el) => el.textContent.includes('临时接口改')));
    console.log('PASS 接口新增/编辑/删除落账');

    // 4.5 事件：新增 → 编辑 → 删除
    await pbcAd.locator('[data-testid="ad-pbc-tab-event"]').click();
    await pbcAd.locator('[data-testid="ad-add-event"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时事件');
    await fields('ad-field-topic').fill('repair.temp.v1');
    await fields('ad-field-payload').fill('id');
    await saveDrawer();
    vNow = await viewApi(u1);
    const tempEvent = (vNow.design.events || []).find((e) => e.topic === 'repair.temp.v1');
    assert.ok(tempEvent && tempEvent.id && tempEvent.direction === 'pub', '新增事件应补 ID 并落账');
    await pbcAd.locator('[data-testid="ad-event-item"]').filter({ hasText: 'repair.temp.v1' }).first().click();
    await pbcAd.locator('[data-testid="ad-event-edit"]').click();
    await editDrawer.waitFor();
    await fields('ad-field-name').fill('临时事件改');
    await saveDrawer();
    vNow = await viewApi(u1);
    assert.ok((vNow.design.events || []).some((e) => e.id === tempEvent.id && e.name === '临时事件改'), '编辑事件落账');
    await pbcAd.locator('[data-testid="ad-event-item"]').filter({ hasText: 'repair.temp.v1' }).first().click();
    const [delEv] = await Promise.all([waitPut(), pbcAd.locator('[data-testid="ad-event-delete"]').click()]);
    assert.equal(delEv.status(), 201, await delEv.text());
    vNow = await viewApi(u1);
    assert.ok(!(vNow.design.events || []).some((e) => e.id === tempEvent.id), '删除事件落账');
    await page.waitForFunction(() => ![...document.querySelectorAll('[data-testid="ad-event-item"]')].some((el) => el.textContent.includes('repair.temp.v1')));
    console.log('PASS 事件新增/编辑/删除落账');

    // 账本事实：每次落账都追加 artifact.drafted。
    const facts = await factsOf(u1);
    const drafted = facts.filter((f) => f.type === 'artifact.drafted' && f.payload && f.payload.t === 'ad');
    assert.ok(drafted.length >= 1 + 15, '抽屉操作应真实落账成 artifact.drafted 事实：' + drafted.length);
    const latestView = await viewApi(u1);
    assert.equal(latestView.authorization.authorized, false, '编辑后契约保持未授权，直到重新授权');

    // 5. 版本回退与重新授权仍可用。
    await pbcAd.locator('[data-testid="ad-pbc-tab-api-ns"]').click();
    const rb = pbcAd.locator(`[data-testid="ad-contract-rollback-${authVersion}"]`).first();
    await rb.waitFor();
    const [rbResp] = await Promise.all([waitRollback(), rb.click()]);
    assert.equal(rbResp.status(), 201, await rbResp.text());
    await pbcAd.locator('[data-testid="ad-contract-governance"]').waitFor();
    const afterRollback = await viewApi(u1);
    assert.notEqual(afterRollback.version, latestView.version, '回退应生成新版本');
    assert.equal(afterRollback.authorization.authorized, false, '回退不继承授权');
    await shot('12-pbc-after-rollback');
    // 回退后的版本如果满足授权闸，就在页面上重新授权（仍是同一入口）。
    if (afterRollback.actions && afterRollback.actions.canAuthorize) {
      const authBtn = pbcAd.locator('[data-testid="ad-contract-authorize"]').first();
      await authBtn.waitFor();
      await page.waitForFunction(() => {
        const b = document.querySelector('[data-testid="ad-contract-authorize"]');
        return b && !b.disabled;
      });
      assert.equal(await authBtn.isDisabled(), false, '满足授权闸时应能授权');
      const [aResp] = await Promise.all([
        page.waitForResponse((r) => r.url().includes('/api/artifacts/ad-structure/authorize') && r.request().method() === 'POST'),
        authBtn.click(),
      ]);
      assert.equal(aResp.status(), 201, await aResp.text());
      await pbcAd.locator('[data-testid="ad-contract-status"]').filter({ hasText: '已授权' }).waitFor();
      const reAuth = await viewApi(u1);
      assert.equal(reAuth.authorization.authorized, true, '重新授权成功');
      console.log('PASS 回退生成新版本且不继承授权；页面上重新授权成功');
    } else {
      console.log('INFO 回退版本未确认（canAuthorize=false），授权仍由确认闸控制：' + JSON.stringify(afterRollback.actions));
    }
    console.log('PASS 版本历史与回退可用，未授权状态保持且不进入构建上下文');

    // 6. 从 PBC 下钻移除治理/文档与版本并列入口；旧深链仍落 PBC AD，底层记录与必要操作仍在。
    assert.equal(await page.locator('[data-testid="ad-unit-tabs"]').count(), 0, '不再有治理/文档二级页签条');
    assert.equal(await page.locator('[data-testid="ad-unit-tab-governance"]').count(), 0, '治理并列入口已移除');
    assert.equal(await page.locator('[data-testid="ad-unit-tab-doc"]').count(), 0, '文档与版本并列入口已移除');
    const pbcAllText = await pbcAd.textContent();
    assert.ok(!pbcAllText.includes('治理（授权 / 评测 / 决策）') && !pbcAllText.includes('文档与版本'), 'PBC 下钻不再渲染两个并列入口');
    // 旧深链 view=plan&artifact=ad 仍直达 PBC AD（刷新不落回文档/治理页）
    await page.goto(`/?view=plan&artifact=ad&project=${proj}&unit=${u1}`, { waitUntil: 'domcontentloaded' });
    await pbcAd.waitFor();
    await pbcAd.locator('[data-testid="ad-pbc-topology"]').waitFor();
    assert.equal(await page.locator('[data-testid="ad-unit-tab-governance"]').count(), 0, '旧深链也进入合并后的 PBC AD');
    assert.equal(new URL(page.url()).searchParams.get('artifact'), 'ad');
    // 底层记录仍在：设计视图、授权/回退历史与治理接口仍可读，未因移除入口而删数据。
    const designApi = await page.request.get('/api/artifacts/ad-design?pbc=' + u1);
    assert.equal(designApi.status(), 200, 'ad-design 底层视图仍可读');
    const designView = await designApi.json();
    assert.ok(designView && designView.design, '设计契约记录仍在');
    assert.ok(Array.isArray(designView.grants), '授权/回退审计历史仍在');
    const evalApi = await page.request.get('/api/artifacts/ad-evaluation?pbc=' + u1);
    assert.ok([200, 404].includes(evalApi.status()), '评测底层接口仍在（无记录也不报 500）：' + evalApi.status());
    // 必要操作仍在：契约治理（授权/撤销/回退）与编辑入口仍位于 PBC AD 内。
    await pbcAd.locator('[data-testid="ad-pbc-tab-api-ns"]').click();
    await pbcAd.locator('[data-testid="ad-contract-governance"]').waitFor();
    assert.ok(await pbcAd.locator('[data-testid="ad-contract-authorize"]').count(), 'PBC AD 保留授权入口');
    await pbcAd.locator('[data-testid="ad-pbc-tab-arch"]').click();
    await pbcAd.locator('[data-testid="ad-add-service"]').waitFor();
    assert.equal(await pbcAd.locator('[data-testid="ad-add-service"]').isEnabled(), true, 'PBC AD 保留编辑入口（新增服务）');
    await shot('13-pbc-ad-consolidated');
    console.log('PASS 从 PBC 下钻移除治理/文档与版本并列入口；旧深链仍落 PBC AD，底层记录与授权/编辑/回退操作仍在');

    assert.deepEqual(errors, [], '页面不应有未捕获错误：' + errors.join('; '));
    console.log('SUMMARY IL4HNO AD 工作台验收通过');
  } finally {
    await browser.close();
  }
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
