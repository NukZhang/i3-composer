"""仅允许当前模块、已声明列与受限比较表达式，避免把契约作为任意 SQL 执行。"""
import re

OPTIONS = {'pgExtensions', 'partialUniqueIndexes', 'exclusionConstraints', 'checkConstraints', 'pgColumns'}


def settings(spec):
    vendor = spec.get('database', 'mysql')
    pg = vendor == 'postgresql'
    if not pg and (vendor != 'mysql' or OPTIONS.intersection(spec)):
        raise ValueError('数据库或方言参数不匹配')
    return dict(dbVendor=vendor, persistenceProvider='postgresql16' if pg else 'mysql8',
                flywayArtifactId='flyway-database-postgresql' if pg else 'flyway-mysql',
                jdbcArtifactGroup='org.postgresql' if pg else 'com.mysql',
                jdbcArtifactId='postgresql' if pg else 'mysql-connector-j',
                datasourceDriver='org.postgresql.Driver' if pg else 'com.mysql.cj.jdbc.Driver',
                jdbcDefault='jdbc:postgresql://localhost:5432/pbc' if pg else 'jdbc:mysql://localhost:3306/pbc',
                testURL='jdbc:h2:mem:pbc;MODE=PostgreSQL;DATABASE_TO_LOWER=TRUE;DB_CLOSE_DELAY=-1'
                        if pg else 'jdbc:h2:mem:cases;MODE=MySQL;DATABASE_TO_UPPER=false')


def constraints(spec, table, fields):
    def identifier(name):
        if not re.fullmatch('[a-z][a-z0-9_]{0,62}', name):
            raise ValueError('约束标识符无效')
        return name

    extra = spec.get('pgColumns', {})
    columns = {'id', 'tenant_id', 'scope_key', 'created_at', *fields}
    sql = []
    extensions = spec.get('pgExtensions', ['btree_gist'])
    if extensions not in ([], ['btree_gist']):
        raise ValueError('只支持 btree_gist')
    if extensions:
        sql.append('CREATE EXTENSION IF NOT EXISTS btree_gist;')
    for name, kind in extra.items():
        if name in columns or kind not in ('timestamptz', 'varchar(64)', 'integer'):
            raise ValueError('附加列类型或名称无效')
        columns.add(identifier(name))
        sql.append(f'ALTER TABLE {table} ADD COLUMN {name} {kind};')

    def column(name):
        if name not in columns:
            raise ValueError('约束引用未声明列 ' + name)
        return name

    def predicate(expr):
        # 语法只允许列比较、NULL 判断与逻辑组合，不允许函数、子查询或注释。
        parts = re.split(r'\s+(?:AND|OR)\s+', expr.strip(), flags=re.I)
        depth = 0
        for part in parts:
            part = part.strip()
            left = len(part) - len(part.lstrip('('))
            right = len(part) - len(part.rstrip(')'))
            depth += left
            depth -= right
            match = re.fullmatch(r"([a-z]\w*)\s*(?:\sIS\s+(?:NOT\s+)?NULL|(?:<>|!=|<=|>=|=|<|>)\s*(?:([a-z]\w*)|-?\d+|'[a-z0-9_-]+'))",
                                 part[left:len(part)-right].strip(), re.I)
            if not match or depth < 0:
                raise ValueError('非法约束表达式')
            column(match[1])
            if match[2]:
                column(match[2])
        if depth:
            raise ValueError('约束括号不匹配')
        return expr.strip()

    names = set()
    for key in ('partialUniqueIndexes', 'exclusionConstraints', 'checkConstraints'):
        for item in spec.get(key, []):
            name = identifier(item['name'])
            if name in names or item.get('table', table) != table:
                raise ValueError('重复约束或跨表引用')
            names.add(name)
            prefix = f'ALTER TABLE {table} ADD CONSTRAINT {name}'
            if key == 'checkConstraints':
                sql.append(f"{prefix} CHECK ({predicate(item['expression'])});")
                continue
            keys = [column(c) for c in item['columns'] if c != 'tenant_id']
            if not keys or len(keys) != len(set(keys)):
                raise ValueError('约束列无效')
            keys.insert(0, 'tenant_id')
            if key == 'partialUniqueIndexes':
                sql.append(f"CREATE UNIQUE INDEX IF NOT EXISTS {name} ON {table} ({', '.join(keys)}) WHERE {predicate(item['where'])};")
            else:
                start, end = item['range']
                if not extensions or start == end or any(extra.get(c) != 'timestamptz' for c in (start, end)):
                    raise ValueError('排斥约束需要 btree_gist 和两个时间列')
                terms = [c+' WITH =' for c in keys] + [f"tstzrange({start}, {end}, '[)') WITH &&"]
                where = f" WHERE ({predicate(item['where'])})" if 'where' in item else ''
                sql.append(f"{prefix} EXCLUDE USING gist ({', '.join(terms)}){where};")
    return '\n'.join(sql or ['SELECT 1;'])+'\n'
