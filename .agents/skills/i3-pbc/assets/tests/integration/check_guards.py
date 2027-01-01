"""在临时副本验证迁移和制品的失败分支，不访问业务库。"""
from pathlib import Path
import os
import json
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
import zipfile

ROOT = Path(__file__).resolve().parents[2]


def frontend_files(frontend_dir):
    for path in Path(frontend_dir).rglob('*'):
        if path.suffix in ('.ts','.tsx','.js','.jsx','.vue','.html','.css') and not {'dist','node_modules'}.intersection(path.parts):
            yield path, path.read_text(encoding='utf8')


def check_g05_no_fake_zero(frontend_dir):
    issues = []
    semantic = Path(frontend_dir).parent/'docs/prototype/semantic-spec.json'
    keys = []
    if semantic.exists():
        spec = json.loads(semantic.read_text())
        keys = [f['key'] for p in spec['pages'] for f in p['metricFields']]
    metric = re.compile('|'.join(['metric','dataComplete','temp','flow','pressure','monitor','reading','value','energy','power','humidity','sensor'] + [re.escape(k) for k in keys]), re.I)
    for path,source in frontend_files(frontend_dir):
        for match in re.finditer(r'(?:\?\?|\|\|)\s*\(?\s*0(?:\.0+)?(?![\w.])',source):
            expr = re.split(r'[;{}\n]',source[:match.start()].rstrip())[-1]
            if metric.search(expr) or metric.search(path.stem):
                issues.append(f'{path}:{source.count(chr(10),0,match.start())+1} G-05 禁止缺失值补零')
    return issues


def check_zero_cdn(frontend_dir):
    external = re.compile(r"""(?:<script\b[^>]*?\bsrc|<link\b[^>]*?\bhref)\s*=\s*['"]?\s*(?:https?:)?//|(?:@import\s+|url\(\s*|import\s+|from\s+)['"]?(?:https?:)?//""",re.I)
    return [str(p) for p,source in frontend_files(frontend_dir) if external.search(source)]


class FrontendGuards(unittest.TestCase):
    def test_frontend(self):
        front = ROOT/'frontend'
        self.assertEqual(check_g05_no_fake_zero(front),[])
        self.assertEqual(check_zero_cdn(front),[])
        modules = '\n'.join(s for p,s in frontend_files(front/'src/modules'))
        for symbol in ('<MetricValue','useDrawerStack(','<FilterBar'):
            self.assertIn(symbol,modules)
        self.assertIn('theme-tokens.css',(front/'src/styles/main.css').read_text())
        spec = ROOT/'docs/prototype/semantic-spec.json'
        if spec.exists():
            self.assertTrue(json.loads(spec.read_text())['zeroCdnPassed'])


class GuardTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.copy = Path(tmp.name)
        for folder in ['scripts','database']:
            shutil.copytree(ROOT/folder,self.copy/folder)
        self.dir = self.copy/'database/migrations/common'

        if not (self.copy/'database/migrations.lock.json').exists():
            self.migration('record')

    def test_dialects(self):
        for dialect,folder in [('postgres','postgresql'),('mysql','mysql')]:
            target=self.dir.parent/folder
            target.mkdir(exist_ok=True)
            path=target/'V999__ddl.sql'
            for sql in ['DROP /* x */ TABLE t','TRUNCATE TABLE t',"SELECT 'demo_user'"]:
                path.write_text(sql)
                self.migration('check','--dialect',dialect,fail='联调' if 'demo' in sql else 'DDL')
            path.write_text('SELECT 1;')
            lock=self.copy/'database/migrations.lock.json'
            old=lock.read_bytes()
            lock.unlink()
            self.migration('record','--dialect',dialect)
            self.assertIn(folder+'/',self.migration('check','--dialect',dialect,'--json'))
            lock.write_bytes(old)

    def migration(self,*args,fail=''):
        result = subprocess.run([sys.executable,'scripts/migrations.py',*args],
                                cwd=self.copy,capture_output=True,text=True)
        if fail:
            self.assertNotEqual(result.returncode,0)
            self.assertIn(fail,result.stderr)
        else:
            self.assertEqual(result.returncode,0,result.stderr)
        return result.stdout.strip()

    def test_resource_jar(self):
        shutil.rmtree(self.copy/'database')
        root=self.copy/'backend/src/main/resources/db/migration'
        root.mkdir(parents=True)
        name='V001__base.sql'
        (root/name).write_text('CREATE TABLE biz(id BIGSERIAL PRIMARY KEY);')
        with zipfile.ZipFile(self.copy/'ready.jar','w') as jar:
            jar.write(root/name,'BOOT-INF/classes/db/migration/'+name)
        self.assertIn('postgres', self.migration('check','--dialect','postgres','--jar','ready.jar','--json'))
        with zipfile.ZipFile(self.copy/'ready.jar','w') as jar:
            jar.writestr('BOOT-INF/classes/db/migration/'+name,'SELECT 1;')
        self.migration('check','--dialect','postgres','--jar','ready.jar',fail='不一致')

    def test_missing_lock(self):
        (self.copy/'database/migrations.lock.json').unlink()
        self.migration('check',fail='缺少迁移锁文件')

    def test_modified_history(self):
        next(self.dir.glob('V001*')).write_text('SELECT 1;')
        self.migration('record',fail='禁止修改')

    def test_duplicate(self):
        (self.dir/'V1__collision.sql').write_text('SELECT 1;')
        self.migration('check',fail='版本冲突')

    def test_new_migration(self):
        path=Path(self.migration('new','ABC123_add_note'))
        self.migration('check',fail='空迁移')
        path.write_text('ALTER TABLE @@table@@ ADD COLUMN note VARCHAR(30);')
        self.migration('check',fail='尚未登记')
        self.migration('record')
        self.migration('check')

    def test_pg_guards(self):
        vendor = self.dir.parent/'postgresql'
        vendor.mkdir(exist_ok=True)
        for ddl, error in [
            ('CREATE TABLE biz_bad (id INT);', 'tenant_id'),
            ('DROP /* blocked */ TABLE biz_bad;', '禁止'),
            ('TRUNCATE TABLE biz_bad;', '禁止'),
            ('CREATE UNIQUE INDEX bad ON biz_bad(id) WHERE ;', 'WHERE'),
            ('ALTER TABLE biz_bad ADD CHECK ();', 'CHECK'),
        ]:
            with self.subTest(ddl=ddl):
                (vendor/'V009__invalid.sql').write_text(ddl)
                self.migration('record','--dialect','postgres',fail=error)
        (vendor/'V009__invalid.sql').unlink()
        (vendor/'V002__collision.sql').write_text('SELECT 1;')
        self.migration('check','--dialect','postgres',fail='版本冲突')

    def test_illegal_artifact(self):
        with zipfile.ZipFile(self.copy/'bad.jar','w') as f:
            f.writestr('BOOT-INF/classes/demo/seed.sql','SELECT 1;')
        self.migration('check','--jar','bad.jar',fail='禁止打包')

    def test_nonlocal_seed(self):
        # 在源码模板目录运行时，先按生成器的规则展开两个数据库分支。
        script=self.copy/'scripts/seed.py'
        source=script.read_text()
        blocks=r'@{2}(mysql|postgresql)@{2}\n(.*?)@{2}enddb@{2}\n'
        for vendor in (('postgresql','mysql') if re.search(blocks,source,re.S) else ('generated',)):
            with self.subTest(vendor=vendor):
                script.write_text(re.sub(blocks,lambda m: m[2] if m[1]==vendor else '',source,flags=re.S))
                result=subprocess.run([sys.executable,'scripts/seed.py','demo'],cwd=self.copy,
                    env={**os.environ,'COMPOSE_PROJECT_NAME':'production'},capture_output=True,text=True)
                self.assertNotEqual(result.returncode,0)
                self.assertIn('仅允许本地',result.stderr)


if __name__=='__main__':
    unittest.main()
