// 用真实项目和 BRD 账本验证慢响应、快速切换及写入归属。
const assert = require('node:assert/strict');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || '123').slice(0, 16);

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  const delays = new Map();
  const activeDelays = [];
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1400, height: 960 } });
    page.setDefaultTimeout(30000);
    async function request(path, code, data) {
      const response = data === undefined
        ? await page.request.get(path)
        : await page.request.post(path, { data });
      const body = await response.json();
      assert.equal(response.status(), code, path + ' ' + JSON.stringify(body));
      return body;
    }
    await request('/api/role', 200, { role: 'PA' });
    // 三个项目都没有单元，选择 BRD 不能依赖当前单元 ID 改变。
    const projects = [];
    for (const label of ['甲', '乙', '丙']) {
      const name = 'BRD切换' + label + '-' + run;
      const { id } = await request('/api/projects', 201, { name });
      projects.push({
        id, name, url: '/api/brd?proj=' + id,
        text: '独有正文 ' + name, note: '独有历史 ' + name,
      });
    }
    const [a, b, c] = projects;
    await request('/api/role', 200, { role: 'BA' });
    for (const p of projects) {
      const saved = await request(p.url, 201, { text: p.text, note: p.note });
      assert.equal(saved.v, 'v0.1');
    }
    const before = await Promise.all(projects.map(p => request(p.url, 200)));

    function hold(p) {
      const delay = { ready: deferred(), release: deferred() };
      delays.set(p.id, delay);
      activeDelays.push(delay);
      return delay;
    }
    const firstB = hold(b);
    const firstC = hold(c);
    await page.route('**/api/brd?proj=*', async route => {
      const delay = delays.get(new URL(route.request().url()).searchParams.get('proj'));
      if (!delay || route.request().method() !== 'GET') return route.continue();
      const response = await route.fetch();
      delay.ready.resolve(response.status());
      await delay.release.promise;
      await route.fulfill({ response });
    });

    const writes = [];
    page.on('request', request => {
      if (request.method() === 'POST' && new URL(request.url()).pathname === '/api/brd') {
        writes.push(new URL(request.url()).search);
      }
    });
    const editor = page.locator('#brd-ed');
    const save = page.getByRole('button', { name: '保存为草稿', exact: true });
    const template = page.getByRole('button', { name: '预览待确认事项模板', exact: true });
    const history = p => page.getByText(p.note, { exact: true });
    async function open(p) {
      await page.locator('.sidebar .trow.sub').filter({ hasText: p.name }).click();
      await page.getByRole('button', { name: '打开 BRD', exact: true }).click();
      await page.getByRole('heading', { name: new RegExp('^BRD · .*' + p.name + '$') }).waitFor();
    }
    async function ready(p) {
      await history(p).waitFor();
      await page.getByTestId('md-mode-source').click();
      assert.equal(await editor.inputValue(), p.text);
      assert.ok(await editor.isEditable());
    }
    async function loading() {
      assert.equal(await editor.isVisible(), false, '加载时必须隐藏旧项目正文');
      for (const p of projects) assert.equal(await history(p).isVisible(), false, p.name);
      assert.equal(await save.isEnabled(), false);
      assert.equal(await template.isEnabled(), false);
      await page.getByRole('status').getByText('正在加载 BRD…', { exact: true }).waitFor();
    }
    async function heard(p, delay) {
      const observed = page.waitForRequest(r => r.url().endsWith(p.url) && r.method() === 'GET');
      await open(p);
      await observed;
      assert.equal(await delay.ready.promise, 200);
    }
    async function release(p, delay) {
      const delivered = page.waitForResponse(r => r.url().endsWith(p.url) && r.request().method() === 'GET');
      delay.release.resolve();
      assert.equal(await (await delivered).finished(), null);
      await afterRender();
    }
    function afterRender() {
      return page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    }

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await open(a);
    await ready(a);
    await page.getByPlaceholder('保存说明（可选）').fill('甲项目未保存的说明');

    const bRead = page.waitForRequest(r => r.url().endsWith(b.url) && r.method() === 'GET');
    // 即使基线没有发起乙的读取，也先断言加载保护，避免把超时误当成测试成功。
    bRead.catch(() => {});
    await open(b);
    await loading();
    await bRead;
    assert.equal(await firstB.ready.promise, 200);
    assert.deepEqual(writes, []);
    console.log('PASS 乙加载期间隐藏甲正文和历史并禁用写入');

    // 侧栏标记出现时，全局同步已应用项目列表并开始等待乙，不能只等一个并行请求返回。
    const marker = '刷新标记-' + run;
    // 前端读项目列表会带 ?archived=1（#231），匹配要覆盖查询串。
    await page.route('**/api/projects*', async route => {
      const response = await route.fetch();
      const data = await response.json();
      data.projects.find(p => p.id === a.id).name = marker;
      await route.fulfill({ response, json: data });
    }, { times: 1 });
    await page.getByRole('button', { name: 'BA', exact: true }).click();
    await page.locator('.sidebar .trow.sub').filter({ hasText: marker }).waitFor();
    await heard(c, firstC);
    await loading();
    await release(c, firstC);
    await ready(c);
    assert.equal(await page.getByPlaceholder('保存说明（可选）').inputValue(), '');
    console.log('PASS 无单元的同版本项目可在乙未返回时展示自己的正文与历史');

    assert.equal(await history(b).isVisible(), false);
    assert.deepEqual(writes, []);
    assert.deepEqual(await Promise.all(projects.map(p => request(p.url, 200))), before);

    const { facts: oldFacts } = await request('/api/facts?pbc=units', 200);
    const oldBRDSeq = oldFacts.find(f => f.type === 'brd.saved').seq;
    const result = page.waitForResponse(r => r.url().endsWith(c.url) && r.request().method() === 'POST');
    const edited = c.text + ' · 丙新增段落';
    await editor.fill(edited);
    await save.click();
    const savedResponse = await result;
    assert.equal(savedResponse.status(), 201);
    const { v } = await savedResponse.json();
    await page.getByText(v + ' · 待提交确认', { exact: true }).waitFor();
    assert.equal(await editor.inputValue(), edited);
    console.log('PASS 乙尚未返回，丙保存后仍能刷新版本线');

    const secondB = hold(b);
    await heard(b, secondB);
    await loading();
    await release(b, firstB);
    await loading();
    await release(b, secondB);
    await ready(b);
    console.log('PASS 切回同一项目后，第一次读取的迟到响应仍会被丢弃');

    assert.deepEqual(writes, ['?proj=' + c.id]);
    assert.deepEqual(await request(a.url, 200), before[0]);
    assert.deepEqual(await request(b.url, 200), before[1]);
    const current = await request(c.url, 200);
    assert.equal(current.text, edited);
    const { facts } = await request('/api/facts?pbc=units', 200);
    const saved = facts.filter(f => f.type === 'brd.saved' && f.seq > oldBRDSeq);
    assert.equal(saved.length, 1);
    assert.equal(saved[0].actor, 'BA');
    console.log('PASS 加载完成后实际保存只落入丙的账本', JSON.stringify({ project: c.id, version: current.v, seq: saved[0].seq }));
    console.log('SUMMARY BRD project switch 5/5');
  } finally {
    for (const delay of activeDelays) delay.release.resolve();
    await browser.close();
  }
}

main().catch(error => {
  console.error('FATAL', error);
  process.exitCode = 1;
});
