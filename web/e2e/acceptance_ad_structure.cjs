// AD 结构化验收（Gitee #IL2RJA）：结构视图、抽取、确认、依赖对不上蓝图、
// 以及未确认时「以 Markdown 为准」的判定口径。
//
// 判据是账本（GET /api/facts 里的 artifact.drafted 载荷）与结构读接口，
// 不光看页面文案：页面说「已确认」必须对应账本上真实存在的一版确认。
//
// 用法：BASE=http://127.0.0.1:18120 RUN_TAG=xxx SHOTS=... node acceptance_ad_structure.cjs
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-12);
const shots = process.env.SHOTS;

const adMD = (depUnit) => [
  '# 收费缴费 · 技术设计',
  '',
  '## 1. 组件',
  '',
  '| 名称 | 类型 | 职责 | 端口 |',
  '|---|---|---|---|',
  '| 收费服务 | 服务 | 生成与查询账单 | 8080 |',
  '| 收费前端 | 页面 | 业主人机界面 | |',
  '',
  '## 2. 接口',
  '',
  '| 方法 | 路径 | 说明 | 入参 | 出参 | 错误码 |',
  '|---|---|---|---|---|---|',
  '| GET | `/api/fees` | 列表 | account | id、amount | — |',
  '| POST | `/api/fees/generate` | 批量生成 | account | id | 409 幂等冲突 |',
  '',
  '## 3. 事件',
  '',
  '| 主题 | 方向 | 载荷 |',
  '|---|---|---|',
  '| `fee.bill.created` | pub | id、amount |',
  '',
  '## 4. 数据模型',
  '',
  '| 实体 | 字段 | 关系 |',
  '|---|---|---|',
  '| 账单 | id:bigint、amount:decimal* | |',
  '',
  '## 5. 依赖',
  '',
  `- 依赖 \`${depUnit}\`：\`GET /api/${depUnit}/things\``,
  '',
].join('\n');

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 980 } });
    page.setDefaultTimeout(12000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    const stage = page.locator('main.stage');
    // 截图前等 toast 自己退场：它浮在页面底部，会正好盖住结构卡片的两行证据。
    const shot = async (name) => {
      if (!shots) return;
      const toasts = page.locator('.tst');
      await toasts.first().waitFor({ state: 'detached', timeout: 5000 }).catch(() => {});
      await page.screenshot({ path: join(shots, name + '.png'), animations: 'disabled', fullPage: true });
    };
    const api = (path, init) => page.request.fetch(path, init || {});

    // 1. 签名会话：结构化的确认挂 PO/AD 权限，未签名一律 403。
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    await page.locator('.rolebar .rolebtn.on').getByText('PA', { exact: true }).waitFor();

    // 2. 建项目与两个单元：bpa 有 AD，bpb 还没有任何接口/事件证据。
    const created = await page.request.post('/api/projects', { data: { name: 'AD 结构化-' + run } });
    assert.equal(created.status(), 201, await created.text());
    const { id: proj } = await created.json();
    const suffix = run.slice(0, 6);
    const unitA = 'adbpa' + suffix;
    const unitB = 'adbpb' + suffix;
    for (const [id, name] of [[unitA, '收费缴费'], [unitB, '账单']]) {
      const r = await page.request.post('/api/units', { data: { id, name, kind: 'pbc', proj } });
      assert.equal(r.status(), 201, await r.text());
    }
    const saved = await api(`/api/artifacts?pbc=${unitA}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      data: JSON.stringify({ artifact: 'ad', text: adMD(unitB), note: '结构化验收正文' }),
    });
    assert.equal(saved.status(), 201, await saved.text());
    console.log('PASS 项目、单元与 AD 正文通过真实接口建好');

    // 3. 进入方案页的 AD：默认直接进入 PBC AD；治理/文档与版本并列入口已移除。
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator(`.sidebar [data-proj="${proj}"]`).click();
    await page.locator('.sidebar .trow').filter({ hasText: '收费缴费' }).click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '方案' }).click();
    await page.locator('.ptabs').getByText('AD', { exact: true }).click();
    const pbcAd = stage.locator('[data-testid="ad-pbc-ad"]');
    await pbcAd.waitFor();
    assert.equal(await stage.locator('[data-testid="ad-unit-tabs"]').count(), 0, 'PBC 下钻不再有治理/文档与版本并列入口');
    assert.equal(await stage.locator('[data-testid="ad-unit-tab-doc"]').count(), 0, '文档与版本入口已移除');
    assert.equal(await stage.locator('[data-testid="ad-unit-tab-governance"]').count(), 0, '治理入口已移除');
    assert.ok(await pbcAd.locator('[data-testid="ad-back-overview"]').count(), 'PBC AD 保留返回项目 AD 入口');
    // 结构结论仍以服务端 /api/artifacts/ad-structure 为准：未确认前以 Markdown 为准，计数取预填。
    let sv = await (await api(`/api/artifacts/ad-structure?pbc=${unitA}`)).json();
    assert.ok(sv.resolution.authorityText.includes('以 Markdown 为准'), sv.resolution.authorityText);
    assert.equal(sv.resolution.authority, 'markdown');
    assert.equal(sv.resolution.counts.apis, 2, 'Markdown 预填应数出 2 个接口');
    assert.ok(sv.blueprint.known, '声明了依赖就要核对蓝图');
    assert.ok((sv.blueprint.issues || []).length >= 1, '依赖在蓝图上对不上要明确给出，而不是静默');
    assert.match(JSON.stringify(sv.blueprint.issues), /对不上|判不了/, '依赖核对失败原因应可读');
    await shot('01-ad-pbc-before-extract');

    // 4. 按正文抽取：落一版未确认的草稿，服务端结论仍以 Markdown 为准，并写明原因。
    const extracted = await api(`/api/artifacts/ad-structure?pbc=${unitA}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      data: JSON.stringify({ action: 'extract', expected: sv.etag, note: '抽取初始化草稿' }),
    });
    assert.equal(extracted.status(), 201, await extracted.text());
    const extractedBody = await extracted.json();
    assert.equal(extractedBody.confirmed, false, '抽取只能产出未确认的结构');
    sv = await (await api(`/api/artifacts/ad-structure?pbc=${unitA}`)).json();
    assert.equal(sv.resolution.authority, 'markdown');
    assert.ok(sv.resolution.authorityText.includes('以 Markdown 为准'));
    assert.ok((sv.resolution.reason || '').includes('未确认') || JSON.stringify(sv.resolution).includes('未确认'), '理由应写明未确认：' + (sv.resolution.reason || ''));
    assert.ok(sv.resolution.draft, '抽取的未确认草稿应可读回');
    // PBC AD 页的来源标也随服务端投影变为未确认草稿。
    await page.reload({ waitUntil: 'domcontentloaded' });
    await pbcAd.waitFor();
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="ad-pbc-source"]');
      return el && el.textContent.includes('未确认草稿');
    });
    await shot('02-ad-pbc-extracted-draft');
    console.log('PASS 抽取落未确认草稿，服务端仍以 Markdown 为准并写出原因：' + extractedBody.version);

    // 5. 人确认：落新草稿并带确认人；服务端改成以结构为准，PBC AD 来源标读回已确认结构。
    const toConfirm = sv.resolution.preview || sv.resolution.draft;
    assert.ok(toConfirm, '确认需要一份可确认的结构');
    const confirmed = await api(`/api/artifacts/ad-structure?pbc=${unitA}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      data: JSON.stringify({ action: 'confirm', expected: sv.etag, structure: toConfirm, note: '确认结构化契约' }),
    });
    assert.equal(confirmed.status(), 201, await confirmed.text());
    const confirmedBody = await confirmed.json();
    assert.equal(confirmedBody.confirmed, true);
    assert.equal(confirmedBody.confirmedBy, 'PA', '确认人应是当前会话角色');
    sv = await (await api(`/api/artifacts/ad-structure?pbc=${unitA}`)).json();
    assert.equal(sv.resolution.authority, 'structure');
    assert.ok(sv.resolution.authorityText.includes('以结构化契约为准'));
    assert.ok(sv.resolution.structure && sv.resolution.structure.confirmed === true, '已确认结构应可读回');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await pbcAd.waitFor();
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="ad-pbc-source"]');
      return el && el.textContent.includes('已确认结构');
    });
    const boundaryText = await pbcAd.locator('[data-testid="ad-arch-boundary"]').textContent();
    assert.ok(boundaryText.includes('收费服务'), '确认后 PBC 架构应使用已确认结构呈现服务组件：' + boundaryText.slice(0, 120));
    await shot('03-ad-pbc-confirmed');
    console.log('PASS 确认落新草稿 ' + confirmedBody.version + '，确认人 PA，页面与接口改为以结构为准');

    // 6. 账本证据：两版都落了 artifact.drafted；正文与结构以按版本读的接口为准。
    const factsResp = await api(`/api/facts?pbc=${unitA}`);
    const { facts } = await factsResp.json();
    const adFacts = facts.filter((f) => f.type === 'artifact.drafted' && f.payload && f.payload.t === 'ad');
    assert.ok(adFacts.length >= 3, 'AD 至少应有正文、抽取、确认三版：' + adFacts.length);
    const confirmedFact = adFacts.find((f) => f.payload.v === confirmedBody.version);
    assert.ok(confirmedFact, '确认版本要在账本上');
    assert.equal(confirmedFact.payload.source, '手动编辑');
    assert.equal(confirmedFact.actor, 'PA');
    const versionResp = await api(`/api/artifacts/ad-structure/version?pbc=${unitA}&v=${confirmedBody.version}`);
    assert.equal(versionResp.status(), 200, await versionResp.text());
    const versionView = await versionResp.json();
    assert.equal(versionView.stored.confirmed, true, '账本上这一版的结构应是已确认');
    assert.equal(versionView.stored.confirmedBy, 'PA');
    assert.ok(versionView.text.includes('## 5. 依赖'), 'Markdown 正文必须与结构并存');
    console.log('PASS 账本上确认版本带已确认结构、Markdown 原样保留（seq ' + confirmedFact.seq + '）');

    // 7. 依赖核对换成「已对上」：给 bpb 人工登记 bpa 依赖的那个接口。
    const meta = await api(`/api/projects/${proj}/units/${unitB}/blueprint`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      data: JSON.stringify({ apis: [{ name: '物品列表', method: 'GET', path: `/api/${unitB}/things` }] }),
    });
    assert.equal(meta.status(), 200, await meta.text());
    const afterMeta = await (await api(`/api/artifacts/ad-structure?pbc=${unitA}`)).json();
    assert.ok(afterMeta.blueprint.known, '依赖核对仍应为可判定');
    assert.equal((afterMeta.blueprint.issues || []).length, 0, '补齐蓝图接口后依赖应已对上：' + JSON.stringify(afterMeta.blueprint.issues));

    // 8. 蓝图页的契约改成来自已确认结构：来源文案与蓝图摘要同步。
    await page.locator('.mods').getByRole('button', { name: '蓝图', exact: true }).click();
    await stage.locator('[data-testid="blueprint-units"]').waitFor();
    const contract = stage.locator(`[data-contract="${unitA}"]`);
    await contract.waitFor();
    const contractText = await contract.textContent();
    assert.match(contractText, /GET/, '蓝图契约应含结构里的接口');
    assert.match(contractText, /fee\.bill\.created/, '蓝图契约应含结构里的事件');
    await shot('04-blueprint-from-structure');

    // 9. 读旧版本：旧版 1.0.1 没有结构化区块，按版本读的结构结论不能冒充最新版已确认结构。
    await page.locator('.trow.sub2, .trow').filter({ hasText: '方案' }).first().click();
    await pbcAd.waitFor();
    const verList = (await (await api(`/api/artifacts/ad-structure?pbc=${unitA}`)).json()).version;
    assert.ok(verList);
    const oldResp = await api(`/api/artifacts/ad-structure/version?pbc=${unitA}&v=1.0.1`);
    assert.equal(oldResp.status(), 200, await oldResp.text());
    const oldView = await oldResp.json();
    assert.equal(oldView.stored, undefined, '旧版 1.0.1 不应带结构化契约');
    assert.ok(!oldView.resolution || !oldView.resolution.structure, '读旧版本时不能带入最新版已确认的结构');
    assert.notEqual(oldView.resolution && oldView.resolution.authority, 'structure', '旧版不能声称以已确认结构为准');
    assert.ok((oldView.text || '').length > 0, '旧版正文仍可读');
    await shot('05-old-version-without-structure');
    console.log('PASS 读旧版本时结构结论跟着版本走，不冒充最新版已确认结构');

    assert.deepEqual(errors, [], '页面不应有未捕获错误');
    console.log('SUMMARY 全流程通过');
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error('FAILED', err);
  process.exit(1);
});