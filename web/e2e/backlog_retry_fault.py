"""在独立验收项目里暂时撤销 Go 工具链执行权限。"""

import json
import ipaddress
import subprocess
import sys
import time
from pathlib import Path

control, project, container, image = sys.argv[1:]
assert project.startswith('i3-gitlab-issue-8-') and '-special' in project
assert container == project + '-app-1' and image.startswith('i3-composer:issue8-')

def docker(*args):
    return subprocess.check_output(('docker', *args), text=True, stderr=subprocess.PIPE, timeout=12).strip()

app, = json.loads(docker('inspect', container))
assert app['Config']['Labels']['com.docker.compose.project'] == project
assert app['Config']['Labels']['com.docker.compose.service'] == 'app'
assert app['Config']['Image'] == image and app['Config']['User'] == '65532:65532'
assert not app['HostConfig']['ReadonlyRootfs']
# 独立 Redis 内直接使用主账本，浏览器核对的 units 即登记凭据账。
assert all(item == 'LEDGER_PREFIX=' for item in app['Config']['Env'] if item.startswith('LEDGER_PREFIX='))
address, = [item.removeprefix('ADDR=') for item in app['Config']['Env'] if item.startswith('ADDR=')]
host, port = address.rsplit(':', 1)
assert ipaddress.IPv4Address(host).is_private and not ipaddress.IPv4Address(host).is_loopback and port == '8080'
assert host in {network['IPAddress'] for network in app['NetworkSettings']['Networks'].values()}
binary = '/usr/local/go/bin/go'
baseline = docker('exec', app['Id'], 'stat', '-c', '%a', binary)
assert baseline in ('755', '775', '555')
path = Path(control)
target = path / 'target.tmp'
target.write_text(json.dumps({'base': 'http://' + address}) + '\n')
target.replace(path / 'target.json')
command = path / 'command.json'
response = path / 'response.json'
last = None

while True:
    try:
        signature = command.stat().st_ino
    except FileNotFoundError:
        time.sleep(0.1)
        continue
    if signature == last:
        time.sleep(0.1)
        continue
    last = signature
    action = json.loads(command.read_text())['action']
    reply = {'action': action, 'ok': True}
    try:
        if action == 'disable-go':
            docker('exec', '-u', '0:0', app['Id'], 'chmod', '644', binary)
            assert docker('exec', app['Id'], 'stat', '-c', '%a', binary) == '644'
            ret = subprocess.run(('docker', 'exec', app['Id'], 'test', '-x', binary), timeout=8)
            assert ret.returncode == 1
        elif action == 'restore-go':
            docker('exec', '-u', '0:0', app['Id'], 'chmod', baseline, binary)
            reply['toolchain'] = docker('exec', app['Id'], binary, 'version')
            assert reply['toolchain'].startswith('go version ')
        else:
            raise ValueError('未知的临时工具链故障指令')
    except (OSError, AssertionError, ValueError, subprocess.SubprocessError) as exc:
        reply['ok'], reply['error'] = False, str(exc)
    temp = response.with_suffix('.tmp')
    temp.write_text(json.dumps(reply) + '\n')
    temp.replace(response)
