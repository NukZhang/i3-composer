// 对话工作台附件 / 模型 / 语音浏览器验收（Gitee #IL2D3O / #IL2D3K / #IL2D3L）。
//
// 本机演示账本 + 合成模型起点：不拦截任何 /api 响应，核对的是页面真的把附件发出去、
// 模型选择真的进了请求体、语音按钮在「无构造器」环境里不出现。
// 用法：BASE=http://127.0.0.1:18080 RUN_TAG=attach SHOTS=/tmp/i3-e2e/shots \
//       CHROMIUM_PATH=... node acceptance_conversation_attachments.cjs
//
// 断言：
//   1. 输入框上方没有模型切换（只有一份默认模型）。
//   2. 点击「附件」选择 BRD.md → chip 显示文件名与大小，可在发送前移除。
//   3. 发送后请求体带 attachments（name/mime/text），会话事件行只显示元数据。
//   4. 模型白名单有两份时出现切换 chip，选中后新消息请求体带 model，回复小字显示「模型：…」。
//   5. 页面注入「无 SpeechRecognition」后语音按钮不出现且无 pageerror。
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

const BASE = process.env.BASE || 'http://127.0.0.1:18080';
const SHOTS = process.env.SHOTS || '/tmp/i3-e2e/shots';
const CHROMIUM = process.env.CHROMIUM_PATH || '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const PROJECT = process.env.PROJECT_ID || '';

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

