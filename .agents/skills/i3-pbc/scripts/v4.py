"""向新工程安装独立的 Spec Kit 和显式选择的集成。"""
import json
import shutil
import hashlib

def dump(file,value):
    file.parent.mkdir(parents=True, exist_ok=True)
    file.write_text(json.dumps(value,ensure_ascii=False,indent=2)+'\n')

def change(path,old,new):
    text=path.read_text()
    if text.count(old)!=1:
        raise ValueError('模板入口变化 '+str(path))
    path.write_text(text.replace(old,new))

def extend(root,out,spec,data):
    for f in sorted((root/'bundle').rglob('*')):
        if f.is_file() and f.name!='.DS_Store':
            dest=out/f.relative_to(root/'bundle')
            dest.parent.mkdir(parents=True,exist_ok=True)
            shutil.copy(f,dest.with_suffix('') if dest.suffix=='.tmpl' else dest)
    skills=sorted(out.glob('.agents/skills/speckit-*/SKILL.md'))
    if len(skills)!=10 or len(list(out.glob('.agents/skills/i3-pbc*/SKILL.md')))!=8:
        raise ValueError('请完整安装八个 i3-pbc 技能及 bundle')
    dump(out/'.specify/integrations/codex.manifest.json',dict(integration='codex',version='0.12.3.dev0',
        files={str(f.relative_to(out)):hashlib.sha256(f.read_bytes()).hexdigest() for f in skills}))
    catalog=dict(apiVersion='i3/v1',kind='IntegrationCatalog',pbc=spec['slug'],
        infrastructure=[data['persistenceProvider'],'dapr.state.cache']+(['dapr.pubsub.events'] if spec['writers'] else []),
        dependencies=[])
    bindings={}
    feature='001-'+data['module']
    if spec.get('integrationProfile'):
        feature='002-project-approval'
        source=root/'extensions/approval'
        shutil.copytree(source,out,dirs_exist_ok=True,ignore=shutil.ignore_patterns('__pycache__','.DS_Store'))
        approval(out,catalog,bindings,data['dbVendor'])
    dump(out/'.specify/feature.json',{'feature_directory':'specs/'+feature})
    dump(out/'integrations.yaml',catalog)
    dump(out/'deploy/bindings/local/integrations.yaml',dict(environment='local',bindings=bindings))

