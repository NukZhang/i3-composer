// IL4914 决策卡三档视口实测验收（1440×1000 / 1440×900 / 1280×800）：
//   1. 标准单卡（4 环境发布卡，还原 IL4914 证据载荷）：三档视口默认 overflow == 0 且按钮真实可点；
//   2. 长选项高卡（3 单元 + confirmText + 4 长标签换行选项）：三档视口默认 overflow == 0 且按钮真实可点；
//   3. 普通卡（无选项，批准执行 + 驳回）：三档视口默认 overflow == 0；
//   4. 双待拍板卡：首卡默认 overflow == 0，标题栏快速跳转胶囊点击后切到卡 2 且卡 2 overflow == 0、不牵动外层滚动；
//   5. 无决策卡状态、浅色主题与 390×844 窄屏回归校验。
//
// 用法（纯隔离本地静态 dist + 内存 Mock BFF，零外部依赖）：
//   CHROMIUM_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
//   PLAYWRIGHT_PATH="..." node web/e2e/acceptance_decision_layout_il4914.cjs
//
// 可选环境变量：
//   SHOTS=<dir>  保存关键视口截图。
const assert = require('node:assert/strict');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const DIST = path.resolve(__dirname, '..', 'dist');
const CHROME = process.env.CHROMIUM_PATH || undefined;
const SHOTS = process.env.SHOTS || '';

const VIEWPORTS = [
  { width: 1440, height: 1000 },
  { width: 1440, height: 900 },
  { width: 1280, height: 800 },
];

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.json': 'application/json; charset=utf-8',
  '.woff2': 'font/woff2',
};

const SID = 'WNUY56DMZOVWLTX6AYMDN4PLSS';
const DISPATCH_ID = 'super-' + SID;

const RELEASE_OPTIONS = [
  { key: 'sit', label: 'SIT', description: '系统集成测试环境，验证这一批能装起来、冒烟能过' },
  { key: 'uat', label: 'UAT', description: '用户验收环境，业务方按验收清单过一遍' },
  { key: 'staging', label: '预发', description: '生产同构的预发环境，上线前最后一道' },
  { key: 'prod', label: '生产', description: '正式环境：批次锁定 tag 与 digest，只能整批回滚' },
];

const LONG_OPTIONS = [
  { key: 'sit', label: 'SIT 集成测试', description: '系统集成测试环境，验证这一批能装起来、冒烟能过' },
  { key: 'uat', label: 'UAT 业务验收', description: '用户验收环境，业务方按验收清单过一遍' },
  { key: 'staging', label: 'Staging 预发环境', description: '生产同构的预发环境，上线前最后一道' },
  { key: 'prod', label: 'Production 正式发布', description: '正式环境：批次锁定 tag 与 digest，只能整批回滚' },
];

function makeReleaseDecision(id, overrides = {}) {
  return {
    id,
    dispatchId: DISPATCH_ID,
    level: 'L2',
    state: 'waiting',
    blocking: true,
    actionKind: 'create_release',
    actionPayload: { mode: 'full', note: '按你的要求再发一版', proj: 'p1cc8', units: ['conv-fee'] },
    question: '是否批准把项目 p1cc8 的 1 个单元（conv-fee）发布出去？方式：全量。发布到哪个环境，请在下面的选项里选一个。 说明：按你的要求再发一版',
    evidence: [{ kind: 'run', id: 'p1cc8', digest: 'sha256:81155ff37662556e2f26067ae2b7b2cd991caa175ff6c7afab1b6208099b529d' }],
    options: RELEASE_OPTIONS,
    meta: { projectId: 'p1cc8', units: ['conv-fee'], mode: 'full', note: '按你的要求再发一版' },
    ...overrides,
  };
}

function makeResolvedHistory() {
  return [
    {
      id: 'DEC-W7VSQGL6FD',
      dispatchId: DISPATCH_ID,
      level: 'L2',
      state: 'resolved',
      blocking: false,
      resolution: 'approved',
      optionKey: 'uat',
      by: 'PA',
      reason: '确认批准执行（发起项目级发布），选中：UAT',
      actionKind: 'create_release',
      question: '是否批准把项目 p1cc8 的 1 个单元（conv-fee）发布出去？',
      options: RELEASE_OPTIONS,
      executionResult: { ok: true, summary: '已批准并创建项目 p1cc8 到 UAT 的发布批次 REL-20261218-01（1 个单元）' },
    },
    {
      id: 'DEC-OLC2S4XXHT',
      dispatchId: DISPATCH_ID,
      level: 'L2',
      state: 'resolved',
      blocking: false,
      resolution: 'approved',
      optionKey: 'sit',
      by: 'PA',
      reason: '确认批准执行（发起项目级发布），选中：SIT',
      actionKind: 'create_release',
      question: '是否批准把项目 p1cc8 的 1 个单元（conv-fee）发布出去？',
      options: RELEASE_OPTIONS,
      executionResult: { ok: true, summary: '已批准并创建项目 p1cc8 到 SIT 的发布批次 REL-20261218-02（1 个单元）' },
    },
  ];
}

