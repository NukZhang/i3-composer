// 只读取平台组装的 JSON。页面脚本不可参与像素计算或改写报告。
const { chromium } = require('playwright')
const fs = require('node:fs')
const assert = require('node:assert/strict')
const input = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'))
const {base, spec, password, routes, viewports, html} = input
const output = process.argv[3]
const report = {counts:[], pass:0, total:0, failures:[], consoleErrors:0}
const origin = new URL(base).origin

async function diff(page,a,b) {
  return page.evaluate(async ([a,b])=>{
    async function load(src) {
      const im = new Image()
      im.src = 'data:image/png;base64,'+src
      await im.decode()
      const c = document.createElement('canvas')
      c.width = im.width
      c.height = im.height
      const ctx = c.getContext('2d')
      ctx.drawImage(im,0,0)
      return {c,ctx,image:ctx.getImageData(0,0,c.width,c.height)}
    }
    const {c,ctx,image} = await load(a)
    const target = (await load(b)).image
    if (image.width!==target.width || image.height!==target.height) throw Error('页面尺寸不同')
    let count = 0
    for(let i=0;i<image.data.length;i+=4) {
      const changed=[0,1,2,3].some(k=>image.data[i+k]!==target.data[i+k])
      if(changed) count++
      image.data.set(changed?[255,0,80,255]:[244,244,244,255],i)
    }
    ctx.putImageData(image,0,0)
    return {count,ratio:count/(c.width*c.height),png:c.toDataURL().split(',')[1]}
  },[a.toString('base64'),b.toString('base64')])
}


async function candidate(browser, viewport) {
  const page = await browser.newPage({viewport, locale:'zh-CN', serviceWorkers:'block'})
  page.setDefaultTimeout(8000)
  await page.context().route('**/*', r => new URL(r.request().url()).origin === origin ? r.continue() : r.abort())
  await page.context().routeWebSocket('**/*', ws => ws.close())
  return page
}

async function check(page, {role,ids,i,create}) {
  const click = name => page.getByRole('button',{name,exact:true}).click()
  const path = '/api/' + spec.slug
  const wait = (method='GET') => page.waitForResponse(r =>
    new URL(r.url()).pathname===path && r.request().method()===method).catch(()=>null)
  const first = wait()
  await page.goto(base)
  assert.equal((await first).status(),403)
  {
    await page.getByLabel('账号').fill('case'+(i+1))
    await page.getByLabel('密码').fill(password)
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
    }
    if (ids.length) {
      await page.getByRole('button',{name:'详情'}).first().click()
      await click('关闭')
    }
    const denied = spec.fixtures.find(row=>!ids.includes(row[0]))
    if (denied) assert.equal((await page.request.get(origin+path+'/'+encodeURIComponent(denied[0]),{maxRedirects:0})).status(),404)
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
      const actual = await page.request.get(origin+path+'/'+encodeURIComponent(record.id),{maxRedirects:0})
      assert.deepEqual(await actual.json(),record)
    }
    await click('退出')
    await page.getByLabel('账号').waitFor()
  }
}

async function e2e(browser) {
  assert.ok(password)
  assert.match(spec.slug, /^[a-zA-Z0-9_-]+$/)
  const cases = spec.cases.map(([,role,,ids],i)=>({role,ids,i}))
  assert.ok(cases.length)
  const writer = cases.find(c=>spec.writers.includes(c.role))
  if (writer) cases.push({...writer,create:true})
  for (const c of cases) {
    const page = await candidate(browser, {width:1360,height:820})
    page.on('pageerror',()=>report.consoleErrors++)
    page.on('console',m=>{
      // 权限断言主动触发的 403/404 是浏览器资源诊断。
      if (m.type()==='error' && !/^Failed to load resource: .*\b(403|404)\b/.test(m.text())) report.consoleErrors++
    })
    report.total++
    try {
      await check(page,c)
      report.pass++
    } catch {
      if (!browser.isConnected() || page.isClosed()) throw Error()
      report.failures.push('case'+(c.i+1)+(c.create?'-create':''))
    } finally { await page.close() }
  }
}

async function visual(browser) {
  const canvas = await browser.newPage({offline:true})
  for (const [width,height] of viewports) {
    const viewport = {width,height}
    for (const route of routes) {
      const ref = await browser.newPage({viewport,locale:'zh-CN',offline:true,javaScriptEnabled:false,serviceWorkers:'block'})
      const live = await candidate(browser,viewport)
      let blocked = false
      await ref.context().route('**/*',r=>{blocked=true;return r.abort()})
      await ref.setContent(html)
      assert.equal(ref.url(),'about:blank')
      if (route.baselineSelector) {
        await ref.locator(route.baselineSelector).first().scrollIntoViewIfNeeded()
      }
      if (spec && password) {
        const login=await live.request.post(origin+'/api/i3-session/login',{data:{username:'case1',password},maxRedirects:0})
        assert.equal(login.status(),204)
      }
      const url = new URL(route.route,base)
      assert.equal(url.origin,origin)
      const response=await live.goto(url.href,{waitUntil:'networkidle'})
      assert.ok(response.ok())
      await live.locator(route.selector || 'body').first().waitFor()
      const snap=async(p,name)=>{
        await p.evaluate(()=>document.fonts.ready.then(()=>true))
        return p.screenshot({animations:'disabled',path:output+'/'+report.counts.length+'-'+name+'.png'})
      }
      const a=await snap(ref,'baseline'), b=await snap(live,'actual')
      assert.ok(!blocked)
      const {count,png}=await diff(canvas,a,b)
      fs.writeFileSync(output+'/'+report.counts.length+'-diff.png',Buffer.from(png,'base64'))
      report.counts.push(count)
      await ref.close()
      await live.close()
    }
  }
  await canvas.close()
}

async function main() {
  for(let i=0;;i++) {
    try { await fetch(base,{redirect:'manual',signal:AbortSignal.timeout(1500)});break }
    catch { if(i>=80) throw Error(); await new Promise(r=>setTimeout(r,250)) }
  }
  const browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH || undefined})
  try {
    report.version=browser.version()
    if (html) {
      try { await visual(browser) } catch { report.visualError=true }
    }
    if (spec && input.runE2E) await e2e(browser)
    assert.ok(browser.isConnected())
    fs.writeFileSync(output+'/result.json',JSON.stringify(report))
  } finally { await browser.close() }
}
// 断言异常可能含登录参数、DOM 内容或响应体，禁止转发到日志或账本。
main().catch(()=>{process.exitCode=1})