def approval(out,catalog,bindings,vendor):
    src='backend/src/main/java/pbc/'
    catalog['dependencies'].append(dict(id='approval',name='企业立项审批（示例协议）',owner='项目团队',
        capability='project-approval',direction='bidirectional',protocol='rest-webhook',required=True,
        contract='contracts/external/approval/openapi.json',mapping='contracts/external/approval/mapping.yaml',
        webhook='contracts/webhooks/approval.json',binding='approval',version='1.0.0',
        port=src+'modules/project/port/ApprovalPort.java',
        adapter=src+'integrations/approval/http/HttpApprovalAdapter.java',
        callback=src+'integrations/approval/http/ApprovalWebhook.java',
        verification='tests/contracts/approval.py',status='implemented',
        idempotency='requestId',failure='保留 SENDING，同号重试，冲突终态人工核查'))
    bindings['approval']=dict(provider='mock',endpoint='http://oa:8090',credentialRef='OA_TOKEN',timeoutMs=5000)
    change(out/'compose.yaml','services:\n  '+vendor+':', '''services:\n  oa:
    image: python:3.13-slim
    command: [python, -B, /mock.py]
    volumes: ["./tests/mocks/oa.py:/mock.py:ro"]
    environment:
      OA_TOKEN: ${OA_TOKEN:?set OA_TOKEN}
  '''+vendor+':')
    change(out/'compose.yaml','      ADDR:', '''      OA_ENABLED: "true"
      OA_URL: http://oa:8090
      OA_TOKEN: ${OA_TOKEN:?set OA_TOKEN}
      ADDR:''')
    change(out/'RUN.md','export PBC_DATA_MODE=fixtures','export OA_TOKEN=$(openssl rand -hex 32)\nexport PBC_DATA_MODE=fixtures')
    change(out/'RUN.md','node tests/e2e/verify.cjs','node tests/e2e/verify.cjs\npython3 tests/contracts/approval.py')
    change(out/'RUN.md','unset PASS','unset OA_TOKEN PASS')
    change(out/'pbc.yaml','specification: specs/001-project/spec.md','specification: specs/002-project-approval/spec.md')
    f=out/'frontend/src/modules/project'
    view=f/'views/ProjectList.vue'
    change(view,'import Grid',"""import ApprovalPanel from '../components/ApprovalPanel.vue'
import Grid""")
    change(view,'          <button @click="dialog?.close()">关闭', '''          <ApprovalPanel :key="selected.id" :id="selected.id" :writable="writable" />
          <button @click="dialog?.close()">关闭''')
    with (f/'api/projectApi.ts').open('a') as api:
        api.write("""
export async function approval(id:string,submit:boolean) {
  return (await request(path+'/'+encodeURIComponent(id)+'/approval',submit ? {} : undefined)).json()
}
""")
    p=out/'contracts/openapi/api.json'
    api=json.loads(p.read_text())
    schema={'type':'object','required':['requestId','status'],'properties':{
        'requestId':{'type':'string','nullable':True,'format':'uuid'},
        'status':{'type':'string','enum':['NEW','SENDING','PENDING','APPROVED','REJECTED']}}}
    def body(s):
        return {'content':{'application/json':{'schema':s}}}
    path={'parameters':[dict(name='id',required=True,**{'in':'path','schema':{'type':'string'}})]}
    for method in ['get','post']:
        path[method]={'responses':{'200':{'description':'本地审批状态',**body(schema)},
            '403':{'description':'无权限'},'404':{'description':'不可见'}}}
    path['post']['requestBody']=body({'type':'object'})
    path['post']['responses']['502']={'description':'同号重试'}
    api['paths']['/api/projects/{id}/approval']=path
    dump(p,api)
    def contract(file,route,fields,codes):
        request={'type':'object','required':list(fields),'properties':fields}
        op={'requestBody':{'required':True,**body(request)},'responses':{str(k):{'description':v} for k,v in codes.items()}}
        if route=='/requests':
            op['parameters']=[{'in':'header','name':'Idempotency-Key','required':True,'schema':fields['requestId']}]
        dump(out/file,dict(openapi='3.0.3',info=dict(title=route,version='1.0.0'),paths={route:{'post':op}},
            components={'securitySchemes':{'token':{'type':'http','scheme':'bearer'}}},security=[{'token':[]}]))
    uid=dict(type='string',format='uuid')
    contract('contracts/external/approval/openapi.json','/requests',
        dict(requestId=uid,projectId=dict(type='string'),subject=dict(type='string')),{202:'受理',403:'认证失败',409:'重复号内容冲突'})
    contract('contracts/webhooks/approval.json','/webhooks/approval',
        dict(requestId=uid,status=dict(type='string',enum=['APPROVED','REJECTED'])),
        {204:'完成或相同结果',400:'未知状态',403:'认证失败',404:'未知单号',409:'终态冲突'})
    dump(out/'contracts/external/approval/mapping.yaml',
        dict(requestId='project_approval.request_id',projectId='project.id',subject='project.name',
             status={'APPROVED':'APPROVED','REJECTED':'REJECTED'}))
    change(out/'RUN.md','python3 tests/contracts/approval.py','python3 tests/contracts/approval.py\nnode tests/contracts/approval.cjs')
    change(out/'deploy/kubernetes/base/workload.yaml','            - name: ADDR','''            - name: OA_ENABLED
              value: "true"
            - name: OA_URL
              valueFrom:
                secretKeyRef: {name: projects-approval, key: url}
            - name: OA_TOKEN
              valueFrom:
                secretKeyRef: {name: projects-approval, key: token}
            - name: ADDR''')
    with (out/'docs/integrations/README.md').open('a') as guide:
        guide.write("""
## 立项审批 approval
本地独立 Python 服务模拟企业 OA，使用示例协议，未对应任何真实厂商。进入项目详情，点击提交审批，约两秒后刷新审批。仅一轮审批，项目阶段由业务维护。tests/contracts/approval.py 使用 A，浏览器脚本使用 C。请在新 fixtures 库首次运行。
- 出站由 ApprovalPort 调用 HTTP 适配器，POST /requests，连接 2 秒、读取 5 秒。超时保留 SENDING，通过同号重试确认。模拟服务去重保存在内存中。
- 入站 POST /webhooks/approval，Bearer 认证。相同终态可重放，冲突需人工处理。GET /api/projects/{id}/approval 查询本地状态，丢失回调未自动对账。
- 客户集群必须设置 projects-approval Secret 的 url 和 token，配置与本地 Compose 独立。启用前确认 HTTPS、独立凭据、签名、回调地址、补偿和供应商契约，执行 V004 迁移。生产联调 Unknown。
""")
    with (out/'README.md').open('a') as f:
        f.write('\n[立项审批规格](specs/002-project-approval/spec.md) · [OA 请求](contracts/external/approval/openapi.json) · [回调](contracts/webhooks/approval.json) · [验证脚本](tests/contracts/approval.py)\n')
