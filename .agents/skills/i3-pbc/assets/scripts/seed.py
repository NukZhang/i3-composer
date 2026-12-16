"""仅在本地临时 Compose 库装载验收样例。每个 case 生成一个独立账号。"""
import hashlib
import json
import secrets
import subprocess
from pathlib import Path

import argparse
import os
import re

cli=argparse.ArgumentParser(description=__doc__)
cli.add_argument('mode',choices=['fixtures','demo'])
mode=cli.parse_args().mode
project=os.getenv('COMPOSE_PROJECT_NAME','')
if not re.fullmatch('pbc-(demo|fixtures)-[a-z0-9]{6,32}',project) or not project.startswith('pbc-'+mode+'-'):
    raise SystemExit('仅允许本地 pbc-<模式>-<随机后缀> 项目')
if os.environ.get('DOCKER_HOST') or os.environ.get('DOCKER_CONTEXT'):
    raise SystemExit('仅使用本机默认 Docker 上下文')
host=subprocess.check_output(['docker','context','inspect','--format','{{.Endpoints.docker.Host}}'],text=True).strip()
if not host.startswith('unix://'):
    raise SystemExit('拒绝远程 Docker')
root=Path(__file__).resolve().parents[1]
cmd=['docker','compose','-f',str(root/'compose.yaml'),'-p',project,'exec','-T','mysql','sh','-ec',
     'export MYSQL_PWD="$PBC_SEED_PASSWORD"; exec mysql -N --protocol=socket -upbc_seed pbc']
def execute(sql):
    return subprocess.run(cmd,input=sql,text=True,check=True,stdout=subprocess.PIPE).stdout.strip()
if execute('SELECT kind FROM local_guard.environment;')!=mode:
    raise SystemExit('数据库环境与请求模式不一致')
spec=json.loads((root/'database'/mode/'dataset.json').read_text(encoding='utf8'))
password = secrets.token_urlsafe(18)
table = "@@table@@"
sql = ['START TRANSACTION;']


def value(v):
    return str(v) if type(v) is int else "X'" + v.encode().hex() + "'"


for key, name in spec.get('scopes', {}).items():
    sql.append("INSERT INTO pbc_scope VALUES (" + value(key) + "," + value(name) + ");")
for i, (_, role, scope, _) in enumerate(spec['cases']):
    salt = secrets.token_bytes(16)
    digest = hashlib.pbkdf2_hmac('sha256', password.encode(), salt, 600000)
    row = ['case'+str(i+1), salt.hex()+':'+digest.hex(), role, scope]
    sql.append("INSERT INTO pbc_principal VALUES (" + ','.join(map(value,row)) + ");")
for row in spec['fixtures']:
    sql.append("INSERT INTO " + table + " (id,scope_key,@@names@@) VALUES (" + ','.join(map(value,row)) + ");")
sql.append('COMMIT;')
execute('\n'.join(sql))
print(password)
