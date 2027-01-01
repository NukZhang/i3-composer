"""从受限的业务数据契约生成一个独立 PBC，不执行输入中的代码。"""
import argparse
import runpy
import database
from artifacts import emit
from v4 import extend
from prototype import archive
import hashlib
import json
import re
import shutil
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def require(ok, message):
    if not ok:
        raise ValueError(message)


def literal(x):
    return json.dumps(x, ensure_ascii=False)


def token(x):
    return isinstance(x, str) and re.fullmatch(r'[A-Za-z0-9_/-]{1,48}', x)


def label(x):
    return isinstance(x, str) and re.fullmatch(r'[\w （）()、%.-]{1,80}', x) and x.strip()


def context(spec):
    require(set(spec) - database.OPTIONS - {"database","summary","scopes","ranges","unique"} == set("story title entity slug fields roles writers fixtures cases".split()),
            "缺少输入或存在未支持的业务规则，请核对契约并单独实现扩展")
    entity, slug = spec["entity"], spec["slug"]
    require(re.fullmatch('[A-Z][a-zA-Z0-9]{1,40}', entity) and entity not in
            'Application Session String Integer List Map System Dapr Outbox Object Override Valid Boolean Exception'.split(),
            "entity 须为独立的业务类名")
    require(re.fullmatch('[a-z][a-z0-9-]{1,40}', slug) and slug != 'i3-session', "非法资源名")
    require(label(spec["title"]) and token(spec["story"]), "标题或故事 ID 无效")
    fields, roles, writers = spec["fields"], spec["roles"], spec["writers"]
    require(isinstance(fields, list) and 1 <= len(fields) <= 32, "需 1 至 32 个业务字段")
    names = []
    for name, title, kind in fields:
        require(re.fullmatch('[a-z][a-zA-Z0-9]{0,39}', name) and name.lower() not in
                'id scopekey class wait notify notifyall getclass hashcode tostring finalize clone default new private public protected record static enum package return void int long short float double byte boolean char null this super if else try catch for switch case break continue while assert abstract final throws throw finally import extends implements interface synchronized volatile transient native strictfp const goto instanceof true false do'.split(),
                "非法或保留字段 " + name)
        require(label(title) and kind in ('text', 'int'), "仅支持必填 text、int 和纯文本标签")
        names.append(name)
    require(len(set(t for _, t, _ in fields)) == len(names), "重复列标题")
    require(len(set(n.lower() for n in names)) == len(names), "重复字段")
    require(isinstance(roles, dict) and roles and all(token(r) and r != 'unmapped-role' and
            v in ('all', 'scope') for r,v in roles.items()), "需明确角色范围 all 或 scope")
    require(isinstance(writers, list) and len(set(writers)) == len(writers) and set(writers) <= roles.keys(), "写入角色未声明")
    require(entity.lower() not in "class int float long boolean import byte enum package new public void short double abstract else for this super switch case null return static final true false native default if try catch finally do implements instanceof extends protected break continue private interface synchronized volatile transient assert throw throws char while strictfp goto const".split(), "非法模块名")
    require(not slug.endswith('-'),"资源名不能以短横线结尾")
    summary = spec.get('summary')
    numeric = {n for n,_,k in fields if k=='int'}
    require(summary is None or summary in numeric, "仅支持整数列汇总")
    require(all(token(k) and label(v) for k,v in spec.get("scopes",{}).items()), "范围目录无效")
    ranges = spec.get("ranges",{})
    for name, (lo,hi) in ranges.items():
        require(name in numeric and type(lo) is type(hi) is int and -2**31<=lo<=hi<2**31,"字段范围无效")
    table = "biz_" + slug.replace("-", "_")
    cols = ["f_" + n.lower() for n in names]
    dbnames = ", ".join(cols)
    marks = ", ".join("?" for _ in fields)
    rows, seed, tests, covered = {}, [], [], set()
    for key, scope, *values in spec["fixtures"]:
        require(token(key) and '/' not in key and len(key) <= 36 and token(scope) and key not in rows and
                len(values) == len(names), "样例主键、范围或字段数量错误")
        for v, (n, _, kind) in zip(values, fields):
            require((type(v) is int and -(2**31) <= v < 2**31) if kind == 'int' else
                    (isinstance(v, str) and v.strip() and len(v) <= 200 and '@@' not in v and
                     all(c.isprintable() for c in v)), "样例字段类型或长度错误")
            if n in ranges:
                require(ranges[n][0]<=v<=ranges[n][1],"样例超出业务范围")
        rows[key] = dict(id=key, **dict(zip(names, values)))
        seed.append(f'db.update("INSERT INTO {table} (tenant_id, id, scope_key, {dbnames}) VALUES (\'default\', ?, ?, {marks})", '
                    + ", ".join(map(literal, [key, scope]+values)) + ");")
    require(rows, "请提供脱敏测试数据")
    if 'scope' in roles.values():
        require(len({row[1] for row in spec["fixtures"]}) > 1, "需跨范围的正反样例")

    for i, (ac, role, scope, expected) in enumerate(spec["cases"]):
        require(token(ac) and role in roles and token(scope) and isinstance(expected,list)
                and set(expected) <= rows.keys(), "验收样例缺少角色、范围或预期 ID")
        covered.add(role)
        # 预期直接取自验收样例，不能用被测授权规则计算。
        require(len(expected)<=100,"单个验收场景最多验证 100 条记录")
        want = literal(literal([rows[k] for k in expected]))
        checks = [f'.andExpect(jsonPath("$.total").value({len(expected)}))']
        if summary:
            total = sum(rows[k][summary] for k in expected)
            checks.append(f'.andExpect(jsonPath("$.sum").value({total}L))')
        assertions = '\n        '.join(checks)
        hidden = next((key for key in rows if key not in expected),None)
        denied = '' if hidden is None else f'http.perform(get(API+"/{hidden}").session(session)).andExpect(status().isNotFound());'
        tests.append(f'''// {ac}
  @Test void acceptance{i+1}() throws Exception {{
    var session = login("{role}","{scope}");
    var result = http.perform(get(API).session(session).param("role","admin").param("size","100"))
        .andExpect(status().isOk())
        {assertions}.andReturn();
    var json = new com.fasterxml.jackson.databind.ObjectMapper();
    var actual = json.createArrayNode();
    json.readTree(result.getResponse().getContentAsByteArray()).get("rows").forEach(row -> actual.add(row.get("item")));
    assertEquals(json.readTree({want}), actual);
    {denied}
  }}'''.replace('    \n','\n'))
    for role, mode in roles.items():
        if mode == 'scope':
            require(any(r == role and 0 < len(ids) < len(rows) for _,r,_,ids in spec['cases']),
                    "受限角色需至少一条可见、一条不可见记录")
    require(covered == roles.keys(), "每个角色至少提供一个验收样例")
    unique = spec.get("unique")
    body = dict(zip(names,spec["fixtures"][0][2:]))
    if "unique" in spec:
        require(writers and unique in [n for n,_,k in fields if k=="text"], "unique 须是可写模块的文本字段")
        index = names.index(unique) + 2
        values = {row[index].strip().casefold() for row in spec["fixtures"]}
        require(len(values) == len(spec["fixtures"]), "验收数据违反唯一约束")
        fresh = "fixture-new"
        while fresh in values:
            fresh += "x"
        body[unique] = fresh
    types = {'int':'Integer','text':'String'}
    params = [types[k]+' '+n for n, _, k in fields]
    def validation(n,k):
        if k == 'text':
            return '@NotBlank @Size(max=200) '
        return '@NotNull ' + (f'@Min({ranges[n][0]}L) @Max({ranges[n][1]}L) ' if n in ranges else '')
    columns_ui = [dict(key=n,label=t,type=k,bounds=ranges.get(n)) for n,t,k in fields]
    return dict(**database.settings(spec), summary=summary or '',ui=literal(columns_ui),module=entity.lower(),story=spec['story'],firstRole=spec['cases'][0][1],firstScope=spec['cases'][0][2],
        sorts='\n      '.join(f'case "{n}" -> "b.{c}";' for n,c in zip(names,cols)),
        search=', '.join('b.'+c for c in cols),
        sumSql=f'COALESCE(SUM(b.f_{summary.lower()}),0)' if summary else '0',
        sumValue='totals[1]' if summary else 'null',
        itemValues=', '.join(f'item.{n}()' for n in names),
        summaryLabel=next((t for n,t,_ in fields if n==summary),''),
        entity=entity, slug=slug, title=spec["title"], table=table, names=dbnames, marks=marks,
        hash=hashlib.sha256(literal(spec).encode()).hexdigest()[:12],
        roles='\n      '.join(f'case "{r}" -> {str(v=="all").lower()};' for r,v in roles.items()),
        writers=', '.join(map(literal,writers)), writer=writers[0] if writers else '',
        fields=', '.join(params),
        validated=', '.join(validation(n,k)+p
                            for p,(n,_,k) in zip(params,fields)),
        columns=',\n  '.join(c+(' INT' if k=='int' else ' VARCHAR(200)')+' NOT NULL'
                            for c,(_,_,k) in zip(cols,fields)),
        getters=', '.join(f'rs.getObject("{c}", {types[k]}.class)' for c,(_,_,k) in zip(cols,fields)),
        values=', '.join(f'input.{n}()' for n in names),
        ts='; '.join(n+(': number' if k=='int' else ': string') for n,_,k in fields),
        seed='\n    '.join(seed), cases='\n\n  '.join(tests),
        body=literal(literal(body)))


