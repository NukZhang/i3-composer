"""对已生成的文本编辑做一次有来源的长度收紧，保留旧迁移、用例和原计划。"""
import json
import hashlib
from generate import require, literal


def digest(body):
    return hashlib.sha256(body.encode()).hexdigest()


def dump(value):
    return json.dumps(value, ensure_ascii=False, indent=2) + '\n'


def amend(base, op, entry, folder, data):
    limit = op['maxLength']
    old = json.loads(base[folder+'story.json'])
    require(old == {k:v for k,v in op.items() if k != 'maxLength'}
            and type(limit) is int and 0 < limit < 200, '只能收紧原文本编辑长度')
    sample = old['case'][-1]
    require(sample.strip() == sample and len(sample.encode('utf-16-le')) // 2 <= limit,
            '既有验收样例不符合新约束，请先核对')
    require(op['name'] in [n.lower() for n, _, k in json.loads(base['pbc.json'])['fields'] if k == 'text'],
            '请核对原文本字段')
    plan = json.loads(base[folder+'plan.json'])
    require(plan['test'] == entry['test'], '原验收记录不符')
    module = data['module']
    table = data['table']
    api_path = 'contracts/openapi/api.json'
    name = data['entity'] + ''.join(x.capitalize() for x in op['name'].split('_')) + 'Change'
    controller = f'backend/src/main/java/pbc/modules/{module}/controller/{name}Controller.java'
    panel = f'frontend/src/modules/{module}/components/{name}.vue'
    test = f'backend/src/test/java/pbc/{name}Test.java'
    patch = {}

    def update(path, anchor, text):
        require(digest(base[path]) == plan['changes'][path]['after'] and base[path].count(anchor) == 1,
                '文件已发生变更，请人工合并 '+path)
        patch[path] = base[path].replace(anchor,text)

    update(controller, '@Size(max=200) String value) {}',
           '@Size(max='+str(limit)+''') String value) {
    public Input { if (value != null) value = value.strip(); }
  }''')
    update(panel, 'maxlength="200" min="0"', 'maxlength="'+str(limit)+'"')
    api = json.loads(base[api_path])
    field = api['paths'][entry['path']]['post']['requestBody']['content']['application/json']['schema']['properties']['value']
    require(field.get('maxLength')==200, '编辑原始契约已变化')
    field.update(maxLength=limit, description='去除首尾空白后必填')
    patch[api_path]=dump(api)
    config = 'backend/src/main/resources/application.yml'
    yaml = base[config]
    if '  shutdown: graceful' not in yaml:
        require('shutdown:' not in yaml and 'timeout-per-shutdown-phase' not in yaml, '请核对定制停机配置')
        require(yaml.count('server:\n')==1 and yaml.count('spring:\n')==1,'无法定位服务配置')
        patch[config]=yaml.replace('server:\n','server:\n  shutdown: graceful\n').replace(
            'spring:\n','spring:\n  lifecycle.timeout-per-shutdown-phase: 30s\n')
    query='SELECT f_'+op['name']+' FROM '+table+' WHERE id=?'
    key=literal(op['case'][3])
    before='    String body = '
    testcase='''    String before = db.queryForObject("@sql", String.class, @id);
    var json = new com.fasterxml.jackson.databind.ObjectMapper();
    for (String bad : java.util.List.of("", "   ", "a".repeat(@limit + 1))) {
      http.perform(post(route,@id).session(session).contentType("application/json")
          .content(json.writeValueAsString(java.util.Map.of("value", bad))))
          .andExpect(status().isBadRequest());
    }
    assertEquals(before, db.queryForObject("@sql", String.class, @id));
    assertEquals(0, db.queryForObject("SELECT COUNT(*) FROM pbc_outbox", Integer.class));
'''.replace('@sql',query).replace('@id',key).replace('@limit',str(limit))
    marker = before+literal(literal(dict(value=op['case'][-1])))+';'
    update(test,marker,testcase+before+literal(literal(dict(value=' '+op['case'][-1]+' ')))+';')
    patch[folder+'story.json']=dump(op)
    patch[folder+'amendment.json']=dump(dict(previous=old,changes={
        k:dict(before=digest(base[k]),after=digest(b)) for k,b in patch.items()}))
    return patch
