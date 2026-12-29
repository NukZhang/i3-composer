// PBC AD 接口/事件详情在广告拦截器 EasyList 规则与 p0f03 真实数据结构下的端到端回归验收（Gitee #IL6X80）。
//
// 覆盖：
// 1. 注入官方 EasyList 全局元素隐藏规则（##.ad-detail / ##.ad-field / ##.ad-bar / ##.ad-grid / ##.ad-row / ##.ad-table / ##.ad-tabs）；
// 2. 用测试环境 p0f03/pbc-52e84a0f（物联接入域）与 p0f03/pbc-77a790af（设备与运行域）等价真实结构驱动渲染；
// 3. 用本机实库 pb77f（物联接入域 & 设备与运行域）真实接口联调验证；
// 4. 覆盖亮色/暗色主题、BA/SA 角色、隐藏/展开右栏、宽/中/窄屏与编辑抽屉表单可见性，断言 width>300、height>200、非空文本、0 console/page error。
//
// 用法：BASE=http://127.0.0.1:8080 SHOTS=/tmp/shots PLAYWRIGHT_PATH=... node web/e2e/acceptance_ad_detail_p0f03.cjs
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const SHOTS = process.env.SHOTS || '';
const CHROME = process.env.CHROMIUM_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';

// 官方 EasyList（easylist_general_hide.txt）命中的全局元素隐藏规则
const EASYLIST_COSMETIC_CSS = `
.ad-detail,
.ad-field,
.ad-bar,
.ad-grid,
.ad-row,
.ad-table,
.ad-tabs,
.ad-box,
.ad-drawer {
  display: none !important;
}
`;

