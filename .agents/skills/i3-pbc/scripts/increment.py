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


def aggregate(base, op):
    from database import constraints
    require('access: mybatis-plus' in base['pbc.yaml'] and 'provider: postgresql16' in base['pbc.yaml'],
            '需要 PostgreSQL V5 基线')
    lock = migration_hashes(base, 'postgresql')
    require(lock and lock == json.loads(base[LOCK]), '迁移清单不匹配')
    versions = [re.fullmatch(r'(?:postgresql/)?V(\d+)__[a-zA-Z0-9_]+\.sql', k) for k in lock]
    require(all(versions), '无效迁移文件名')
    numbers = [int(m[1]) for m in versions]
    require(min(numbers) > 0 and len(set(numbers)) == len(numbers), '迁移序号无效或冲突')
    version = max(numbers)
    reserved = set(('class package enum record void int long boolean float byte char short double return '
                    'new default static final import private protected public extends implements interface '
                    'true false null this super break continue do for switch if else while assert try catch '
                    'throw throws finally abstract synchronized transient volatile native strictfp const goto '
                    'instanceof clone finalize getClass hashCode notify notifyAll toString wait').split())
    manifest = base['pbc.yaml']
    match = re.search(r'^modules: (\[.*\])\r?$', manifest, re.M)
    require(match, '缺少模块清单')
    modules = json.loads(match[1])
    patch = {}
    api = json.loads(base[API])
    items = op.get('aggregates', op.get('entities', [op]))
    require(isinstance(items, list) and items, '缺少实体')
    for item in items:
        spec = {**op, **item}
        mod, entity, table, route = (spec[k] for k in ('module', 'entity', 'table', 'apiPrefix'))
        require(spec.get('database', 'postgresql') == 'postgresql' and
                re.fullmatch('[a-z][a-z0-9_]{0,62}', mod) and mod not in reserved
                and re.fullmatch('[A-Z][a-zA-Z0-9]{0,62}', entity)
                and entity not in ('String', 'Long', 'Integer', 'Boolean', 'BigDecimal', 'List', 'SecurityContext')
                and re.fullmatch('biz_[a-z][a-z0-9_]{0,58}', table)
                and re.fullmatch('/api(/[a-zA-Z0-9_-]+)+', route), '非法聚合定义')
        require(not any(re.search(r'(?i)\bcreate\s+table\s+(?:if not exists\s+)?'+table+r'\b', body)
                        for path, body in {**base, **patch}.items() if path.endswith('.sql')), '表已存在')
        if mod not in modules:
            modules.append(mod)
        pkg = 'pbc.modules.'+mod
        folder = JAVA+'modules/'+mod+'/'
        columns = {'id', 'tenant_id', 'deleted_at', 'scope_key', 'created_at'}
        names = reserved | {'id', 'tenantId', 'deletedAt', 'scopeKey', 'createdAt'}
        ddl = ["tenant_id VARCHAR(64) NOT NULL DEFAULT 'default'", "id VARCHAR(64) PRIMARY KEY",
               "scope_key VARCHAR(128) NOT NULL", "created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP",
               "deleted_at TIMESTAMP WITH TIME ZONE"]
        fields = []
        require(spec['fields'] and spec['operations'], '缺少字段或操作')
        for f in spec['fields']:
            name, col, sql, java = (f[k] for k in ('name', 'column', 'sqlType', 'javaType'))
            require(re.fullmatch('[a-z][a-zA-Z0-9]*', name) and name not in names and
                    re.fullmatch('[a-z][a-z0-9_]{0,62}', col) and col not in columns and
                    re.fullmatch(r'VARCHAR\(\d+\)|NUMERIC\(\d+,\d+\)|TEXT|INTEGER|BIGINT|BOOLEAN|DATE|TIMESTAMPTZ', sql)
                    and java in ('String', 'BigDecimal', 'Integer', 'Long', 'Boolean', 'LocalDate', 'OffsetDateTime')
                    and isinstance(f.get('nullable', True), bool), '字段无效')
            names.add(name)
            columns.add(col)
            definition = col+' '+sql.replace('TIMESTAMPTZ', 'TIMESTAMP WITH TIME ZONE')+('' if f.get('nullable', True) else ' NOT NULL')
            if 'default' in f:
                require(re.fullmatch(r"'[a-zA-Z0-9_ -]*'|-?\d+(\.\d+)?|TRUE|FALSE", str(f['default'])), '默认值非法')
                definition += ' DEFAULT '+str(f['default'])
            ddl.append(definition)
            fields.append(f'    @TableField("{col}") public {java} {name};')
        version += 1
        patch[MIG+f'V{version:03d}__{table}.sql'] = f'CREATE TABLE {table} (\n    '+',\n    '.join(ddl)+'\n);\n'
        if spec.get('partialUniqueIndexes'):
            version += 1
            patch[f'database/migrations/postgresql/V{version:03d}__{table}_indexes.sql'] = constraints(
                dict(pgExtensions=[], partialUniqueIndexes=spec['partialUniqueIndexes']), table, columns)

        def source(layer, suffix, body):
            path = folder+layer+'/'+entity+suffix+'.java'
            require(path not in patch, '重复实体')
            patch[path] = f'package {pkg}.{layer};\n\n'+body

        source('domain', '', f"""import com.baomidou.mybatisplus.annotation.*;
import java.math.BigDecimal;
import java.time.*;

@TableName("{table}")
public class {entity} {{
    @TableId public String id;
    @TableField("tenant_id") public String tenantId;
    @TableField("scope_key") public String scopeKey;
{chr(10).join(fields)}
}}
""")
        source('mapper', 'Mapper', f"""import com.baomidou.mybatisplus.core.mapper.BaseMapper;
import org.apache.ibatis.annotations.Mapper;
import {pkg}.domain.{entity};

@Mapper
public interface {entity}Mapper extends BaseMapper<{entity}> {{}}
""")
        patch[f'backend/src/main/resources/mapper/{mod}/{entity}Mapper.xml'] = f"""<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE mapper PUBLIC "-//mybatis.org//DTD Mapper 3.0//EN" "https://mybatis.org/dtd/mybatis-3-mapper.dtd">
<mapper namespace="{pkg}.mapper.{entity}Mapper">
    <resultMap id="entity" type="{pkg}.domain.{entity}"><id column="id" property="id"/></resultMap>
</mapper>
"""
        # 只生成契约声明的路由。状态流转规则需由 Story 补齐，默认拒绝。
        dto = entity+'Dto'
        props = ', '.join(f['javaType']+' '+f['name'] for f in spec['fields'])
        values = ', '.join('row.'+f['name'] for f in spec['fields'])
        assignments = '\n'.join(f"        row.{f['name']} = data.{f['name']}();" for f in spec['fields']
                                if f['column'] != 'status' or 'transition' not in spec['operations'])
        writers = ', '.join(literal(role) for role in json.loads(base['pbc.json']).get('writers', []))
        source('dto', 'Dto', f"""import java.math.BigDecimal;
import java.time.*;

public record {dto}(String id, {props}) {{}}
""")
        policy = ''
        if 'transition' in spec['operations']:
            require(any(f['column'] == 'status' and f['javaType'] == 'String' for f in spec['fields']),
                    '流转操作需要 status 字段')
            edges = []
            for edge in spec.get('transitions', []):
                require(all(re.fullmatch('[A-Za-z0-9_]+', edge[k]) for k in ('from', 'to')), '非法状态')
                edges.append(literal(edge['from']+'->'+edge['to']))
            policy = f"""
    private int move(String id, String from, String to) {{
        var c = identity();
        if (c.roles().stream().noneMatch(List.<String>of({writers})::contains)
                || !List.<String>of({', '.join(edges)}).contains(from + "->" + to))
            throw new org.springframework.web.server.ResponseStatusException(org.springframework.http.HttpStatus.FORBIDDEN);
        return mapper.update(null, new com.baomidou.mybatisplus.core.conditions.update.UpdateWrapper<{entity}>()
            .eq("tenant_id", c.tenantId()).eq("scope_key", c.orgScope()).isNull("deleted_at")
            .eq("id", id).eq("status", from).set("status", to));
    }}
"""
        endpoints = {
            'list': ('get', '', f'List<{dto}> list()', 'mapper.selectList(scope()).stream().map(this::view).toList()'),
            'detail': ('get', '/{id}', f'{dto} detail(@PathVariable String id)', 'view(mapper.selectOne(scope().eq("id", id)))'),
            'create': ('post', '', f'int create(@RequestBody {dto} row)', 'insert(input(row))'),
            'update': ('put', '/{id}', f'int update(@PathVariable String id, @RequestBody {dto} row)', 'change(id, input(row))'),
            'transition': ('post', '/{id}/transition', 'int transition(@PathVariable String id, @RequestParam String from, @RequestParam String to)', 'move(id, from, to)')}
        methods, routes = [], []
        for action in spec['operations']:
            require(action in endpoints, '未知操作')
            verb, suffix, signature, expression = endpoints[action]
            path = api['paths'].setdefault(route+suffix, {})
            require(verb not in path, '重复接口')
            operation = dict(responses={'200': dict(description='OK')})
            if suffix:
                operation['parameters'] = [{'in': 'path', 'name': 'id', 'required': True, 'schema': {'type': 'string'}}]
            if action == 'transition':
                operation['parameters'].extend({'in': 'query', 'name': k, 'required': True, 'schema': {'type': 'string'}}
                                               for k in ('from', 'to'))
            path[verb] = operation
            args = ', '.join(re.findall(r' (id|row|from|to)\b', signature))
            plain = re.sub(r'@(PathVariable|RequestBody|RequestParam) ', '', signature)
            methods.append(f'    public {plain} {{ return {expression}; }}')
            routes.append(f'    @{verb.title()}Mapping("{suffix}")\n    public {signature} {{ return service.{action}({args}); }}')
        imports = f'import {pkg}.dto.{dto};\nimport java.util.List;\n'
        source('service', 'Service', imports+f"""import {pkg}.domain.{entity};
import {pkg}.mapper.{entity}Mapper;
import pbc.infrastructure.security.*;
import com.baomidou.mybatisplus.core.conditions.query.QueryWrapper;
import org.springframework.stereotype.Service;

@Service
public class {entity}Service {{
    private final {entity}Mapper mapper;
    public {entity}Service({entity}Mapper mapper) {{ this.mapper = mapper; }}
    private SecurityContext identity() {{
        var c = SecurityContextHolder.current();
        if (c == null || c.userId().isBlank() || c.tenantId().isBlank() || c.orgScope().isBlank())
            throw new SecurityException();
        return c;
    }}
    private QueryWrapper<{entity}> scope() {{
        var c = identity();
        return new QueryWrapper<{entity}>().eq("tenant_id", c.tenantId()).eq("scope_key", c.orgScope()).isNull("deleted_at");
    }}
    private {dto} view({entity} row) {{
        return row == null ? null : new {dto}(row.id, {values});
    }}
    private {entity} input({dto} data) {{
        if (identity().roles().stream().noneMatch(List.<String>of({writers})::contains))
            throw new SecurityException();
        var row = new {entity}();
{assignments}
        return row;
    }}
    private int insert({entity} row) {{
        var c = identity();
        row.id = java.util.UUID.randomUUID().toString();
        row.tenantId = c.tenantId();
        row.scopeKey = c.orgScope();
        return mapper.insert(row);
    }}
    private int change(String id, {entity} row) {{
        row.id = null;
        row.tenantId = null;
        row.scopeKey = null;
        return mapper.update(row, scope().eq("id", id));
    }}
{policy}{chr(10).join(methods)}
}}
""")
        source('controller', 'Controller', imports+f"""import {pkg}.service.{entity}Service;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("{route}")
public class {entity}Controller {{
    private final {entity}Service service;
    public {entity}Controller({entity}Service service) {{ this.service = service; }}
{chr(10).join(routes)}
}}
""")
        patch[f'backend/src/test/java/pbc/modules/{mod}/{entity}Test.java'] = f"""package {pkg};

import {pkg}.domain.{entity};
import com.baomidou.mybatisplus.annotation.TableName;
import org.junit.jupiter.api.Test;
import static org.junit.jupiter.api.Assertions.assertEquals;

class {entity}Test {{
    @Test void tableMapping() {{
        assertEquals("{table}", {entity}.class.getAnnotation(TableName.class).value());
    }}
}}
"""
    require(not set(patch).intersection(base), '禁止覆盖已有文件')
    patch['pbc.yaml'] = manifest[:match.start(1)]+literal(modules)+manifest[match.end(1):]
    patch[API] = dump(api)
    patch[LOCK] = dump(migration_hashes({**base, **patch}, 'postgresql'))
    return patch


