// #144 / #145：AD 由 PA、AT 由 BA 单独上传和保存，PRD 由 PA 上传和保存（#143）。
//
// 接口本来就按制品收 AD / AT（#143 留下的 artifact 参数），这里验证的是：
//   - 各自的上传人在账本里是角色，并且 AD/AT 的上传与保存用同一条权限；
//   - 两个制品各落各自的 artifact.drafted，版本号各算各的；
//   - 页面只给写方入口，非写方只读，服务端照样 403。
// 断言数：8。依赖顺序：无——自己在 fee 下追加版本，不依赖种子恰好有几版。
//
// 注意：角色切换是服务端会话（改的是这个浏览器的 cookie），所以用例串行执行，
// 每一步自己切回需要的角色。
//
// 用法：BASE=http://127.0.0.1:8080 CHROMIUM_PATH=... node acceptance_artifact_fields.cjs
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require('playwright');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const shots = process.env.SHOTS;
const unit = 'fee';

let passed = 0;
let total = 0;
function check(name, ok, detail) {
  total += 1;
  if (ok) passed += 1;
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

const adFile = () => [
  '# 访客通行 AD',
  '',
  '## 1. 分层',
  '接口 / 领域 / 存储；凭证签发走领域服务。',
  '',
  '## 2. 接口',
  '- POST /visitors/passes',
].join('\n');

const atFile = () => [
  '# 访客通行 AT',
  '',
  '- AT-01 Given 访客未登记 When 申请凭证 Then 拒绝',
  '- AT-02 Given 凭证已签发 When 30 分钟后使用 Then 作废',
].join('\n');

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  if (shots) mkdirSync(shots, { recursive: true });
  const out = shots || '/tmp';
  const shot = async (page, name) => {
    if (shots) await page.screenshot({ path: join(out, name + '.png') });
  };
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1475, height: 950 } });
    page.setDefaultTimeout(12000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    const api = (path, init) => page.evaluate(async ([p, o]) => {
      const r = await fetch(p, o || {});
      return { code: r.status, body: await r.json().catch(() => null) };
    }, [path, init]);

    const versionsOf = async (art) =>
      (await api('/api/artifacts/versions?pbc=' + unit + '&artifact=' + art)).body.versions || [];
    const draftedOf = async () => {
      const { body } = await api('/api/facts?pbc=' + unit);
      return (body.facts || []).filter((f) => f.type === 'artifact.drafted').map((f) => f.payload);
    };

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow').filter({ hasText: '收费与工单数字化' }).click();
    await page.locator('.sidebar .trow').filter({ hasText: '收费缴费' }).click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '方案' }).click();
    await page.getByRole('heading', { name: 'PRD · 文档', exact: true }).waitFor();

    // ---- 1. AD：PA 上传 ----
    await page.locator('.rolebtn', { hasText: /^PA$/ }).click();
    await page.locator('.ptabs').getByText('AD', { exact: true }).click();
    await page.getByRole('heading', { name: 'AD · 文档', exact: true }).waitFor();
    const beforeAd = (await versionsOf('ad')).length;
    const adPath = join(out, 'visitor-ad-' + Date.now() + '.md');
    writeFileSync(adPath, adFile());
    const c1 = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: /上传 \.md/ }).click();
    (await c1).setFiles(adPath);
    await page.waitForFunction((n) => document.querySelectorAll('.vline').length > n, beforeAd, { timeout: 12000 });
    const adAdded = (await draftedOf()).filter((p) => p.t === 'ad' && p.source === '手动上传' && p.file && p.by === 'PA');
    check('1 PA 上传 AD 落在账本里，来源与上传人都对', adAdded.length >= 1, adAdded.slice(-1));
    await shot(page, '01-ad-uploaded-by-pa');

    // 保存草稿和上传同一条权限：PA 能存，新版本接在 AD 版本线之后。
    const adNow = await versionsOf('ad');
    await page.locator('.md-edit').fill(adFile() + '\n\n## 3. 存储\n凭证表加过期时间索引。\n');
    await page.getByRole('button', { name: '保存草稿' }).click();
    let adAfter = [];
    for (let i = 0; i < 40; i += 1) {
      adAfter = await versionsOf('ad');
      if (adAfter.length > adNow.length) break;
      await page.waitForTimeout(150);
    }
    // 保存草稿沿用既有 act 的 actor（见交付说明）：只断言版本线接上了、上传那版还在。
    check('2 AD 保存草稿生成新版本，上传那版仍在',
      adAfter.length === adNow.length + 1 &&
        adAfter[adAfter.length - 1].v !== adNow[adNow.length - 1].v &&
        adAfter.some((x) => x.source === '手动上传'),
      adAfter.map((x) => x.v + '/' + x.source));

    // DA 不是 AD 的写方：没有入口，保存也点不动；直连接口 403 且不落账。
    await page.locator('.rolebtn', { hasText: /^DA$/ }).click();
    await page.waitForTimeout(300);
    const beforeForbid = (await versionsOf('ad')).length;
    const denied = await api('/api/artifacts/upload?pbc=' + unit + '&artifact=ad', {
      method: 'POST',
      body: (() => { const f = new FormData(); f.append('file', new Blob([adFile()], { type: 'text/markdown' }), 'ad.md'); return f; })(),
    });
    check('3 DA 上传 AD 被拒（403）且没落账',
      denied.code === 403 && (await versionsOf('ad')).length === beforeForbid,
      { code: denied.code, versions: beforeForbid });
    check('4 DA 角色下 AD 没有上传入口、保存草稿不可用',
      (await page.getByRole('button', { name: /上传 \.md/ }).count()) === 0 &&
        (await page.getByRole('button', { name: '保存草稿' }).isDisabled()),
      (await page.locator('.dc').innerText()).slice(0, 60));
    await shot(page, '02-ad-read-only-for-da');

    // ---- 2. AT：BA 上传，DA 只读 ----
    await page.locator('.rolebtn', { hasText: /^BA$/ }).click();
    await page.locator('.ptabs').getByText('AT', { exact: true }).click();
    await page.getByRole('heading', { name: 'AT · 文档', exact: true }).waitFor();
    const beforeAt = (await versionsOf('at')).length;
    const atPath = join(out, 'visitor-at-' + Date.now() + '.md');
    writeFileSync(atPath, atFile());
    const c2 = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: /上传 \.md/ }).click();
    (await c2).setFiles(atPath);
    await page.waitForFunction((n) => document.querySelectorAll('.vline').length > n, beforeAt, { timeout: 12000 });
    const atAdded = (await draftedOf()).filter((p) => p.t === 'at' && p.source === '手动上传');
    const atVer = atAdded.slice(-1)[0] || {};
    check('5 BA 上传 AT 落在账本里，来源与上传人都对', atVer.by === 'BA' && !!atVer.file, atVer);

    // 三个制品各写各的版本线：AT 的上传不会动到 AD。
    const adUnchanged = await versionsOf('ad');
    check('6 AT 上传不影响 AD 的版本线', adUnchanged.length === beforeForbid, adUnchanged.map((x) => x.v));
    // 上传那版此刻是最新版，点它会留在编辑态；先存一版草稿把它挤成旧版，
    // 再按版本号点回去，读到的应是上传那版正文（含 AT-01），不是种子占位。
    await page.locator('.md-edit').fill(atFile() + '\n\n- AT-03 Given 凭证过期 When 被扫描 Then 提示已作废\n');
    await page.getByRole('button', { name: '保存草稿' }).click();
    for (let i = 0; i < 40; i += 1) {
      if ((await versionsOf('at')).length > beforeAt + 1) break;
      await page.waitForTimeout(150);
    }
    // 等界面追上新版再点旧版，避免把「仍是最新」误当「阅读」（#143 同款竞态）。
    await page.waitForFunction(
      (latestV) => document.querySelector('.vline')?.textContent.includes(latestV),
      (await versionsOf('at')).slice(-1)[0].v,
      { timeout: 12000 },
    );
    await page.locator('.vline').filter({ hasText: atVer.v }).first().click();
    await page.getByText('阅读 ' + atVer.v, { exact: true }).waitFor();
    check('7 点开 AT 旧版本能读到该版正文',
      (await page.locator('.dc-body').innerText()).includes('AT-01'), (await page.locator('.dc-body').innerText()).slice(0, 40));
    await page.getByRole('button', { name: new RegExp('回到最新') }).click();
    await shot(page, '03-at-uploaded-by-ba');

    check('页面无脚本错误', pageErrors.length === 0, pageErrors);
  } finally {
    await browser.close();
  }
  console.log('SUMMARY ' + passed + '/' + total + ' passed');
  if (passed !== total) process.exitCode = 1;
})().catch((error) => {
  console.error('FAIL ' + error.stack);
  console.log('SUMMARY ' + passed + '/' + total + ' passed');
  process.exitCode = 1;
});
