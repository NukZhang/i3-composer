"""从已审核迁移生成 @@persistenceProvider@@ 快照。仅使用无网络、无挂载的临时容器。"""
import argparse
import json
import re
from pathlib import Path
import subprocess
import time
from migrations import ROOT, DIR, LOCK, snapshot, versions, require


def run(*args, data=None):
    return subprocess.check_output(['docker', *args], input=data, text=True, timeout=120).strip()


def export():
    files = snapshot()
    versions(files)
    require(json.loads(LOCK.read_text()) == files, '请先审核迁移和清单')
@@postgresql@@
    cid = run('run', '-d', '--network', 'none', '--tmpfs', '/var/lib/postgresql/data',
              '-e', 'POSTGRES_HOST_AUTH_METHOD=trust', '-e', 'POSTGRES_USER=pbc', 'postgres:16-alpine')
@@enddb@@
@@mysql@@
    cid = run('run', '-d', '--network', 'none', '--tmpfs', '/var/lib/mysql',
              '-e', 'MYSQL_ALLOW_EMPTY_PASSWORD=yes', '-e', 'MYSQL_DATABASE=pbc', 'mysql:8.4')
@@enddb@@
    try:
        def query(sql):
@@postgresql@@
            return run('exec','-i',cid,'psql','-U','pbc','-d','pbc','-At','-v','ON_ERROR_STOP=1',data=sql)
@@enddb@@
@@mysql@@
            return run('exec','-i',cid,'mysql','-uroot','--default-character-set=utf8mb4',
                       '--binary-mode','--batch','--skip-column-names','--raw','pbc',data=sql)
@@enddb@@
        for _ in range(60):
            # 跳过 entrypoint 初始化期间的临时数据库进程。
            if run('exec',cid,'cat','/proc/1/comm') in ('postgres','mysqld'):
                try:
                    query('SELECT 1;')
                    break
                except subprocess.CalledProcessError:
                    pass
            time.sleep(1)
        else:
            raise RuntimeError('@@dbVendor@@ 未就绪')
        for filename in sorted(files,key=lambda f:int(Path(f).name[1:].split('__')[0])):
            query(((DIR.parent if '/' in filename else DIR)/filename).read_text())
@@postgresql@@
        ddl = run('exec',cid,'pg_dump','-U','pbc','--schema-only','--no-owner','--no-privileges','pbc')
        # 新版 pg_dump 每次生成随机客户端保护标记，不写入可复核的结构快照。
        ddl = re.sub(r'(?m)^\\(?:un)?restrict .*$', '', ddl).strip()
        cols = query("""SELECT json_build_object('table',table_name,'column',column_name,
          'type',data_type,'nullable',is_nullable)
          FROM information_schema.columns WHERE table_schema='public'
          ORDER BY table_name,ordinal_position""")
@@enddb@@
@@mysql@@
        ddl = run('exec', cid, 'mysqldump', '-uroot', '--no-data', '--skip-comments',
                  '--skip-add-drop-table','--set-gtid-purged=OFF','pbc')
        cols = query("""SELECT JSON_OBJECT('table',TABLE_NAME,'column',COLUMN_NAME,
          'type',COLUMN_TYPE,'nullable',IS_NULLABLE,'key',COLUMN_KEY,'comment',COLUMN_COMMENT)
          FROM information_schema.columns WHERE TABLE_SCHEMA='pbc'
          ORDER BY TABLE_NAME,ORDINAL_POSITION""")
@@enddb@@
        return {'current.sql':ddl+'\n','tables.json':json.dumps(
            dict(migrations=files, columns=[json.loads(line) for line in cols.splitlines()]),
            ensure_ascii=False, indent=2)+'\n'}
    finally:
        run('rm','-f',cid)


if __name__ == '__main__':
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('--check', action='store_true')
    args = cli.parse_args()
    output = ROOT/'database/schema'
    for name, body in export().items():
        path = output/name
        if args.check:
            require(path.is_file() and path.read_text()==body, '快照已过期 '+name)
        else:
            output.mkdir(exist_ok=True)
            path.write_text(body)
        print(name)
