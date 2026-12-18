// 三个常见视口下量「待拍板卡的驳回键」相对决策列表可视区的位置：
// 判断它是默认就看不见（裁切），还是只是排在滚动区下面。
const { chromium } = require('/Users/nukzhang/.hermes/hermes-agent/node_modules/playwright');
const BASE='http://127.0.0.1:18120', SID=process.env.SID;
(async()=>{
  const b=await chromium.launch({executablePath:'/Users/nukzhang/Library/Caches/ms-playwright/chromium-1217/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing',headless:true});
  for (const vp of [{width:1440,height:1000},{width:1440,height:900},{width:1280,height:800}]) {
    const p=await b.newPage({viewport:vp});
    await p.goto(BASE+'/',{waitUntil:'domcontentloaded'});
    await p.evaluate(async()=>{await fetch('/api/role',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({role:'PA'})});});
    await p.goto(`${BASE}/conversation?session=${SID}&view=chat`,{waitUntil:'domcontentloaded'});
    await p.waitForSelector('[data-testid="decision-approve-btn"], [data-testid="decision-option-sit"]',{timeout:30000});
    const info=await p.evaluate(()=>{
      const list=document.querySelector('.decisions-list');
      const card=list.querySelector('.decision-card.blocking');
      if(!card) return {pending:false};
      const lr=list.getBoundingClientRect();
      const pick=(sel)=>{const e=card.querySelector(sel); if(!e) return null; const r=e.getBoundingClientRect();
        return {top:+r.top.toFixed(0),bottom:+r.bottom.toFixed(0),fullyVisible:r.top>=lr.top&&r.bottom<=lr.bottom};};
      const rej=card.querySelector('[data-testid="decision-reject-btn"]');
      const r=rej.getBoundingClientRect();
      return {pending:true, decision:card.getAttribute('data-decision'),
        list:{top:+lr.top.toFixed(0),bottom:+lr.bottom.toFixed(0),clientH:list.clientHeight,scrollH:list.scrollHeight},
        option:pick('[data-testid="decision-option-sit"]'), reject:pick('[data-testid="decision-reject-btn"]'),
        rejectOverflowPx:+Math.max(0, r.bottom-lr.bottom).toFixed(0)};
    });
    console.log(JSON.stringify(vp), JSON.stringify(info));
    await p.close();
  }
  await b.close();
})();
