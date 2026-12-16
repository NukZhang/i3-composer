"""增量值使用严格 JSON 类型。旧模板只在原计划摘要匹配时升级。"""
import json
import re
from generate import require, literal


def strengthen(files, op, data):
    name, kind = op['name'], op['operation']
    amount = kind == 'amount'
    module = name if amount else data['module']
    cls = data['entity'] + ''.join(x.capitalize() for x in name.split('_')) + 'Change'
    controller = f'backend/src/main/java/pbc/modules/{module}/controller/{cls}Controller.java'
    test = f'backend/src/test/java/pbc/{cls}Test.java'
    panel = f'frontend/src/modules/{module}/components/{cls}.vue'
    api_path = 'contracts/openapi/api.json'
    path = '/api/'+data['slug']+'/{id}/'+name
    error = 'INVALID_'+name.upper()+'_VALUE'
    target = 'Integer' if amount else 'java.time.LocalDate'
    validation = '''    if (!value.isIntegralNumber() || !value.canConvertToInt() || value.intValue() < 0)
      throw new IllegalArgumentException();
    return value.intValue();''' if amount else r'''    if (!value.isTextual() || !value.textValue().matches("[0-9]{4}-[0-9]{2}-[0-9]{2}"))
      throw new IllegalArgumentException();
    var day = java.time.LocalDate.parse(value.textValue());
    if (day.getYear() < 1000) throw new IllegalArgumentException();
    return day;'''
    dto = '''  private static final String @error = "@error";
  public record Input(@NotNull com.fasterxml.jackson.databind.JsonNode value) {}

  // 先检查 JSON 类型，防止小数被截断为整数、数组被解码为日期。
  private static @target parse(com.fasterxml.jackson.databind.JsonNode value) {
@validation
  }

  @ExceptionHandler({org.springframework.web.bind.MethodArgumentNotValidException.class,
      org.springframework.http.converter.HttpMessageNotReadableException.class,
      IllegalArgumentException.class, java.time.DateTimeException.class})
  @ResponseStatus(org.springframework.http.HttpStatus.BAD_REQUEST)
  public java.util.Map<String,String> invalid() {
    return java.util.Map.of("code", @error);
  }'''.replace('@error',error).replace('@target',target).replace('@validation',validation)
    original = files[controller]
    source, count = re.subn(r'  public record Input\(@NotNull (?:@Min\(0\) Integer|java.time.LocalDate) value\) \{\}',
                            lambda _: dto, original)
    require(count == 1 and original.count('service.save(id, body.value(),') == 1, '不是旧版值控制器')
    files[controller] = source.replace('service.save(id, body.value(),','service.save(id, parse(body.value()),')
    vue = files[panel]
    for anchor, suffix in [('<input ', 'input'), ('<button ', 'save'),
                           ('<p v-if="values.length', 'values'), ('<p v-if="total', 'total')]:
        require(vue.count(anchor)==1, '无法唯一定位增量控件')
        vue = vue.replace(anchor,anchor.replace(' ',f' data-testid="{name}-{suffix}" ',1))
    attrs = 'min="0" max="2147483647" step="1"' if amount else 'min="1000-01-01" max="9999-12-31"'
    files[panel] = vue.replace(' && (!writable || true)','').replace('maxlength="200" min="0"',attrs)
    api = json.loads(files[api_path])
    post = api['paths'][path]['post']
    require('400' not in post['responses'], '已存在定制错误响应')
    post['responses']['400'] = dict(description=error,content={'application/json':dict(schema=dict(
        type='object',required=['code'],properties={'code':dict(type='string',enum=[error])}))})
    if not amount:
        post['requestBody']['content']['application/json']['schema']['properties']['value']['description'] = '有效日期，年份 1000 至 9999'
    files[api_path] = json.dumps(api,ensure_ascii=False,indent=2)+'\n'
    inputs = [-1,1.5,2147483648,'1',None] if amount else ['2026-02-29','2026-2-1',[2026,1,1],None]
    bodies = ', '.join(literal(s) for s in ['', '{}'] + [literal(dict(value=v)) for v in inputs])
    sql = 'SELECT COUNT(*) FROM biz_'+name if amount else 'SELECT COUNT(f_'+name+') FROM '+data['table']
    checks = '''    int previous = db.queryForObject("@sql", Integer.class);
    for (String bad : java.util.List.of(@bodies)) {
      http.perform(post(route,@key).session(session).contentType("application/json").content(bad))
          .andExpect(status().isBadRequest()).andExpect(jsonPath("$.code").value("@error"));
    }
    assertEquals(previous, db.queryForObject("@sql", Integer.class));
    assertEquals(0, db.queryForObject("SELECT COUNT(*) FROM pbc_outbox", Integer.class));
'''.replace('@sql',sql).replace('@bodies',bodies).replace('@key',literal(op['case'][3])).replace('@error',error)
    marker = '    String body = '
    require(files[test].count(marker)==1,'找不到原验收入口')
    files[test] = files[test].replace(marker,checks+marker)
    return [controller, panel, api_path, test]
