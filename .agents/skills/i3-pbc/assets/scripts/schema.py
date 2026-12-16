"""从已审核迁移生成 MySQL 8 快照。仅使用无网络、无挂载的临时容器。"""
import argparse
import json
import subprocess
import time
from migrations import ROOT, DIR, LOCK, snapshot, versions, require


def run(*args, data=None):
    return subprocess.check_output(['docker', *args], input=data, text=True, timeout=120).strip()


def export():
    files = snapshot()
    versions(files)
    require(json.loads(LOCK.read_text()) == files, '请先审核迁移和清单')
    cid = run('run', '-d', '--network', 'none', '--tmpfs', '/var/lib/mysql',
              '-e', 'MYSQL_ALLOW_EMPTY_PASSWORD=yes', '-e', 'MYSQL_DATABASE=pbc', 'mysql:8.0')
    try:
        def query(sql):
            return run('exec','-i',cid,'mysql','-uroot','--default-character-set=utf8mb4',
                       '--binary-mode','--batch','--skip-column-names','--raw','pbc',data=sql)
        for _ in range(60):
            # 跳过 entrypoint 初始化期间的临时 Mysqld。
            if run('exec',cid,'cat','/proc/1/comm') == 'mysqld':
                try:
                    query('SELECT 1;')
                    break
                except subprocess.CalledProcessError:
                    pass
            time.sleep(1)
        else:
            raise RuntimeError('MySQL 未就绪')
        for filename in sorted(files,key=lambda f:int(f[1:].split('__')[0])):
            query((DIR/filename).read_text())
        ddl = run('exec', cid, 'mysqldump', '-uroot', '--no-data', '--skip-comments',
                  '--skip-add-drop-table','--set-gtid-purged=OFF','pbc')
        cols = query("""SELECT JSON_OBJECT('table',TABLE_NAME,'column',COLUMN_NAME,
          'type',COLUMN_TYPE,'nullable',IS_NULLABLE,'key',COLUMN_KEY,'comment',COLUMN_COMMENT)
          FROM information_schema.columns WHERE TABLE_SCHEMA='pbc'
          ORDER BY TABLE_NAME,ORDINAL_POSITION""")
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