function decisionsForMode(mode) {
  const hist = makeResolvedHistory();
  if (mode === 'single') return [makeReleaseDecision('DEC-Z7AQC2DZ5D'), ...hist];
  if (mode === 'two') return [makeReleaseDecision('DEC-Z7AQC2DZ5D'), makeReleaseDecision('DEC-6QO6JW2RST'), ...hist];
  if (mode === 'long') {
    return [
      makeReleaseDecision('DEC-LONGOPT01', {
        question: '是否批准把项目 p1cc8 的 3 个核心交付单元（conv-fee、conv-ops、conv-billing）发布出去？方式：灰度切流。发布到哪个环境，请在下面的选项里选一个。',
        options: LONG_OPTIONS,
        meta: { confirmText: '该批次将锁定 3 个单元的正式 tag 与 digest，请确认目标环境。' },
        actionPayload: { mode: 'canary', proj: 'p1cc8', units: ['conv-fee', 'conv-ops', 'conv-billing'] },
      }),
      ...hist,
    ];
  }
  if (mode === 'plain') {
    return [
      {
        id: 'DEC-PLAIN0001',
        dispatchId: DISPATCH_ID,
        level: 'L2',
        state: 'waiting',
        blocking: true,
        actionKind: 'tag_unit',
        actionPayload: { proj: 'p1cc8', unit: 'conv-fee', tag: 'v1.0.0' },
        question: '是否批准为费用报销单元（conv-fee）打上正式交付标签 v1.0.0 并进入项目级发布编排？',
        evidence: [{ kind: 'check', id: 'AC-001', digest: 'sha256:fbca5f18abc1234567890' }],
        meta: { confirmText: '打 tag 后该版本制品将被锁定，后续发布批次将直接引用此 digest。' },
      },
      ...hist,
    ];
  }
  return [];
}

