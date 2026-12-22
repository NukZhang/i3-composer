// 先构建 web，再运行 SHOTS=/tmp/unit-draft node web/e2e/unit_draft_project_scope.cjs。
// 全部请求在浏览器中拦截，只验证生产构建的 DOM 和请求，不推断后端是否落库。
const assert = require('node:assert/strict');
const { existsSync, mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

async function run(page) {
  const projects = ['alpha', 'beta', 'gamma'].map(id => ({ id, name: id.toUpperCase() }));
  const session = { role: 'ba', name: 'BA', acts: ['pbc'], signed: true, items: [] };
  const posts = [];
  const errors = [];
  let pending;
  let nextPostFailure = null;
  let revision = 0;
  page.on('pageerror', err => errors.push(err.message));
  await page.route('**/*', async route => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname;
    if (url.origin !== 'https://pilot.invalid') return route.abort();
    if (req.method() === 'POST' && path === '/api/role') {
      revision++;
      return route.fulfill({ json: session });
    }
    if (req.method() === 'POST' && path === '/api/units') {
      posts.push(req.postDataJSON());
      console.log('POST', path, JSON.stringify(posts.at(-1)));
      const failSpec = nextPostFailure;
      nextPostFailure = null;
      if (pending) await pending.promise;
      if (failSpec) {
        return route.fulfill({ status: failSpec.status, json: { error: failSpec.error } });
      }
      revision++;
      return route.fulfill({ status: 201, json: {} });
    }
    if (req.method() !== 'GET') {
      errors.push(req.method() + ' ' + path);
      return route.abort();
    }
    if (path.startsWith('/api/')) {
      // alpha 与 beta 已有单元（入口「新建单元」），gamma 为空项目（入口「手动新建」）。
      const units = ['alpha', 'beta'].map(id => ({
        id: 'unit-' + id, proj: id, name: 'PBC ' + id + ' v' + revision, kind: 'pbc',
      }));
      const data = {
        '/api/role': session, '/api/inbox': session, '/api/projects': { projects }, '/api/units': { units },
        '/api/agents': { agents: [{ id: 'bot-a', name: 'Agent A', product: true }] },
        '/api/state': { pbc: url.searchParams.get('pbc'), versions: {}, commits: [], gates: { all: [] } },
      };
      return route.fulfill({ json: data[path] || {} });
    }
    const file = join(__dirname, '../dist', path === '/' ? 'index.html' : path);
    return existsSync(file) ? route.fulfill({ path: file }) : route.abort();
  });

  const name = page.locator('#new-unit-name');
  const id = page.locator('#new-unit-id');
  const responsibility = page.locator('#new-pbc-responsibility');
  const profile = page.locator('#pbc-profile');
  const form = page.locator('.card').filter({ has: name });
  const kind = form.locator('select').first();
  const agent = form.locator('select').last();
  const create = form.getByRole('button', { name: '创建', exact: true });
  const cancel = form.getByRole('button', { name: '取消' });
  const shot = async label => {
    if (process.env.SHOTS) {
      mkdirSync(process.env.SHOTS, { recursive: true });
      await page.screenshot({ path: join(process.env.SHOTS, label + '.png'), fullPage: true });
    }
  };
  async function switchTo(project) {
    await page.locator('[data-proj="' + project + '"]').first().click();
    await page.waitForURL(url => url.searchParams.get('project') === project);
    assert.equal(await name.count(), 0, '切换项目应销毁表单');
  }
  async function openBlank(expectedProjectName, emptyProject = false) {
    await page.getByRole('button', { name: emptyProject ? '手动新建' : '新建单元' }).click();
    if (expectedProjectName) {
      assert.equal(await form.getByText('挂在项目「' + expectedProjectName + '」下', { exact: true }).count(), 1);
    }
    assert.deepEqual(await Promise.all([id, name, kind, responsibility, profile].map(x => x.inputValue())),
      ['', '', 'pbc', '', '']);
    await kind.selectOption('agent');
    assert.equal(await agent.inputValue(), '');
    await kind.selectOption('pbc');
  }
  async function fill(type, label) {
    await id.fill(label);
    await name.fill(label);
    if (type === 'agent') {
      await kind.selectOption('agent');
      await agent.selectOption('bot-a');
    } else {
      await responsibility.fill('职责 ' + label);
      await profile.selectOption('material-inbound');
    }
  }
  async function submit() {
    const sent = page.waitForRequest(r => r.method() === 'POST' && r.url().endsWith('/api/units'));
    await create.evaluate(button => { button.click(); button.click(); });
    await sent;
  }

  await page.goto('https://pilot.invalid/?view=projects&project=alpha');
  await page.locator('[data-unit="unit-alpha"]').first().click();
  await switchTo('alpha');

  // 1. 覆盖 PBC 与 Agent：A 填写草稿 -> 切 B（含 DOM 更新前连点旧创建按钮）-> 关闭且不发请求 -> B 打开全初始值 -> 取消重开 -> A→B→A 往返。
  for (const type of ['pbc', 'agent']) {
    await openBlank('ALPHA');
    await fill(type, 'alpha-' + type);
    await shot('alpha-' + type);
    // 在 Vue 更新 DOM 前触发旧按钮，验证提交守卫也能挡住错项目请求。
    await create.evaluate(button => {
      document.querySelector('[data-proj="beta"]').click();
      button.click();
    });
    await page.waitForURL(url => url.searchParams.get('project') === 'beta');
    assert.equal(await name.count(), 0);
    await shot('beta-closed-' + type);
    await openBlank('BETA');
    await shot('beta-empty-' + type);
    await fill(type, 'beta-' + type);
    await cancel.click();
    await openBlank('BETA');
    await switchTo('alpha');
  }

  // 2. 直接 A → B（不在 B 打开表单）→ A 往返，及同一轮同步 A → B → A，均必须清空 A 的草稿。
  await openBlank('ALPHA');
  await fill('pbc', 'roundtrip-alpha');
  await switchTo('beta');
  await switchTo('alpha');
  await openBlank('ALPHA');

  await fill('agent', 'sync-bounce-alpha');
  await page.evaluate(() => {
    document.querySelector('[data-proj="beta"]').click();
    document.querySelector('[data-proj="alpha"]').click();
  });
  await name.waitFor({ state: 'detached' });
  await openBlank('ALPHA');
  await cancel.click();

  // 3. 空项目（0 单元，「手动新建」入口）切换项目同样关闭并清空表单。
  await switchTo('gamma');
  await openBlank('GAMMA', true);
  await fill('pbc', 'gamma-draft');
  await switchTo('alpha');
  await openBlank('ALPHA');
  await cancel.click();
  assert.deepEqual(posts, []);

  // 4. 同项目正常刷新保留 PBC 与 Agent 输入。
  for (const type of ['pbc', 'agent']) {
    await openBlank('ALPHA');
    await fill(type, 'keep-' + type);
    const nextRev = revision + 1;
    await page.locator('.rolebtn', { hasText: 'BA' }).click();
    await page.locator('main').getByText('PBC alpha v' + nextRev, { exact: true }).first().waitFor();
    const fields = type === 'agent' ? [id, name, kind, agent] : [id, name, kind, responsibility, profile];
    assert.deepEqual(await Promise.all(fields.map(x => x.inputValue())), type === 'agent'
      ? ['keep-agent', 'keep-agent', 'agent', 'bot-a']
      : ['keep-pbc', 'keep-pbc', 'pbc', '职责 keep-pbc', 'material-inbound']);
    await cancel.click();
  }
  assert.deepEqual(posts, []);

  // 5. 旧响应（成功）触发全局刷新：不关闭、不改写新表单。
  for (const target of ['beta', 'alpha']) {
    await openBlank('ALPHA');
    await fill('pbc', 'old-' + target);
    pending = Promise.withResolvers();
    await submit();
    if (target === 'beta') await switchTo('beta');
    else await cancel.click();
    await openBlank(target.toUpperCase());
    await fill(target === 'beta' ? 'agent' : 'pbc', 'new-' + target);
    assert.equal(await create.isEnabled(), true);
    const nextRev = revision + 1;
    pending.resolve();
    pending = null;
    await page.locator('main').getByText('PBC ' + target + ' v' + nextRev, { exact: true }).first().waitFor();
    const fields = target === 'beta' ? [id, name, kind, agent] : [id, name, kind, responsibility, profile];
    assert.deepEqual(await Promise.all(fields.map(x => x.inputValue())), target === 'beta'
      ? ['new-beta', 'new-beta', 'agent', 'bot-a']
      : ['new-alpha', 'new-alpha', 'pbc', '职责 new-alpha', 'material-inbound']);
    await shot('refreshed-' + target);
    await submit();
    await name.waitFor({ state: 'detached' });
    await switchTo('alpha');
  }

  // 6. 旧响应（失败 409）异步返回：不关闭或改写新表单，也不把旧错误弹到新表单上。
  await openBlank('ALPHA');
  await fill('pbc', 'stale-fail');
  pending = Promise.withResolvers();
  nextPostFailure = { status: 409, error: '旧草稿模拟冲突' };
  await submit();
  await switchTo('beta');
  await openBlank('BETA');
  await fill('pbc', 'fresh-after-fail');
  pending.resolve();
  pending = null;
  await page.evaluate(() => new Promise(done => setTimeout(done, 50)));
  assert.equal(await name.inputValue(), 'fresh-after-fail');
  assert.equal(await create.isEnabled(), true);
  assert.equal(await page.locator('#toast').getByText('旧草稿模拟冲突').count(), 0);
  await cancel.click();
  await switchTo('alpha');

  // 7. 同草稿内先选 Agent 再切回 PBC 提交时，不能泄漏旧 agentId；正常 Agent 提交也仅发一次。
  await openBlank('ALPHA');
  await kind.selectOption('agent');
  await agent.selectOption('bot-a');
  await kind.selectOption('pbc');
  await fill('pbc', 'clean-pbc');
  await submit();
  await name.waitFor({ state: 'detached' });

  await openBlank('ALPHA');
  await fill('agent', 'normal-agent');
  await submit();
  await name.waitFor({ state: 'detached' });

  const pbc = label => ({ id: label, name: label, kind: 'pbc', proj: 'alpha', responsibility: '职责 ' + label,
    profile: 'material-inbound', agentId: '' });
  const bot = (proj, label) => ({ id: label, name: label, kind: 'agent', proj, responsibility: '',
    profile: '', agentId: 'bot-a' });
  assert.deepEqual(posts, [
    pbc('old-beta'),
    bot('beta', 'new-beta'),
    pbc('old-alpha'),
    pbc('new-alpha'),
    pbc('stale-fail'),
    pbc('clean-pbc'),
    bot('alpha', 'normal-agent'),
  ]);
  assert.deepEqual(errors, []);
  console.log('PASS 项目切换、取消、往返、空项目、同项目刷新、旧成功/失败响应、构成切换清理与单次提交');
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 }, serviceWorkers: 'block' });
    page.setDefaultTimeout(6000);
    await run(page);
  } finally {
    await browser.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
