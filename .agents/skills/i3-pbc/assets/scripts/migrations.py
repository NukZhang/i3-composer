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
        match = PATTERN.fullmatch(name)
        require(match, '迁移文件名不合法 '+name)
        n = int(match[1])
        require(n > 0 and n not in found, '迁移版本冲突 '+name)
        found.add(n)
    return found


def snapshot():
    result = {}
    for file in sorted(DIR.iterdir()):
        require(file.is_file() and not file.is_symlink(), '主迁移目录只接受普通 SQL 文件')
        raw = file.read_bytes()
        sql = re.sub(r'(?m)^\s*--.*$', '',raw.decode('utf8')).strip()
        require(sql, '空迁移 '+file.name)
        require(not re.search(r'(?i)\b(pbc_seed|pbc_demo|fixture_only|demo_user|case[0-9]+)\b',sql),
                '疑似联调数据 '+file.name)
        result[file.name] = hashlib.sha256(raw).hexdigest()
    require(result, '没有可用迁移')
    versions(result)
    return result


def compare(old, new):
    for path, digest in old.items():
        require(new.get(path)==digest,'禁止修改或删除已登记迁移 '+path)
    for n in versions(set(new)-set(old)):
        require(n>max(versions(old),default=0),'新增版本必须晚于已登记版本')


def artifact(path, files):
    prefix = 'BOOT-INF/classes/db/migration/common/'
    with zipfile.ZipFile(path) as jar:
        actual = {}
        for name in jar.namelist():
            if name.endswith('/'):
                continue
            require(not re.search(r'(?i)(^|/)(demo|fixtures?|prototype|tests?|performance|pbc\.json|local-fixtures\.py|seed\.sql|data\.sql)(/|$)',name),
                    '禁止打包测试资源 '+name)
            if name.startswith(prefix):
                actual[name[len(prefix):]] = hashlib.sha256(jar.read(name)).hexdigest()
            elif name.startswith('BOOT-INF/classes/'):
                require(not name.lower().endswith('.sql'), '未批准的 SQL '+name)
                if name.startswith('BOOT-INF/classes/static/'):
                    body = jar.read(name)
                    require(b'fixture-only' not in body and b'pbc_seed' not in body, '前端包含联调标记')
        require(actual==files, '制品和正式迁移清单不一致')


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('action',choices=['new','check','record'])
    cli.add_argument('description',nargs='?')
    cli.add_argument('--base',help='集成分支的可信提交或 ref')
    cli.add_argument('--jar',type=Path)
    args=cli.parse_args()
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
