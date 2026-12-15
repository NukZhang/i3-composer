// 五步步骤条与逐步记录的浏览器断言（Gitee #IL2RJC）。
//
// 只看 DOM 与接口投影，不依赖截图：五步标签、Prepare 两半、每步「谁做的/模型/输入版本」
// 与单步重跑入口都要能在真实页面上读到。
// 用法：BASE=http://127.0.0.1:18097 node five_steps_check.cjs
const { chromium } = require('playwright');

const CHROME = '/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing';
const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const SHOTS = process.env.SHOTS || '';

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

async function main() {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  try {
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });

    // 1) 接口层：五步定义与 guidance 投影同源。
    const stages = await page.evaluate(async (base) => (await fetch(base + '/api/item-stages')).json(), BASE);
    const keys = (stages.stages || []).map((s) => s.key);
    check('接口返回五步定义', JSON.stringify(keys) === JSON.stringify(['prepare', 'clarify', 'plan', 'build', 'verify']), keys);

    const detail = await page.evaluate(async (base) => (await fetch(base + '/api/items/US-01?pbc=fee')).json(), BASE);
    const pipeline = detail?.guidance?.pipeline || [];
    check('guidance 管线是五步且顺序一致', JSON.stringify(pipeline.map((s) => s.key)) === JSON.stringify(keys),
      pipeline.map((s) => `${s.index}:${s.key}`));
    const records = detail?.guidance?.stageRecords || [];
    // 五步各一条记录。缺模型/输入版本时这些字段整体省略（omitempty），
    // 页面按「空 = 没记」显示「未记录（判不了）」——下面逐页签断言这一点。
    check('每步都有记录条目（谁做的/模型/输入版本）',
      records.length === 5 && records.every((r) => r.key && r.name && r.label),
      records.map((r) => `${r.key}:${r.actor || '-'}/${r.model || '-'}/${r.inputVersion || '-'}`));
    check('Prepare 拆成准入与规格两半',
      !!detail?.guidance?.prepareAdmit && !!detail?.guidance?.prepareSpec,
      { admit: detail?.guidance?.prepareAdmit, spec: detail?.guidance?.prepareSpec });

    // 2) 页面层：从需求池点进这条 Story，读步骤条与当前面板。
    // 页面状态由 S 驱动，不走 hash 路由；从入口点进去才是用户真实的路径。
    const project = page.locator('.sidebar .trow.sub').filter({ hasText: '收费与工单数字化' });
    await project.waitFor();
    const unitRow = page.locator('.sidebar [data-unit="fee"]');
    if (!(await unitRow.isVisible())) await project.click();
    await unitRow.click();
    await page.locator('.sidebar .trow.sub2').filter({ hasText: '构建' }).click();
    await page.locator('.ptab').filter({ hasText: 'Backlog' }).click();
    const row = page.locator('.backlog-tb').getByRole('row')
      .filter({ has: page.getByRole('cell', { name: 'US-01', exact: true }) });
    await row.getByRole('button', { name: '查看' }).click();
    const tab = page.getByTestId('step-tab-prepare');
    await tab.waitFor({ timeout: 15000 });
    const stage = page.getByTestId('item-guidance-pipeline');
    const labels = await stage.locator('.step-tab .st-name').allTextContents();
    check('步骤条显示五步中文名', JSON.stringify(labels) === JSON.stringify(['准备与规格', '业务澄清', '方案与任务', '实现与评审', '验收与打 tag']), labels);
    const idx = await stage.locator('.step-tab .st-idx').allTextContents();
    check('步骤条序号是 STEP 1..5', JSON.stringify(idx) === JSON.stringify(['STEP 1', 'STEP 2', 'STEP 3', 'STEP 4', 'STEP 5']), idx);

    // 3) 逐页签读每步记录
    for (const key of keys) {
      await stage.getByTestId('step-tab-' + key).click();
      const rec = stage.getByTestId('stage-record');
      await rec.waitFor({ timeout: 8000 });
      const model = await rec.getByTestId('stage-record-model').textContent();
      const input = await rec.getByTestId('stage-record-input').textContent();
      const rerun = await stage.getByTestId('stage-rerun-btn').textContent();
      check(`STEP ${keys.indexOf(key) + 1} ${key} 能读到记录与重跑入口`,
        (model || '').trim().length > 0 && (input || '').trim().length > 0 && (rerun || '').includes('重跑'),
        { model, input, rerun });
    }
    // Prepare 面板里 spec 半边在
    await stage.getByTestId('step-tab-prepare').click();
    check('Prepare 面板分开显示 spec 半边', await stage.getByTestId('prepare-spec-half').isVisible());

    if (SHOTS) {
      const fs = require('fs');
      fs.mkdirSync(SHOTS, { recursive: true });
      await page.screenshot({ path: SHOTS + '/five-steps.png', fullPage: false });
    }
  } finally {
    await browser.close();
  }
  const failed = results.filter((r) => !r.ok);
  console.log(`\n${results.length - failed.length}/${results.length} passed`);
  if (failed.length) process.exitCode = 1;
}

main().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});