function startMockServer(state) {
  assert.ok(fs.existsSync(path.join(DIST, 'index.html')), '请先执行 npm --prefix web run build 生成 web/dist');
  const server = http.createServer((req, res) => {
    const u = new URL(req.url, 'http://127.0.0.1');
    const p = u.pathname;
    if (p.startsWith('/api/')) {
      if (p.includes('/stream')) {
        res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
        res.write(': ok\n\n');
        return;
      }
      res.setHeader('Content-Type', 'application/json; charset=utf-8');
      if (p === '/api/role') return res.end(JSON.stringify({ role: 'PA', signed: true }));
      if (p === '/api/inbox') return res.end(JSON.stringify({ role: 'PA', signed: true, unread: 0, items: [] }));
      if (p === '/api/projects') {
        return res.end(JSON.stringify({
          projects: [{ id: 'p1cc8', name: '对话工作台端到端验证（重跑）', status: 'active' }],
        }));
      }
      if (p === '/api/units') {
        return res.end(JSON.stringify({
          units: [
            { id: 'conv-fee', name: '费用报销', project: 'p1cc8', kind: 'PBC', head: '1.0.1' },
            { id: 'conv-ops', name: '运营看板', project: 'p1cc8', kind: 'PBC', head: '' },
          ],
        }));
      }
      if (p === '/api/models') {
        return res.end(JSON.stringify({ default: 'fixture-model', models: ['fixture-model'], source: 'env' }));
      }
      if (p === '/api/live') return res.end(JSON.stringify({ ok: true, jobs: [], workers: [] }));
      if (p === '/api/sessions') {
        return res.end(JSON.stringify({
          sessions: [{
            id: SID,
            title: '对话工作台端到端验证（重跑）',
            projectId: 'p1cc8',
            agentId: 'superagent',
            pendingDecisions: decisionsForMode(state.mode).filter((d) => d.blocking).length,
            updatedAt: '2026-12-23T12:00:00Z',
            lastSnippet: '拍板卡已发出，等你拍板后再继续。',
            by: 'PA',
          }],
        }));
      }
      if (p === `/api/sessions/${SID}`) {
        return res.end(JSON.stringify({
          id: SID,
          title: '对话工作台端到端验证（重跑）',
          projectId: 'p1cc8',
          agentId: 'superagent',
          draftVersion: 'sha256:ec555d61e618abcdef0123456789abcdef',
          binding: {
            purpose: 'coordinator',
            projectId: 'p1cc8',
            goalId: 'goal-' + SID,
            dispatchId: DISPATCH_ID,
            executorDigest: 'sha256:ec555d61e618abcdef',
          },
          capabilities: { sendModes: ['queue', 'steer'] },
        }));
      }
      if (p === `/api/sessions/${SID}/turns`) return res.end(JSON.stringify({ turns: [] }));
      if (p === `/api/sessions/${SID}/events`) {
        const after = u.searchParams.get('after') || '';
        return res.end(JSON.stringify({
          sessionId: SID,
          dispatchId: DISPATCH_ID,
          capabilities: { sendModes: ['queue', 'steer'] },
          activeTurnId: '',
          hasMore: false,
          nextCursor: '2',
          events: after ? [] : [
            { id: 'ev-1', seq: 1, type: 'text', at: '2026-12-23T11:55:00Z', data: { speaker: 'human', text: '再发一版到 SIT' } },
            { id: 'ev-2', seq: 2, type: 'text', at: '2026-12-23T11:55:02Z', data: { speaker: 'agent', model: 'fixture-model', text: '拍板卡已发出，等你拍板后再继续。' } },
          ],
        }));
      }
      if (p === `/api/dispatches/${DISPATCH_ID}/decisions`) {
        return res.end(JSON.stringify({
          dispatchId: DISPATCH_ID,
          canResolve: true,
          projectInactive: false,
          decisions: decisionsForMode(state.mode),
        }));
      }
      if (p.includes('/goals')) return res.end(JSON.stringify({ goals: [] }));
      if (p === '/api/state') return res.end(JSON.stringify({ pbc: 'conv-fee', items: [], commits: [], facts: [] }));
      return res.end(JSON.stringify({}));
    }

    let filePath = path.join(DIST, p === '/' ? 'index.html' : p);
    if (!fs.existsSync(filePath) || fs.statSync(filePath).isDirectory()) {
      filePath = path.join(DIST, 'index.html');
    }
    res.setHeader('Content-Type', MIME[path.extname(filePath)] || 'application/octet-stream');
    fs.createReadStream(filePath).pipe(res);
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server)));
}

async function measure(page) {
  return page.evaluate(() => {
    const vpH = window.innerHeight;
    const list = document.querySelector('.decisions-list');
    const transcript = document.querySelector('.conversation-transcript');
    const composer = document.querySelector('[data-testid="workspace-composer"]');
    const sendBtn = composer ? composer.querySelector('button[type="submit"]') : null;
    const main = document.querySelector('.workspace-main');
    const out = {
      viewportH: vpH,
      horizontalOverflow: Math.max(0, document.documentElement.scrollWidth - window.innerWidth),
      transcriptH: transcript ? Math.round(transcript.getBoundingClientRect().height) : 0,
      sendBtnInViewport: sendBtn ? sendBtn.getBoundingClientRect().bottom <= vpH + 1 : false,
      mainScrollTop: main ? Math.round(main.scrollTop) : 0,
      list: null,
      cards: {},
    };
    if (!list) return out;
    const lr = list.getBoundingClientRect();
    out.list = {
      top: Math.round(lr.top),
      bottom: Math.round(lr.bottom),
      clientH: list.clientHeight,
      scrollH: list.scrollHeight,
      scrollTop: Math.round(list.scrollTop),
    };
    const pick = (card, sel) => {
      const el = card.querySelector(sel);
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return {
        top: Math.round(r.top),
        bottom: Math.round(r.bottom),
        visible: r.top >= lr.top - 1 && r.bottom <= lr.bottom + 1,
        overflowPx: Math.max(0, Math.round(r.bottom - lr.bottom)),
      };
    };
    for (const card of list.querySelectorAll('.decision-card.blocking')) {
      const id = card.getAttribute('data-decision');
      const optBtns = [...card.querySelectorAll('.decision-option-btn')];
      const optMaxBottom = optBtns.length ? Math.max(...optBtns.map((b) => b.getBoundingClientRect().bottom)) : null;
      const optMinTop = optBtns.length ? Math.min(...optBtns.map((b) => b.getBoundingClientRect().top)) : null;
      out.cards[id] = {
        optionsAll: optBtns.length ? {
          top: Math.round(optMinTop),
          bottom: Math.round(optMaxBottom),
          visible: optMinTop >= lr.top - 1 && optMaxBottom <= lr.bottom + 1,
          overflowPx: Math.max(0, Math.round(optMaxBottom - lr.bottom)),
        } : null,
        approve: pick(card, '[data-testid="decision-approve-btn"]'),
        reject: pick(card, '[data-testid="decision-reject-btn"]'),
      };
    }
    return out;
  });
}

