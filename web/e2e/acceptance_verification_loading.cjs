// IL1O5O：经侧栏进入验证页，只控制浏览器读取请求的时序和错误。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const empty = 'verify-empty-' + (process.env.RUN_TAG || Date.now().toString(36))
  .replace(/[^a-z0-9]/gi, '').toLowerCase().slice(-12);
const statePath = (id) => '/api/state?pbc=' + id;
const escaped = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

(async () => {
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  const results = [];
  const evidence = {};
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 970 } });
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const json = async (response, status) => {
      const body = await response.json();
      assert.equal(response.status(), status, response.url() + ' · ' + JSON.stringify(body));
      return body;
    };
    const get = async (path) => json(await page.request.get(path), 200);
    await json(await page.request.post('/api/role', { data: { role: 'PA' } }), 200);
    await json(await page.request.post('/api/units', {
      data: { id: empty, name: '验证空单元 ' + empty, kind: 'pbc', proj: 'p1' },
    }), 201);

    const { units } = await get('/api/units');
    const ids = ['fee', 'dun', 'qa', empty];
    const states = Object.fromEntries(await Promise.all(ids.map(async (id) => [id, await get(statePath(id))])));
    assert.ok(states.fee.checks?.length, 'fee 必须有真实的验收清单');
    assert.ok(states.dun.commits[0]?.tag, 'dun 必须有种子 tag');
    assert.ok(states.qa.commits[0]?.tag, 'qa 必须有种子 tag');
    assert.equal(states[empty].commits?.length || 0, 0);
    const facts = async (id) => (await get('/api/facts?pbc=' + id)).facts || [];
    const before = Object.fromEntries(await Promise.all(ids.map(async (id) => [id, await facts(id)])));
    evidence.state = ids.map((id) => ({
      pbc: states[id].pbc, seq: states[id].seq, head: states[id].commits?.[0]?.no,
      tag: states[id].commits?.[0]?.tag, checks: states[id].checks?.map((check) => check.id) || [],
    }));

    const writes = [];
    page.on('request', (request) => {
      if (request.method() === 'POST' && /\/(tag|decide)(\?|$)/.test(request.url())) writes.push(request.url());
    });
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    const tag = page.getByRole('button', { name: '打 tag 固化交付物' });
    const verify = page.locator('.sidebar .trow.sub2').filter({ hasText: '验证' });
    const title = page.getByRole('heading', { name: /^验证/ });
    const terminalEmpty = page.getByText(/当前提交没有可用的验收清单/);
    const noCommit = page.getByText('还没有提交', { exact: true });
    const reading = page.getByText('正在读取单元…', { exact: true });
    const failed = page.getByText('读取单元失败，判不了。', { exact: true });
    const feeCheck = page.getByRole('button', { name: new RegExp(escaped(states.fee.checks[0].n)) });
    const dunTag = page.getByText(states.dun.commits[0].tag + ' 已交付', { exact: true });
    const role = (id) => page.locator('.rolebar').getByRole('button', { name: id, exact: true });
    const select = async (id) => {
      const row = page.locator(`.sidebar [data-unit="${id}"]`);
      if (!await row.isVisible()) {
        await page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).click();
      }
      await row.click();
      await verify.click();
      await page.locator('.unitbar').getByText(new RegExp(escaped(units.find((unit) => unit.id === id).name))).waitFor();
    };
    const observed = async (label, marker, reason) => {
      const value = {
        heading: await title.innerText(), checklist: await page.locator('.unitbar').innerText(),
        empty: await terminalEmpty.isVisible(), noCommit: await noCommit.isVisible(),
        disabled: await tag.isVisible() && await tag.isDisabled(),
        reading: await reading.isVisible(), failed: await failed.isVisible(),
        reason: await page.getByText(reason, { exact: true }).isVisible(),
        feeCheck: await feeCheck.isVisible(), dunTag: await dunTag.isVisible(),
      };
      evidence[label] = value;
      record(label, value[marker] && value.reason && value.disabled
        && !value.heading.includes('0/0') && !/验收清单 \d+ 条/.test(value.checklist)
        && !value.empty && !value.noCommit && !value.feeCheck && !value.dunTag);
      if (shots) await page.screenshot({ path: join(shots, label + '.png'), animations: 'disabled' });
    };
    const record = (label, ok) => {
      results.push({ label, ok });
      console.log((ok ? 'PASS ' : 'FAIL ') + label + (evidence[label] ? ' ' + JSON.stringify(evidence[label]) : ''));
    };
    const queue = [];
    const hold = (path) => {
      let arrived;
      let release;
      const requested = new Promise((resolve) => { arrived = resolve; });
      const response = new Promise((resolve) => { release = resolve; });
      queue.push({ path, arrived, response });
      return { path, requested, release };
    };
    await page.route((url) => url.pathname === '/api/state' || url.pathname.endsWith('/replay'), async (route) => {
      const url = new URL(route.request().url());
      const index = queue.findIndex((entry) => entry.path === url.pathname + url.search);
      if (index < 0) return route.continue();
      const [entry] = queue.splice(index, 1);
      const response = await route.fetch();
      entry.arrived();
      const failure = await entry.response;
      // 切换单元可取消浏览器读取，原始服务端响应仍可在随后释放。
      try {
        if (failure) {
          await route.fulfill({ status: 500, json: { error: '专项模拟单元读取失败' } });
        } else {
          await route.fulfill({ response });
        }
      } catch (error) {
        if (!/aborted|Target closed|Invalid InterceptionId/i.test(error.message)) throw error;
      }
    });
    const waitForHeld = (held) => new Promise((resolve, reject) => {
      const timeout = setTimeout(() => reject(new Error('未收到 ' + held.path)), 5000);
      held.requested.then(() => {
        clearTimeout(timeout);
        resolve();
      });
    });
    const waitForTerminal = async (locator) => locator.waitFor({ timeout: 5000 });

    const initial = hold(statePath('fee'));
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await waitForHeld(initial);
    await verify.click();
    await observed('01-initial-loading', 'reading', '判不了 · 正在读取单元');
    initial.release();
    await waitForTerminal(feeCheck);
    await page.getByText(new RegExp('HEAD ' + escaped(states.fee.commits[0].no))).waitFor();
    record('02-real-checklist-and-head', true);

    const delayed = hold(statePath('dun'));
    await select('dun');
    await waitForHeld(delayed);
    await observed('03-switch-loading', 'reading', '判不了 · 正在读取单元');
    const errorToast = page.getByText(/拉取账本失败.*专项模拟单元读取失败/).last();
    delayed.release(true);
    await errorToast.waitFor();
    await observed('04-read-failure', 'failed', '判不了 · 读取单元失败');
    await role('BA').click();
    await waitForTerminal(dunTag);
    record('05-recovered-existing-tag', !await tag.isVisible());

    // 从一个有 tag 的单元切走，最新单元应在旧响应释放前完成读取。
    const old = hold(statePath('dun'));
    await role('SA').click();
    await waitForHeld(old);
    const emptyResponse = page.waitForResponse((response) => response.url().endsWith(statePath(empty))
      && response.status() === 200, { timeout: 1600 }).then(() => true, () => false);
    await select(empty);
    record('06-latest-unit-before-old-response', await emptyResponse);
    old.release();
    await waitForTerminal(terminalEmpty);
    await waitForTerminal(noCommit);
    record('07-confirmed-empty-and-tag-gate', await tag.isDisabled() && !await dunTag.isVisible());
    if (shots) await page.screenshot({ path: join(shots, '07-confirmed-empty.png'), animations: 'disabled' });

    const abandoned = hold(statePath('fee'));
    await select('fee');
    await waitForHeld(abandoned);
    const revisited = hold(statePath('fee'));
    await select('dun');
    await select('fee');
    const reread = await waitForHeld(revisited).then(() => true, () => false);
    if (!reread) {
      abandoned.release();
      await waitForHeld(revisited);
    }
    await observed('08-revisit-loading', 'reading', '判不了 · 正在读取单元');
    revisited.release();
    await waitForTerminal(feeCheck);
    if (reread) abandoned.release(true);
    // 再次刷新；被放弃的同名单元读取不得回写错误，也不能污染下一次读取。
    const refreshResponse = page.waitForResponse((response) => response.url().endsWith(statePath('fee'))
      && response.status() === 200);
    await role('PA').click();
    await refreshResponse;
    await waitForTerminal(feeCheck);
    record('09-repeat-refresh-keeps-current-evidence', reread && !await failed.isVisible() && !await dunTag.isVisible());

    const failedRefresh = hold(statePath('fee'));
    await role('BA').click();
    await waitForHeld(failedRefresh);
    const failedResponse = page.waitForResponse((response) => response.status() === 500
      && response.url().endsWith(statePath('fee')));
    failedRefresh.release(true);
    await failedResponse.then((response) => response.finished());
    await errorToast.waitFor();
    await observed('10-failed-refresh-with-previous-evidence', 'failed', '判不了 · 读取单元失败');
    await role('PA').click();
    await waitForTerminal(feeCheck);

    const replayPath = (id) => '/api/units/' + id + '/replay?tag=' + states[id].commits[0].tag;
    const staleReplay = hold(replayPath('dun'));
    await select('dun');
    await waitForHeld(staleReplay);
    await select('qa');
    const replay = (id) => page.getByText('回放 ' + states[id].commits[0].tag, { exact: true });
    await waitForTerminal(replay('qa'));
    const staleReplayResponse = page.waitForResponse((response) => response.url().endsWith(replayPath('dun')));
    staleReplay.release();
    await staleReplayResponse.then((response) => response.finished());
    // 让浏览器提交这次响应引发的 DOM 更新。
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    record('11-late-tag-replay-keeps-current-unit', await replay('qa').isVisible() && !await replay('dun').isVisible());

    const after = Object.fromEntries(await Promise.all(ids.map(async (id) => [id, await facts(id)])));
    evidence.facts = ids.map((id) => ({
      pbc: id, before: before[id].map(({ seq, type }) => ({ seq, type })),
      after: after[id].map(({ seq, type }) => ({ seq, type })),
    }));
    assert.deepEqual(after, before);
    assert.deepEqual(writes, []);
    assert.deepEqual(errors, []);
    record('12-facts-and-dom', true);
  } finally {
    if (shots) writeFileSync(join(shots, 'verification-loading.json'), JSON.stringify({ results, evidence }, null, 2) + '\n');
    await browser.close();
  }
  assert.ok(results.every((result) => result.ok), '验证页读取状态与预期不符');
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
