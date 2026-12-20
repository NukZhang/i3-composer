import {contexts} from './model.js'

export const systemSequence={
 name:'运行异常到维护闭环',
 actors:['现场设备','设备与运行 PBC','维护与安全 PBC','能碳管理 PBC','运行 / 维护人员'],
 rows:[[0,1,'TelemetryNormalized · 携带质量码'],[1,4,'呈现运行状态 / AlarmRaised'],[1,2,'AlarmRaised → 工单创建'],[2,4,'派工、处置与验收'],[2,1,'WorkOrderClosed · 回写处置结果'],[0,3,'计量读数供数'],[3,4,'异常复核与账单核算']],
 note:'系统级视图只表达跨 PBC 的业务交接。服务内部的事务、状态、不变量和幂等策略在对应 PBC 下钻时序中展开。'
}

export const systemJourneys=[
 {id:'journey-alarm',role:'运行值班员',goal:'发现设备告警并跟进维修闭环',context:'从值班人员的实际操作看：先在运行工作台确认异常，再由维护域接单处置，最终回到告警查看闭环结果。',pbcs:['asset','maintenance'],steps:[['运行值班员','设备与运行','确认告警与设备上下文'],['设备与运行','维护与安全','AlarmRaised → 创建或关联在途工单'],['维护与安全','维修工程师','派工、接单、现场处理与验收'],['维护与安全','设备与运行','WorkOrderClosed → 回写处置状态']] ,sequence:{name:'运行值班员 · 告警转工单闭环',actors:['运行值班员','GinSpace 工作台','设备与运行 PBC','维护与安全 PBC','维修工程师'],rows:[[0,1,'查看告警与设备状态'],[1,2,'查询告警详情 / 历史数据'],[2,0,'返回告警等级、质量码与资产信息'],[0,1,'确认并发起转单'],[1,2,'请求转单（告警标识、租户、站点）'],[2,3,'AlarmRaised · 携带告警与资产标识'],[3,3,'幂等检查并创建 / 关联在途工单'],[3,4,'派工并通知维修人员'],[4,3,'提交维修结论与证据'],[3,2,'WorkOrderClosed · 处置结果回写'],[2,1,'刷新告警处置状态'],[1,0,'展示已闭环结果']],note:'跨 PBC 仅传递告警、资产与工单业务标识；维修域拥有工单状态，运行域拥有告警状态。'}},
 {id:'journey-energy',role:'能碳管理员',goal:'复核读数并完成账单审核与锁账',context:'从能碳管理员视角，系统先汇集设备与巡检读数，能源域复核异常、计算账单、职责分离审核并锁账。',pbcs:['asset','maintenance','energy'],steps:[['能碳管理员','能碳管理','查看计量读数与待复核异常'],['能碳管理','设备与运行','读取测点映射与设备主数据'],['维护与安全','能碳管理','巡检人工抄表进入计量读数'],['能碳管理','能碳管理','复核读数 → 核算 → 独立审核 → 分摊锁账']],sequence:{name:'能碳管理员 · 读数复核与账单锁账',actors:['能碳管理员','GinSpace 工作台','能碳管理 PBC','设备与运行 PBC','维护与安全 PBC','账单审核员'],rows:[[0,1,'打开计量异常与账期'],[1,2,'读取读数 / 账单待办'],[2,3,'查询设备、测点与质量码'],[3,2,'返回设备上下文与数据质量'],[2,4,'拉取巡检人工抄表事件'],[4,2,'PatrolReadingSubmitted · 读数来源可追溯'],[2,2,'复核读数并计算账单快照'],[2,5,'提交职责分离审核'],[5,2,'通过 / 驳回并记录原因'],[2,2,'分摊并锁定账期版本']],note:'账单核算、审核、差异处理角色必须按规则分离；跨域数据只通过接口/事件取得，不共享写表。'}}
]

