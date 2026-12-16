// 基准从归档 HTML 独立渲染。仅装载清单内静态资源，不执行原型脚本。
const { chromium } = require('playwright')
const fs = require('node:fs')
const path = require('node:path')
const crypto = require('node:crypto')
const assert = require('node:assert/strict')
const dir = path.resolve(__dirname,'../../docs/prototype')
const report = path.resolve(process.env.EVIDENCE || 'visual-results')
const sha = bytes => crypto.createHash('sha256').update(bytes).digest('hex')
const manifestPath = path.join(dir,'manifest.json')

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

async function verify(browser) {
  const manifest = require(manifestPath)
  const mapping = require(path.join(dir,'mapping.json'))
  const resources = new Map()
  for(const [name,digest] of Object.entries(manifest.files)) {
    const file = path.resolve(dir,'original',name)
    assert.ok(fs.realpathSync(file).startsWith(path.join(dir,'original')+path.sep))
    const bytes = fs.readFileSync(file)
    assert.equal(sha(bytes),digest,'原型内容已变化 '+name)
    resources.set('/'+name,file)
  }
  const base = new URL(process.env.BASE || 'http://127.0.0.1:18080')
  assert.ok(['127.0.0.1','localhost'].includes(base.hostname),'仅在本机联调')
  const summary = []
  for(const [width,height] of manifest.viewports) {
    const options = {viewport:{width,height},deviceScaleFactor:1,locale:'zh-CN',serviceWorkers:'block'}
    const ref = await browser.newPage({...options,javaScriptEnabled:false})
    const live = await browser.newPage(options)
    const blocked = []
    await ref.route('**/*',route=>{
      const u=new URL(route.request().url())
      const f=resources.get(decodeURIComponent(u.pathname))
      if(u.origin==='https://prototype.invalid' && f) return route.fulfill({path:f})
      blocked.push(u.pathname)
      return route.abort()
    })
    await ref.goto('https://prototype.invalid/'+manifest.entry)
    const login = await live.request.post(new URL('/api/i3-session/login',base).href,
      {data:{username:'case1',password:process.env.PASS}})
    assert.equal(login.status(),204)
    const response = live.waitForResponse(r=>new URL(r.url()).pathname===mapping.endpoint)
    await live.goto(base.href)
    assert.equal((await response).status(),200)
    await live.locator('table').waitFor()
    for(const selector of Object.values(mapping.selectors)) {
      await ref.locator(selector).first().waitFor({state:'attached',timeout:3000})
      await live.locator(selector).first().waitFor({state:'attached',timeout:3000})
    }
    const snap=async(p,name)=>{
      await p.mouse.move(1,1)
      await p.evaluate(()=>document.fonts.ready.then(()=>true))
      return p.screenshot({fullPage:true,animations:'disabled',path:path.join(report,width+'-'+name+'.png')})
    }
    const a=await snap(ref,'baseline'), b=await snap(live,'actual')
    assert.deepEqual(blocked,[],'原型存在未归档的资源')
    const {count,ratio,png}=await diff(live,a,b)
    fs.writeFileSync(path.join(report,width+'-diff.png'),Buffer.from(png,'base64'))
    summary.push({width,height,count,ratio,passed:ratio<=manifest.maxDiffRatio})
    await ref.close()
    await live.close()
  }
  assert.ok(summary.length)
  const result={browser:browser.version(),manifest:sha(fs.readFileSync(manifestPath)),summary}
  fs.writeFileSync(path.join(report,'result.json'),JSON.stringify(result,null,2))
  console.log(result)
  assert.ok(summary.every(x=>x.passed),'超出视觉差异阈值')
}
;(async()=>{
  fs.mkdirSync(report,{recursive:true})
  fs.rmSync(path.join(report,'result.json'),{force:true})
  if(!fs.existsSync(manifestPath)) throw Error('Unknown 判不了，缺少原型基准')
  const browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH || undefined})
  try {await verify(browser)} finally {await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1})
