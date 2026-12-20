import {createApp,ref,computed} from 'vue/dist/vue.esm-bundler.js'
import template from './desk.html?raw'
import brdMarkdown from './brd.md?raw'
import {contexts,seed,getGraph,systemFlows,externalSystems} from './model.js'
import {systemSequence,systemJourneys,sequences,useCases,goals} from './flow.js'
import './style.css'

const dbKey='ginspace-pbc-ddd-prototype-v1'
const colorTone={moment:0,role:1,party:2,place:2,thing:2,description:3}
function esc(s){return String(s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]))}
function renderMarkdown(md){let html='';let inList=false;for(const raw of md.split(/\r?\n/)){const line=raw.trim();if(!line){if(inList){html+='</ul>';inList=false}continue}const h=line.match(/^(#{1,3})\s+(.+)$/);if(h){if(inList){html+='</ul>';inList=false}const n=h[1].length;html+=`<h${n}>${esc(h[2])}</h${n}>`;continue}if(line.startsWith('- ')){if(!inList){html+='<ul>';inList=true}html+=`<li>${esc(line.slice(2))}</li>`;continue}if(inList){html+='</ul>';inList=false}html+=`<p>${esc(line).replace(/\*\*(.+?)\*\*/g,'<strong>$1</strong>')}</p>`}if(inList)html+='</ul>';return html}

createApp({template,setup(){
 const ctx=ref(''),mode=ref('ad'),tab=ref('arch'),drawer=ref(null),drawerDraft=ref(''),drawerEditing=ref(false),notice=ref(''),dark=ref(false),zoom=ref(1),selectedCase=ref('AT-01'),seq=ref(0),atTab=ref('usecase'),showBuildClass=ref(false),relationFilter=ref('all'),filterAPI=ref('all'),selectedApiId=ref(''),journeyId=ref(systemJourneys[0].id)
 let records=seed();try{const stored=JSON.parse(localStorage.getItem(dbKey));if(stored?.records?.length){const defaults=new Map(records.map(r=>[r.id,r]));records=stored.records.map(r=>({...defaults.get(r.id),...r}))}dark.value=localStorage.getItem('i3-theme')==='dark'}catch{}
 const model=ref({revision:1,records}),all=computed(()=>model.value.records),by=id=>all.value.find(x=>x.id===id),list=(kind,c=ctx.value)=>all.value.filter(x=>x.kind===kind&&(!c||x.ctx===c)),current=computed(()=>by(ctx.value)||{}),currentCase=computed(()=>useCases.find(c=>c.id===selectedCase.value)||useCases[0]),currentSequence=computed(()=>ctx.value?sequences.filter(s=>s.ctx===ctx.value)[seq.value]||sequences.find(s=>s.ctx===ctx.value):systemJourneys.find(j=>j.id===journeyId.value)?.sequence||systemSequence),currentJourney=computed(()=>systemJourneys.find(j=>j.id===journeyId.value)||systemJourneys[0])
 const pbcTabs=computed(()=>ctx.value?{arch:'PBC 架构',aggregate:'领域模型',table:'物理模型','api-ns':'南北向接口','api-ew':'东西向接口',event:'事件清单',sequence:'域内时序',check:'设计检查'}:{arch:'PBC 架构',aggregate:'概念模型',sequence:'系统时序',check:'设计检查'})
 const flowPairs=computed(()=>systemFlows.map(f=>({a:contexts.findIndex(c=>c.id===f.from),b:contexts.findIndex(c=>c.id===f.to),items:[f]})))
 const graph=computed(()=>getGraph(ctx.value,tab.value==='table'?'table':'aggregate',all.value,by))
 const apiList=computed(()=>list('api').filter(a=>filterAPI.value==='all'||a.direction===filterAPI.value))
 const currentApiList=computed(()=>list('api').filter(a=>a.ctx===ctx.value&&a.direction===(tab.value==='api-ns'?'north-south':'east-west')))
 const selectedApi=computed(()=>currentApiList.value.find(a=>a.id===selectedApiId.value)||currentApiList.value[0]||null)
 function selectApi(a){selectedApiId.value=a?.id||''}
 const outbound=computed(()=>list('api','').filter(a=>a.direction==='east-west'&&by(a.caller)?.ctx===ctx.value&&a.ctx!==ctx.value))
 const subList=computed(()=>list('sub','').filter(x=>by(x.aggregate)?.ctx===ctx.value))
 const currentUseCases=computed(()=>useCases.filter(c=>!ctx.value||c.ctx===ctx.value))
 const selectedAggregate=computed(()=>by(currentCase.value.aggregate))
 const checks=computed(()=>{
  const rows=[];for(const c of contexts){const tables=list('table',c.id),apis=list('api',c.id),evs=list('event',c.id),subs=list('sub',c.id)
   rows.push({ctx:c.id,name:'表均归属本 PBC 聚合',count:tables.filter(t=>!by(t.aggregate)||by(t.aggregate)?.ctx!==c.id).length,state:tables.every(t=>by(t.aggregate)?.ctx===c.id)?'通过':'需检查'})
   rows.push({ctx:c.id,name:'接口调用方与实现方已登记',count:apis.filter(a=>a.direction==='east-west'&&!by(a.caller)).length,state:apis.every(a=>a.direction!=='east-west'||by(a.caller))?'通过':'需检查'})
   rows.push({ctx:c.id,name:'事件订阅均可追溯发布事件',count:subs.filter(s=>!by(s.event)).length,state:subs.every(s=>by(s.event))?'通过':'需检查'})
  }return rows
 })
 const switchMode=m=>{mode.value=m;ctx.value='';tab.value=m==='brd'?'overview':m==='at'?'usecase':m==='build'?'build':'arch';drawer.value=null;document.querySelector('main')?.scrollTo(0,0)}
 function go(c,t='arch'){mode.value='ad';ctx.value=c;tab.value=t;selectedApiId.value='';seq.value=0;filterAPI.value='all';drawer.value=null;document.querySelector('main')?.scrollTo(0,0)}
 function openRecord(x){if(!x)return;drawer.value=x;drawerDraft.value=x.description||x.scope||x.purpose||x.responsibility||x.rule||x.request||x.payload||x.fields||x.attributes||'';drawerEditing.value=false}
 function saveRecord(){if(!drawer.value)return;const next={...model.value,revision:model.value.revision+1,records:all.value.map(x=>x.id===drawer.value.id?{...x,description:drawerDraft.value,...(['api'].includes(x.kind)?{request:drawerDraft.value}:['event','sub'].includes(x.kind)?{payload:drawerDraft.value}:['table'].includes(x.kind)?{fields:drawerDraft.value}:{responsibility:drawerDraft.value})}:x)};model.value=next;drawer.value=by(drawer.value.id);drawerEditing.value=false;try{localStorage.setItem(dbKey,JSON.stringify(next));toast('已保存本机原型草案')}catch{toast('内容已更新，但浏览器本地存储不可用')}}
 function toast(s){notice.value=s;setTimeout(()=>notice.value='',2500)}
 function focus(x){if(!x)return; if(x.kind==='context')return go(x.id);if(x.ctx&&x.ctx!==ctx.value&&x.kind!=='entity'&&x.kind!=='relation')ctx.value=x.ctx;openRecord(x)}
 function selectUseCase(id){selectedCase.value=id;atTab.value='usecase'}
 function openLinked(kind,key){const x=all.value.find(r=>r.kind===kind&&(r.id===key||r.name===key||r.physical===key||r.route?.includes(key)));if(x)focus(x);else toast('关联设计尚未登记')}
 function theme(){dark.value=!dark.value;try{localStorage.setItem('i3-theme',dark.value?'dark':'light')}catch{}}
 function chooseSeq(index){seq.value=index;ctx.value?go(ctx.value,'sequence'):switchMode('ad')}
 function chooseJourney(id){journeyId.value=id;ctx.value='';mode.value='ad';tab.value='sequence'}
 const domainColor=(record)=>colorTone[record?.modelColor]??null
 return {model,all,by,list,contexts,ctx,current,mode,tab,drawer,selectedApiId,selectedApi,currentApiList,selectApi,drawerDraft,drawerEditing,notice,dark,zoom,relationFilter,filterAPI,apiList,outbound,subList,graph,pbcTabs,systemFlows,externalSystems,systemSequence,systemJourneys,currentJourney,journeyId,chooseJourney,sequences,useCases,goals,currentSequence,currentCase,currentUseCases,selectedAggregate,checks,switchMode,go,openRecord,saveRecord,toast,focus,selectUseCase,openLinked,theme,chooseSeq,showBuildClass,atTab,selectedCase,brdHtml:renderMarkdown(brdMarkdown),domainColor}
}}).mount('#app')