export const sequences=[
 {id:'seq-asset',ctx:'asset',name:'遥测归一、质量校验与告警',actors:['边缘网关','MQTT Broker','协议适配器','归一化 / 质量服务','规则执行器','时序写入服务'],rows:[[0,1,'上报 raw 帧（设备认证）'],[1,2,'按 Topic 路由'],[2,3,'解析位号、量纲与采集时间'],[3,3,'质量码计算；缺码拒绝'],[3,4,'加载已发布规则只读镜像'],[4,5,'告警去重后批量写入时序库'],[4,1,'AlarmRaised → 维护 PBC']],failure:'质量码非空；规则镜像版本冲突拒载；断网补传保留原时间戳和 replayId；数据不完整不得以零值替代。'},
 {id:'seq-maint',ctx:'maintenance',name:'告警转工单与单点在途',actors:['事件总线','工单服务','工单聚合','维护人员','验收人员'],rows:[[0,1,'接收 AlarmRaised（至少一次）'],[1,2,'按租户 + 资产 + 类型检查在途单'],[2,1,'命中则返回既有工单号'],[1,2,'首次触发创建工单并固化 SLA 快照'],[2,0,'同事务写 Outbox / WorkOrderOpened'],[1,3,'派单、接单与现场作业'],[3,4,'提交结论和证据'],[4,2,'白名单状态迁移并关闭']],failure:'幂等键、唯一索引和事件 Inbox 防重复；状态迁移需 expectedVersion；作业票未批准不得进入作业状态；验收人与整改人按规则分离。'},
 {id:'seq-energy',ctx:'energy',name:'计量读数复核、账单审核与锁账',actors:['遥测 / 巡检来源','计量服务','账单服务','核算员','审核员','差异处理人'],rows:[[0,1,'提交读数与来源、质量码'],[1,1,'校验表计检定与异常规则'],[1,2,'仅有效读数进入核算输入'],[2,3,'提交账单核算'],[3,2,'保存公式与数据快照'],[2,4,'审核并校验四权互斥'],[2,5,'处理差异并执行分摊'],[2,2,'锁账；保留历史版本']],failure:'检定过期读数禁止结算；账单审核角色须与核算、读数复核、差异处理人互斥；账期冻结后不覆盖历史。'}
]
export const useCases=[
 {id:'AT-01',actor:'运行值班员',goal:'识别不完整运行数据',ctx:'asset',aggregate:'agg-telemetry',api:'GET /api/iot/points/{tag}/history',event:'TelemetryNormalized',table:'iot_ts_data',given:'查询区间存在缺失点，质量码非零占比超过规则阈值',when:'运行人员查看测点历史与总览',then:'返回 dataComplete=false 与质量码；图表显式标识缺失区间，不填 0、不连直线',decision:'数据完整且质量合格？',yes:'展示可信数据与正常状态',no:'提示数据不完整并保留异常点',branchYes:'是',branchNo:'否',sequenceId:'seq-asset'},
 {id:'AT-02',actor:'运行值班员 / 工单服务',goal:'同一告警只创建一张在途工单',ctx:'maintenance',aggregate:'agg-workorder',api:'POST /api/workorders/{id}/dispatch',event:'WorkOrderOpened',table:'work_order',given:'同租户同资产同类型已有在途工单',when:'相同告警再次请求转单',then:'拒绝重复创建并返回既有工单号；不重复发布 WorkOrderOpened',decision:'存在在途单？',yes:'返回已存在工单',no:'创建新工单',branchYes:'存在',branchNo:'不存在',sequenceId:'seq-maint'},
 {id:'AT-03',actor:'安全管理员 / 作业负责人',goal:'无有效许可和气检时禁止开工',ctx:'maintenance',aggregate:'agg-permit',api:'POST /api/permits',event:'HazardRaised',table:'permit_gas_test',given:'作业票尚未批准或气体检测超出有效窗口',when:'负责人尝试将工单转入作业中',then:'拒绝状态迁移并提示缺失条件，记录审计，不记录开工事实',decision:'许可、人员资质和气检均有效？',yes:'允许进入作业状态',no:'阻止开工并说明缺项',branchYes:'全部有效',branchNo:'存在缺项',sequenceId:'seq-maint'},
 {id:'AT-04',actor:'抄表复核员 / 核算员',goal:'异常或检定过期读数不得进入账单',ctx:'energy',aggregate:'agg-meter',api:'POST /api/meters/{id}/readings',event:'MeterReadingAccepted',table:'meter_anomaly',given:'读数倒走或计量器具检定已过期',when:'提交账单核算',then:'该读数被阻断或要求复核，账单不纳入无效读数且保留原因',decision:'读数有效且检定在有效期？',yes:'进入核算输入',no:'阻断并进入异常复核',branchYes:'有效',branchNo:'无效 / 待复核',sequenceId:'seq-energy'},
 {id:'AT-05',actor:'核算员 / 审核员 / 差异处理人',goal:'账单职责分离并锁定核算结果',ctx:'energy',aggregate:'agg-bill',api:'POST /api/bills/{id}/audit',event:'BillSettled',table:'energy_bill',given:'账单已完成核算；申请审核人与核算人相同',when:'审核员提交审核通过',then:'审核被拒绝且账单不进入已审核/已锁账；保留原账单版本和审计记录',decision:'四类责任角色相互独立？',yes:'审核通过并继续分摊锁账',no:'拒绝审核并记录原因',branchYes:'互斥',branchNo:'角色冲突',sequenceId:'seq-energy'},
 {id:'AT-06',actor:'碳核算员',goal:'碳结果追溯到活动数据和因子版本',ctx:'energy',aggregate:'agg-carbon',api:'GET /api/metrics/{code}',event:'CarbonCalculated',table:'carbon_factor',given:'相同因子代码的有效期存在重叠版本',when:'核算员发布因子并重新计算历史期间',then:'禁止重叠因子生效；已核算历史结果保留原 factorVersion，不被静默覆盖',decision:'因子有效期唯一且来源完整？',yes:'按指定版本核算并留存引用',no:'阻止发布 / 核算并显示冲突',branchYes:'唯一',branchNo:'重叠或来源缺失',sequenceId:'seq-energy'}
]
export const goals=[
 {id:'UC-01',name:'运行异常闭环',actor:'运行值班员 / 维护人员',cases:['AT-01','AT-02']},
 {id:'UC-02',name:'执行安全作业',actor:'作业负责人 / 安全管理员',cases:['AT-03']},
 {id:'UC-03',name:'核算能耗账单',actor:'抄表复核员 / 核算员 / 审核员',cases:['AT-04','AT-05']},
 {id:'UC-04',name:'完成碳核算',actor:'碳核算员',cases:['AT-06']}
]
export const pbcLabels=Object.fromEntries(contexts.map(c=>[c.id,c.name]))
