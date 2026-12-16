"""临时副本校验清单，避免改动实际配置。"""
import json, shutil, subprocess, sys, tempfile
from pathlib import Path

root=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as tmp:
    d=Path(tmp)
    for folder in ('backend/src','contracts','scripts','deploy/bindings','tests'):
        shutil.copytree(root/folder,d/folder)
    shutil.copy(root/'pbc.json',d)
    cat=json.loads((root/'integrations.yaml').read_text())
    def verify(value,*args,error=None):
        (d/'integrations.yaml').write_text(json.dumps(value))
        p=subprocess.run([sys.executable,'scripts/validate-integrations.py',*args],cwd=d,capture_output=True,text=True)
        if error:
            assert p.returncode and error in p.stderr,p.stderr
        else:
            assert not p.returncode,p.stderr
    verify(cat)
    verify(dict(cat,pbc=''),error='pbc')
    verify(cat,'--environment','production',error='环境不匹配')
    if cat['dependencies']:
        dep=cat['dependencies'][0]
        verify(dict(cat,dependencies=[dep,dep]),error='重复依赖')
        verify(dict(cat,dependencies=[dict(dep,contract='../missing')]),error='路径')
        if dep['id']=='approval':
            file=d/'deploy/bindings/local/integrations.yaml'
            data=json.loads(file.read_text())
            data['environment']='production'
            file.write_text(json.dumps(data))
            verify(cat,'--environment','production',error='禁止模拟绑定')
            data['bindings']={}
            file.write_text(json.dumps(data))
            verify(cat,'--environment','production',error='必需绑定缺失')
    print('集成清单正反例通过')
