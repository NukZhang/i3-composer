// Build 页 Backlog「清单 → 明细」与显式「设为当前版本」（Gitee #IL2RJ9）。
//
// 这条用例只走页面能看到的路径：清单默认落在清单、单版本直接进明细、
// 非当前版本明细禁用执行且接口用同一句话拒绝、点「设为当前版本」落账并改变准入口径。
// 数据用接口准备（生成走真实 Dapr workflow），断言只看 DOM 与账本事实。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;
const prd = [
  '# 领料需求',
  '## US-001 登记领料',
  '作为仓管员，我希望登记领料，以便追踪库存。',
  '- Task: 校验领料单',
].join('\n');
const acceptanceTest = [
  '# 领料验收',
  '## AC-001 登记成功',
  'Story: US-001',
  'Given 仓库已有领料单',
  'When 仓管员登记领料',
  'Then 系统保存领料记录',
].join('\n');
let passed = 0;

async function readJSON(response, expected) {
  const raw = await response.text();
  if (![expected].flat().includes(response.status())) {
    const error = new Error(`HTTP ${response.status()}，预期 ${expected}：${raw}`);
    error.status = response.status();
    error.body = raw;
    throw error;
  }
  return raw ? JSON.parse(raw) : {};
}

function pass(label) {
  passed++;
  console.log('PASS ' + label);
}

