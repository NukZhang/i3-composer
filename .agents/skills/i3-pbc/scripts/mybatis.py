"""新工程的业务表走 MyBatis-Plus，认证和 Outbox 保持原有事务数据源。"""
import re
from v4 import change


def install(root, out, spec, data):
    entity, module = data['entity'], data['module']
    names = [n for n, _, _ in spec['fields']]
    if {'scopeName', 'createdAt'} & set(names):
        raise ValueError('字段与存储元数据重名')
    package = f'pbc.modules.{module}.repository.mybatis'
    props = []
    for name, _, kind in spec['fields']:
        java = 'Integer' if kind == 'int' else 'String'
        props.append(f'@TableField("f_{name.lower()}") public {java} {name};')
    fields = dict(data, pkg=package, properties='\n  '.join(props), members=', '.join(names),
        results='\n    '.join(f'<result column="f_{n.lower()}" property="{n}"/>' for n in names),
        assign='\n    '.join(f'row.{n} = item.{n}();' for n in names),
        amount='totals.amount()' if spec.get('summary') else 'null',
        allowed=', '.join(f'"{n}"' for n in names),
        order='\n      '.join(f"""<when test='sort == "{n}"'>b.f_{n.lower()}</when>""" for n in names))
    src = out/'backend/src/main'
    for path in sorted((root/'mybatis').glob('*')):
        if path.name == 'Writes.java' and not spec['writers']:
            continue
        dest = src/'java'/package.replace('.', '/') if path.suffix == '.java' else src/'resources/mapper'/module
        dest.mkdir(parents=True, exist_ok=True)
        (dest/(entity+path.name)).write_text(re.sub(r'@@(\w+)@@', lambda m: fields[m[1]], path.read_text()))
    change(out/'backend/pom.xml', '<dependencies>', '''<dependencies>
    <dependency><groupId>com.baomidou</groupId><artifactId>mybatis-plus-spring-boot3-starter</artifactId><version>3.5.7</version></dependency>''')
    change(out/'pbc.yaml', 'access: jdbc', 'access: mybatis-plus')
    # 默认雪花 ID 会在隔离容器启动时解析宿主名。本工程的主键一律由业务显式传入。
    change(src/'java/pbc/Application.java', '  public static void main(String[] args) {', '''  @org.springframework.context.annotation.Bean
  com.baomidou.mybatisplus.core.incrementer.IdentifierGenerator explicitIds() {
    return entity -> { throw new IllegalStateException("业务必须显式分配主键"); };
  }

  public static void main(String[] args) {''')
