// 用目录导入和真实工作流验收质量报告的测试来源。
const assert = require('node:assert/strict');
const { mkdtemp, mkdir, writeFile, rm } = require('node:fs/promises');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const run = (process.env.RUN_TAG || '124').toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 13);
const unit = 'quality-' + run;
const query = '?pbc=' + unit;
const status = '当前提交暂无测试证据';
const custom = '当前提交的业务测试';
const example = '通用示例测试';

(async () => {
  await requirePubsub(base);
  const folder = await mkdtemp(join(tmpdir(), 'quality-source-'));
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1400, height: 960 } });
    page.setDefaultTimeout(45000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const request = async (method, path, code, data) => {
      const response = await page.request.fetch(path, { method, data });
      const body = await response.json();
      assert.equal(response.status(), code, path + ' ' + JSON.stringify(body));
      return body;
    };
    const post = (path, code, data) => request('POST', path, code, data);
    const get = (path) => request('GET', path, 200);
    const role = (role) => post('/api/role', 200, { role });
    const switchUnit = async (id) => {
      const project = page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' });
      const row = page.locator('.sidebar [data-unit="' + id + '"]');
      await project.waitFor();
      if (!await row.isVisible()) await project.click();
      await row.click();
      await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    };
    const quality = () => page.locator('.ptab').filter({ hasText: '质量报告' }).click();
    const stage = page.locator('.stage');
    const heading = (source) => stage.getByText(new RegExp('机器自检 · ' + source + ' · 提交中的代码'));

    await role('PA');
    await post('/api/units', 201, { id: unit, name: '自有源码质量报告', kind: 'pbc', proj: 'p1' });
    await role('BA');
    const item = await post('/api/tasks' + query, 201, {
      title: '执行目录导入的访客测试', type: 'new', env: 'test', mode: 'fast',
      accept: ['当输入访客姓名，则应返回问候语'], data: ['visitor.name'], acceptBy: 'BA 访客验收', complyBy: 'SA 访客合规',
    });
    await role('DA');

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await switchUnit(unit);
    await quality();
    await heading(status).waitFor();
    assert.equal(await heading(example).count(), 0);
    console.log('PASS 无当前提交测试证据时不显示实施或示例测试');

    await page.locator('.ptab').filter({ hasText: '源码与流水线' }).click();
    const files = {
      'go.mod': 'module example.org/quality-source\n\ngo 1.22\n',
      'main.go': 'package main\n\nfunc greet(name string) string { return "Hi " + name }\nfunc main() {}\n',
      'main_test.go': 'package main\nimport "testing"\nfunc TestVisitorGreeting(t *testing.T) { if greet("Lin") != "Hi Lin" { t.Fatal("greeting") } }\nfunc TestEmptyName(t *testing.T) { if greet("") != "Hi " { t.Fatal("empty") } }\n',
    };
    await Promise.all(Object.entries(files).map(([name, value]) => writeFile(join(folder, name), value)));
    await page.getByTestId('code-source-folder').setInputFiles(folder);
    const replace = page.getByRole('button', { name: '替换文件树' });
    const save = page.getByRole('button', { name: '保存为草稿' });
    await Promise.race([replace.waitFor(), page.waitForFunction(() =>
      Array.from(document.querySelectorAll('button')).some(b => b.textContent.trim() === '保存为草稿' && !b.disabled))]);
    if (await replace.isVisible()) await replace.click();
    const [saved] = await Promise.all([
      page.waitForResponse(r => r.url().endsWith('/api/artifacts' + query) && r.request().method() === 'POST'),
      save.click(),
    ]);
    assert.equal(saved.status(), 201, await saved.text());
    const itemPath = '/api/items/' + item.id;
    await post(itemPath + '/run' + query, 202);
    let state;
    for (const deadline = Date.now() + 100000; Date.now() < deadline; await delay(480)) {
      state = await get('/api/state' + query);
      if (state.items[item.id]?.run === 'verified') break;
      assert.ok(!['blocked', 'failed'].includes(state.items[item.id]?.run), JSON.stringify(state.items[item.id]));
    }
    assert.equal(state.items[item.id]?.run, 'verified');
    const head = state.commits[0];
    const code = state.versions.code.find(v => v.v === head.tree.code && v.st === 'accepted');
    assert.equal(code.source, '手动编辑');
    assert.deepEqual(code.files, files);
    assert.deepEqual([state.test.commit, state.test.pass, state.test.total], [head.no, 2, 2]);
    const { facts } = await get(itemPath + query);
    const tested = facts.find(f => f.type === 'test.run' && f.payload.commit === head.no);
    assert.deepEqual([tested.payload.pass, tested.payload.total], [2, 2]);
    assert.match(head.digest, /^sha256:[a-f0-9]{64}$/);
    await quality();
    await heading(custom).waitFor();
    const report = stage.locator('.card').filter({ has: page.getByRole('heading', { name: '测试与构建 · 提交 ' + head.no }) });
    await report.getByText('2/2', { exact: true }).waitFor();
    await report.getByText('构建产物摘要', { exact: false }).waitFor();
    if (process.env.SHOTS) {
      await mkdir(process.env.SHOTS, { recursive: true });
      await stage.screenshot({ path: join(process.env.SHOTS, 'issue124-quality-source.png'), animations: 'disabled' });
    }
    console.log('PASS 导入源码的当前提交显示真实业务测试和构建证据', JSON.stringify({ unit, item: item.id, commit: head.no, testSeq: tested.seq, tests: '2/2', digest: head.digest }));

    await switchUnit('fee');
    await quality();
    await heading(example).waitFor();
    assert.equal(await heading(custom).count(), 0);
    console.log('PASS 演示种子的真实测试仍显示通用示例来源');
    console.log('SUMMARY Quality test source 3/3');
  } finally {
    const cleanup = new AbortController();
    try {
      await Promise.race([browser.close(), delay(10000, undefined, { signal: cleanup.signal })]);
    } finally {
      cleanup.abort();
      await rm(folder, { force: true, recursive: true });
    }
  }
})().then(() => process.exit(0), error => { console.error('FATAL', error); process.exit(1); });