def generate(spec, out, prototype=None, *, v5=False):
    data = context({k:v for k,v in spec.items() if k != 'integrationProfile'})
    if 'integrationProfile' in spec:
        require(spec['integrationProfile']=='project-approval' and spec['entity']=='Project'
                and spec['slug']=='projects' and spec['writers'] and
                any(f[0]=='name' and f[2]=='text' for f in spec['fields']), '项目审批需要可写 Project 和文本 name')
    out.mkdir(parents=True, exist_ok=False)
    try:
        base = ROOT / "assets"
        for f in sorted(base.rglob('*')):
            if f.name == 'PostgresMigrationTest.java' and data['dbVendor'] != 'postgresql':
                continue
            if v5 and 'jdbc' in f.parts:
                continue
            if not f.is_file() or f.name == '.DS_Store':
                continue
            if not spec['writers'] and f.name in ('Outbox.java','pubsub.yaml'):
                continue
            if not spec['writers'] and f.name in ('@@entity@@CommandService.java','@@entity@@Repository.java','Jdbc@@entity@@Repository.java','CreateForm.vue','Create@@entity@@Request.java','@@entity@@CreatedEvent.java'):
                continue
            dst = out / str(f.relative_to(base)).replace('@@entity@@',data['entity']).replace('@@module@@',data['module'])
            if dst.suffix == ".tmpl":
                dst = dst.with_suffix("")
            text = re.sub(r'@@unique@@\n(.*?)@@endunique@@\n',lambda m: m[1] if spec.get('unique') else '',
                          f.read_text(encoding='utf8'), flags=re.S)
            text = re.sub(r'@@write@@\n(.*?)@@end@@\n',lambda m: m[1] if spec['writers'] else '',
                          text, flags=re.S)
            text = re.sub(r'@@(mysql|postgresql)@@\n(.*?)@@enddb@@\n',
                          lambda m: m[2] if m[1] == data['dbVendor'] else '', text, flags=re.S)
            text = re.sub(r'@@(\w+)@@',lambda m:data[m[1]],text)
            require('@@' not in text, '残留未解析模板标记')
            dst.parent.mkdir(parents=True,exist_ok=True)
            dst.write_text(text,encoding='utf8')
            if dst.suffix == '.sh':
                dst.chmod(0o755)
        for part in ('backend','database','frontend','prototype','acceptance','integration','incremental'):
            skill = ROOT.parent/('i3-pbc-'+part)/'SKILL.md'
            if skill.is_file():
                dst = out/'.agents/skills'/skill.parent.name/'SKILL.md'
                dst.parent.mkdir(parents=True,exist_ok=True)
                shutil.copyfile(skill,dst)
        if prototype:
            archive(prototype, out, spec)
        emit(spec, out)
        extend(ROOT,out,spec,data)
        if v5:
            from mybatis import install
            install(ROOT, out, spec, data)
        pg = data['dbVendor'] == 'postgresql'
        if pg:
            migration = out/'database/migrations/postgresql/V004__pg_constraints.sql'
            migration.parent.mkdir()
            migration.write_text(database.constraints(spec, data['table'], data['names'].split(', ')))
        if spec.get("unique"):
            # 旧项目保留前三版迁移。唯一性由数据库保证，应用层不做有竞态的先查后写。
            column = "f_" + spec["unique"].lower()
            migration = out/"database/migrations/common"/("V005__unique_key.sql" if pg else "V004__unique_key.sql")
            migration.write_text(f"CREATE UNIQUE INDEX uq_{column} ON {data['table']} ({column});\n",encoding="utf8")
        digests = runpy.run_path(str(out/'scripts/migrations.py'))['snapshot']()
        (out/'database/migrations.lock.json').write_text(json.dumps(digests,indent=2,sort_keys=True)+'\n')
        (out/'pbc.json').write_text(json.dumps(spec,ensure_ascii=False,indent=2)+'\n',encoding='utf8')
    except BaseException:
        shutil.rmtree(out)
        raise


if __name__ == '__main__':
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('contract',type=Path)
    cli.add_argument('output',type=Path)
    cli.add_argument('--prototype',type=Path,help='静态原型目录，仅归档和生成待核对映射')
    cli.add_argument('--v5',action='store_true')
    args = cli.parse_args()
    try:
        generate(json.loads(args.contract.read_text(encoding='utf8')),args.output,args.prototype,v5=args.v5)
    except (ValueError, TypeError, KeyError, OSError, AttributeError) as e:
        cli.error(str(e))