function buildP0f03Fixtures() {
  const mkExtraApis = (prefix, pbcId, compId, start, count) => {
    const out = [];
    for (let i = 0; i < count; i += 1) {
      const n = start + i;
      out.push({
        id: `API-${String(n).padStart(3, '0')}`,
        name: `${prefix}扩展接口 ${n}`,
        method: n % 2 === 0 ? 'GET' : 'POST',
        path: `/api/${prefix === '物联' ? 'iot' : 'asset'}/ext-${n}`,
        direction: 'north_south',
        providerPbcId: pbcId,
        providerComponentId: compId,
        consumers: ['ACT-001'],
        request: `分页与过滤条件 #${n}`,
        response: `结果列表 #${n}`,
      });
    }
    return out;
  };

  const iotNs = [
    { id: 'API-001', name: '注册设备', method: 'POST', path: '/api/iot/devices', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备标识、名称、类型、协议、接入地址、采集周期、认证方式、功能位置KKS', response: '设备ID、状态已注册-未认证、密钥一次性返回', errors: [{ code: 'E_DEVICE_DUPLICATE', meaning: '设备标识在租户内已存在' }] },
    { id: 'API-002', name: '查询接入台账', method: 'GET', path: '/api/iot/devices', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '分页、关键字', response: '接入台账列表' },
    { id: 'API-003', name: '批量补关联业务设备', method: 'POST', path: '/api/iot/devices/batch-link', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备映射表', response: '补关联结果' },
    { id: 'API-004', name: '重置设备密钥', method: 'POST', path: '/api/iot/devices/{deviceId}/secret/reset', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备ID', response: '新密钥' },
    { id: 'API-005', name: '停用设备', method: 'POST', path: '/api/iot/devices/{deviceId}/disable', direction: 'north_south', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备ID、停用原因', response: '设备状态停用', errors: [{ code: 'E_DEVICE_STATE_INVALID', meaning: '设备状态不允许停用' }] },
    ...mkExtraApis('物联', 'PBC-001', 'CMP-001', 6, 24),
  ];
  const iotEw = [
    { id: 'API-031', name: '设备数据上报', method: 'POST', path: '/api/iot/ingest/telemetry', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-016'], request: '设备标识、测点数据、质量码、时间戳', response: '写入结果' },
    { id: 'API-032', name: '网关补传上报', method: 'POST', path: '/api/iot/ingest/backfill', direction: 'east_west', providerPbcId: 'PBC-001', providerComponentId: 'CMP-001', consumers: ['ACT-016'], request: '补传数据包', response: '补传确认' },
  ];
  const iotEvs = [
    { id: 'EVT-001', name: '设备已注册', topic: 'iot.device.registered', direction: 'pub', producerPbcId: 'PBC-001', producerComponentId: 'CMP-001', consumers: ['PBC-002'], payload: '设备ID、设备标识、功能位置KKS、协议、注册时间' },
    { id: 'EVT-002', name: '设备已停用', topic: 'iot.device.disabled', direction: 'pub', producerPbcId: 'PBC-001', producerComponentId: 'CMP-001', consumers: ['PBC-002'], payload: '设备ID、停用原因、操作时间' },
  ];

  const assetNs = [
    { id: 'API-001', name: '查询设备台账列表', method: 'GET', path: '/api/asset/list', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001', 'ACT-011'], request: '分页、筛选、关键字', response: '设备台账12列分页数据', errors: [{ code: 'E_FORBIDDEN', meaning: '无数据权限' }] },
    { id: 'API-002', name: '新增设备', method: 'POST', path: '/api/asset', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备基础属性', response: '设备编码' },
    { id: 'API-003', name: '编辑设备', method: 'PUT', path: '/api/asset/{assetCode}', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '设备变更字段', response: '更新结果' },
    { id: 'API-004', name: '查询设备详情', method: 'GET', path: '/api/asset/{assetCode}', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: 'assetCode', response: '台账完整详情' },
    { id: 'API-005', name: '发起设备调拨', method: 'POST', path: '/api/asset/{assetCode}/transfer', direction: 'north_south', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['ACT-001'], request: '调出/调入部门、位置节点、生效日期、原因', response: '调拨单号与审批状态' },
    ...mkExtraApis('台账', 'PBC-002', 'CMP-001', 6, 33),
  ];
  const assetEw = [
    { id: 'API-041', name: '推送物联设备关联', method: 'POST', path: '/api/asset/internal/iot-link', direction: 'east_west', providerPbcId: 'PBC-002', providerComponentId: 'CMP-001', consumers: ['PBC-001'], request: 'deviceId、assetCode', response: '关联确认' },
  ];
  const assetEvs = [
    { id: 'EVT-001', name: '设备主数据变更事件', topic: 'asset.changed', direction: 'pub', producerPbcId: 'PBC-002', producerComponentId: 'CMP-001', payload: '设备编码、变更类型、变更原因、操作人' },
    { id: 'EVT-002', name: '设备调拨发起事件', topic: 'asset.transfer.started', direction: 'pub', producerPbcId: 'PBC-002', producerComponentId: 'CMP-001', payload: '调拨单号、设备编码、目标位置' },
  ];

  return {
    'pbc-52e84a0f': {
      unit: 'pbc-52e84a0f',
      version: '1.0.4',
      stageScope: 'pbc_detail',
      pbcGroups: [{ pbc: { id: 'PBC-001', name: '物联接入域' }, components: [{ id: 'CMP-001', name: 'iot-ingest-service' }], aggregates: [], tables: [], apis: [...iotNs, ...iotEw], events: iotEvs, sequences: [] }],
      apis: { northSouth: iotNs, eastWest: iotEw, unlabeled: [] },
      events: { published: iotEvs, subscribed: [], unlabeled: [] },
      apiSpecs: [],
      eventSpecs: [],
      traceLinks: [],
      unowned: { datastores: [], middleware: [] },
      sequences: { system: [], pbc: [] },
      coverage: { missing: [] },
      validation: { issues: [] },
      authorization: { authorized: false },
      grants: [],
      actions: { canAuthorize: true, canRevokeAuthorization: false, canRollback: false },
      project: { actorNames: { 'ACT-001': '园区管理员', 'ACT-016': '园区边缘网关' }, pbcNames: { 'PBC-001': '物联接入域', 'PBC-002': '设备与运行域' }, subscriptions: [], eventFlows: [] },
    },
    'pbc-77a790af': {
      unit: 'pbc-77a790af',
      version: '1.0.1',
      stageScope: 'pbc_detail',
      pbcGroups: [{ pbc: { id: 'PBC-002', name: '设备与运行域' }, components: [{ id: 'CMP-001', name: '设备台账服务' }], aggregates: [], tables: [], apis: [...assetNs, ...assetEw], events: assetEvs, sequences: [] }],
      apis: { northSouth: assetNs, eastWest: assetEw, unlabeled: [] },
      events: { published: assetEvs, subscribed: [], unlabeled: [] },
      apiSpecs: [],
      eventSpecs: [],
      traceLinks: [],
      unowned: { datastores: [], middleware: [] },
      sequences: { system: [], pbc: [] },
      coverage: { missing: [] },
      validation: { issues: [] },
      authorization: { authorized: false },
      grants: [],
      actions: { canAuthorize: true, canRevokeAuthorization: false, canRollback: false },
      project: { actorNames: { 'ACT-001': '园区管理员', 'ACT-011': '数字化专员' }, pbcNames: { 'PBC-001': '物联接入域', 'PBC-002': '设备与运行域' }, subscriptions: [], eventFlows: [] },
    },
  };
}

async function assertDetailVisible(page, testId, expectedPattern, label, minW = 300, minH = 200) {
  const info = await page.evaluate((tid) => {
    const el = document.querySelector(`[data-testid="${tid}"]`);
    if (!el) return { exists: false };
    const cs = getComputedStyle(el);
    const rect = el.getBoundingClientRect();
    return {
      exists: true,
      className: el.className,
      display: cs.display,
      visibility: cs.visibility,
      opacity: cs.opacity,
      width: Math.round(rect.width),
      height: Math.round(rect.height),
      text: (el.innerText || '').trim(),
    };
  }, testId);

  assert.equal(info.exists, true, `${label}: detail 元素不存在`);
  assert.notEqual(info.display, 'none', `${label}: detail 被隐藏 (display:none)`);
  assert.equal(info.visibility, 'visible', `${label}: detail visibility 异常`);
  assert.equal(info.opacity, '1', `${label}: detail opacity 异常`);
  assert.ok(!info.className.split(/\s+/).includes('ad-detail'), `${label}: detail 严禁含 ad-detail 类名`);
  assert.ok(info.width > minW, `${label}: detail 宽度 ${info.width}px <= ${minW}px`);
  assert.ok(info.height > minH, `${label}: detail 高度 ${info.height}px <= ${minH}px`);
  assert.ok(info.text.length > 20, `${label}: detail 文本为空`);
  if (expectedPattern) {
    assert.match(info.text, expectedPattern, `${label}: detail 文本未命中预期 ${expectedPattern}`);
  }
  console.log(`  [PASS] ${label} -> ${info.width}x${info.height}px, class="${info.className}", text="${info.text.slice(0, 60).replace(/\n/g, ' ')}..."`);
}

async function switchRole(page, role) {
  const btn = page.locator('.rolebtn').filter({ hasText: new RegExp(`^${role}$`) }).first();
  if (await btn.isVisible().catch(() => false)) {
    const isOn = await btn.evaluate((el) => el.classList.contains('on'));
    if (!isOn) {
      await btn.click();
      await page.waitForTimeout(500);
    }
  }
}

async function setTheme(page, mode) {
  await page.evaluate((m) => {
    localStorage.setItem('i3-theme', m);
    document.body.classList.toggle('light', m === 'light');
  }, mode);
  await page.waitForTimeout(200);
}

async function saveShot(page, name) {
  if (!SHOTS) return;
  mkdirSync(SHOTS, { recursive: true });
  await page.screenshot({ path: join(SHOTS, name), fullPage: false });
}

async function runScenario({ browser, name, viewport, theme, role, mockP0f03, unit, project, steps, expandRightPane = false, checkEditDrawer = false }) {
  console.log(`\n=== Scenario: ${name} (${viewport.width}x${viewport.height}, theme=${theme}, role=${role}, rightPane=${expandRightPane}) ===`);
  const context = await browser.newContext({ viewport, colorScheme: theme });
  const page = await context.newPage();

  const consoleErrors = [];
  const pageErrors = [];
  page.on('console', (m) => { if (m.type() === 'error') consoleErrors.push(m.text()); });
  page.on('pageerror', (e) => pageErrors.push(String(e)));

  await page.addInitScript((m) => {
    localStorage.setItem('i3-theme', m);
  }, theme);

  if (mockP0f03) {
    const fixtures = buildP0f03Fixtures();
    await page.route('**/api/**', async (route) => {
      const url = route.request().url();
      const u = new URL(url);
      if (u.pathname === '/api/projects') {
        const resp = await route.fetch();
        const j = await resp.json();
        const projects = Array.isArray(j.projects) ? [...j.projects] : [];
        if (!projects.some((p) => p.id === 'p0f03')) {
          projects.push({ id: 'p0f03', ws: '', name: 'GinSpace项目测试', owner: 'BA' });
        }
        return route.fulfill({ status: resp.status(), contentType: 'application/json', body: JSON.stringify({ ...j, projects }) });
      }
      if (u.pathname === '/api/units') {
        const resp = await route.fetch();
        const j = await resp.json();
        const units = Array.isArray(j.units) ? [...j.units] : [];
        if (!units.some((x) => x.id === 'pbc-52e84a0f')) {
          units.push({ id: 'pbc-52e84a0f', name: '物联接入域', code: 'PBC-001', kind: 'pbc', proj: 'p0f03', head: '1.0.4', line: '1.0' });
        }
        if (!units.some((x) => x.id === 'pbc-77a790af')) {
          units.push({ id: 'pbc-77a790af', name: '设备与运行域', code: 'PBC-002', kind: 'pbc', proj: 'p0f03', head: '1.0.1', line: '1.0' });
        }
        return route.fulfill({ status: resp.status(), contentType: 'application/json', body: JSON.stringify({ ...j, units }) });
      }
      if (u.pathname === '/api/state') {
        const pbc = u.searchParams.get('pbc') || '';
        if (fixtures[pbc]) {
          const fx = fixtures[pbc];
          return route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              pbc,
              project: 'p0f03',
              name: fx.pbcGroups[0].pbc.name,
              kind: 'pbc',
              versions: { ad: [{ v: fx.version, st: 'draft' }] },
            }),
          });
        }
        return route.continue();
      }
      if (u.pathname === '/api/artifacts/ad-design') {
        const pbc = u.searchParams.get('pbc') || u.searchParams.get('unit') || '';
        if (fixtures[pbc]) {
          return route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(fixtures[pbc]),
          });
        }
        return route.continue();
      }
      if (url.includes('p0f03') || url.includes('pbc-52e84a0f') || url.includes('pbc-77a790af')) {
        const resp = await route.fetch();
        if (resp.status() === 404) {
          return route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
        }
        return route.fulfill({ response: resp });
      }
      return route.continue();
    });
  }

  await page.goto(`${BASE}/?view=plan&project=${project}&unit=${unit}&artifact=ad`, { waitUntil: 'domcontentloaded', timeout: 30000 });
  await page.locator('[data-testid="ad-pbc-tab-api-ns"]').waitFor({ timeout: 25000 });
  await setTheme(page, theme);
  await switchRole(page, role);

  // 注入官方 EasyList 全局元素隐藏规则，模拟 uBlock Origin / AdBlock / Adblock Plus / AdGuard / Brave
  await page.addStyleTag({ content: EASYLIST_COSMETIC_CSS });

  if (expandRightPane) {
    const toggleBtn = page.locator('button').filter({ hasText: '显示右栏' }).first();
    if (await toggleBtn.isVisible().catch(() => false)) {
      await toggleBtn.click();
      await page.waitForTimeout(300);
    }
  }

  for (const step of steps) {
    await page.locator(`[data-testid="ad-pbc-tab-${step.tab}"]`).click();
    await page.waitForTimeout(350);
    if (typeof step.itemIndex === 'number') {
      const sel = step.tab === 'event' ? '[data-testid="ad-event-item"]' : '[data-testid="ad-api-item"]';
      const items = page.locator(sel);
      const count = await items.count();
      if (count > step.itemIndex) {
        await items.nth(step.itemIndex).click();
        await page.waitForTimeout(300);
      }
    }
    const detailTestId = step.tab === 'event' ? 'ad-event-detail' : 'ad-api-detail';
    await assertDetailVisible(page, detailTestId, step.expect, `${name}/${step.tab}`, step.minW || 300, step.minH || 200);
    if (step.shot) await saveShot(page, step.shot);
  }

  if (checkEditDrawer) {
    await page.locator('[data-testid="ad-pbc-tab-api-ns"]').click();
    await page.waitForTimeout(250);
    const editBtn = page.locator('[data-testid="ad-api-edit"]').first();
    if (await editBtn.isEnabled()) {
      await editBtn.click();
      await page.waitForTimeout(300);
      const drawerInfo = await page.evaluate(() => {
        const d = document.querySelector('[data-testid="ad-edit-drawer"]');
        const field = d ? d.querySelector('.arch-field') : null;
        return {
          drawerDisplay: d ? getComputedStyle(d).display : null,
          fieldDisplay: field ? getComputedStyle(field).display : null,
          fieldRect: field ? field.getBoundingClientRect().toJSON() : null,
        };
      });
      assert.notEqual(drawerInfo.drawerDisplay, 'none', `${name}: 编辑抽屉不应被 EasyList 隐藏`);
      assert.notEqual(drawerInfo.fieldDisplay, 'none', `${name}: 编辑抽屉表单行不应被 EasyList ##.ad-field 隐藏`);
      assert.ok(drawerInfo.fieldRect && drawerInfo.fieldRect.height > 20, `${name}: 编辑抽屉表单行高度应 > 20px`);
      console.log(`  [PASS] ${name}/edit-drawer -> field display=${drawerInfo.fieldDisplay}, h=${Math.round(drawerInfo.fieldRect.height)}px`);
      await page.keyboard.press('Escape');
    }
  }

  assert.deepEqual(pageErrors, [], `${name}: 不得出现 pageerror: ${pageErrors.join('; ')}`);
  assert.deepEqual(consoleErrors, [], `${name}: 不得出现 console error: ${consoleErrors.join('; ')}`);
  await context.close();
}

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  try {
    // 1. p0f03 物联接入域（亮色 + BA + EasyList 注入 + 1440x900，对应图 1 + 东西向 + 事件 + 编辑抽屉）
    await runScenario({
      browser,
      name: 'p0f03-iot-light-BA-1440',
      viewport: { width: 1440, height: 900 },
      theme: 'light',
      role: 'BA',
      mockP0f03: true,
      project: 'p0f03',
      unit: 'pbc-52e84a0f',
      checkEditDrawer: true,
      steps: [
        { tab: 'api-ns', itemIndex: 4, expect: /停用设备[\s\S]*\/api\/iot\/devices\/\{deviceId\}\/disable/, shot: 'p0f03_iot_light_BA_ns5.png' },
        { tab: 'api-ew', itemIndex: 0, expect: /设备数据上报[\s\S]*\/api\/iot\/ingest\/telemetry/, shot: 'p0f03_iot_light_BA_ew1.png' },
        { tab: 'event', itemIndex: 0, expect: /设备已注册[\s\S]*iot\.device\.registered/, shot: 'p0f03_iot_light_BA_ev1.png' },
      ],
    });

    // 2. p0f03 设备与运行域（亮色 + BA + EasyList 注入 + 1728x1000，对应图 2 & 图 3）
    await runScenario({
      browser,
      name: 'p0f03-asset-light-BA-1728',
      viewport: { width: 1728, height: 1000 },
      theme: 'light',
      role: 'BA',
      mockP0f03: true,
      project: 'p0f03',
      unit: 'pbc-77a790af',
      steps: [
        { tab: 'api-ns', itemIndex: 0, expect: /查询设备台账列表[\s\S]*\/api\/asset\/list/, shot: 'p0f03_asset_light_BA_ns1.png' },
        { tab: 'api-ew', itemIndex: 0, expect: /推送物联设备关联[\s\S]*\/api\/asset\/internal\/iot-link/ },
        { tab: 'event', itemIndex: 0, expect: /设备主数据变更事件[\s\S]*asset\.changed/, shot: 'p0f03_asset_light_BA_ev1.png' },
      ],
    });

    // 3. p0f03 物联接入域（暗色 + SA + 展开右栏 + EasyList 注入 + 1440x900）
    await runScenario({
      browser,
      name: 'p0f03-iot-dark-SA-rpOpen',
      viewport: { width: 1440, height: 900 },
      theme: 'dark',
      role: 'SA',
      mockP0f03: true,
      project: 'p0f03',
      unit: 'pbc-52e84a0f',
      expandRightPane: true,
      steps: [
        { tab: 'api-ns', itemIndex: 4, expect: /停用设备/, shot: 'p0f03_iot_dark_SA_ns5.png' },
        { tab: 'api-ew', itemIndex: 0, expect: /设备数据上报/ },
        { tab: 'event', itemIndex: 0, expect: /设备已注册/ },
      ],
    });

    // 4. 窄屏（760x900 + EasyList 注入）
    await runScenario({
      browser,
      name: 'p0f03-asset-narrow-760',
      viewport: { width: 760, height: 900 },
      theme: 'light',
      role: 'BA',
      mockP0f03: true,
      project: 'p0f03',
      unit: 'pbc-77a790af',
      steps: [
        { tab: 'api-ns', itemIndex: 0, expect: /查询设备台账列表/, minW: 300, minH: 200 },
        { tab: 'event', itemIndex: 0, expect: /设备主数据变更事件/, minW: 300, minH: 200 },
      ],
    });

    // 5. 本机实库 pb77f 真实数据联调（物联接入域 + 设备与运行域，亮色 BA 与 暗色 SA，均注入 EasyList）
    const unitsRes = await fetch(`${BASE}/api/units`).then((r) => r.json()).catch(() => ({ units: [] }));
    const pb77fUnits = (unitsRes.units || []).filter((u) => u.proj === 'pb77f' && u.kind === 'pbc');
    if (pb77fUnits.length >= 2) {
      await runScenario({
        browser,
        name: 'local-pb77f-unit1-light-BA',
        viewport: { width: 1440, height: 900 },
        theme: 'light',
        role: 'BA',
        mockP0f03: false,
        project: 'pb77f',
        unit: pb77fUnits[0].id,
        steps: [
          { tab: 'api-ns', itemIndex: 0, expect: /名称|方法与路径/, shot: 'local_pb77f_u1_light_BA_ns.png' },
          { tab: 'api-ew', itemIndex: 0, expect: /名称|方法与路径|尚未登记/ },
          { tab: 'event', itemIndex: 0, expect: /事件名称|Topic|尚未登记/, shot: 'local_pb77f_u1_light_BA_ev.png' },
        ],
      });
      await runScenario({
        browser,
        name: 'local-pb77f-unit2-dark-SA',
        viewport: { width: 1440, height: 900 },
        theme: 'dark',
        role: 'SA',
        mockP0f03: false,
        project: 'pb77f',
        unit: pb77fUnits[1].id,
        steps: [
          { tab: 'api-ns', itemIndex: 0, expect: /名称|方法与路径/, shot: 'local_pb77f_u2_dark_SA_ns.png' },
          { tab: 'api-ew', itemIndex: 0, expect: /名称|方法与路径|尚未登记/ },
          { tab: 'event', itemIndex: 0, expect: /事件名称|Topic|尚未登记/ },
        ],
      });
    } else {
      console.log('Skipping live pb77f check (project pb77f not present on target BASE)');
    }

    console.log('\nALL ACCEPTANCE CHECKS PASSED!');
  } finally {
    await browser.close();
  }
})();