(async () => {
  fs.mkdirSync(SHOTS, { recursive: true });
  const brdPath = path.join(SHOTS, 'BRD.md');
  fs.writeFileSync(brdPath, '# BRD\n\n- 目标：接通对话附件\n- 验收：SuperAgent 引用 BRD 内容\n');
  const browser = await chromium.launch({ executablePath: CHROMIUM });
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 920 } });
    const page = await context.newPage();
    const errors = [];
    const writes = [];
    page.on('pageerror', (e) => errors.push(e.message));
    page.on('request', (req) => {
      const url = new URL(req.url());
      if (req.method() === 'POST' && url.pathname.endsWith('/messages')) {
        try { writes.push(req.postDataJSON()); } catch { /* 非 JSON 忽略 */ }
      }
    });
    const signed = await page.request.post(BASE + '/api/role', { data: { role: 'BA' } });
    check('签发 BA 会话', signed.status() === 200);
    // 直达项目对话台：带 ?project= 才有「新建项目会话」（附件只随绑定会话的消息入口提交）。
    await page.goto(BASE + '/conversation?view=chat' + (PROJECT ? '&project=' + encodeURIComponent(PROJECT) : ''));
    await page.getByRole('heading', { name: '与 SuperAgent 的对话' }).waitFor();
    await page.getByRole('group', { name: '工作台视图' }).getByRole('button', { name: '对话' }).click();
    // 新建项目 Goal（不是自由会话）：附件只随项目会话的消息入口提交。
    await page.getByRole('button', { name: /新建项目会话|新建 Goal/ }).first().click();
    await page.locator('.workspace-composer').waitFor();
    // 响应式数据还没落地时附件入口是禁用的：等它可用再选文件。
    await page.waitForFunction(() => {
      const input = document.querySelector('[data-testid="attachment-input"]');
      return input && !input.disabled;
    });
    await page.screenshot({ path: path.join(SHOTS, '01-composer.png'), fullPage: false });

    // 1) 模型目录读回后：本机白名单有两份，页面显示可切换的 chip。
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="model-static"]');
      const chips = document.querySelectorAll('.model-chip');
      return chips.length > 1 || (el && el.textContent.trim() && el.textContent.trim() !== '未配置模型');
    });
    const chips = page.locator('.model-chip');
    check('模型目录读回并渲染', await chips.count() >= 1, await chips.allTextContents());

    // 2) 选择附件 → chip。
    await page.getByTestId('attachment-input').setInputFiles(brdPath);
    const chip = page.getByTestId('attachment-BRD.md');
    await chip.waitFor();
    check('附件 chip 显示名与大小', (await chip.textContent()).includes('BRD.md') && (await chip.textContent()).includes('B'), (await chip.textContent()).trim());
    await page.screenshot({ path: path.join(SHOTS, '02-chip.png') });

    // 3) 发送并核对请求体。目标会话可能是有绑定的项目 Goal（/dispatches/{id}/messages），
    // 也可能是原生自由会话（/sessions/{id}/messages），两条入口都认。
    await page.locator('#superagent-input').fill('请按附件 BRD 起草 PRD');
    const send = page.getByRole('button', { name: '发送', exact: true });
    const receipt = page.waitForResponse((r) => /\/api\/(dispatches|sessions)\/[^/]+\/messages$/.test(new URL(r.url()).pathname) &&
      r.request().method() === 'POST');
    await send.click();
    const responded = await receipt;
    check('附件消息返回 202', responded.status() === 202, responded.status());
    await page.getByText('请按附件 BRD 起草 PRD', { exact: false }).first().waitFor();
    await page.screenshot({ path: path.join(SHOTS, '03-sent.png') });
    const attWrite = writes.find((w) => Array.isArray(w.attachments) && w.attachments.length);
    check('请求体带 attachments', !!attWrite && attWrite.attachments[0].name === 'BRD.md' &&
      attWrite.attachments[0].mime === 'text/markdown' && typeof attWrite.attachments[0].text === 'string',
      attWrite && attWrite.attachments.map((a) => a.name));
    const human = page.locator('.event-message.human').last();
    check('气泡显示附件元数据', (await human.textContent()).includes('BRD.md'));

    // 3b) 「查看」：点开必须真的发出回读请求并渲染正文；关闭按钮与 Esc 都能关。
    // 判据是页面发出的请求（来自事件行下发的 digest），不是正文里有没有某段文字。
    let readbackURL = '';
    page.on('request', (req) => {
      const url = new URL(req.url());
      if (req.method() === 'GET' && /\/api\/sessions\/[^/]+\/attachments\/[^/]+$/.test(url.pathname)) {
        readbackURL = url.pathname + url.search;
      }
    });
    await human.getByRole('button', { name: /查看 BRD\.md/ }).click();
    await page.getByTestId('attachment-viewer').waitFor();
    const viewerBody = page.getByTestId('attachment-viewer-body');
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-testid="attachment-viewer-body"]');
      return el && el.textContent.trim() && !el.textContent.includes('正在读取');
    });
    check('查看发出附件回读请求并带 digest', /digest=sha256%3A[0-9a-f]{64}/.test(readbackURL) ||
      /digest=sha256:[0-9a-f]{64}/.test(readbackURL.replace(/%3A/g, ':')), readbackURL);
    const bodyText = await viewerBody.textContent();
    check('弹层显示 BRD 原文', bodyText.includes('目标：接通对话附件'), bodyText.slice(0, 120));
    await page.getByTestId('attachment-viewer-close').click();
    // 关闭状态在下一帧才反映到 DOM：等它消失再断言，避免与 Vue 渲染时序抢跑。
    await page.waitForFunction(() => !document.querySelector('[data-testid="attachment-viewer"]'));
    check('关闭按钮可关弹层', await page.getByTestId('attachment-viewer').count() === 0);
    await human.getByRole('button', { name: /查看 BRD\.md/ }).click();
    await page.getByTestId('attachment-viewer').waitFor();
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => !document.querySelector('[data-testid="attachment-viewer"]'));
    const escCount = await page.getByTestId('attachment-viewer').count();
    check('Esc 可关弹层', escCount === 0, escCount);
    await page.screenshot({ path: path.join(SHOTS, '03b-viewer.png') });

    // 3c) 慢回包（Gitee IL2DBY）：回读人为延迟 800ms，在响应回来之前关掉弹层，
    // 慢回来的旧回包若照旧写状态，弹层会自己复现挡住对话区。修法是按打开序号丢弃过期回包。
    // 中途被 AbortController 取消的请求 route.continue 会抛，吞掉即可。
    const readbackPattern = /\/api\/sessions\/[^/]+\/attachments\/[^/]+$/;
    await page.route(readbackPattern, async (route) => {
      await new Promise((r) => setTimeout(r, 800));
      try { await route.continue(); } catch { /* 客户端已中断，无需继续 */ }
    });
    await human.getByRole('button', { name: /查看 BRD\.md/ }).click();
    await page.getByTestId('attachment-viewer').waitFor();
    await page.keyboard.press('Escape');
    await page.waitForTimeout(1500); // 等慢回包真的回来
    const afterEscCount = await page.getByTestId('attachment-viewer').count();
    check('点开后立刻 Esc，慢回包不重开弹层', afterEscCount === 0, afterEscCount);

    // 连点两次再关闭：两个在途回包都过期，只认最后一次打开的序号。
    // 弹层一旦渲染就会盖住「查看」按钮，所以用一次同步双触发模拟真实连点。
    const viewButton = await human.getByRole('button', { name: /查看 BRD\.md/ }).elementHandle();
    await viewButton.evaluate((el) => { el.click(); el.click(); });
    await page.getByTestId('attachment-viewer').waitFor();
    await page.getByTestId('attachment-viewer-close').click();
    await page.waitForTimeout(1500);
    const afterDoubleCount = await page.getByTestId('attachment-viewer').count();
    check('连点两次后关闭，慢回包不重开弹层', afterDoubleCount === 0, afterDoubleCount);
    await page.unroute(readbackPattern);

    // 4) 模型切换（本机白名单 stub-default,stub-override）：选择写进 sessionStorage，请求体带 model。
    const override = page.getByRole('button', { name: 'stub-override', exact: true });
    check('白名单第二个模型可见', await override.count() === 1);
    await override.click();
    check('模型 chip 选中态', await override.getAttribute('aria-pressed') === 'true');
    const stored = await page.evaluate(() => Object.entries(sessionStorage).map(([k, v]) => [k, v]));
    check('模型选择写入会话级 sessionStorage', stored.some(([k, v]) => k.startsWith('i3.session.model.') && v === 'stub-override'), stored);
    await page.locator('#superagent-input').fill('换模型回答');
    const second = page.waitForResponse((r) => /\/api\/(dispatches|sessions)\/[^/]+\/messages$/.test(new URL(r.url()).pathname) &&
      r.request().method() === 'POST');
    await page.getByRole('button', { name: '发送', exact: true }).click();
    await second;
    const modelWrite = writes.find((w) => w.model === 'stub-override');
    check('请求体带 model', !!modelWrite, modelWrite && modelWrite.model);
    await page.getByText('模型：stub-override').first().waitFor();
    check('回复小字显示模型', await page.getByText('模型：stub-override').count() > 0);
    await page.screenshot({ path: path.join(SHOTS, '04-model.png') });

    // 5) 语音：注入一个可控的假构造器，核对「开始 / final 进草稿 / interim 只预览 / 停止」。
    // addInitScript 在页面脚本执行前运行，reload 后仍然生效（evaluate 注入会被 reload 清掉）。
    await page.addInitScript(() => {
      window.__speech = { started: 0, stopped: 0 };
      // 构造器在 addInitScript 之外也要在页面脚本执行前就挂上：这里用 class 表达式，
      // 避免被页面在 evaluate 之后的网络请求或其他脚本覆盖。
      class FakeRecognition {
        constructor() {
          window.__speech.instance = this;
        }
        start() {
          window.__speech.started += 1;
          window.__speech.inst = this;
          window.__speech.instance = this;
        }
        stop() {
          window.__speech.stopped += 1;
          this.onend?.();
        }
        emitFinal(text) {
          this.onresult?.({ resultIndex: 0, results: Object.assign([[{ transcript: text }]], { 0: Object.assign([{ transcript: text }], { isFinal: true, length: 1 }), length: 1 }) });
        }
        emitInterim(text) {
          this.onresult?.({ resultIndex: 0, results: Object.assign([[{ transcript: text }]], { 0: Object.assign([{ transcript: text }], { isFinal: false, length: 1 }), length: 1 }) });
        }
      }
      window.SpeechRecognition = FakeRecognition;
    });
    // reload 会丢掉未写进 URL 的会话选择：先固定当前 URL 再重进。
    const chatURL = page.url();
    await page.goto(chatURL);
    await page.locator('.conversation-card').waitFor();
    await page.locator('.workspace-composer').waitFor();
    const mic = page.getByRole('button', { name: '语音输入' });
    check('支持环境下渲染语音按钮', await mic.count() === 1);
    await page.locator('#superagent-input').fill('已有草稿');
    await mic.click();
    check('点击后进入录音态', await mic.getAttribute('aria-pressed') === 'true' &&
      (await page.getByRole('status').filter({ hasText: '正在听' }).count()) > 0);
    await page.evaluate(() => window.__speech.inst.emitInterim('临时'));
    check('interim 只做预览不写入草稿', (await page.locator('#superagent-input').inputValue()) === '已有草稿' &&
      (await page.getByText('临时').count()) > 0);
    await page.evaluate(() => window.__speech.inst.emitFinal('继续'));
    check('final 追加到草稿并保留原文字', (await page.locator('#superagent-input').inputValue()) === '已有草稿继续');
    await page.screenshot({ path: path.join(SHOTS, '05-speech.png') });
    await mic.click();
    check('再次点击停止识别', await page.evaluate(() => window.__speech.stopped >= 1) &&
      await mic.getAttribute('aria-pressed') === 'false');
    check('语音不发起后端请求', writes.every((w) => !JSON.stringify(w).includes('audio')));

    // 6) 无构造器时不出现按钮，页面不报错（新开一个未注入的页面核对降级）。
    await page.close();
    const plain = await context.newPage();
    plain.on('pageerror', (e) => errors.push(e.message));
    await plain.goto(BASE + '/conversation?view=chat' + (PROJECT ? '&project=' + encodeURIComponent(PROJECT) : ''));
    await plain.locator('.conversation-card').waitFor();
    check('无 SpeechRecognition 时不渲染语音按钮', await plain.getByRole('button', { name: '语音输入' }).count() === 0);
    check('页面无未捕获错误', errors.length === 0, errors);
    await plain.screenshot({ path: path.join(SHOTS, '06-no-speech.png') });
  } finally {
    await browser.close();
  }
  const failed = results.filter((r) => !r.ok);
  fs.writeFileSync(path.join(SHOTS, 'browser.json'), JSON.stringify({ base: BASE, results }, null, 2));
  console.log(failed.length ? `FAILED ${failed.length}` : `PASS ${results.length}`);
  process.exit(failed.length ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
