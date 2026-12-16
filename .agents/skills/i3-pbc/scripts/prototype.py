"""归档经确认的静态原型，生成可复核的清单。原始文件不参与应用打包。"""
from pathlib import Path
import hashlib
import json
import shutil


def archive(source, out, spec):
    base = out/'docs/prototype'
    original = base/'original'
    source = source.resolve()
    if source in out.resolve().parents or not (source/'index.html').is_file():
        raise ValueError('原型须为独立的静态目录，包含 index.html')
    files = {}
    allowed = {'.html','.css','.js','.png','.jpg','.jpeg','.svg','.woff','.woff2','.ttf','.webp','.gif','.ico'}
    for f in sorted(source.rglob('*')):
        if f.is_symlink():
            raise ValueError('原型不接受符号链接')
        if not f.is_file() or f.suffix.lower() not in allowed:
            continue
        rel = f.relative_to(source)
        if any(part.startswith('.') for part in rel.parts):
            continue
        target = original/rel
        target.parent.mkdir(parents=True,exist_ok=True)
        shutil.copyfile(f,target)
        files[rel.as_posix()] = hashlib.sha256(target.read_bytes()).hexdigest()
    manifest = dict(story=spec['story'],files=files,entry='index.html',
                    viewports=[[1360,820],[390,844]], maxDiffRatio=0.005)
    (base/'manifest.json').write_text(json.dumps(manifest,indent=2,ensure_ascii=False)+'\n')
    module = spec['entity'].lower()
    mapping = dict(page=f"frontend/src/modules/{module}/views/{spec['entity']}List.vue",
                   endpoint='/api/'+spec['slug'],fields={n:t for n,t,_ in spec['fields']},
                   selectors={'search':'.tools input','table':'tbody','pager':'footer','detail':'tbody .link'})
    (base/'mapping.json').write_text(json.dumps(mapping,indent=2,ensure_ascii=False)+'\n')
