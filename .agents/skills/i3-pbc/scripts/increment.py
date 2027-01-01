"""读取冻结的文件映射，输出增量文件。绝不执行基线中的脚本。"""
import datetime
import hashlib
import json
import re
import sys

from values import strengthen
from generate import ROOT, context, label, literal, require

JAVA = 'backend/src/main/java/pbc/'
MIG = 'database/migrations/common/'
LOCK = 'database/migrations.lock.json'
INDEX = 'docs/story-index.json'
API = 'contracts/openapi/api.json'


def dump(value):
    return json.dumps(value, ensure_ascii=False, indent=2) + '\n'


def digest(body):
    return hashlib.sha256(body.encode()).hexdigest()


def migration_hashes(base, vendor):
    root = 'database/migrations/'
    return {path.removeprefix(root).removeprefix('common/'): digest(body)
            for path, body in base.items() if path.startswith((MIG, root+vendor+'/'))}


def apply(base, op):
    spec = json.loads(base['pbc.json'])
    data = context({k: v for k, v in spec.items() if k != 'integrationProfile'})
    require(set(op) - {'maxLength'} == set('story dependsOn title mode operation name version case'.split()), '增量契约字段不匹配')
    story, name, kind = op['story'], op['name'], op['operation']
    require(re.fullmatch('[A-Z][A-Z0-9]*-[0-9]{1,8}', story) and label(op['title']), 'Story 编号或标题无效')
    require(re.fullmatch('[a-z][a-z0-9_]{1,25}', name) and not name.endswith('_'), '资源名无效')
    require(kind in ('edit', 'date', 'member', 'amount'), '不支持的操作，请单独设计')
    child = kind in ('member', 'amount')
    require(op['mode'] == ('extend' if child else 'modify'), '操作和模式不匹配')
    index = json.loads(base.get(INDEX, '{}'))
    history = [spec['story'], *index]
    if 'maxLength' in op:
        from amend import amend
        require(kind == 'edit', 'maxLength 仅适用于文本编辑')
        # 首次提交也可显式指定上限。复用同一段校验逻辑，不重新执行已经落地的 SQL。
        initial = {}
        if story not in index:
            initial = apply(base, {k:v for k,v in op.items() if k != 'maxLength'})
            base = {**base, **initial}
            index = json.loads(base[INDEX])
        require(list(index)[-1] == story, '仅支持最近一次文本编辑的校验整改')
        folder = f"specs/{int(story.split('-')[1]):03d}-{name}/"
        require(folder+'amendment.json' not in base, '该整改已执行')
        require(json.loads(base[LOCK]) == migration_hashes(base, data["dbVendor"]),
                '迁移清单不匹配')
        initial.update(amend(base, op, index[story], folder, data))
        initial[INDEX] = base[INDEX]
        return initial
    if story in index and kind in ('amount', 'date'):
        # 仅升级同一份冻结输入的旧模板。禁止覆盖后续 Story、手改文件或再次执行迁移。
        folder = f"specs/{int(story.split('-')[1]):03d}-{name}/"
        require(list(index)[-1] == story and json.loads(base[folder+'story.json']) == op,
                '只能升级当前 Story 的原始契约')
        plan = json.loads(base[folder+'plan.json'])
        require(folder+'values-upgrade.json' not in base, '已经升级过当前契约')
        require(json.loads(base[LOCK]) == migration_hashes(base, data["dbVendor"]),
                '迁移清单不匹配')
        updated = base.copy()
        paths = strengthen(updated,op,data)
        for path in paths:
            require(plan['changes'][path]['after']==digest(base[path]), '文件已有改动 '+path)
        patch = {path:updated[path] for path in paths}
        patch[folder+'values-upgrade.json'] = dump({k:dict(before=digest(base[k]), after=digest(patch[k])) for k in paths})
        patch[INDEX] = base[INDEX]
        return patch
    require(story not in index, '该 Story 已生成，禁止重复执行。文本编辑如需收紧上限，请在原 AT 契约指定 maxLength 后重试')
    require(story not in history and op['dependsOn'] and isinstance(op['dependsOn'], list)
            and set(op['dependsOn']) <= set(history), '重复 Story 或前置 Story 未交付')
    require(not any(i['name'] == name for i in index.values()), '增量资源已存在')
    fields = {n.lower(): k for n, _, k in spec['fields']}
    if kind == 'edit':
        require(fields.get(name) == 'text' and spec.get('unique', '').lower() != name, '仅允许编辑非唯一文本字段')
    if kind == 'date':
        require(name not in fields, '不能覆盖原字段')
    module = data['module']
    target = name if child else module
    if child:
        require(re.fullmatch('[a-z][a-z0-9]+', name) and name not in ('class','package','import','new','default','public'),
                '模块名无效')
        require(not any(k.startswith(JAVA+'modules/'+name+'/') for k in base), '已有模块不能重建')
    writer, reader, area, visible, hidden, sample = op['case']
    areas = {f[0]: f[1] for f in spec['fixtures']}
    require(writer in spec['writers'] and spec['roles'][writer] == 'scope' and reader in spec['roles']
            and reader not in spec['writers'] and visible in areas and areas[visible] == area
            and hidden in areas and areas[hidden] != area, '须提供有效的本区写入、只读和跨区反例')
    if kind == 'amount':
        require(type(sample) is int and 0 <= sample <= 2147483647, '金额样例无效')
    elif kind == 'date':
        datetime.date.fromisoformat(sample)
    else:
        require(label(sample), '文本样例无效')
    patch = {}

    def add(path, body):
        require(path not in base and path not in patch, '新增文件已存在 '+path)
        patch[path] = body

    def replace(path, anchor, text):
        original = patch.get(path, base[path])
        require(original.count(anchor) == 1, '无法定位唯一修改点，需手工合并 '+path)
        patch[path] = original.replace(anchor, text)

    slug, entity, parent = data['slug'], data['entity'], data['table']
    mp = 'access: mybatis-plus' in base['pbc.yaml']
    require(mp or 'access: jdbc' in base['pbc.yaml'], '未识别数据访问方式')
    column = 'f_' + name
    table = 'biz_' + name if child else parent
    path = '/api/'+slug+'/{id}/'+name
    topic = slug+'.'+name+('.created' if child else '.updated')
    class_name = entity + ''.join(x.capitalize() for x in name.split('_')) + 'Change'
    version = op['version']
    require(re.fullmatch('[0-9]{14}', version), '使用冻结的 UTC 迁移版本')
    datetime.datetime.strptime(version, '%Y%m%d%H%M%S')
    lock = json.loads(base[LOCK])
    require(lock and lock == migration_hashes(base, data["dbVendor"]), '迁移清单不匹配')
    migrations = []
    if not index:
        migrations.append('ALTER TABLE pbc_outbox ADD COLUMN event_type VARCHAR(120) NULL;')
        relay = JAVA+'infrastructure/messaging/Outbox.java'
        replace(relay, 'SELECT event_id, entity_id FROM', 'SELECT event_id, entity_id, event_type FROM')
        replace(relay, 'dapr.publish(key, (String) row.get("entity_id"));', '''String type = (String) row.get("event_type");
        String id = (String) row.get("entity_id");
        if (type == null) dapr.publish(key, id);
        else dapr.publishChange(type, key, id);''')
        dapr = JAVA+'infrastructure/dapr/Dapr.java'
        anchor = '  public void publish(String eventId, String id) {'
        replace(dapr, anchor, '''  public void publishChange(String name, String eventId, String id) {
    if (!name.matches("[a-z0-9_-]+[.][a-z0-9_]+[.](created|updated)"))
      throw new IllegalArgumentException("未知事件类型");
    http.post().uri(topic.substring(0, topic.lastIndexOf('/') + 1) + name)
        .body(Map.of("eventId", eventId, "id", id)).retrieve().toBodilessEntity();
  }

''' + anchor)
        # 引入写入后绕过旧详情缓存。只插入新分支，保护自定义逻辑。
        service = JAVA+f'modules/{module}/service/{entity}QueryService.java'
        anchor = '    // 此模板仅支持新增。若引入转移或撤权，须先实现失效策略或取消详情缓存。'
        template = (ROOT/'assets/backend/src/main/java/pbc/modules/@@module@@/service/@@entity@@QueryService.java').read_text()
        old = anchor + template.split(anchor)[1].split('    return item;')[0] + '    return item;'
        old = re.sub(r'@@(\w+)@@', lambda m:data[m[1]], old)
        replace(service, old, f'    return repo.find(scope,id).map({entity}Mapper::response).orElseThrow();')
        replace('pbc.yaml', 'detailCache: {api: state, required: false}', 'detailCache: {enabled: false}')
    if child:
        sql_type = 'INT' if kind == 'amount' else 'VARCHAR(200)'
        migrations.append(f'''CREATE TABLE {table} (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  id VARCHAR(36) PRIMARY KEY,
  parent_id VARCHAR(36) NOT NULL,
  entry_value {sql_type} NOT NULL,
  FOREIGN KEY (parent_id) REFERENCES {parent}(id)
);
CREATE INDEX idx_{name}_parent ON {table}(parent_id);''')
        select = f'SELECT c.entry_value FROM {table} c JOIN {parent} p ON c.parent_id=p.id WHERE p.id=#{{id}} ORDER BY c.id'
        sql = f'INSERT INTO {table} (id,parent_id,entry_value) VALUES (#{{key}},#{{id}},#{{value}})'
        modules = [module]+[i['name'] for i in index.values() if i['mode']=='extend']
        replace('pbc.yaml','modules: '+literal(modules),'modules: '+literal(modules+[name]))
    else:
        if kind == 'date':
            migrations.append(f'ALTER TABLE {table} ADD COLUMN {column} DATE NULL;')
        select = f'SELECT {column} FROM {table} WHERE id=#{{id}} AND {column} IS NOT NULL'
        sql = f'UPDATE {table} SET {column}=#{{value}} WHERE id=#{{id}}'
    if migrations:
        require(int(version)>max(int(k.split("/")[-1][1:].split('__')[0]) for k in lock), '迁移版本落后或冲突')
        filename = f"V{version}__{story.replace('-','_')}_{name}.sql"
        body = '\n'.join(migrations)+'\n'
        add(MIG+filename, body)
        lock[filename] = digest(body)
        patch[LOCK] = dump(lock)
    java, constraint, input_type, schema = {
        'amount': ('Integer','@NotNull @Min(0)','number',dict(type='integer',minimum=0,maximum=2147483647)),
        'date': ('java.time.LocalDate','@NotNull','date',dict(type='string',format='date'))
    }.get(kind, ('String','@NotBlank @Size(max=200)','text',dict(type='string',maxLength=200)))
    render = dict(data, package='pbc.modules.'+target, type=class_name, path=path, java=java,
        title=op['title'], child=literal(child), constraint=constraint, topic=topic, command='insert' if child else 'update',
        result='java.lang.'+java if '.' not in java else java, select=select, sql=sql,
        jdbcSelect=select.replace('#{id}','?'), jdbcSave=re.sub(r'#\{\w+\}', '?', sql),
        args='key, id, value' if child else 'value, id', input=input_type, action='新增' if child else '保存',
        initial="''" if child else "body.values[0] ?? ''",
        total='values.stream().mapToLong(Integer::longValue).sum()' if kind=='amount' else 'null',
        assertTotal=f'.andExpect(jsonPath("$.total").value({sample}))' if kind=='amount' else '',
        writer=writer,reader=reader,area=area,id=visible,hidden=hidden,sample=literal(sample),
        payload=literal(literal(dict(value=sample))))

    def emit(source, dest):
        text = (ROOT/'incremental'/source).read_text()
        add(dest, re.sub(r'@@(\w+)@@',lambda m:render[m[1]],text))

    root = JAVA+'modules/'+target+'/'
    for unit in ('Controller','Service','Repository'):
        file = unit+'.java'
        emit('Legacy.java' if unit=='Repository' and not mp else file, root+unit.lower()+'/'+class_name+file)
    if mp:
        emit('Repository.xml',f'backend/src/main/resources/mapper/{target}/{class_name}Repository.xml')
    emit('Test.java',f'backend/src/test/java/pbc/{class_name}Test.java')
    emit('Panel.vue',f'frontend/src/modules/{target}/components/{class_name}.vue')
    view = f'frontend/src/modules/{module}/views/{entity}List.vue'
    anchor = '<script setup lang="ts">'
    replace(view,anchor,anchor+f"\nimport {class_name} from '../../{target}/components/{class_name}.vue'")
    anchor = '          <button @click="dialog?.close()">关闭</button>'
    replace(view, anchor, f'''          <{class_name} :key="selected.id + '-{name}'" :id="selected.id" :writable="writable"
            @saved="dialog?.close(); search()" />
''' + anchor)
    api = json.loads(base[API])
    require(path not in api['paths'], 'API 已存在')
    response = dict(description='当前值',content={'application/json':dict(schema=dict(type='object',properties={
        'values':dict(type='array',items=schema),'total':dict(type='integer',format='int64',nullable=True)}))})
    api['paths'][path] = dict(parameters=[{'in':'path','name':'id','required':True,'schema':{'type':'string'}}],
        get=dict(responses={'200':response,'404':dict(description='不可见')}),
        post=dict(responses={'200':response,'403':dict(description='禁止写入'),'404':dict(description='不可见')},
                  requestBody=dict(required=True,content={'application/json':dict(schema=dict(
                      type='object',required=['value'],properties=dict(value=schema)))})))
    patch[API] = dump(api)
    add('contracts/events/'+topic+'.json',dump(dict(topic=topic,required=['eventId','id'],id=parent)))
    test = 'pbc.'+class_name+'Test.acceptance'
    index[story] = dict(mode=op['mode'],name=name,table=table,topic=topic,test=test,path=path)
    patch[INDEX] = dump(index)
    folder = f"specs/{int(story.split('-')[1]):03d}-{name}/"
    add(folder+'story.json',dump(op))
    add(folder+'spec.md',f"# {story} {op['title']}\n\nGET / POST {path}。沿用父资源的数据范围和新增权限。\n")
    if kind in ('amount', 'date'):
        strengthen(patch,op,data)
    add(folder+'plan.json',dump(dict(regression=history,test=test,changes={
        k:dict(before=digest(base[k]) if k in base else None,after=digest(b)) for k,b in sorted(patch.items())})))
    return patch


if __name__ == '__main__':
    request = json.load(sys.stdin)
    print(dump(apply(request['files'],request['contract'])))
