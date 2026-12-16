"""只在新的预览目录输出改动文件，供审阅后合并。"""
import argparse
import json
from pathlib import Path
from increment import apply


def preview(project, contract, output):
    if output.exists() or project.resolve() in output.resolve().parents:
        raise ValueError('请指定工程外尚不存在的预览目录')
    files = {}
    for p in project.rglob('*'):
        rel = p.relative_to(project)
        if set(rel.parts) & {'.git', 'target', 'node_modules', 'dist', '__pycache__'}:
            continue
        if p.is_symlink():
            raise ValueError('不跟随链接 '+str(rel))
        if p.is_file() and p.suffix in {'.java','.ts','.vue','.xml','.yaml','.sql','.json','.md'}:
            files[rel.as_posix()] = p.read_text()
    patch = apply(files,json.loads(contract.read_text()))
    output.mkdir(parents=True)
    for path, body in patch.items():
        target = output/path
        target.parent.mkdir(parents=True,exist_ok=True)
        target.write_text(body)
        print('修改' if path in files else '新增', path)


if __name__ == '__main__':
    cli = argparse.ArgumentParser(description=__doc__)
    for name in ('project','contract','output'):
        cli.add_argument(name,type=Path)
    args = cli.parse_args()
    preview(args.project,args.contract,args.output)
