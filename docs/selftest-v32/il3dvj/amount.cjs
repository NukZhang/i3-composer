const { chromium }=require('playwright'),assert=require('node:assert/strict')
;(async()=>{
 const base = new URL(process.env.BASE)
 assert.equal(base.hostname,'127.0.0.1')
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH})
 try {
 const p=await browser.newPage()
 p.setDefaultTimeout(12000)
 await p.goto(base.href)
 await p.getByLabel('账号').fill('case2')
 await p.getByLabel('密码').fill(process.env.PASS)
 await p.getByRole('button',{name:'登录'}).click()
 const show=async()=>{
   await p.locator('tr').filter({hasText:'PR-026'}).getByRole('button',{name:'详情'}).click()
   await p.getByTestId('allocation-total').waitFor()
 }
 await show()
 const path=base.origin+'/api/projects/A/allocation'
 assert.equal(await p.getByTestId('allocation-total').innerText(),'合计 0')
 for (const data of [{value:-1},{value:1.5},{value:2147483648},{value:'1'},{value:null},{},'']) {
   const r=await p.request.post(path,{headers:{'Content-Type':'application/json'},data})
   assert.equal(r.status(),400)
   assert.equal((await r.json()).code,'INVALID_ALLOCATION_VALUE')
 }
 console.log('7 invalid inputs rejected with 400 INVALID_ALLOCATION_VALUE')
 const project=async()=> (await (await p.request.get(base.origin+'/api/projects/A')).json()).budget
 const before=await project()
 assert.equal(before,1280)
 for (const amount of [100,42]) {
   await p.getByTestId('allocation-input').fill(String(amount))
   await p.getByTestId('allocation-save').click()
   await p.getByRole('dialog').waitFor({state:'hidden'})
   await show()
 }
 assert.equal(await p.getByTestId('allocation-total').innerText(),'合计 142')
 assert.deepEqual((await p.getByTestId('allocation-values').innerText()).split('、').sort(),['100','42'])
 assert.equal(await project(),before)
 console.log('100 + 42 = 142, original budget =',before)
 if(process.env.SHOT)await p.screenshot({path:process.env.SHOT})
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exit(1)})
