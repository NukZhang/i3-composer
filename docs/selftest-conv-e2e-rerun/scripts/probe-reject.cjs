// 三档常见视口下量「待拍板卡的动作行」相对决策列表可视区的位置（Gitee #IL46B8）。
//
// 判据分两层，缺一不可：
//   1) 默认状态：待拍板卡的动作行（驳回 / 批准 / 选项）在列表初始位置就完整可见；
//   2) 滚到底：把列表滚到最底，最后一张卡的动作行与卡片下边缘必须完整露出。
// 两种卡都要量：带 N 个选项的卡（如发布环境）和不带选项、只有两键的普通卡。
//
// 本轮的差异：本轮主链的卡都已在驱动脚本里点掉，所以这里用一张**刻意留下**的待拍板
// 发布卡（四选项）来量；没有待拍板卡时脚本如实报错退出，不伪造结论。
//
// 用法：BASE=http://127.0.0.1:<port> SID=<会话> node probe-reject.cjs
//   SHOTS=<目录> 时同时存三档视口截图。
const { chromium } = require('/Users/nukzhang/.hermes/hermes-agent/node_modules/playwright');
const BASE = process.env.BASE || 'http://127.0.0.1:18150';
const CHROME = process.env.CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
const SESSIONS = (process.env.SIDS || process.env.SID || '').split(',').filter(Boolean);

async function measure(page) {
  return page.evaluate(() => {
    const list = document.querySelector('.decisions-list');
    if (!list) return { error: 'no .decisions-list' };
    const lr = list.getBoundingClientRect();
    const out = { list: { top: Math.round(lr.top), bottom: Math.round(lr.bottom), clientH: list.clientHeight, scrollH: list.scrollHeight, scrollTop: Math.round(list.scrollTop) } };
    const pick = (card, sel) => {
      const el = card.querySelector(sel);
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return {
        top: Math.round(r.top), bottom: Math.round(r.bottom),
        visible: r.top >= lr.top - 1 && r.bottom <= lr.bottom + 1,
        overflowPx: Math.max(0, Math.round(r.bottom - lr.bottom)),
      };
    };
    for (const card of list.querySelectorAll('.decision-card.blocking')) {
      const cr = card.getBoundingClientRect();
      out[card.getAttribute('data-decision')] = {
        hasOptions: !!card.querySelector('[data-testid="decision-option-sit"]'),
        card: { top: Math.round(cr.top), bottom: Math.round(cr.bottom), h: Math.round(cr.height) },
        options: pick(card, '[data-testid="decision-option-sit"]'),
        approve: pick(card, '[data-testid="decision-approve-btn"]'),
        reject: pick(card, '[data-testid="decision-reject-btn"]'),
      };
    }
    return out;
  });
}

// 把待拍板卡的动作行滚进可视区再量一次：这是「卡比列表高时，滚一下够不够得着」的判据。
// 上一轮脚本滚的是列表最底（会滚过待拍板卡，量到的是别的卡），这一轮改成按元素滚。
// 逐张卡滚：多张待拍板卡时，后面那张的动作行本来就落在列表可视区外（列表封顶 34dvh），
// 判据因此分两种情形——「只有一张待拍板卡时默认可见」与「多张时滚一下能整行露出」。
async function scrollCardIntoView(page, decisionId) {
  await page.evaluate((id) => {
    const card = document.querySelector(`.decision-card[data-decision="${id}"]`);
    const btn = card && card.querySelector('[data-testid="decision-reject-btn"]');
    if (btn) btn.scrollIntoView({ block: 'nearest' });
  }, decisionId);
  await page.waitForTimeout(200);
}

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  for (const sid of SESSIONS) {
    for (const vp of [{ width: 1440, height: 1000 }, { width: 1440, height: 900 }, { width: 1280, height: 800 }]) {
      const page = await browser.newPage({ viewport: vp });
      await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
      await page.evaluate(async () => {
        await fetch('/api/role', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ role: 'PA' }) });
      });
      await page.goto(`${BASE}/conversation?session=${sid}&view=chat`, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('[data-testid="decision-reject-btn"]', { timeout: 30000 });
      const initial = await measure(page);
      const cards = Object.keys(initial).filter((k) => k.startsWith('DEC-'));
      const after = {};
      for (const id of cards) {
        await scrollCardIntoView(page, id);
        const one = await measure(page);
        after[id] = one[id];
      }
      console.log(JSON.stringify({ session: sid.slice(0, 8), viewport: vp, initial, afterScroll: after }));
      if (process.env.SHOTS) {
        await page.screenshot({ path: `${process.env.SHOTS}/reject-${vp.width}x${vp.height}-${sid.slice(0, 6)}.png` });
      }
      await page.close();
    }
  }
  await browser.close();
})().catch((e) => {
  console.error('测量异常：', e);
  process.exit(2);
});
