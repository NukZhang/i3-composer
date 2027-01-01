"""Flyway 版本分配、基线校验及 JAR 资源检查。只在当前工程内读写。"""
import argparse
import hashlib
import json
import re
import subprocess
import zipfile
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DIR = ROOT/'database/migrations/common'
LOCK = ROOT/'database/migrations.lock.json'
PATTERN = re.compile(r'V([0-9]+)__([a-zA-Z0-9_]+)\.sql')


def require(ok, msg):
    if not ok:
        raise SystemExit(msg)


def versions(files):
    found = set()
    for name in files:
        match = PATTERN.fullmatch(Path(name).name)
        require(match, '迁移文件名不合法 '+name)
        n = int(match[1])
        require(n > 0 and n not in found, '迁移版本冲突 '+name)
        found.add(n)
    return found


VENDOR = '@@dbVendor@@'


def guard_pg16_ddl(sql, gist=False):
    # 先去注释再按迁移版本和语句顺序检查，后置扩展不能替前面的约束兜底。
    sql = re.sub(r'/\*.*?\*/|--[^\n]*', ' ', sql, flags=re.S)
    for statement in sql.split(';'):
        normalized = ' '.join(statement.replace('"', '').split())
        text = normalized.lower()
        require(not re.search(r'\b(drop table|truncate)\b', text), '禁止 DROP TABLE / TRUNCATE')
        for table in re.finditer(r"\bcreate table (?:if not exists )?(?:\w+\.)?biz_\w+\s*\(", text):
            require(re.match(r"\s*tenant_id varchar\s*\(64\) not null default '(?-i:default)'\s*[,)]",
                             normalized[table.end():], re.I), '业务表首列必须是 tenant_id')
        if re.fullmatch(r'create extension (?:if not exists )?btree_gist', text):
            gist = True
        if re.search(r'\bexclude using gist\b', text):
            require(gist, '排斥约束前需声明 btree_gist')
        if 'create unique index' in text and re.search(r'\bwhere\b', text):
            require(re.split(r'\bwhere\b', text)[-1].strip(' ()'), 'WHERE 谓词为空')
        for check in re.finditer(r'\bcheck\b', text):
            expr = text[check.end():].strip()
            require(re.match(r'\(\s*[^\s)]', expr) and ')' in expr and
                    text.count('(') == text.count(')') and not re.search(r'\bcheck\s*\([ ()]*\)|(?:[=<>!]|\band|\bor)\s*\)', text),
                    '非法 CHECK 约束')
    return gist


def snapshot():
    result, scripts = {}, {}
    for directory in (DIR, DIR.parent/VENDOR):
        require(not directory.is_symlink(), '禁止迁移目录链接')
        if directory != DIR and not directory.exists():
            continue
        for file in sorted(directory.iterdir()):
            require(file.is_file() and not file.is_symlink(), '主迁移目录只接受普通 SQL 文件')
            raw = file.read_bytes()
            sql = re.sub(r'(?m)^\s*--.*$', '',raw.decode('utf8')).strip()
            require(sql, '空迁移 '+file.name)
            require(not re.search(r'(?i)\b(pbc_seed|pbc_demo|fixture_only|demo_user|case[0-9]+)\b',sql),
                    '疑似联调数据 '+file.name)
            key = file.name if directory == DIR else VENDOR+'/'+file.name
            result[key] = hashlib.sha256(raw).hexdigest()
            scripts[key] = sql
    require(result, '没有可用迁移')
    versions(result)
    if VENDOR == 'postgresql':
        gist = False
        for name in sorted(scripts, key=lambda k: int(PATTERN.fullmatch(Path(k).name)[1])):
            gist = guard_pg16_ddl(scripts[name], gist)
    return result


def compare(old, new):
    for path, digest in old.items():
        require(new.get(path)==digest,'禁止修改或删除已登记迁移 '+path)
    for n in versions(set(new)-set(old)):
        require(n>max(versions(old),default=0),'新增版本必须晚于已登记版本')


def artifact(path, files):
    prefix = 'BOOT-INF/classes/db/migration/'
    with zipfile.ZipFile(path) as jar:
        actual = {}
        for name in jar.namelist():
            if name.endswith('/'):
                continue
            require(not re.search(r'(?i)(^|/)(demo|fixtures?|prototype|tests?|performance|pbc\.json|local-fixtures\.py|seed\.sql|data\.sql)(/|$)',name),
                    '禁止打包测试资源 '+name)
            if name.startswith(prefix):
                key = name[len(prefix):]
                require(key.startswith(('common/', VENDOR+'/')), '未批准的 SQL '+name)
                key = key.removeprefix('common/')
                require(key not in actual, '重复迁移 '+key)
                actual[key] = hashlib.sha256(jar.read(name)).hexdigest()
            elif name.startswith('BOOT-INF/classes/'):
                require(not name.lower().endswith('.sql'), '未批准的 SQL '+name)
                if name.startswith('BOOT-INF/classes/static/'):
                    body = jar.read(name)
                    require(b'fixture-only' not in body and b'pbc_seed' not in body, '前端包含联调标记')
        require(actual==files, '制品和正式迁移清单不一致')


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('action',choices=['new','check','record','artifact'])
    cli.add_argument('description',nargs='?')
    cli.add_argument('--base',help='集成分支的可信提交或 ref')
    cli.add_argument('--jar',type=Path)
    args=cli.parse_args()
    if args.action == 'artifact':
        args.jar = args.jar or (Path(args.description) if args.description else None)
        require(args.jar, '提供 JAR 路径')
    files=snapshot()
    old=json.loads(LOCK.read_text())
    compare(old,files)
    if args.base:
        base=subprocess.check_output(['git','rev-parse','--verify','--end-of-options',
                                      args.base+'^{commit}'],cwd=ROOT,text=True).strip()
        data=subprocess.check_output(['git','show',base+':database/migrations.lock.json'],cwd=ROOT)
        compare(json.loads(data),files)
    if args.action=='new':
        require(re.fullmatch('[A-Za-z0-9_]+',args.description or ''),'提供任务号与英文描述')
        version=max(int(datetime.now(timezone.utc).strftime('%Y%m%d%H%M%S')),max(versions(files))+1)
        while True:
            path=DIR/f'V{version}__{args.description}.sql'
            try:
                with path.open('x') as f:
                    f.write('-- 填入增量 SQL，检查兼容性和回退方案后执行 record。\n')
                print(path)
                return
            except FileExistsError:
                version+=1
    if args.action=='record':
        LOCK.write_text(json.dumps(files,indent=2,sort_keys=True)+'\n')
    else:
        require(files==old,'新迁移尚未登记，审核后执行 record')
    if args.jar:
        artifact(args.jar,files)
    print('迁移检查通过',len(files))


if __name__=='__main__':
    main()
