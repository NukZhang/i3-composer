// IL1O5Q：在独立演示账本上走模板占位、上传、重新交付、验收和打 tag。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const suffix = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').toLowerCase().slice(-12);
const unit = 'at-check-' + suffix;
const query = '?pbc=' + unit;
const tagPath = '/api/units/' + unit + '/tag';
const decidePath = '/api/checks/AT-01/decide' + query;
const file = 'visitor-at.md';
const md = '### AT-01 一次性凭证\n- Given：访客持有已使用的凭证\n- When：访客再次出示凭证\n- Then：系统拒绝通行\n';
const accept = '当访客再次出示已使用的凭证，则应拒绝通行';

async function json(response, status) {
  const body = await response.json();
  assert.equal(response.status(), status, response.url() + ' · ' + JSON.stringify(body));
  return body;
}

async function until(read, predicate, description) {
  for (const deadline = Date.now() + 120_000; Date.now() < deadline; await delay(500)) {
    const value = await read();
    if (predicate(value)) return value;
  }
  assert.fail('等待超时：' + description);
}

(async () => {
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 970 } });
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const get = async (path) => json(await page.request.get(path), 200);
    const post = async (path, status, data) => json(await page.request.post(path, { data }), status);
    const state = () => get('/api/state' + query);
    const facts = async () => (await get('/api/facts' + query)).facts;
    const shot = async (name) => {
      if (shots) await page.screenshot({ path: join(shots, name + '.png'), animations: 'disabled' });
    };
    const deliver = async (title) => {
      const item = await post('/api/tasks' + query, 201, {
        title, type: 'feature', env: 'test', mode: 'fast', accept: [accept],
        data: ['visitor.pass.status'], acceptBy: 'BA 验收', complyBy: 'SA 合规',
      });
      await post('/api/items/' + item.id + '/run' + query, 202);
      return until(state, (s) => {
        const task = s.items[item.id];
        assert.notEqual(task?.run, 'blocked', JSON.stringify(task?.steps));
        return task?.run === 'waiting' && task.step === 5 && task.steps.slice(0, 5).every((step) => step.st === 'done');
      }, item.id + ' 机器五步完成');
    };
    const currentAT = (s) => s.versions.at.find((row) => row.v === s.commits[0].tree.at);
    const verify = page.locator('.sidebar .trow.sub2').filter({ hasText: '验证' });

    await post('/api/role', 200, { role: 'PA' });
    await post('/api/units', 201, { id: unit, name: 'AT 上传验收 ' + unit, kind: 'pbc', proj: 'p1' });
    const scaffold = await deliver(accept);
    const scaffoldAT = currentAT(scaffold);
    assert.equal(scaffoldAT.st, 'accepted');
    assert.match(scaffoldAT.md, /模板占位，非本单元口径/);
    assert.match(scaffoldAT.md, /### AC-1/);
    assert.equal(scaffold.checks?.length || 0, 0);
    assert.match((await post(tagPath, 400)).error, /没有验收清单/);
    console.log('PASS 模板 AT 已提交且含格式完整的草案，机器五步完成后仍没有验收清单，tag 返回 400');

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    const unitRow = page.locator(`.sidebar [data-unit="${unit}"]`);
    if (!await unitRow.isVisible()) {
      await page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' }).click();
    }
    await unitRow.click();
    await verify.click();
    await page.getByText('没有验收清单', { exact: true }).waitFor();
    await page.getByText(/当前提交没有可用的验收清单/).waitFor();
    await page.getByText(/重新发起交付后，回到这里逐项验收/).waitFor();
    await shot('01-scaffold');
    await page.getByRole('button', { name: '打开 AT 方案' }).click();
    await page.getByRole('heading', { name: 'AT · 文档', exact: true }).waitFor();
    const chooser = page.waitForEvent('filechooser');
    const uploadResponse = page.waitForResponse((response) => response.url().includes('/api/artifacts/upload?')
      && response.request().method() === 'POST');
    await page.getByRole('button', { name: /上传 \.md/ }).click();
    await (await chooser).setFiles({ name: file, mimeType: 'text/markdown', buffer: Buffer.from(md) });
    const upload = await json(await uploadResponse, 201);
    assert.equal(upload.source, '手动上传');
    console.log('PASS 验证页提示重新交付，入口打开 AT 编辑页，浏览器上传草稿返回 201');

    const delivered = await deliver('补齐访客通行验收');
    const head = delivered.commits[0];
    const at = currentAT(delivered);
    assert.notEqual(head.no, scaffold.commits[0].no);
    assert.notEqual(at.v, upload.version);
    assert.equal(at.md, md);
    assert.equal(at.source, '手动上传');
    assert.equal(at.file, file);
    assert.equal(at.st, 'accepted');
    assert.equal(delivered.checkCommit, head.no);
    const { commit, id, st, t } = delivered.checks[0];
    assert.deepEqual({ count: delivered.checks.length, commit, id, st, t },
      { count: 1, commit: head.no, id: 'AT-01', st: 'todo', t: '系统拒绝通行' });
    assert.match((await post(tagPath, 400)).error, /1 条验收未通过/);
    console.log('PASS 重新交付保留文件、来源和正文，清单绑定本次提交，未人工验收时 tag 返回 400');

    await verify.click();
    await page.getByRole('heading', { name: 'AT-01', exact: true }).waitFor();
    await shot('02-uploaded-check');
    const decideResponse = page.waitForResponse((response) => response.url() === new URL(decidePath, base).href
      && response.request().method() === 'POST');
    await page.getByRole('button', { name: '通过', exact: true }).click();
    await json(await decideResponse, 201);
    const tagged = await post(tagPath, 201);
    assert.ok(tagged.tag);
    const events = await facts();
    const uploadFact = events.find((f) => f.type === 'artifact.drafted' && f.payload.t === 'at' && f.payload.v === upload.version);
    const commitFact = events.find((f) => f.type === 'commit.created' && f.payload.no === head.no);
    const verdictFact = events.find((f) => f.type === 'check.decided' && f.payload.commit === head.no);
    const tagFact = events.find((f) => f.type === 'tag.created' && f.payload.commit === head.no);
    assert.equal(uploadFact?.payload.file, file);
    assert.ok(head.treeSha && commitFact?.payload.treeSha === head.treeSha);
    assert.equal(verdictFact?.payload.st, 'pass');
    assert.equal(tagFact?.payload.tag, tagged.tag);
    assert.ok(uploadFact.seq < commitFact.seq && commitFact.seq < verdictFact.seq && verdictFact.seq < tagFact.seq);
    await page.getByText(tagged.tag + ' 已交付', { exact: true }).waitFor();
    await shot('03-tagged');
    if (shots) {
      const evidence = {
        scaffold: { commit: scaffold.commits[0].no, at: scaffoldAT.v, checks: 0, tagStatus: 400 },
        upload: { seq: uploadFact.seq, at: upload.version, file, source: at.source },
        delivery: { seq: commitFact.seq, commit: head.no, at: at.v, check: id, status: st, tagStatus: 400 },
        decision: { seq: verdictFact.seq, check: id, status: verdictFact.payload.st },
        tag: { seq: tagFact.seq, commit: head.no, name: tagged.tag, status: 201 },
      };
      writeFileSync(join(shots, 'facts.json'), JSON.stringify(evidence, null, 2) + '\n');
    }
    console.log('PASS 人工判定通过后 tag 返回 201，事实序列与提交版本一致');
    console.log('SUMMARY 4/4 passed');
  } finally {
    await browser.close();
  }
})().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
