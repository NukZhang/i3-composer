// 仅在没有宿主机映射端口的本机 Compose 烟测网络中使用。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const { chromium } = require('playwright');

async function run() {
  const id = fs.readFileSync('/evidence/session-id','utf8').trim();
  assert.match(id,/^[A-Z2-7]{26,64}$/);
  const key = fs.readFileSync('/fixture/ingress-key','utf8').trim();
  const role = await fetch('http://app:8080/api/role',{
    method:'POST', headers:{'content-type':'application/json'}, body:'{"role":"PA"}',
  });
  assert.equal(role.status,200);
  const cookie=role.headers.get('set-cookie').split(';')[0];
  await role.arrayBuffer();
  const proxy=http.createServer((req,res)=>{
    if (req.method!=='GET') { res.writeHead(403).end(); return; }
    const upstream=http.request({hostname:'app',port:8080,path:req.url,method:req.method,headers:{
      accept:req.headers.accept || '*/*', cookie, 'x-i3-session-key':key,
      'x-i3-session-principal':'fixture-subject','x-i3-session-role':'PA',
    }}, result=>{
      res.writeHead(result.statusCode,result.headers);
      result.pipe(res);
    });
    upstream.on('error',()=>{if(!res.headersSent)res.writeHead(502);res.end();});
    res.on('close',()=>{if(!res.writableEnded)upstream.destroy();});
    upstream.end();
  });
  await new Promise((resolve,reject)=>{
    proxy.once('error',reject);
    proxy.listen(0,'127.0.0.1',resolve);
  });
  const base='http://127.0.0.1:'+proxy.address().port;
  try {
    const browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH});
    try {
      const context=await browser.newContext({viewport:{width:1440,height:960}});
      const conversation=await context.newPage();
      const notices=await context.newPage();
      const query=new URLSearchParams({project:'fixture-project',session:id});
      await conversation.goto(base+'/conversation?'+query);
      await notices.goto(base);
      await notices.locator('.trow').filter({hasText:'通知中心'}).click();
      const selector='[data-decision="il1byt-pilot-review"]';
      const other='[data-decision="il1byt-pilot-reject"]';
      const decision=conversation.locator(selector);
      const notice=notices.locator(selector+'[data-session="'+id+'"]');
      const otherNotice=notices.locator(other+'[data-session="'+id+'"]');
      await notices.bringToFront();
      await decision.getByText('待拍板',{exact:true}).waitFor();
      await notice.waitFor();
      await conversation.locator(other).getByText('待拍板',{exact:true}).waitFor();
      await otherNotice.waitFor();
      await decision.screenshot({path:'/evidence/browser-pending.png'});
      await conversation.locator(other).screenshot({path:'/evidence/browser-reject-pending.png'});
      console.log('PASS 两条原生 L2 在拍板前均出现在对话及通知中心');
      fs.writeFileSync('/evidence/browser-ready','true\n');
      await decision.getByText('批准 · PA · IL1BYT 单项目试点合成验收',{exact:true}).waitFor();
      await notice.waitFor({state:'detached'});
      await decision.screenshot({path:'/evidence/browser-resolved.png'});
      await conversation.locator(other).getByText('驳回 · PA · IL1BYT 单项目试点合成验收',{exact:true}).waitFor();
      await otherNotice.waitFor({state:'detached'});
      await conversation.locator(other).screenshot({path:'/evidence/browser-rejected.png'});
      await notices.getByTestId('decision-waiting').screenshot({path:'/evidence/browser-notice.png'});
      console.log('PASS 网关在同一个 Compose 中拍板后，已打开的对话台与通知中心自动同步');
    } finally {
      await browser.close();
    }
  } finally {
    proxy.close();
    proxy.closeAllConnections();
  }
}
run().catch(e=>{console.error(e.message);process.exitCode=1;});
