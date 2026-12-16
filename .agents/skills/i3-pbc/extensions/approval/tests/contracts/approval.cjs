const { chromium } = require('playwright')
const assert = require('node:assert/strict')
const { BASE, PASS, CHROMIUM_PATH, COMPOSE_PROJECT_NAME } = process.env
assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(BASE) && COMPOSE_PROJECT_NAME.startsWith('pbc-fixtures-'))
;(async()=>{
  const browser=await chromium.launch({executablePath:CHROMIUM_PATH||undefined})
  try {
    const page=await browser.newPage({viewport:{width:1360,height:820}})
    page.setDefaultTimeout(6000)
    const click=name=>page.getByRole('button',{name,exact:true}).click()
    await page.goto(BASE)
    await page.getByLabel('账号').fill('case1')
    await page.getByLabel('密码').fill(PASS)
    await click('登录')
    await page.locator('tbody tr').filter({hasText:'PR-028'}).getByRole('button',{name:'详情'}).click()
    await click('提交审批')
    await page.getByText('立项审批 · 审批中').waitFor()
    for(let n=0;n<12;n++){
      await page.waitForTimeout(350)
      await click('刷新审批')
      if(await page.getByText('立项审批 · 已通过').isVisible()) break
    }
    await page.getByText('立项审批 · 已通过').waitFor()
    await page.locator('.approval button:enabled').waitFor()
    await page.screenshot({path:'visual-results/approval.png'})
    console.log('PR-028 OA UI PASS')
  } finally { await browser.close() }
})().catch(e=>{console.error(e);process.exitCode=1})
