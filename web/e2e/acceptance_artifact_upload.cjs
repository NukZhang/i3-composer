// #143 / US-005 手动上传 PRD 的浏览器验收。
//
// 判据是账本（GET /api/facts 里的 artifact.drafted）、版本线接口和页面本身，
// 不是 toast 文案。断言数：16。依赖顺序：无——自己在 fee 下追加版本，
// 不依赖种子账本恰好有几版。
//
// 用法：BASE=http://127.0.0.1:8080 CHROMIUM_PATH=... node acceptance_artifact_upload.cjs
const assert = require('node:assert/strict');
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

// prdFile 是一份「像真 PRD」的 md：标题、背景、规则三段，不是一个词占位。
const prdFile = () => [
  '# 访客通行 PRD',
  '',
  '## 1. 背景',
  '访客到园区门口要等人来开闸。',
  '',
  '## 4. 关键规则',
  '- 凭证一次有效，过期 30 分钟作废。',
].join('\n');

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  if (shots) mkdirSync(shots, { recursive: true });
  const shot = async (page, name) => {
    if (shots) await page.screenshot({ path: join(shots, name + '.png') });
  };
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1475, height: 950 } });
    page.setDefaultTimeout(12000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e)));

    // 角色是服务端会话，页面上的高亮是本地状态、跟着 refresh 走：切过角色再回来，
    // 高亮不会自己复位。先用按钮名把会话切过去（带 #12 那条断言顺带核对），再等页面追上。
    const beRole = async (role) => {
      const btn = page.locator('.rolebtn', { hasText: new RegExp('^' + role + '$') });
      if ((await btn.getAttribute('class') || '').split(/\s+/).includes('on')) return;
      await btn.click();
      await page.locator('.rolebtn.on', { hasText: new RegExp('^' + role + '$') }).waitFor();
    };

    const api = (path, init) => page.evaluate(async ([p, o]) => {
      const r = await fetch(p, o || {});
      return { code: r.status, body: await r.json().catch(() => null) };
    }, [path, init]);

    // 切入收费缴费单元的方案页，用 PA 核对上传归因。
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.sidebar .trow').filter({ hasText: '收费与工单数字化' }).click();
    await page.locator('.sidebar .trow').filter({ hasText: '收费缴费' }).click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '方案' }).click();
    await beRole('PA');
    await page.locator('.ptabs').getByText('PRD', { exact: true }).click();
    await page.getByRole('heading', { name: 'PRD · 文档', exact: true }).waitFor();

    const factsPath = '/api/facts?pbc=' + unit;
    const drafted = async () => {
      const { body } = await api(factsPath);
      return (body.facts || []).filter((f) => f.type === 'artifact.drafted').map((f) => f.payload);
    };
    const before = await drafted();
    const beforePrdV = (await api('/api/artifacts/versions?pbc=' + unit + '&artifact=prd')).body.versions || [];

    // ---- 1. 上传：真实文件选择器，走浏览器自己的 multipart ----
    const file = join(shots || '/tmp', 'visitor-prd-' + Date.now() + '.md');
    writeFileSync(file, prdFile());
    const chooser = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: /上传 \.md/ }).click();
    (await chooser).setFiles(file);
    await page.waitForFunction(
      (n) => (document.querySelectorAll('.vline').length > n),
      beforePrdV.length,
      { timeout: 12000 },
    );
    await shot(page, '01-after-upload');

    // ---- 2. 账本：多一条 artifact.drafted，来源「手动上传」，带文件名 ----
    const after = await drafted();
    check('1 账本多了一条 artifact.drafted', after.length === before.length + 1, { before: before.length, after: after.length });
    const added = after.filter((p) => !before.some((b) => b.v === p.v && b.at === p.at));
    const ver = added[0] || {};
    check('2 新版本的来源是「手动上传」', ver.source === '手动上传', ver);
    check('3 新版本带上传人、时间与来源文件名',
      ver.by === 'PA' && !!ver.at && String(ver.file || '').endsWith('.md'), ver);
    check('4 新版本是 PRD 草稿', ver.t === 'prd' && ver.st === 'draft', ver);

    // ---- 3. 版本线接口：列表不带正文，按 v 才取正文 ----
    const list = (await api('/api/artifacts/versions?pbc=' + unit + '&artifact=prd')).body.versions || [];
    check('5 版本线比上传前多一版', list.length === beforePrdV.length + 1, { before: beforePrdV.length, after: list.length });
    const listed = list.find((x) => x.v === ver.v) || {};
    check('6 列表不带正文，但带来源/来源文件', !('md' in listed) && listed.source === '手动上传' && !!listed.file, listed);

    // ---- 4. 编辑保存：接着上传版本往后编，不覆盖它 ----
    // 上传的那一版此刻是最新版，编辑器本来就是它；先保存一版，它才成为「旧版本」。
    await page.getByTestId('md-mode-source').click();
    await page.locator('.md-edit').fill(prdFile() + '\n## 5. 验收口径\n每条规则都要能对到编号。\n');
    await page.getByTestId('md-mode-wysiwyg').click();
    await page.getByRole('button', { name: '保存草稿' }).click();
    // 保存是异步的（POST + 重拉投影）：等版本线真的多了这一版再断言，
    // 不拿「点击已经发生」当成「账本已经落账」。
    let afterEdit = [];
    for (let i = 0; i < 40; i += 1) {
      afterEdit = (await api('/api/artifacts/versions?pbc=' + unit + '&artifact=prd')).body.versions || [];
      if (afterEdit.length > list.length) break;
      await page.waitForTimeout(150);
    }
    const versionsNow = afterEdit.map((x) => x.v);
    check('7 保存草稿接在上传版本之后（上传那版仍在）', afterEdit.length === list.length + 1 && versionsNow.includes(ver.v), versionsNow);

    // ---- 5. 页面：点版本线里上传的那一版，看到的是只读正文 ----
    // 保存草稿后页面靠 SSE 重拉投影。点旧版本前要等界面真的追上新版：
    // 否则 S.versions 里上传那版仍是最新，openVersion 会把它当「回到最新」而不是阅读，
    // 随后重拉落地，阅读态就被冲掉了（测试先前在这里偶发失败）。
    await page.waitForFunction(
      (latestV) => {
        const first = document.querySelector('.vline');
        return first && first.textContent.includes(latestV);
      },
      versionsNow[versionsNow.length - 1],
      { timeout: 12000 },
    );
    const row = page.locator('.vline').filter({ hasText: ver.v }).first();
    await row.click();
    await page.getByText('阅读 ' + ver.v, { exact: true }).waitFor();
    const body = await page.locator('.dc-body').innerText();
    check('8 点开版本后正文是该版 PRD', body.includes('访客通行 PRD') && body.includes('凭证一次有效'), body.slice(0, 60));
    check('9 阅读旧版本时编辑器进入只读态', (await page.locator('.dm-shell').getAttribute('data-readonly')) === 'true');
    check('10 阅读状态记着来源与文件名',
      (await page.locator('.dc-meta').innerText()).includes('手动上传') &&
        (await page.locator('.dc-meta').innerText()).includes(String(ver.file)), await page.locator('.dc-meta').innerText());
    await shot(page, '02-reading-version');

    const backBtn = page.getByRole('button', { name: new RegExp('回到最新') });
    await backBtn.scrollIntoViewIfNeeded();
    await backBtn.click();
    await page.locator('.dm-shell[data-readonly="false"]').waitFor();
    check('11 回到最新后编辑器恢复可编辑态', (await page.locator('.dm-prosemirror').getAttribute('contenteditable')) === 'true');

    // 用 DA 打开 PRD 编辑入口，独立的匿名请求仍需签发会话。
    const beforeReject = (await drafted()).length;
    await beRole('DA');
    check('12 DA 可以上传和保存 PRD 草稿',
      await page.getByRole('button', { name: /上传 \.md/ }).isEnabled() &&
        await page.getByRole('button', { name: '保存草稿' }).isEnabled() &&
        (await page.locator('.dm-prosemirror').getAttribute('contenteditable')) === 'true');
    await shot(page, '03-role-available');
    const form = new FormData();
    form.append('file', new Blob([prdFile()], { type: 'text/markdown' }), 'x.md');
    const forbidden = await fetch(new URL('/api/artifacts/upload?pbc=' + unit + '&artifact=prd', base), {
      method: 'POST', body: form,
    });
    check('13 匿名上传返回 403 且没写账本', forbidden.status === 403 &&
      (await drafted()).length === beforeReject, forbidden.status);

    const badFile = join(shots || '/tmp', 'prd-' + Date.now() + '.docx');
    writeFileSync(badFile, 'not markdown');
    const chooser3 = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: /上传 \.md/ }).click();
    (await chooser3).setFiles(badFile);
    // 等的是「这一条」拒绝提示，不是先前的切换角色提示：toast 是队列，取 first 会读到上一条。
    const toast = await page
      .locator('#toast .tst', { hasText: '只接受 .md' })
      .first()
      .innerText({ timeout: 8000 })
      .catch(() => '');
    check('14 非 .md 被拒且说明原因，账本没变',
      /只接受 \.md/.test(toast) && (await drafted()).length === beforeReject, toast);
    // 点版本线读旧版只是视图：不写任何事实。
    const beforeRead = (await drafted()).length;
    await page.locator('.vline').filter({ hasText: ver.v }).first().click();
    await page.getByText('阅读 ' + ver.v, { exact: true }).waitFor();
    // 读旧版只是视图：再点另一版（上传那版之外的旧版）也不写事实。
    const otherRow = page.locator('.vline').filter({ hasNotText: ver.v }).first();
    await otherRow.click();
    await page.waitForTimeout(400);
    check('15 读旧版本不写账本', (await drafted()).length === beforeRead, (await drafted()).length);
    await shot(page, '04-bad-file');

    check('16 页面无脚本错误', pageErrors.length === 0, pageErrors);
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