def apply(base, op):
    if op.get('operation') in ('aggregate', 'module'):
        return aggregate(base, op)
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
    from pathlib import Path
    if len(sys.argv) == 1:
        request = json.load(sys.stdin)
        print(dump(apply(request['files'], request['contract'])))
    else:
        import argparse
        import os
        parser = argparse.ArgumentParser()
        parser.add_argument('--spec', required=True)
        parser.add_argument('--root', type=Path, default=Path.cwd())
        args = parser.parse_args()
        spec = json.load(sys.stdin) if args.spec == '-' else json.loads(Path(args.spec).read_text())
        require(spec.get('operation') in ('aggregate', 'module'), '仅限聚合增量')
        root = args.root.resolve()
        base = {}
        for folder, dirs, files in os.walk(root):
            dirs[:] = [d for d in dirs if d not in {'.git', 'node_modules', 'target', 'dist'}]
            for name in dirs+files:
                file = Path(folder)/name
                rel = file.relative_to(root).as_posix()
                require(not file.is_symlink(), '禁止链接 '+rel)
                if file.is_file():
                    needed = rel in ('pbc.yaml', 'pbc.json', API, LOCK) or rel.startswith('database/migrations/')
                    base[rel] = file.read_bytes().decode() if needed else ''
        for path, body in apply(base, spec).items():
            file = root/path
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_bytes(body.encode())
