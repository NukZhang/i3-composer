// IL4IIE 医美 BRD 系统设计恢复验收：受控 B 阶段失败 → 总览可见 → 从 B 续跑 →
// 完成快照候选 PBC 只读预览 → 显式确认绑定到交付单元 → 绑定后可编辑且未自动授权。
//
// 用法（独立隔离实例 + 可控模型替身，不要在 18164 演示实例上跑）：
//   BASE=http://127.0.0.1:18180 RUN_TAG=xxx SHOTS=docs/selftest-IL4IIE/shots \
//   CHROMIUM_PATH="..." PLAYWRIGHT_PATH="..." node web/e2e/acceptance_brd_design_recovery_il4iie.cjs
//
// 可控模型替身：第一次进入 B 阶段返回 HTTP 524，续跑后按阶段返回可通过校验的 JSON；
// 脚本从仓库读取医美 BRD 原样导入确认。
const assert = require('node:assert/strict');
const { readFileSync, mkdirSync, writeFileSync, existsSync, unlinkSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).toLowerCase().slice(-10);
const shots = process.env.SHOTS;
const chrome = process.env.CHROMIUM_PATH || undefined;
const repo = join(__dirname, '..', '..');

async function main() {
  assert.ok(base, '请将 BASE 设为独立隔离验收实例');
  if (shots) mkdirSync(shots, { recursive: true });
  // 如果给了替身状态目录：清掉 B 计数，确保本轮第一次 B 受控失败。
  const stateDir = process.env.FAKE_MODEL_STATE;
  if (stateDir) {
    for (const f of ['stage-B.count']) {
      const p = join(stateDir, f);
      if (existsSync(p)) unlinkSync(p);
    }
  }
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1560, height: 1040 } });
    page.setDefaultTimeout(24000);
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

    const created = await page.request.post('/api/projects', { data: { name: '医美设计恢复-' + run } });
    assert.equal(created.status(), 201, await created.text());
    const { id: proj } = await created.json();

    // 导入并确认医美 BRD 原文（空项目，不预建单元）。
    const brd = readFileSync(join(repo, 'docs/proposals/2026-12-multi-agent/ad-workbench/brd.md'));
    const uploaded = await page.request.post(`/api/projects/${proj}/brd/uploads`, {
      multipart: { file: { name: 'brd.md', mimeType: 'text/markdown', buffer: brd } },
    });
    assert.ok([200, 201].includes(uploaded.status()), await uploaded.text());
    const upJSON = await uploaded.json();
    const brdVersion = upJSON.v || upJSON.version;
    const confirmed = await page.request.post(`/api/projects/${proj}/brd/versions/${brdVersion}/confirm`, { data: {} });
    assert.equal(confirmed.status(), 200, await confirmed.text());

    await page.locator(`.sidebar [data-proj="${proj}"]`).click();
    const navAd = page.locator('.sidebar [data-testid="nav-ad-overview"]');
    await navAd.waitFor();
    await navAd.click();

    const runCard = page.locator('[data-testid="ad-design-run"]');
    await runCard.waitFor();
    const status = runCard.locator('[data-testid="ad-design-run-status"]');
    await status.waitFor();
    assert.equal((await status.textContent()).trim(), '未开始', '新项目设计运行应显示未开始');
    const startBtn = runCard.locator('[data-testid="ad-design-run-start"]');
    await startBtn.waitFor();
    assert.equal(await startBtn.isEnabled(), true, '有权限时有发起入口');
    await shot('01-not-started');

    // 发起设计运行：受控替身在 B 阶段返回 HTTP 524 → 阻塞。
    await startBtn.click();
    await page.waitForFunction(
      () => (document.querySelector('[data-testid="ad-design-run-status"]')?.textContent || '').trim() === '阻塞',
      null, { timeout: 30000 },
    );
    const stageTag = await runCard.locator('[data-testid="ad-design-run-stage-name"]').textContent();
    assert.ok(stageTag.includes('阶段 B'), '阻塞阶段应显示阶段 B：' + stageTag);
    const errText = await runCard.locator('[data-testid="ad-design-run-error"]').textContent();
    assert.ok(errText.includes('DESIGN_MODEL_FAILED') && errText.includes('HTTP 524'), '错误摘要应可读：' + errText);
    assert.ok(!errText.includes('fake-secret-bearer-token') && !errText.includes('sk-fake1234567890abcdef'), '页面不得暴露密钥');
    const sugg = await runCard.locator('[data-testid="ad-design-run-suggestion"]').textContent();
    assert.ok(sugg.includes('从阶段 B 继续'), '建议应说明可从 B 继续：' + sugg);
    const resumeBtn = runCard.locator('[data-testid="ad-design-run-resume"]');
    await resumeBtn.waitFor();
    assert.equal(await startBtn.count(), 0, '阻塞且 BRD 未变时不重复提供发起入口');
    assert.equal(await runCard.locator('[data-testid="ad-design-run-stage"]').count(), 2, '运行详情应列出 A/B 阶段记录');
    const blockedText = await runCard.textContent();
    assert.ok(blockedText.includes(brdVersion), '应显示关联 BRD 版本 ' + brdVersion);
    await shot('02-blocked');

    // 续跑：从阶段 B 继续，复用 A，最终完成。
    const resumePending = page.waitForResponse((r) =>
      r.url().includes(`/api/projects/${proj}/design/runs`) && r.request().method() === 'POST' && r.status() === 202);
    await resumeBtn.click();
    const resumeResp = await resumePending;
    const resumeJSON = await resumeResp.json();
    assert.equal(resumeJSON.resumed, true, '续跑回执应标 resumed');
    assert.equal(resumeJSON.resumeFrom, 'B', '续跑起点是 B');
    await page.waitForFunction(
      () => (document.querySelector('[data-testid="ad-design-run-status"]')?.textContent || '').trim() === '完成',
      null, { timeout: 90000 },
    );
    const runID = resumeJSON.runId;
    const runView = await (await page.request.get(`/api/projects/${proj}/design/runs/${runID}`)).json();
    assert.equal(runView.state, 'done', '运行应完成');
    assert.equal(runView.stages.filter((s) => s.stage === 'A' && s.state === 'finished').length, 1, 'A 阶段只完成一次');
    assert.ok(runView.stages.some((s) => s.stage === 'B' && s.state === 'failed') &&
      runView.stages.some((s) => s.stage === 'B' && s.state === 'finished'), 'B 先失败后续跑成功');
    assert.equal(runView.design.actors.length, 8, 'A 产出 8 个业务角色');
    assert.equal(runView.design.scenarios.length, 10, 'A 产出 10 个有序场景');

    const ov = page.locator('[data-testid="ad-overview"]');
    await ov.waitFor();
    await ov.locator('[data-testid="ad-system-graph"]').waitFor();
    const cards = ov.locator('[data-testid="ad-overview-pbc"]');
    await cards.first().waitFor();
    assert.equal(await cards.count(), 2, '完成快照应在新系统关系图中展示 2 个候选 PBC 节点');
    const candidateCards = ov.locator('[data-testid="ad-candidate-card"]');
    await candidateCards.first().waitFor();
    assert.equal(await candidateCards.count(), 2, '完成快照应展示 2 张候选 PBC 卡片');
    assert.equal(await ov.locator('[data-testid="ad-overview-candidate-tag"]').count(), 2, '候选卡片标明候选 PBC');
    const units0 = await (await page.request.get('/api/units')).json();
    assert.equal((units0.units || []).filter((u) => u.proj === proj).length, 0, '总览不能自动建交付单元');
    await shot('03-done-candidates');

    // 只读预览候选 PBC。
    await candidateCards.first().locator('[data-testid="ad-overview-preview-pbc"]').click();
    const previewCard = page.locator('[data-testid="ad-candidate-preview"]');
    await previewCard.waitFor();
    const pbcAd = previewCard.locator('[data-testid="ad-pbc-ad"]');
    await pbcAd.waitFor();
    await pbcAd.locator('[data-testid="ad-pbc-candidate-note"]').waitFor();
    assert.ok((await previewCard.locator('[data-testid="ad-candidate-preview-source"]').textContent()).includes('设计草案（只读）'));
    assert.ok((await pbcAd.locator('[data-testid="ad-pbc-source"]').textContent()).includes('设计草案（只读）'));
    const previewHTTP = await (await page.request.get(
      `/api/projects/${proj}/ad-overview/candidate?pbc=${encodeURIComponent((await page.locator('[data-testid="ad-overview-pbc"]').first().getAttribute('data-pbc-key')) || 'PBC-001')}&runId=${encodeURIComponent(runID)}`,
    )).json();
    assert.equal(previewHTTP.readOnly, true, '候选预览接口 readOnly=true');
    assert.equal(await previewCard.locator('[data-testid="ad-candidate-bind"]').isEnabled(), true, '可显式确认绑定');
    await shot('04-candidate-preview');

    // 显式确认绑定：生成真实交付单元并写入结构草稿（不自动确认、不自动授权）。
    const bindPending = page.waitForResponse((r) =>
      r.url().includes(`/api/projects/${proj}/ad-overview/bind`) && r.request().method() === 'POST');
    await previewCard.locator('[data-testid="ad-candidate-bind"]').click();
    const bindResp = await bindPending;
    assert.equal(bindResp.status(), 201, '绑定应创建并写入草稿');
    const bindJSON = await bindResp.json();
    assert.equal(bindJSON.confirmed, false, '绑定不自动确认');
    assert.equal(bindJSON.authorized, false, '绑定不自动授权');
    const unitId = bindJSON.unitId;
    await previewCard.waitFor({ state: 'detached', timeout: 15000 }).catch(() => {});
    await page.waitForFunction(
      (uid) => !![...document.querySelectorAll('[data-testid="ad-overview-pbc"]')].find((el) => el.getAttribute('data-unit') === uid),
      unitId, { timeout: 20000 },
    );
    const unitCount = (await (await page.request.get('/api/units')).json()).units.filter((u) => u.proj === proj).length;
    assert.equal(unitCount, 1, '绑定后恰好生成 1 个真实交付单元');

    // BRD 变更提示重新校验：保存新 BRD 版本后刷新运行状态。
    const brdNew = await page.request.post(`/api/brd?proj=${proj}`, {
      data: { text: brd.toString('utf8') + '\n\n## 补充说明\n\n- 用于验证 BRD 变更后的重新校验提示。\n', note: '补充说明' },
    });
    assert.equal(brdNew.status(), 201, await brdNew.text());
    const brdNewJSON = await brdNew.json();
    await runCard.locator('[data-testid="ad-design-run-refresh"]').click();
    const brdChange = runCard.locator('[data-testid="ad-design-run-brd-change"]');
    await brdChange.waitFor();
    const changeText = await brdChange.textContent();
    assert.ok(changeText.includes('重新校验') && changeText.includes(brdVersion) && changeText.includes(brdNewJSON.v || brdNewJSON.version),
      'BRD 变更应提示重新校验并显示固定/最新版本：' + changeText);
    await shot('06-brd-changed');

    // 绑定后可下钻编辑：草稿来源、未确认、未授权、可编辑。
    const unitCard = ov.locator(`[data-testid="ad-overview-pbc"][data-unit="${unitId}"]`);
    await unitCard.locator('[data-testid="ad-overview-enter-pbc"]').click();
    const unitPbcAd = page.locator('[data-testid="ad-pbc-ad"]');
    await unitPbcAd.waitFor();
    await unitPbcAd.locator('[data-testid="ad-arch-service"]').first().waitFor();
    assert.ok((await unitPbcAd.locator('[data-testid="ad-pbc-source"]').textContent()).includes('未确认草稿'), '绑定后来源应为未确认草稿');
    assert.equal(await unitPbcAd.locator('[data-testid="ad-pbc-candidate-note"]').count(), 0, '绑定后不再是候选只读预览');
    const addSvc = unitPbcAd.locator('[data-testid="ad-add-service"]');
    await addSvc.waitFor();
    assert.equal(await addSvc.isEnabled(), true, '绑定后可编辑（新增服务入口可用）');
    const designView = await (await page.request.get(`/api/artifacts/ad-design?pbc=${unitId}`)).json();
    assert.equal(designView.source, 'draft', '绑定后为草稿');
    assert.equal(designView.confirmed, false, '绑定后未确认');
    assert.equal(designView.actions.canEdit, true, '绑定后 canEdit=true');
    assert.equal(designView.authorization.authorized, false, '绑定后未授权');
    assert.equal(designView.design.extractedFrom, `design-run:${runID}/${bindJSON.pbcId}`, '保留追溯来源');
    await shot('05-bound-pbc-editable');

    assert.deepEqual(errors, [], '页面不应有 JS 运行错误');

    const evidence = {
      proj, runTag: run, unitId, brdVersion, newBrdVersion: brdNewJSON.v || brdNewJSON.version,
      runId: runID,
      runState: runView.state,
      aStagesFinished: runView.stages.filter((s) => s.stage === 'A' && s.state === 'finished').length,
      actors: runView.design.actors.map((a) => a.name),
      scenarioNames: runView.design.scenarios.map((s) => s.name),
      bind: bindJSON,
      designAuthorization: designView.authorization,
      designSource: designView.source,
      designConfirmed: designView.confirmed,
      extractedFrom: designView.design.extractedFrom,
    };
    if (shots) writeFileSync(join(shots, 'ui-evidence.json'), JSON.stringify(evidence, null, 2));
    console.log('PASS 未开始/阻塞状态在总览可见，错误摘要脱敏并可解释');
    console.log('PASS 从阶段 B 续跑复用 A 并完成（8 角色 / 10 有序场景）');
    console.log('PASS 完成快照候选 PBC 只读预览（设计草案）');
    console.log('PASS 显式确认绑定生成交付单元与草稿，不自动确认/授权，绑定后可编辑');
    console.log('SUMMARY IL4IIE BRD 设计恢复验收通过 proj=' + proj + ' unit=' + unitId);
  } finally {
    await browser.close();
  }
}

main().catch((e) => { console.error(e); process.exit(1); });
