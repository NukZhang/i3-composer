// 只在新初始化的隔离 Compose 项目运行。可写工程会新增一条记录。
const { chromium } = require('playwright')
const assert = require('node:assert/strict')
const spec = {...require('../../pbc.json'), ...require('../../database/fixtures/dataset.json')}

async function verify(browser) {
  const page = await browser.newPage({viewport:{width:1360,height:820}})
  page.setDefaultTimeout(8000)
  const click = name => page.getByRole('button',{name,exact:true}).click()
  const path = '/api/' + spec.slug
  const wait = (method='GET') => page.waitForResponse(r =>
    new URL(r.url()).pathname===path && r.request().method()===method)
  const first = wait()
  await page.goto(process.env.BASE || 'http://127.0.0.1:18080')
  assert.equal((await first).status(),403)
  const cases = spec.cases.map(([ac,role,scope,ids],i)=>({ac,role,scope,ids,i}))
  const writer = cases.find(c=>spec.writers.includes(c.role))
  for (const {ac,role,scope,ids,i,create} of [...cases,...(writer?[{...writer,create:true}]:[])]) {
    await page.getByLabel('账号').fill('case'+(i+1))
    await page.getByLabel('密码').fill(process.env.PASS)
    let response = wait()
    await click('登录')
    for (let offset=0;offset<Math.max(1,ids.length);offset+=6) {
      if (offset) {
        response = wait()
        await click('下一页')
      }
      const res = await response
      assert.equal(res.status(),200)
      const data = await res.json()
      assert.equal(data.total,ids.length)
      assert.deepEqual(data.rows.map(row=>row.item.id),ids.slice(offset,offset+6))
      await page.locator('table').waitFor()
      if (spec.summary) {
        const index = 2+spec.fields.findIndex(f=>f[0]===spec.summary)
        const sum = spec.fixtures.filter(row=>ids.includes(row[0])).reduce((n,row)=>n+row[index],0)
        assert.equal(data.sum,sum)
      }
      const shown = page.locator('tbody tr')
      assert.equal(await shown.count(),data.rows.length)
      for (const [j,id] of ids.slice(offset,offset+6).entries()) {
        const [,key,...values] = spec.fixtures.find(row=>row[0]===id)
        assert.deepEqual((await shown.nth(j).locator('td').allTextContents()).map(t=>t.trim()),[
          ...values.map((v,k)=>String(v)+(String(spec.ranges?.[spec.fields[k][0]])==='0,100'?'%':'')),
          spec.scopes?.[key]||key,'详情'])
      }
      if (!i && !offset && !create && process.env.SHOT) await page.screenshot({path:process.env.SHOT})
    }
    if (ids.length) {
      await page.getByRole('button',{name:'详情'}).first().click()
      await click('关闭')
    }
    const denied = spec.fixtures.find(row=>!ids.includes(row[0]))
    if (denied) assert.equal((await page.request.get(new URL(path,page.url()).href+'/'+denied[0])).status(),404)
    const canWrite = spec.writers.includes(role)
    assert.equal(await page.getByRole('button',{name:'新增',exact:true}).count(),Number(canWrite))
    await page.getByLabel('关键词').fill('no-matching-record-9639')
    await click('查询')
    await page.getByText('没有匹配的记录').waitFor()
    if (create) {
      await click('新增')
      for (const [index,field] of spec.fields.entries()) {
        const value = spec.unique === field[0] ? 'E2E-' + Date.now() : String(spec.fixtures[0][index+2])
        await page.getByLabel(field[1],{exact:true}).fill(value)
      }
      const saved = wait('POST')
      await click('保存')
      const result = await saved
      assert.equal(result.status(),201)
      const record = await result.json()
      await page.getByText('记录详情').waitFor()
      await click('关闭')
      const actual = await page.request.get(new URL(path,page.url()).href+'/'+record.id)
      assert.deepEqual(await actual.json(),record)
      console.log('新增成功',record.id)
    }
    await click('退出')
    await page.getByLabel('账号').waitFor()
    console.log(ac,role,scope,'通过')
  }
}

;(async()=>{
  const browser = await chromium.launch({executablePath:process.env.CHROMIUM_PATH || undefined})
  try {await verify(browser)} finally {await browser.close()}
})().catch(err=>{console.error(err);process.exitCode=1})
