// 蓝图验收（Gitee #IL2RJ5）：模块入口能打开、PPC 清单与状态、依赖边登记、
// 三元环保存失败并点名环上的单元，以及编排页的依赖顺序提示。
//
// 与其他专项脚本同一写法：BASE 指向独立验收实例，RUN_TAG 区分本轮数据。
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_PATH || 'playwright');

const base = process.env.BASE;
const run = (process.env.RUN_TAG || Date.now().toString(36)).slice(-12);
const shots = process.env.SHOTS;

async function main() {
  assert.ok(base, '请将 BASE 设为独立验收实例');
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1440, height: 980 } });
    page.setDefaultTimeout(10000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    const stage = page.locator('main.stage');
    const shot = async (name) => {
      if (shots) await page.screenshot({ path: join(shots, name + '.png'), animations: 'disabled' });
    };

    // 1. 先建立签名会话：蓝图写类动作挂既有角色权限，未签名一律 403。
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebar').getByRole('button', { name: 'PA', exact: true }).click();
    await page.locator('.rolebar .rolebtn.on').getByText('PA', { exact: true }).waitFor();

    // 2. 建项目与三个单元（接口写入，页面只负责展示与登记依赖）。
    const created = await page.request.post('/api/projects', { data: { name: '蓝图验收-' + run } });
    assert.equal(created.status(), 201);
    const { id: proj } = await created.json();
    const units = ['bpa' + run.slice(0, 6), 'bpb' + run.slice(0, 6), 'bpc' + run.slice(0, 6)];
    const names = ['门户', '收费缴费', '账单'];
    for (let i = 0; i < units.length; i += 1) {
      const r = await page.request.post('/api/units', {
        data: { id: units[i], name: names[i], kind: 'pbc', proj },
      });
      assert.equal(r.status(), 201, '登记单元失败：' + (await r.text()));
    }

    // 3. 从侧栏选中这个项目，再从顶栏点「蓝图」——两处入口都要能进同一页。
    //    蓝图是项目级的：不先选项目，页面只会对着别的项目（或空项目）说话。
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator(`.sidebar [data-proj="${proj}"]`).click();
    await page.locator('.mods').getByRole('button', { name: '蓝图', exact: true }).click();
    await stage.getByRole('heading', { name: '蓝图', exact: true }).waitFor();
    // 侧栏同一个视图：点它回到蓝图，不新增菜单项。
    await page.locator('.sidebar .trow').getByText('蓝图', { exact: true }).click();
    await stage.locator('[data-testid="blueprint-units"]').waitFor();
    for (const name of names) {
      await stage.getByRole('button', { name, exact: true }).waitFor();
    }
    await stage.getByText('规划中', { exact: true }).first().waitFor();
    // 没有 AD、没有登记 → 契约写「判不了」，不是空成功。
    assert.ok(
      (await stage.locator('[data-contract]').allTextContents()).some((t) => t.includes('判不了')),
      '没有 AD 也没有人工登记时应显示「判不了」',
    );
    await shot('01-units');
    console.log('PASS 蓝图从顶栏打开：列出本项目单元、状态与「判不了」的契约');

    // 4. 登记一条依赖并保存落账。
    await stage.getByRole('button', { name: '登记依赖', exact: true }).click();
    const form = stage.locator('[data-testid="blueprint-edge-form"]');
    await form.waitFor();
    await form.locator('#bp-edge-from').selectOption(units[0]);
    await form.locator('#bp-edge-to').selectOption(units[1]);
    await form.locator('#bp-edge-via').fill('GET /api/fees');
    await form.locator('[data-testid="blueprint-edge-add"]').click();
    const [saved] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/blueprint/edges') && r.request().method() === 'PUT'),
      form.locator('[data-testid="blueprint-edge-save"]').click(),
    ]);
    assert.equal(saved.status(), 200, await saved.text());
    await stage.locator('[data-testid="blueprint-edges"]').getByText(units[1], { exact: false }).first().waitFor();
    // 账本上确实多了一条依赖事实，actor 是 PA。
    const facts = await page.request.get('/api/facts?pbc=units');
    const edgeFact = (await facts.json()).facts.find((f) => f.type === 'blueprint.edge');
    assert.ok(edgeFact, '依赖边应落账');
    assert.equal(edgeFact.actor, 'PA');
    console.log('FACT', JSON.stringify({ type: edgeFact.type, seq: edgeFact.seq, actor: edgeFact.actor }));
    await shot('02-edge-saved');
    console.log('PASS 登记一条依赖并落账 blueprint.edge（actor=PA）');

    // 5. 三元环：保存失败，报错点名环上的单元，且账本不增加事实。
    const before = (await (await page.request.get('/api/facts?pbc=units')).json()).facts.length;
    await form.locator('#bp-edge-from').selectOption(units[1]);
    await form.locator('#bp-edge-to').selectOption(units[2]);
    await form.locator('#bp-edge-via').fill('b.bill');
    await form.locator('[data-testid="blueprint-edge-add"]').click();
    await form.locator('#bp-edge-from').selectOption(units[2]);
    await form.locator('#bp-edge-to').selectOption(units[0]);
    await form.locator('#bp-edge-via').fill('c.web');
    await form.locator('[data-testid="blueprint-edge-add"]').click();
    const [rejected] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/blueprint/edges') && r.request().method() === 'PUT'),
      form.locator('[data-testid="blueprint-edge-save"]').click(),
    ]);
    assert.equal(rejected.status(), 400);
    const body = await rejected.json();
    assert.deepEqual(body.cyclePath[0], body.cyclePath[body.cyclePath.length - 1], 'cyclePath 应首尾相同');
    const cycleText = await stage.locator('[data-testid="blueprint-cycle-error"]').textContent();
    for (const id of units) {
      assert.ok(cycleText.includes(id), '环报错应点名单元 ' + id + '：' + cycleText);
    }
    assert.match(cycleText, /→/);
    const after = (await (await page.request.get('/api/facts?pbc=units')).json()).facts.length;
    assert.equal(after, before, '成环的保存不该留下事实');
    await shot('03-cycle-rejected');
    console.log('PASS 三元环保存失败、报错点名环上单元、账本不增事实');

    // 6. 编排页按蓝图给提示。先取消勾选被依赖方，模拟「只发调用方」：
