"""从同一组字段和验收用例派生对外契约与可追踪的交付文档。"""
import json


def emit(spec, out):
    def write(path, obj):
        dst = out / path
        dst.parent.mkdir(parents=True, exist_ok=True)
        dst.write_text(json.dumps(obj, ensure_ascii=False, indent=2)+'\n', encoding='utf8')

    # 同一组初始验收材料派生两份独立维护的数据文件，均不进应用包。
    dataset = {key:spec[key] for key in ['scopes','cases','fixtures'] if key in spec}
    write('database/demo/dataset.json',dataset)
    write('database/fixtures/dataset.json',dataset)

    def ref(name):
        return {'$ref': '#/components/schemas/'+name}

    def response(schema):
        return dict(description='成功',content={'application/json':{'schema':schema}})

    def parameter(name, **schema):
        return {'name':name,'in':'query','schema':schema}

    def obj(fields):
        return dict(type='object', required=list(fields), properties=fields, additionalProperties=False)

    text = {'type':'string'}
    props = {}
    for n, label, kind in spec['fields']:
        field = dict(title=label,type='string',minLength=1,maxLength=200)
        if kind=='int':
            lo,hi = spec.get('ranges',{}).get(n,[-2147483648,2147483647])
            field = dict(title=label,type='integer',format='int32',minimum=lo,maximum=hi)
        props[n] = field
    item = obj({'id':text,**props})
    schemas = dict(Item=item,Login=obj(dict(username=text,password=dict(type='string',format='password'))),
                   Row=obj(dict(item=ref('Item'),scopeName=text)),
                   Page=obj(dict(rows=dict(type='array',items=ref('Row')),total=dict(type='integer',format='int64'),
                                 sum=dict(type='integer',format='int64',nullable=True))))
    write('contracts/schemas/item.json',item)
    forbidden = {'403':dict(description='未登录或权限不足')}
    invalid = {'400':dict(description='请求无效')}
    base = '/api/'+spec['slug']
    page = response(ref('Page'))
    page['headers'] = {'X-Can-Create':{'schema':{'type':'boolean'}}}
    paths = {
        **{path: {'get':dict(responses={'200':dict(description='当前请求身份与追踪信息'),
                                        '403':dict(description='未登录')})}
           for path in ('/api/security/context','/api/session')},
        '/api/i3-session/login':{'post':dict(security=[], requestBody=dict(required=True,content={
            'application/json':{'schema':ref('Login')}}),responses={'204':dict(description='建立会话'),**forbidden})},
        '/api/i3-session/logout':{'post':dict(responses={'204':dict(description='结束会话')})},
        base:{'get':dict(parameters=[
            parameter('q',type='string',maxLength=100),parameter('page',type='integer',minimum=1,default=1),
            parameter('size',type='integer',minimum=1,maximum=100,default=10),
            parameter('sort',type='string',enum=['id',*props],default='id'),
            parameter('desc',type='boolean',default=False)],
            responses={'200':page,**invalid,**forbidden})},
        base+'/{id}':{'get':dict(parameters=[{'name':'id','in':'path','required':True,'schema':text}],
                          responses={'200':response(ref('Item')),'404':dict(description='记录不存在或不可见'),**forbidden})}}
    if spec['writers']:
        schemas['Create'] = obj(props)
        paths[base]['post'] = dict(requestBody=dict(required=True,content={'application/json':{'schema':ref('Create')}}),
                                    responses={'201':response(ref('Item')),**invalid,**forbidden})
        if spec.get('unique'):
            paths[base]['post']['responses']['409'] = dict(description=spec['unique']+' 已存在')
        write('contracts/events/'+spec['slug']+'.created.json',obj(dict(eventId=text,id=text)))
    cookie = {'type':'apiKey','in':'cookie','name':'PBC_biz_'+spec['slug'].replace('-','_')}
    write('contracts/openapi/api.json',dict(openapi='3.0.3',info=dict(title=spec['title'],version='0.1.0'),
        paths=paths,components=dict(schemas=schemas,securitySchemes=dict(session=cookie)),security=[dict(session=[])]))

    def doc(path, title, lines):
        file = out / path
        file.parent.mkdir(parents=True,exist_ok=True)
        file.write_text('# '+title+'\n\n'+'\n'.join(lines)+'\n',encoding='utf8')

    doc('docs/database/data-dictionary.md',spec['title']+'字段',[
        '| API 字段 | 名称 | 表列 | 类型 | 约束 |','|---|---|---|---|---|',
        *[f"| {n} | {t} | f_{n.lower()} | {k} | {spec.get('ranges',{}).get(n,'必填')} |" for n,t,k in spec['fields']]])
    doc('docs/acceptance/traceability.md',spec['story']+' 验收预期',[
        '以下为输入预期。运行测试后单独记录结果。','',
        '| 编号 | 本地账号 | 服务端角色 | 范围 | 可见 ID（升序） | Java 用例 |',
        '|---|---|---|---|---|---|',
        *[f"| {ac} | case{i} | {r} | {scope} | {', '.join(ids) or '空'} | acceptance{i} |"
          for i,(ac,r,scope,ids) in enumerate(spec['cases'],1)],'',
        '浏览器入口为 tests/e2e/verify.cjs。核对数据库返回、页面字段、范围标签以及越权详情。'])
    doc('docs/requirements/PRD.md',spec['title']+' · '+spec['story'],[
        '按服务端会话查看、搜索、排序并分页面展示记录。权限范围由账号管理方提供。','',
        *[f"- {r} 可查看{'全部' if scope=='all' else '所属范围的'}记录，{'可在所属范围新增' if r in spec['writers'] else '只读'}。"
          for r,scope in spec['roles'].items()],'',
        ('合计字段为 '+spec['summary']+'，统计所有符合权限和搜索条件的记录。') if spec.get('summary') else '返回匹配条数。',
        '示例输入与验收数据见 pbc.json。'])
