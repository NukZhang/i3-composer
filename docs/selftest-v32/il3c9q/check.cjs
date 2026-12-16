const { chromium } = require('playwright'), assert=require('node:assert/strict')
;(async()=>{
 const b=await chromium.launch({executablePath:process.env.CHROMIUM_PATH})
 try {
 const p=await b.newPage({viewport:{width:1360,height:940}});p.setDefaultTimeout(5000)
 await p.goto(process.env.BASE)
 await p.getByLabel('账号').fill('case2');await p.getByLabel('密码').fill(process.env.PASS)
 await p.getByRole('button',{name:'登录'}).click()
 const show=async()=>{await p.locator("tr").filter({hasText:"PR-026"}).getByRole("button",{name:"详情"}).click();await p.getByRole('dialog').waitFor()}
 for(const [key,title,value,action] of [['name','项目名称编辑','华东一期','保存'],['member','项目成员','陈东','新增'],['allocation','预算明细','100','新增'],['allocation','预算明细','42','新增'],['expected_end_date','预计完成日期','2027-06-01','保存']]){
 await show()
 const field=p.getByLabel(title)
 await p.locator('dialog form button:disabled').first().waitFor({state:'hidden'})
 await field.fill(value)
 const done=p.waitForResponse(r=>r.url().endsWith('/A/'+key)&&r.request().method()==='POST')
 await field.locator('..').locator('..').getByRole('button',{name:action}).click()
 const response=await done;assert.equal(response.status(),200);console.log(key,await response.text())
 await p.getByRole('dialog').waitFor({state:'hidden'})
 }
 await show()
 for(const text of ['华东一期','陈东','合计 142'])await p.locator('dialog').getByText(text,{exact:true}).first().waitFor()
 await p.waitForFunction(()=>document.querySelector('input[type=date]')?.value==='2027-06-01')
 assert.equal(await p.getByLabel('项目名称编辑').inputValue(),'华东一期')
 await p.screenshot({path:process.env.SHOT})
 const api=p.request
 assert.equal((await api.post(process.env.BASE+'/api/projects/B/member',{data:{value:'跨区'}})).status(),404)
 await api.post(process.env.BASE+'/api/i3-session/login',{data:{username:'case3',password:process.env.PASS}})
 assert.equal((await api.post(process.env.BASE+'/api/projects/B/member',{data:{value:'只读'}})).status(),403)
 console.log('跨区 404 只读 403')
 }finally{await b.close()}
})().catch(e=>{console.error(e);process.exit(1)})
