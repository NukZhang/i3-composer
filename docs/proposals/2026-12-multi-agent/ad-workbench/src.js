import {diagram} from './diagram.js'
import {createApp,ref,computed} from 'vue/dist/vue.esm-bundler.js'
import template from './desk.html?raw'
import {workflow,apiOwners} from './flow.js'
import {seed,tableSQL} from './seed.js'
import {requirements} from './business.js'
import brdMarkdown from './brd.md?raw'
import './style.css'
const kinds={entity:'业务对象',relation:'对象关系',context:'限界上下文',service:'服务',aggregate:'聚合',api:'接口',event:'发布事件',sub:'事件订阅',table:'数据表'}
 const forms={context:'category scope language db mq',service:'purpose runtime',aggregate:'service entities values action state rule test commands stateMachine invariants repository factory',api:'aggregate direction caller route action request response requestSchema responseSchema role roles tenant errors idem compatibility',event:'aggregate domain trigger topic payload cloudEvent partitionKey ordering retry compatibility policy',sub:'aggregate event policy consumerGroup dedup retry ordering',table:'aggregate physical fields dataDictionary index ddl migration retention ref',entity:'aggregate service entityType identity lifecycle responsibility attributes',relation:'from to cardinality meaning'}
const labels={name:'名称',caller:'调用方',direction:'调用方向',category:'子域类型',scope:'职责与边界',language:'统一语言',db:'自有数据库',mq:'中间件',purpose:'服务职责',runtime:'部署方式',service:'归属服务',entities:'内部实体',values:'值对象',action:'命令 / 查询',state:'状态迁移',rule:'业务不变量',test:'验收场景',aggregate:'聚合根',route:'方法与路径',request:'请求参数',response:'响应字段',role:'角色与租户范围',errors:'异常与错误码',idem:'幂等策略',domain:'来源领域事件',trigger:'触发条件',topic:'集成事件主题与版本',payload:'消息字段',policy:'投递 / 消费策略',event:'订阅来源',physical:'表名',fields:'字段与类型',index:'索引与约束',ref:'关联表（可选）',entityType:'对象类型',identity:'身份标识',lifecycle:'生命周期',responsibility:'领域职责',attributes:'关键属性（候选）',from:'关系起点',to:'关系终点',cardinality:'关系基数',meaning:'关系语义',commands:'命令契约',stateMachine:'状态机',invariants:'聚合不变量',repository:'仓储边界',factory:'工厂职责',requestSchema:'OpenAPI 请求 Schema',responseSchema:'OpenAPI 响应 Schema',roles:'角色权限',tenant:'租户隔离',compatibility:'兼容与版本',cloudEvent:'CloudEvents Envelope',partitionKey:'分区键',ordering:'顺序性',retry:'重试与死信',consumerGroup:'消费者组',dedup:'消费幂等',dataDictionary:'字段数据字典',ddl:'DDL',migration:'迁移策略',retention:'保留与脱敏'}
const keys=k=>['name',...forms[k].split(' ')]
const refs={service:'service',aggregate:'aggregate',event:'event',ref:'table',from:'entity',to:'entity'}
const storeKey='i3-ad-domain-v5'
const ends=['企微侧边栏','小程序','店务系统','平台管理端','外部支付渠道']
const calls=[[0,0],[1,1],[2,2],[3,3],[3,4],[4,1]]
function migrateAggregate(record){if(record.kind!=='aggregate'||record.rule!=='聚合内状态变更必须满足不变量')return record;const next={...record,action:String(record.action||'').replace(/^Create/, '创建').replace(/ → Update/, ' → 更新'),state:'待业务确认',rule:'待领域专家确认：补充本聚合必须始终成立的业务约束',test:'待补充：基于聚合不变量设计成功、拒绝、幂等与并发场景'};next.commands=JSON.stringify([{name:next.action.split(' → ')[0],input:'Command',returns:next.name+'Id'},{name:next.action.split(' → ')[1]||'更新'+next.name,input:next.name+'Id',returns:'DomainEvent'}],null,2);next.stateMachine=JSON.stringify({status:'待业务确认',initial:null,transitions:[]},null,2);next.invariants=JSON.stringify([{id:'INV-'+next.id+'-1',rule:next.rule,level:'aggregate',status:'pending-review'}],null,2);next.factory=`${next.name}Factory：校验创建命令并初始化待确认状态`;return next}
function escapeHtml(text){return text.replace(/[&<>\"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','\"':'&quot;',"'":'&#39;'}[c]))}
function markdownToHtml(markdown){const lines=markdown.replace(/\r/g,'').split('\n'),out=[];let list=false;for(const raw of lines){const line=raw.trim();if(!line){if(list){out.push('</ul>');list=false}continue}if(line.startsWith('- ')){if(!list){out.push('<ul>');list=true}out.push('<li>'+escapeHtml(line.slice(2)).replace(/\*\*(.+?)\*\*/g,'<strong>$1</strong>')+'</li>');continue}if(list){out.push('</ul>');list=false}const heading=line.match(/^(#{1,3})\s+(.+)$/);if(heading){const n=heading[1].length;out.push(`<h${n}>${escapeHtml(heading[2])}</h${n}>`);continue}out.push('<p>'+escapeHtml(line).replace(/\*\*(.+?)\*\*/g,'<strong>$1</strong>')+'</p>')}if(list)out.push('</ul>');return out.join('\n')}
createApp({template,setup(){
 const ctx=ref(''),tab=ref('arch'),mode=ref('ad'),draft=ref(null),error=ref(''),selected=ref(''),notice=ref(''),zoom=ref(1),dark=ref(false),relationFilter=ref('all'),historyOpen=ref(false)
 let data={revision:1,records:seed()}
 try{const saved=JSON.parse(localStorage.getItem(storeKey));if(saved){const defaults=new Map(seed().map(x=>[x.id,x]));data={...saved,records:(saved.records||[]).map(r=>{const base=defaults.get(r.id)||{};const merged={...base,...r};if(r.kind==='entity'){merged.attributes=r.attributes||base.attributes||'';merged.responsibility=r.responsibility||base.responsibility||''}if(['api','event'].includes(r.kind)){merged.contractVersion=r.contractVersion||'v1';merged.approvalStatus=r.approvalStatus||'unauthorized';merged.authorizedBy=r.authorizedBy||'';merged.authorizedAt=r.authorizedAt||''}return migrateAggregate(merged)})}}dark.value=localStorage.getItem('i3-theme')==='dark'}catch{notice.value='本地存储不可用'}
 const model=ref(data),brdRequirements=requirements
 const brdHtml=computed(()=>markdownToHtml(brdMarkdown)),all=computed(()=>model.value.records),by=id=>all.value.find(x=>x.id===id),list=(k,c=ctx.value)=>all.value.filter(x=>x.kind===k&&(!c||x.ctx===c)),contexts=computed(()=>list('context','')),current=computed(()=>by(ctx.value)||{})
 const w=workflow(ctx,model,list,by,toast)
 for(const x of list('api',''))if(!x.caller){x.caller=apiOwners[x.route]||'';x.direction=by(x.caller)?'east-west':x.caller?'north-south':x.direction}
 const service=x=>x.kind==='service'?x.id:x.service||by(x.aggregate)?.service
 const serviceRecord=x=>by(service(x))
 const owned=(s,k)=>list(k,s.ctx).filter(x=>service(x)===s.id)
 const linked=x=>all.value.filter(y=>(y.caller===x.id||Object.keys(refs).some(f=>y[f]===x.id)))
 const options=f=>list(refs[f],f==='event'?'':draft.value.ctx).filter(x=>x.id!==draft.value.id)
 const tabs=computed(()=>ctx.value?{arch:'PBC 架构',aggregate:'领域模型',table:'物理模型','api-ns':'南北向接口','api-ew':'东西向接口',event:'事件清单',sequence:'域内时序',check:'设计检查'}:{arch:'PBC 架构',aggregate:'概念模型',sequence:'跨域时序',check:'设计检查'})
 function switchMode(m){if(m==='ad')return go('');mode.value=m;ctx.value='';tab.value=m==='at'?'usecase':m==='brd'?'overview':'build';w.phase.value=0;w.editing.value=null;document.querySelector('main')?.scrollTo(0,0)}
 function go(c,t='arch',id=''){mode.value='ad';ctx.value=c;tab.value=t;if(t==='sequence')w.seq.value=0;draft.value=null;selected.value=id;zoom.value=1;document.querySelector('main')?.scrollTo(0,0)}
 function focus(x){if(!x)return toast('关联设计缺失，请核对 AD');if(['entity','relation'].includes(x.kind))return edit(x);go(x.ctx,({service:'arch',context:'arch',api:x.direction==='east-west'?'api-ew':'api-ns',sub:'event'})[x.kind]||x.kind,x.id)}
 function edit(x){draft.value={...x};error.value=''}
 function editModel(x){selected.value='';edit(x)}
 function add(kind='service',c=ctx.value,s=''){if(kind.startsWith('api-'))kind='api';const x={kind,ctx:c,id:crypto.randomUUID(),name:''};for(const f of keys(kind))x[f]='';if(kind==='aggregate')x.service=s||list('service',c)[0]?.id||'';if('aggregate' in x)x.aggregate=list('aggregate',c).find(a=>!s||a.service===s)?.id||'';if(kind==='api')x.direction=tab.value==='api-ew'?'east-west':'north-south';if(['api','event'].includes(kind)){x.contractVersion='v1';x.approvalStatus='unauthorized';x.authorizedBy='';x.authorizedAt=''};if(kind==='table'&&by(s)?.kind==='aggregate')x.aggregate=s;edit(x)}
 let timer
 function toast(text){notice.value=text;clearTimeout(timer);timer=setTimeout(()=>notice.value='',2700)}
 function save(remove=false){const x={...draft.value};const old=by(x.id);const fail=t=>error.value=t
 if(remove){if(w.cases.some(c=>c.slice(9).includes(x.id)))return fail('验收场景正在引用该记录');if(['aggregate','context','table'].includes(x.kind))return fail('领域边界与物理映射受保护');if(linked(x).length)return fail('存在关联记录，请先调整下方引用');if(!confirm('确认删除 '+x.name+'？'))return}
 else{for(const f of keys(x.kind)){x[f]=x[f]?.trim()||'';if((f==='name'||refs[f]&&f!=='ref')&&!x[f])return fail('请填写'+labels[f])}
 if(x.kind==='table'){
  if(!x.physical||!x.fields)return fail('请填写表名和字段，用换行或 · 分隔字段')
  if(!old||old.fields!==x.fields||old.physical!==x.physical){
   if(!x.ddl||x.ddl===old?.ddl)x.ddl=tableSQL(x)
   if(!x.dataDictionary||x.dataDictionary===old?.dataDictionary)x.dataDictionary=JSON.stringify(x.fields.split(/\s*·\s*|\n/).filter(Boolean).map(f=>({name:f.split(' ')[0],type:f.slice(f.indexOf(' ')+1)})),null,2)
  }
 }
 if(x.kind==='api'&&(!x.caller||x.caller===service(x)))return fail('请选择独立调用方')
 if(list(x.kind,x.ctx).some(y=>y.id!==x.id&&y.name===x.name))return fail('同类名称已存在')
 for(const f of ['route','physical','topic'])if(x[f]&&all.value.some(y=>x.id!==y.id&&x[f]===y[f]&&(f==='topic'||x.ctx===y.ctx)))return fail(labels[f]+'已存在')}
 let contractHistory=model.value.contractHistory||[]
 if(!remove&&['api','event'].includes(x.kind)){
  if(!old){x.contractVersion=x.contractVersion||'v1';x.approvalStatus='unauthorized';x.authorizedBy='';x.authorizedAt=''}
  else if(contractChangedFields(old,x).length){const currentNo=Number(String(old.contractVersion||'v1').replace(/\D/g,''))||1;contractHistory=[...contractHistory,{recordId:x.id,version:old.contractVersion||'v1',snapshot:{...old},createdAt:new Date().toISOString(),summary:'修改：'+contractChangedFields(old,x).join('、')}];x.contractVersion='v'+(currentNo+1);x.approvalStatus='unauthorized';x.authorizedBy='';x.authorizedAt=''}
 }
 const records=old?all.value.filter(y=>!remove||y.id!==x.id).map(y=>y.id===x.id?x:y):[...all.value,x]
 const next={...model.value,revision:model.value.revision+1,records,contractHistory}
 try{localStorage.setItem(storeKey,JSON.stringify(next))}catch{return fail('无法写入本机，请检查浏览器存储权限')}
 model.value=next;draft.value=null;toast(remove?'已删除':'已保存到本机 · v'+next.revision);if(['entity','relation'].includes(x.kind))return;if(!remove&&ctx.value&&tab.value!=='check'&&tab.value!=='arch')focus(x)
 }
 const issues=computed(()=>all.value.flatMap(x=>{let missing=keys(x.kind).filter(f=>!['entities','values','ref'].includes(f)&&!x[f]).map(f=>labels[f]);if(x.kind==='service'&&!owned(x,'aggregate').length)missing.push('聚合归属');if(x.kind==='aggregate'&&!linked(x).length)missing.push('关联契约或表');if(x.kind==='event'&&!linked(x).length)missing.push('订阅方确认');if(x.kind==='api'&&(!/^(GET|POST|PUT|PATCH|DELETE) \/\S+$/.test(x.route)||![x.requestSchema,x.responseSchema].every(validSchema)))missing.push('校验方法、路径及 OpenAPI Schema');if(x.kind==='event'&&!structured(x,'cloudEvent'))missing.push('CloudEvents Envelope');if(x.kind==='event'&&(!x.partitionKey||!x.retry))missing.push('分区、重试或死信策略');if(x.kind==='table'&&(!x.ddl||!x.dataDictionary))missing.push('DDL 或字段数据字典');if(x.kind==='table'){for(const col of x.index.match(/\(([^)]+)\)/)?.[1].split(',')||[])if(!x.fields.includes(col.trim()+' '))missing.push('索引缺少字段 '+col)}return missing.length?[{id:x.id,ctx:x.ctx,missing}]:[]}))
 function authorizeContract(record){
  if(!record||!['api','event'].includes(record.kind))return
  if(record.kind==='api'&&(!/^(GET|POST|PUT|PATCH|DELETE) \/\S+$/.test(record.route)||!validSchema(record.requestSchema)||!validSchema(record.responseSchema)))return toast('接口路径、请求和响应 Schema 完整后才能授权')
  if(record.kind==='event'&&(!record.topic||!structured(record,'cloudEvent')))return toast('事件主题与 CloudEvents 契约完整后才能授权')
  if(!confirm(`确认授权认可 ${record.name} ${record.contractVersion||'v1'}？授权后 AI 开发将以此契约为依据。`))return
  const updated={...record,approvalStatus:'authorized',authorizedBy:'当前评审人（本地原型）',authorizedAt:new Date().toISOString()}
  const next={...model.value,revision:model.value.revision+1,records:all.value.map(x=>x.id===record.id?updated:x)}
  try{localStorage.setItem(storeKey,JSON.stringify(next))}catch{return toast('无法写入本机，请检查浏览器存储权限')}
  model.value=next;toast('已授权认可 · '+(updated.contractVersion||'v1'))
 }
 function rollbackContract(recordId,version){
  const current=by(recordId),entry=contractHistoryFor(recordId).find(v=>v.version===version)
  if(!current||!entry)return toast('找不到该契约版本')
  if(!confirm(`回退到 ${version} 的契约内容？将创建一个新版本，且需要重新授权。`))return
  const n=Number(String(current.contractVersion||'v1').replace(/\D/g,''))||1
  const restored={...entry.snapshot,contractVersion:'v'+(n+1),approvalStatus:'unauthorized',authorizedBy:'',authorizedAt:''}
  const history=[...(model.value.contractHistory||[]),{recordId,version:current.contractVersion||'v1',snapshot:{...current},createdAt:new Date().toISOString(),summary:`回退操作：以 ${version} 内容创建新版本 v${n+1}`}]
  const next={...model.value,revision:model.value.revision+1,records:all.value.map(x=>x.id===recordId?restored:x),contractHistory:history}
  try{localStorage.setItem(storeKey,JSON.stringify(next))}catch{return toast('无法写入本机，请检查浏览器存储权限')}
  model.value=next;selected.value=recordId;toast(`已生成 v${n+1} · 尚未授权`)
 }
 function validSchema(v){try{const s=JSON.parse(v);return s.type==='object'&&s.properties&&typeof s.properties==='object'}catch{return false}}
 function structured(x,f){try{return JSON.parse(x[f])}catch{return null}}
 const checks=computed(()=>issues.value.filter(i=>!ctx.value||i.ctx===ctx.value))
 const flows=computed(()=>list('sub','').map(x=>({x,from:by(x.event),to:by(x.aggregate)})).filter(f=>!ctx.value?f.from.ctx!==f.to.ctx:[f.from.ctx,f.to.ctx].includes(ctx.value)))
 const modelGraph=computed(()=>diagram(ctx.value,contexts.value,list,by,pairs.value,tab.value==='table'?'table':'aggregate'))
 const domainSelection=computed(()=>ctx.value&&tab.value==='aggregate'?(by(selected.value)||null):null)
 const domainAggregate=computed(()=>{const x=domainSelection.value;if(x?.kind==='aggregate')return x;const aggregateId=x?.kind==='relation'?by(x.from)?.aggregate:x?.aggregate;return aggregateId?by(aggregateId):null})
 const domainObjects=computed(()=>domainAggregate.value?list('entity',ctx.value).filter(x=>x.aggregate===domainAggregate.value.id):[])
 const domainRelations=computed(()=>domainAggregate.value?list('relation',ctx.value).filter(r=>{const a=by(r.from),b=by(r.to);return a?.aggregate===domainAggregate.value.id||b?.aggregate===domainAggregate.value.id}):[])
 const domainContracts=computed(()=>domainAggregate.value?all.value.filter(x=>x.aggregate===domainAggregate.value.id&&['api','event','sub','table'].includes(x.kind)):[])
 const domainIntegrations=computed(()=>domainAggregate.value?list('sub','').filter(x=>x.aggregate===domainAggregate.value.id||by(x.event)?.aggregate===domainAggregate.value.id):[])
 const domainATCases=computed(()=>domainAggregate.value?w.caseMeta.filter(c=>c.aggregate===domainAggregate.value.id):[])
 const contractHistoryFor=id=>[...(model.value.contractHistory||[])].filter(v=>v.recordId===id).sort((a,b)=>b.createdAt.localeCompare(a.createdAt))
 const contractChangedFields=(before,after)=>keys(after.kind).filter(f=>String(before?.[f]||'')!==String(after[f]||'')).map(f=>labels[f]||f)
 const pairs=computed(()=>{const map=new Map();for(const f of flows.value){const a=contexts.value.indexOf(by(f.from.ctx)),b=contexts.value.indexOf(by(f.to.ctx)),key=[a,b].sort().join('-');if(!map.has(key))map.set(key,{a,b,items:[]});map.get(key).items.push(f)}return [...map.values()].sort((x,y)=>Math.abs(x.a-x.b)-Math.abs(y.a-y.b))})
 const curve=(a,b,i)=>{let x=100+200*a+(b>a?22:-22)+i*4,y=100+200*b+(a>b?22:-22)-i*4,h=35+i*23;return `M${x} 0 C${x} ${h} ${y} ${h} ${y} 3`}
 const items=s=>tab.value==='api-ns'?owned(s,'api').filter(x=>x.direction==='north-south'):tab.value==='api-ew'?owned(s,'api').filter(x=>x.direction==='east-west'):tab.value==='event'?[...owned(s,'event'),...owned(s,'sub')]:owned(s,tab.value)
 const choice=computed(()=>{const rows=list('service').flatMap(items);return rows.find(x=>x.id===selected.value)||rows[0]})
 function showDomainEdge(edge){if(!ctx.value||tab.value!=='aggregate'||relationFilter.value==='all')return true;return edge.kind===({internal:'aggregate-member',reference:'cross-aggregate',event:'event'}[relationFilter.value])}
 function graphSelect(x){
  if(tab.value==='table'){if(x.kind==='aggregate')return add('table',ctx.value,x.id);selected.value=x.id;return edit(x)}
  if(x.kind==='context')return go(x.id,'aggregate')
  if(!ctx.value&&x.kind==='entity')return go(x.ctx,'aggregate',x.aggregate)
  if(['aggregate','entity','relation'].includes(x.kind)){selected.value=x.id;return}
  focus(x)
 }
 const outbound=computed(()=>list('api','').filter(x=>x.direction==='east-west'&&by(x.caller)?.ctx===ctx.value&&x.ctx!==ctx.value))
 function showCase(i){switchMode('at');w.caseId.value=i}
 function showSequence(){const target=w.selectedUseCase.value;go(target.ctx,'sequence');w.seq.value=w.sequenceChoices.value.findIndex(s=>s.id===target.sequenceId)}
 function theme(){dark.value=!dark.value;try{localStorage.setItem('i3-theme',dark.value?'dark':'light')}catch{}}
 return {model,brdRequirements,brdHtml,all,ctx,...w,outbound,showCase,showSequence,tab,mode,switchMode,draft,error,selected,notice,zoom,dark,kinds,keys,labels,refs,ends,calls,by,list,contexts,current,service,serviceRecord,owned,linked,modelGraph,domainSelection,domainAggregate,domainObjects,domainRelations,domainContracts,domainIntegrations,domainATCases,contractHistoryFor,contractChangedFields,authorizeContract,rollbackContract,historyOpen,options,tabs,go,focus,edit,editModel,add,save,checks,relationFilter,showDomainEdge,flows,pairs,curve,items,choice,graphSelect,theme}
}}).mount('#app')