//    蓝图上 bpa 调 bpb，bpb 不在这一批、也没上线 → 明确阻止，而不是只发一句警告。
    await page.goto('/?view=release&project=' + encodeURIComponent(proj), { waitUntil: 'domcontentloaded' });
    const hint = stage.locator('[data-testid="orch-blueprint"]');
    await hint.waitFor();
    // 默认全选：依赖在同一批里，按顺序发即可。
    assert.match(await hint.textContent(), /蓝图顺序|发布顺序判不了/);
    const releaseBtn = stage.getByRole('button', { name: /发布本批次/ });
    assert.equal(await releaseBtn.isDisabled(), true, '单元还没打 tag，发布按钮本就该禁用');

    const depCard = stage.locator('.orch-card').filter({ hasText: names[1] });
    await depCard.click();
    await depCard.getByText('未勾选', { exact: true }).waitFor();
    await hint.getByText('蓝图不允许这样发', { exact: true }).waitFor();
    const blockedText = await hint.textContent();
    assert.ok(blockedText.includes(names[1]), '阻断提示应点名没上线的依赖单元：' + blockedText);
    assert.match(blockedText, /还没上线/);
    // 接口同样拒绝：页面与接口用同一句理由，不是两套解释。
    const blocked = await page.request.post('/api/projects/' + encodeURIComponent(proj) + '/orch/release', {
      data: { env: 'SIT', mode: 'full', units: [units[0]] },
    });
    assert.equal(blocked.status(), 400);
    const blockedBody = await blocked.json();
    assert.match(blockedBody.error, /还没上线/);
    assert.ok(Array.isArray(blockedBody.blockers) && blockedBody.blockers.length > 0);
    await shot('04-orch-hint');
    console.log('PASS 编排页展示蓝图提示；依赖不在本批且未上线时页面与接口一起阻止');

    assert.deepEqual(errors, []);
    console.log('SUMMARY 4/4 passed');
  } finally {
    await browser.close();
  }
}

main().catch((error) => {
  console.error('FATAL', error);
  process.exitCode = 1;
});