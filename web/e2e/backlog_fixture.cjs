// 在隔离的验收账本上准备可锁定、可生成的真实 Backlog。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;

async function readJSON(response, expected) {
  const raw = await response.text();
  assert([expected].flat().includes(response.status()), `HTTP ${response.status()}，预期 ${expected}：${raw}`);
  return JSON.parse(raw);
}

async function withBacklog({ name, prd, at }, run) {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1024 } });
    page.setDefaultTimeout(30000);
    const projectName = `Backlog ${name} ${tag}`;
    const unit = `${name}-${tag}`;
    const panel = page.getByRole('region', { name: 'Backlog 草稿生成', exact: true });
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

    await page.goto(base);
    await role('PA');
    const { id: project } = await request('POST', '/api/projects', { name: projectName }, 201);
    // 隔离项目登记后才有真实项目 ID，专项用它构造单元级接口。
    request.project = project;
    request.unit = unit;
    await request('POST', '/api/units', { id: unit, name: '领料验收 PBC', proj: project, kind: 'pbc' }, 201);
    const unitPath = `/api/projects/${project}/units/${unit}`;
    const inputs = unitPath + '/backlog-inputs';
    const generations = unitPath + '/backlog-generations';
    const generationURL = (id) => generations + '/' + encodeURIComponent(id);
    // PRD 归 PA 写（#143/#178），AT 归 BA，AD 归 PA。
    const updatePRD = async (prd) => {
      await role('PA');
      await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'prd', text: prd }, 201);
    };
    await updatePRD(prd);
    await role('BA');
    await upload('/api/projects/' + project + '/brd/uploads', 'brd.md', 'text/markdown', '# 仓库领料\n追踪库存。');
    await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'at', text: at }, 201);
    await role('PA');
    await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'ad', text: '# 领料设计\n保留领料单号。' }, 201);
    await upload('/api/prototype-deliveries?pbc=' + unit, 'prototype.html', 'text/html', '<!doctype html><h1>领料登记</h1>');

    const lock = async () => {
      const check = await request('GET', inputs);
      assert.equal(check.ready, true, JSON.stringify(check));
      return request('POST', inputs, { token: check.token }, 201);
    };
    const readGeneration = (id) => request('GET', generationURL(id));
    const waitGeneration = async (id) => {
      for (let i = 0; i < 150; i++) {
        const detail = await readGeneration(id);
        if (['generated', 'failed'].includes(detail.status)) return detail;
        await delay(400);
      }
      assert.fail(`等待生成终态超时 ${id}`);
    };
    const generate = async (snapshot) => request('POST', generations, {
      snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash,
    }, [200, 201, 202]);
    const open = async () => {
      await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
      await page.locator(`.sidebar [data-unit="${unit}"]`).click();
      await page.locator('.ptabs').getByRole('button', { name: 'Backlog', exact: true }).click();
      await panel.waitFor();
    };
    const openGeneration = (id) => panel.getByRole('table', { name: '生成历史', exact: true }).getByRole('button', { name: id, exact: true }).click();
    const facts = async (ledger = unit) => (await request('GET', '/api/facts?pbc=' + ledger)).facts;
    const screenshot = async (locator, file) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await page.locator('#toast .tst').first().waitFor({ state: 'hidden' });
      await locator.screenshot({ path: join(shots, file), animations: 'disabled' });
    };
    const saveFacts = (data) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      writeFileSync(join(shots, 'facts.json'), JSON.stringify({ project, unit, ...data }, null, 2) + '\n');
    };
    await run({ page, panel, role, updatePRD, request, lock, generate, generationURL, generations, waitGeneration, readGeneration, open, openGeneration, facts, screenshot, saveFacts });
  } finally {
    await browser.close();
  }
}

module.exports = { withBacklog, readJSON };