async function run() {
  const state = { mode: 'single' };
  const server = await startMockServer(state);
  const base = `http://127.0.0.1:${server.address().port}`;
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  const errors = [];
  if (SHOTS) fs.mkdirSync(SHOTS, { recursive: true });

  try {
    // 1. 单卡标准发布卡 / 单卡长选项高卡 / 单卡无选项普通卡：三档视口默认 overflow == 0 且真实可点
    for (const mode of ['single', 'long', 'plain']) {
      state.mode = mode;
      for (const vp of VIEWPORTS) {
        const page = await browser.newPage({ viewport: vp });
        page.on('pageerror', (e) => errors.push(`${mode}@${vp.width}x${vp.height}: ${e.message}`));
        await page.goto(`${base}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
        await page.waitForSelector('[data-testid="decision-reject-btn"]', { timeout: 15000 });
        await page.waitForTimeout(150);

        const m = await measure(page);
        const ids = Object.keys(m.cards);
        assert.equal(ids.length, 1, `${mode}@${vp.width}x${vp.height} 应有 1 张待拍板卡`);
        const c = m.cards[ids[0]];
        assert.equal(m.horizontalOverflow, 0, `${mode}@${vp.width}x${vp.height} 不应横向溢出`);
        assert.ok(m.list.clientH <= Math.ceil(vp.height * 0.34) + 1, `${mode}@${vp.width}x${vp.height} 列表不超过 34dvh`);
        assert.ok(m.transcriptH >= 180, `${mode}@${vp.width}x${vp.height} 转录区不应被压低于 180px`);
        assert.equal(c.reject.overflowPx, 0, `${mode}@${vp.width}x${vp.height} 驳回按钮溢出 ${c.reject.overflowPx}px`);
        assert.equal(c.reject.visible, true, `${mode}@${vp.width}x${vp.height} 驳回按钮不可见`);
        await page.locator('[data-testid="decision-reject-btn"]').click({ trial: true });

        if (c.optionsAll) {
          assert.equal(c.optionsAll.overflowPx, 0, `${mode}@${vp.width}x${vp.height} 选项按钮溢出 ${c.optionsAll.overflowPx}px`);
          assert.equal(c.optionsAll.visible, true, `${mode}@${vp.width}x${vp.height} 选项按钮不可见`);
          await page.locator('[data-testid="decision-option-sit"]').click({ trial: true });
          await page.locator('[data-testid="decision-option-prod"]').click({ trial: true });
        }
        if (c.approve) {
          assert.equal(c.approve.overflowPx, 0, `${mode}@${vp.width}x${vp.height} 批准按钮溢出 ${c.approve.overflowPx}px`);
          await page.locator('[data-testid="decision-approve-btn"]').click({ trial: true });
        }
        assert.equal(await page.locator('[data-testid="decisions-jump-bar"]').count(), 0, '单卡时不渲染多卡跳转栏');

        if (SHOTS && vp.width === 1280) {
          await page.screenshot({ path: path.join(SHOTS, `il4914-${mode}-1280x800.png`) });
        }
        console.log(`PASS ${mode}@${vp.width}x${vp.height} list=${m.list.top}-${m.list.bottom} reject=${c.reject.top}-${c.reject.bottom} ov=${c.reject.overflowPx}`);
        await page.close();
      }
    }

    // 2. 双待拍板卡：首卡默认 overflow == 0，点标题栏 #2 胶囊直达卡 2 且卡 2 overflow == 0、不牵动外层滚动
    state.mode = 'two';
    for (const vp of VIEWPORTS) {
      const page = await browser.newPage({ viewport: vp });
      page.on('pageerror', (e) => errors.push(`two@${vp.width}x${vp.height}: ${e.message}`));
      await page.goto(`${base}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('[data-testid="decisions-jump-bar"]', { timeout: 15000 });
      await page.waitForTimeout(150);

      const before = await measure(page);
      assert.equal(before.cards['DEC-Z7AQC2DZ5D'].reject.overflowPx, 0, `two@${vp.width}x${vp.height} 首卡驳回不应溢出`);
      assert.equal(before.cards['DEC-Z7AQC2DZ5D'].optionsAll.overflowPx, 0, `two@${vp.width}x${vp.height} 首卡选项不应溢出`);

      await page.locator('[data-testid="decision-jump-DEC-6QO6JW2RST"]').click();
      await page.waitForTimeout(350);
      const afterJump = await measure(page);
      assert.equal(afterJump.mainScrollTop, 0, `two@${vp.width}x${vp.height} 切卡不应滚动外层主区`);
      assert.equal(afterJump.cards['DEC-6QO6JW2RST'].reject.overflowPx, 0, `two@${vp.width}x${vp.height} 跳转后卡 2 驳回应可见`);
      assert.equal(afterJump.cards['DEC-6QO6JW2RST'].optionsAll.overflowPx, 0, `two@${vp.width}x${vp.height} 跳转后卡 2 选项应可见`);
      await page.locator('.decision-card[data-decision="DEC-6QO6JW2RST"] [data-testid="decision-reject-btn"]').click({ trial: true });

      if (SHOTS && vp.width === 1280) {
        await page.screenshot({ path: path.join(SHOTS, 'il4914-two-jumped-1280x800.png') });
      }
      console.log(`PASS two@${vp.width}x${vp.height} card1.ov=0 jump->card2.ov=${afterJump.cards['DEC-6QO6JW2RST'].reject.overflowPx}`);
      await page.close();
    }

    // 3. 无决策卡状态 + 浅色主题 + 窄屏 390×844
    state.mode = 'empty';
    {
      const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
      page.on('pageerror', (e) => errors.push(`empty@1280x800: ${e.message}`));
      await page.goto(`${base}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('[data-testid="workspace-composer"]', { timeout: 15000 });
      await page.waitForTimeout(150);
      const m = await measure(page);
      assert.equal(m.list, null, '无决策卡时不渲染 .decisions-list');
      assert.equal(m.sendBtnInViewport, true, '无决策卡时发送按钮在视口内');
      assert.ok(m.transcriptH >= 350, '无决策卡时转录区占据主体空间');
      console.log(`PASS empty@1280x800 transcriptH=${m.transcriptH} sendBtnInViewport=${m.sendBtnInViewport}`);
      await page.close();
    }

    state.mode = 'single';
    {
      const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
      await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
      page.on('pageerror', (e) => errors.push(`light@1280x800: ${e.message}`));
      await page.goto(`${base}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('[data-testid="decision-reject-btn"]', { timeout: 15000 });
      await page.waitForTimeout(150);
      const m = await measure(page);
      assert.equal(m.cards['DEC-Z7AQC2DZ5D'].reject.overflowPx, 0, '浅色主题 1280×800 驳回不应溢出');
      assert.equal(m.horizontalOverflow, 0, '浅色主题 1280×800 不应横向溢出');
      if (SHOTS) await page.screenshot({ path: path.join(SHOTS, 'il4914-single-light-1280x800.png') });
      console.log('PASS light@1280x800 reject.ov=0');
      await page.close();
    }

    {
      const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
      page.on('pageerror', (e) => errors.push(`mobile@390x844: ${e.message}`));
      await page.goto(`${base}/conversation?session=${SID}&view=chat`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('[data-testid="decision-reject-btn"]', { timeout: 15000 });
      await page.waitForTimeout(150);
      const m = await measure(page);
      assert.equal(m.horizontalOverflow, 0, '窄屏 390×844 不应横向溢出');
      assert.equal(m.cards['DEC-Z7AQC2DZ5D'].reject.overflowPx, 0, '窄屏 390×844 驳回不应溢出');
      console.log('PASS mobile@390x844 horizontalOverflow=0 reject.ov=0');
      await page.close();
    }

    assert.deepEqual(errors, [], '不应出现页面脚本错误');
    console.log('ALL PASS IL4914 decision layout checks');
  } finally {
    await browser.close();
    server.close();
  }
}

run().catch((err) => {
  console.error(err);
  process.exit(1);
});
