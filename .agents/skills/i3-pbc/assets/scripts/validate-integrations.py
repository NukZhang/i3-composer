"""清单采用 JSON 兼容 YAML，按随附 Schema 使用的关键字检查，再核对工程引用。"""
import json
import argparse
import re
from pathlib import Path
from urllib.parse import urlsplit

root=Path(__file__).resolve().parents[1]

def check(condition,why):
    if not condition:
        raise SystemExit('集成检查失败 '+why)

def load(path):
    return json.loads((root/path).read_text())

def validate(value,rule,path):
    types={'string':str,'integer':int,'boolean':bool,'array':list,'object':dict}
    check(type(value) is types[rule['type']],path+' 类型')
    if 'enum' in rule:
        check(value in rule['enum'],path+' 取值')
    if isinstance(value,dict):
        for name in rule.get('required',[]):
            check(name in value,path+' 缺少 '+name)
        for name,child in value.items():
            sub=rule.get('properties',{}).get(name,rule.get('additionalProperties'))
            check(isinstance(sub,dict),path+' 未声明字段 '+name)
            validate(child,sub,path+'.'+name)
    elif isinstance(value,list):
        for child in value:
            validate(child,rule['items'],path+'[]')
    elif isinstance(value,str):
        check(len(value.strip())>=rule.get('minLength',0) and re.search(rule.get('pattern',''),value),path)
    elif 'minimum' in rule:
        check(value>=rule['minimum'],path)

def main():
    cli=argparse.ArgumentParser()
    cli.add_argument('--binding',default='deploy/bindings/local/integrations.yaml')
    cli.add_argument('--environment',default='local')
    args=cli.parse_args()
    cat=load('integrations.yaml')
    config=load(args.binding)
    for name,doc in [('catalog',cat),('binding',config)]:
        validate(doc,load('contracts/schemas/integration-'+name+'.schema.json'),name)
    check(cat['pbc']==load('pbc.json')['slug'],'PBC 不匹配')
    check(config['environment']==args.environment,'环境不匹配')
    seen=set()
    keys=set()
    for dep in cat['dependencies']:
        name=dep['id']
        key=dep['binding']
        check(name not in seen and key not in keys,'重复依赖或绑定 '+name)
        seen.add(name)
        keys.add(key)
        if dep['status']=='implemented':
            for field in ['port','adapter','verification']+(['callback','webhook'] if dep['protocol']=='rest-webhook' else []):
                check(field in dep,'缺少 '+field)
        for field in ['contract','mapping','port','adapter','webhook','callback','verification']:
            if field in dep:
                file=(root/dep[field]).resolve()
                check(root in file.parents and file.is_file(),name+' 路径 '+field)
                if field in ('contract','webhook') and file.suffix=='.json':
                    contract=load(file)
                    if 'openapi' in contract:
                        check(contract['info']['version']==dep['version'] and contract['paths'],name+' 契约版本')
        binding=config['bindings'].get(key)
        check(binding or not dep['required'],name+' 必需绑定缺失')
        if not binding:
            continue
        if args.environment!='local':
            check(not dep['required'] or dep['status']=='implemented',name+' 尚未实现')
            check(binding['provider']!='mock' and 'oa:8090' not in binding['endpoint'],name+' 禁止模拟绑定')
            if dep['protocol'].startswith('rest'):
                url=urlsplit(binding['endpoint'])
                check(url.scheme=='https' and url.hostname and not url.username and not url.query,name+' 需要 HTTPS 地址')
        print(name,dep['direction'],dep['protocol'],binding['provider'],dep['contract'])
    check(set(config['bindings'])<=keys,'存在未登记绑定')
    print('依赖清单检查通过',len(seen),'项，未连接外部系统')

if __name__=='__main__':
    main()