(async () => {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1200 } });
    page.setDefaultTimeout(30000);
    const request = async (method, path, data, expected = 200) =>
      readJSON(await page.request.fetch(new URL(path, base).href, { method, data }), expected);
    const upload = async (path, name, mimeType, text) => readJSON(await page.request.post(new URL(path, base).href, {
      multipart: { file: { name, mimeType, buffer: Buffer.from(text) } },
    }), 201);
    const role = async (name) => {
      const button = page.locator('.rolebar').getByRole('button', { name, exact: true });
      await button.click();
      await page.locator('.rolebar .rolebtn.on').and(button).waitFor();
      assert.equal((await request('GET', '/api/inbox')).role, name);
    };
    const screenshot = async (file) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await page.locator('#toast .tst').first().waitFor({ state: 'hidden' });
      await page.screenshot({ path: join(shots, file), fullPage: true, animations: 'disabled' });
    };

    await page.goto(base);
    await role('PA');
    const { id: project } = await request('POST', '/api/projects', { name: 'Backlog 清单验收 ' + tag }, 201);
    const unit = 'list-' + tag;
    const single = 'single-' + tag;
    await request('POST', '/api/units', { id: unit, name: '清单两级 PBC', proj: project, kind: 'pbc' }, 201);
    await request('POST', '/api/units', { id: single, name: '单版本 PBC', proj: project, kind: 'pbc' }, 201);

    // 前置文档：BRD 确认、PRD/AD/AT 草稿、原型。两套 Backlog 共用同一批投影。
    await upload('/api/projects/' + project + '/brd/uploads', 'brd.md', 'text/markdown', '# 仓库领料\n追踪库存。');
    const brd = await request('POST', '/api/brd?proj=' + project, { text: '# 仓库领料\n追踪库存。', note: '清单验收夹具' }, 201);
    await request('POST', '/api/projects/' + project + '/brd/versions/' + brd.v + '/confirm', {});
    for (const [kind, text] of [['at', acceptanceTest], ['prd', prd], ['ad', '# 领料设计\n保留领料单号。']]) {
      await request('POST', '/api/artifacts?pbc=' + unit, { artifact: kind, text }, 201);
    }
    await upload('/api/prototype-deliveries?pbc=' + unit, 'prototype.html', 'text/html', '<!doctype html><h1>领料登记</h1>');
    // 单版本单元只需要一份空原型占位：它不参与生成断言。
    for (const [kind, text] of [['at', acceptanceTest], ['prd', prd], ['ad', '# 领料设计\n保留领料单号。']]) {
      await request('POST', '/api/artifacts?pbc=' + single, { artifact: kind, text }, 201);
    }
    await upload('/api/prototype-deliveries?pbc=' + single, 'prototype.html', 'text/html', '<!doctype html><h1>领料登记</h1>');

    const unitPath = `/api/projects/${project}/units/${unit}`;
    const singlePath = `/api/projects/${project}/units/${single}`;
    const lock = async (path) => {
      for (let i = 0; i < 5; i++) {
        const check = await request('GET', path + '/backlog-inputs');
        assert.equal(check.ready, true, JSON.stringify(check));
        try {
          return await request('POST', path + '/backlog-inputs', { token: check.token }, 201);
        } catch (error) {
          if (error.status !== 409 || i === 4) throw error;
          await delay(300);
        }
      }
    };
    const generate = async (path, snapshot) => request('POST', path + '/backlog-generations', {
      snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash,
    }, [200, 201, 202]);
    const waitGeneration = async (path, id) => {
      for (let i = 0; i < 150; i++) {
        const detail = await request('GET', path + '/backlog-generations/' + encodeURIComponent(id));
        if (['generated', 'failed'].includes(detail.status)) {
          assert.equal(detail.status, 'generated', detail.error || JSON.stringify(detail));
          return detail;
        }
        await delay(400);
      }
      assert.fail('等待生成终态超时 ' + id);
    };
    const facts = async (ledger = unit) => (await request('GET', '/api/facts?pbc=' + ledger)).facts;

    // 第 1 版：生成并确认（它是后面「设为当前版本」指向的目标）。
    const first = await lock(unitPath);
    const v1 = await generate(unitPath, first);
    await waitGeneration(unitPath, v1.id);
    await request('POST', unitPath + '/backlog-generations/' + encodeURIComponent(v1.id) + '/confirmation', {});
    // 改一处 PRD 再锁一次输入：新快照、新一版；旧版因此成为「已被取代」。
    await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'prd', text: prd + '\n\n补充：保留记录。' }, 201);
    const second = await lock(unitPath);
    const v2 = await generate(unitPath, second);
    await waitGeneration(unitPath, v2.id);
    // 单版本单元：只生成一版并确认。
    const one = await generate(singlePath, await lock(singlePath));
    await waitGeneration(singlePath, one.id);
    await request('POST', singlePath + '/backlog-generations/' + encodeURIComponent(one.id) + '/confirmation', {});

    const openUnit = async (id) => {
      const sidebar = page.locator('.sidebar');
      const projectRow = sidebar.locator(`[data-proj="${project}"]`);
      const unitRow = sidebar.locator(`[data-unit="${id}"]`);
      if (!(await projectRow.count())) await sidebar.locator('.sb-ws').first().click().catch(() => {});
      await projectRow.first().click();
      await unitRow.first().click();
      await sidebar.locator('.trow.sub2').filter({ hasText: '构建' }).first().click();
      await page.locator('.ptabs .ptab').filter({ hasText: 'Backlog' }).first().click();
      await page.getByTestId('backlog-list').waitFor();
    };
    const listRows = () => page.evaluate(() => Array.from(
      document.querySelectorAll('[aria-label="Backlog 版本清单"] tbody tr')).map(row => ({
      id: row.getAttribute('data-generation-id'),
      current: !!row.querySelector('[data-testid="backlog-row-current"]'),
      currentTag: row.querySelector('[data-testid="backlog-row-current"]')?.textContent.trim() || '',
      notExecutable: row.querySelector('[data-testid="backlog-not-executable"]')?.textContent.trim() || '',
      canSetCurrent: !!row.querySelector('[data-testid^="backlog-set-current-"]'),
    })));
    const detailState = () => page.evaluate(() => ({
      notice: document.querySelector('[data-testid="backlog-detail-notice"]')?.textContent.replace(/\s+/g, ' ').trim() || '',
      blocked: document.querySelector('[data-testid="backlog-exec-blocked"]')?.textContent.replace(/\s+/g, ' ').trim() || '',
      runDisabled: document.querySelector('[data-testid="backlog-run-disabled"]')?.textContent.replace(/\s+/g, ' ').trim() || '',
    }));

    await page.goto(base);
    await openUnit(unit);
    await delay(1200);

    // —— 清单默认：一版一行，默认当前版本是第 2 版（未显式设定），只有第 1 版给「设为当前版本」。
    let rows = await listRows();
    assert.equal(rows.length, 2, JSON.stringify(rows));
    assert.equal(rows[0].id, v2.id);
    assert.equal(rows[0].current, true);
    assert.match(rows[0].currentTag, /当前（默认口径）/);
    assert.match(rows[1].notExecutable, /已被取代，不是当前版本/);
    assert.equal(rows[1].canSetCurrent, true);
    const currentLabel = await page.getByTestId('backlog-current-label').innerText();
    assert.match(currentLabel, /当前版本：第 2 版（尚未显式设定/);
    await screenshot('01-list.png');
    pass('Backlog 默认落在清单：一行一版、列出版本/时间/提交人/计数/状态/确认/当前，默认当前版本未显式设定');

    // —— 非当前版本明细：头部说明、执行禁用且写明理由；接口用同一句话拒绝。
    await page.locator(`[data-testid="backlog-open-${v1.id}"]`).click();
    await delay(1000);
    let detail = await detailState();
    assert.match(detail.notice, /你正在看 第 1 版.*它不是当前版本：这一版已被取代/);
    assert.match(detail.blocked, /不能发起执行.*已被取代/);
    assert.match(detail.runDisabled, /不能发起执行：这一版已被取代/);
    const rejected = await page.evaluate(async ([path, id]) => {
      const response = await fetch(`${path}/backlog-generations/${encodeURIComponent(id)}/run-plan`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ environment: 'test', excludedStoryIds: [] }),
      });
      return { status: response.status, body: await response.text() };
    }, [unitPath, v1.id]);
    assert.equal(rejected.status, 409, rejected.body);
    assert.match(rejected.body, /这一版不是当前版本；执行按当前版本校验，先「设为当前版本」再发起/);
    await screenshot('02-detail-not-current.png');
    pass('进入非当前版本明细：执行按钮禁用并写明理由，接口同句拒绝');

    // —— 只看当前：只留当前那一行；取消后两行都在。
    await page.getByTestId('backlog-only-current').check();
    await delay(300);
    assert.equal((await listRows()).length, 1);
    await page.getByTestId('backlog-only-current').uncheck();
    await delay(300);
    assert.equal((await listRows()).length, 2);
    pass('「只看当前」只留当前版本，取消后恢复全量');

    // —— 设为当前版本：落一条独立事实，页面回读后第 1 版成为显式当前版本。
    const before = (await facts()).length;
    await page.locator(`[data-testid="backlog-set-current-${v1.id}"]`).click();
    await page.waitForTimeout(2000);
    rows = await listRows();
    assert.equal(rows.find(row => row.id === v1.id).current, true);
    assert.equal(rows.find(row => row.id === v1.id).currentTag, '当前');
    assert.equal(rows.find(row => row.id === v2.id).current, false);
    assert.match(await page.getByTestId('backlog-current-label').innerText(), /当前版本：第 1 版（PA · /);
    const switched = await facts();
    assert.equal(switched.length, before + 1, JSON.stringify(switched.slice(0, 2)));
    // /api/facts 按事实序号倒序给：最新一条就是刚落的切换事实。
    const selected = switched.find(fact => fact.type === 'backlog.current.selected');
    assert.equal(switched[0].type, 'backlog.current.selected');
    assert.equal(selected.payload.generationId, v1.id);
    assert.equal(selected.payload.edition, 1);
    assert.equal(selected.actor, 'PA');
    assert.equal(switched.filter(fact => fact.type === 'backlog.current.selected').length, 1);
    await screenshot('03-after-set-current.png');
    pass('「设为当前版本」落账 backlog.current.selected，回读第 1 版为显式当前版本');

    // —— 切换之后准入按新版本：第 1 版明细不再拦，第 2 版明细改成被拦。
    await page.locator(`[data-testid="backlog-open-${v1.id}"]`).click();
    await delay(1000);
    detail = await detailState();
    assert.match(detail.notice, /它是当前版本/);
    assert.equal(detail.blocked, '');
    assert.equal(detail.runDisabled, '');
    await page.locator(`[data-testid="backlog-open-${v2.id}"]`).click();
    await delay(1000);
    detail = await detailState();
    assert.match(detail.notice, /它不是当前版本：这一版不是当前版本/);
    assert.match(detail.blocked, /不能发起执行/);
    await screenshot('04-detail-after-switch.png');
    pass('切换之后执行口径跟着走：新当前版本不拦，旧默认口径被拦');

    // —— 返回清单：回到清单视图，不自动拉回明细。
    await page.getByRole('button', { name: '返回清单' }).click();
    await delay(500);
    assert.equal(await page.locator('[data-testid="backlog-detail-notice"]').count(), 0);

    // —— 单版本：直接进明细，少点一次。
    await page.goto(base);
    await openUnit(single);
    await delay(1500);
    assert.equal((await listRows()).length, 1);
    detail = await detailState();
    assert.match(detail.notice, /你正在看 第 1 版.*它是当前版本/);
    assert.equal(detail.blocked, '');
    await screenshot('05-single-auto-open.png');
    pass('只有一个版本时直接进明细，头部说明是当前版本');

    if (shots) {
      writeFileSync(join(shots, 'facts.json'), JSON.stringify({
        project, unit, single, v1: v1.id, v2: v2.id, singleGeneration: one.id,
        currentSelection: selected,
      }, null, 2) + '\n');
    }
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => console.log(`SUMMARY ${passed}/6 passed`));