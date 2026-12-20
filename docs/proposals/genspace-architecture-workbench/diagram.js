// 顶层使用业务对象，局部使用聚合根与外部标识引用；同一条关系只在所属聚合内展开引用。
const terms={资产:'Asset',空间:'Space',组织:'Organization',资产分类:'AssetClass',接入设备:'IoTDevice',物模型:'DeviceModel',测点:'PointTag',遥测读数:'TelemetryReading',运行告警:'Alarm',工单:'WorkOrder',SLA规则:'SLARule',巡检任务:'PatrolTask',巡检点:'PatrolPoint',作业票:'WorkPermit',承包商:'Contractor',隐患:'Hazard',计量器具:'Meter',抄表读数:'MeterReading',能耗账单:'EnergyBill',账单费用项:'BillItem',分摊规则:'AllocationRule',结算单元:'SettlementUnit',排放源:'EmissionSource',碳因子:'CarbonFactor',碳核算记录:'CarbonCalculation',渠道:'Channel',活动:'Campaign',线索:'Lead',归因触点:'Touchpoint',内容:'Content',客户:'Customer',商品:'Product',订单:'Order',订单项:'OrderItem','支付 / 退款':'Payment',支付:'Payment',支付流水:'Transaction',预约:'Booking',接诊记录:'Encounter',治疗记录:'Treatment',随访任务:'FollowUp',履约单:'ServiceCase',会员档案:'Member',权益账户:'BenefitAccount',权益流水:'Ledger',活动参与:'Participation',客服工单:'Ticket',供应商:'Supplier',采购单:'Purchase',采购明细:'PurchaseItem',供给商品:'SupplyItem',库存余额:'Stock',库存流水:'StockLog',服务明细:'ServiceItem'}
const slots={asset:[0,1,2,3,4,5],maintenance:[0,1,2,3,4,5],energy:[0,1,2,3,4,5],ads:[0,1,2,5,4],trade:[0,1,4,2,5],fulfill:[0,1,2,5,3],member:[0,1,2,5,4,3],org:[0,1,2,3,4,5]}
const box=(x,y,w,h)=>({left:x+'px',top:y+'px',width:w+'px',height:h+'px'})
function connect(a,b,label,dash=false,record=null){
 const x=a.x+a.w/2,y=a.y+a.h/2,X=b.x+b.w/2,Y=b.y+b.h/2
 const dx=Math.sign(X-x),dy=Math.sign(Y-y)
 const sx=x+dx*a.w/2,sy=y+dy*a.h/2,ex=X-dx*b.w/2,ey=Y-dy*b.h/2
 return {d:`M${sx} ${sy} L${ex} ${ey}`,x:(sx+ex)/2,y:(sy+ey)/2,label,dash,record}
}
export function diagram(ctx,contexts,list,by,pairs,view='aggregate'){
 const groups=[],nodes=[],edges=[]
 function node(record,x,y,w,h,type,title,subtitle){let tone=view==='table'||['event','reference'].includes(type)?null:/客户$|供应商|持有人|购买人|收款方|核销人|医生/.test(title)?1:/渠道$|会员档案|权益账户|库存余额|门店|仓库|企业|自然人/.test(title)?2:/商品$|规格|类型|类别|内容|额度|金额|方式|快照|库存量/.test(title)?3:/订单|支付|退款|流水|记录|预约|履约|活动|线索|触点|采购|任务|工单|明细/.test(title)?0:null
 const colorTone={moment:0,role:1,party:2,place:2,thing:2,description:3}; if(record?.modelColor)tone=colorTone[record.modelColor]??tone
 const n={record,x,y,w,h,type,title,subtitle,tone,style:box(x,y,w,h)};nodes.push(n);return n}
 if(!ctx){
  const places=[[0,0],[1,0],[2,0],[2,1],[1,1]]
  contexts.forEach((c,i)=>{
   const x=14+places[i][0]*366,y=16+places[i][1]*284
   const gh=Math.max(220,64+Math.ceil(list('entity',c.id).length/3)*96)
   groups.push({record:c,x,y,w:326,h:gh,style:box(x,y,326,gh),title:c.name,sub:c.category})
   const map=new Map()
   list('entity',c.id).filter(e=>e.showTop!==false).forEach((e,j)=>{
    const pos=slots[c.id][j]??j
    map.set(e.id,node(e,x+10+112*(pos%3),y+56+96*Math.floor(pos/3),82,46,'entity',e.name,terms[e.name]||e.entityType))
   })
   for(const r of list('relation',c.id).filter(r=>r.showTop!==false))if(map.has(r.from)&&map.has(r.to))edges.push(connect(map.get(r.from),map.get(r.to),`${r.meaning} · ${r.cardinality.replace('0..1:1','0..1').replace('0..N','0..*')}`,false,r))
  })
  for(const p of pairs){const a=groups[p.a],b=groups[p.b];if(a&&b)edges.push({...connect(a,b,'',true),hint:p.items.map(f=>f.from.name).join(' / ')})}
  return {groups,nodes,edges,width:1086,height:536}
 }
 if(view==='table'){
  const tables=list('table'), mapped=new Map(),links=[]
  // 聚合成对排布，关联线只通过标题下方和表格下方的预留通道。
  const roots=list('aggregate').map(a=>({a,own:tables.filter(t=>t.aggregate===a.id)}))
  const rows=[]
  for(let i=0;i<roots.length;i+=2)rows.push(roots.slice(i,i+2))
  const count=r=>Math.max(1,r.own.length)
  const width=Math.max(920,...rows.map(row=>row.reduce((sum,r)=>sum+count(r)*289,0)))
  let y=14
  for(const row of rows){
   const h=Math.max(1,...row.flatMap(r=>r.own.map(t=>t.fields.split(/\s*·\s*|\n/).length)))*20+132
   const space=(width-row.reduce((sum,r)=>sum+count(r)*289,0))/row.length
   let x=14
   for(const {a,own} of row){
    const w=Math.max(1,own.length)*289+space-14
    groups.push({record:a,style:box(x,y,w,h),title:a.name+' 聚合',sub:by(a.service).name+'　'+(own.length?own.length+' 张表':'待映射 · 点击新增表')})
    own.forEach((t,j)=>{const fields=t.fields.split(/\s*·\s*|\n/);const n=node(t,x+(w-own.length*289)/2+23+289*j,y+57,243,52+20*fields.length,'table',t.physical,t.name);n.fields=fields;n.base=y+h;mapped.set(t.id,n)})
    x+=w+14
   }
   y+=h+18
  }
  let lane=0
  for(const t of tables){const a=mapped.get(t.id),b=mapped.get(t.ref);if(!a||!b)continue
   const cross=t.aggregate!==b.record.aggregate
   const x=a.x+122,X=b.x+122,Y=b.y+b.h
   if(a.y!==b.y){const right=width+24+lane++*40,top=a.y-11,bottom=b.base-13
    links.push({d:`M${x} ${a.y} V${top} H${right} V${bottom} H${X} V${Y}`,x:right,y:(top+bottom)/2,label:'引用',dash:true,record:t})
   }else if(Math.abs(a.x-b.x)<290)links.push(connect({...a,h:50},{...b,h:50},cross?'引用':/\bFK\b/.test(t.fields)?'N : 1':'关联',cross,t))
   else links.push({d:`M${x} ${a.y+a.h} V${a.base-12} H${X} V${Y}`,label:cross?'引用':'关联',x:(x+X)/2,y:a.base-12,dash:cross,record:t})
  }
  return {groups,nodes,edges:links,width:width+24+lane*40,height:y}
 }
 const roots=list('aggregate'),objects=list('entity'),rels=list('relation')
 let y=14
 for(let i=0;i<roots.length;i+=2){let row=0
  roots.slice(i,i+2).forEach((a,col)=>{
   const x=14+col*510,parts=[]
   const push=(r,t,name,desc,label)=>parts.push([r,t,name,desc,label])
   const own=objects.filter(o=>o.aggregate===a.id)
   for(const o of own)if(o.name!==a.name&&o.entityType!=='聚合根')push(o,o.entityType==='外部引用'?'reference':'entity',o.name,terms[o.name]||o.entityType,rels.find(r=>r.to===o.id)?.cardinality||'包含')
   for(const name of (a.entities||'').split('、'))if(name&&!name.includes('待领域')&&!own.some(o=>o.name===name))push(a,'entity',name,terms[name]||'Entity','包含')
   for(const r of rels){const u=by(r.from),v=by(r.to);if(v?.aggregate===a.id&&u?.aggregate!==a.id&&u)push(r,'reference',u.name+' ID','跨聚合标识符引用',r.cardinality+' · 不表示数据库外键')}
   for(const name of (a.values||'').split('、'))if(name)push(a,'value',name,'Value Object','持有')
   for(const e of list('event').filter(e=>e.aggregate===a.id))push(e,'event',e.domain||e.name,e.name,'发布')
   const h=68+Math.max(2,parts.length)*58;row=Math.max(row,h)
   groups.push({record:a,style:box(x,y,492,h),title:a.name+' 聚合边界',sub:(by(a.service)?.name||'')+' · 事务一致性边界'})
   const root=node(a,x+20,y+(h+42)/2-30,130,60,'aggregate',a.name,terms[a.name]||'Aggregate Root')
   parts.forEach(([r,t,name,desc,label],j)=>{
    const n=node(r,x+274,y+54+j*58,196,44,t,name,desc)
    const start=root.x+root.w,mid=root.y+30,end=n.y+22
    edges.push({d:`M${start} ${mid} C${start+40} ${mid} ${start+22} ${end} ${start+62} ${end} H${n.x}`,label,x:n.x-40,y:end,dash:t==='reference'||t==='event',kind:t==='reference'?'cross-aggregate':t==='event'?'event':'aggregate-member'})
   })
  });y+=row+16
 }
 return {groups,nodes,edges,width:1030,height:y}
}
