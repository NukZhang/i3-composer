"""在临时副本验证迁移和制品的失败分支，不访问业务库。"""
from pathlib import Path
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import zipfile

ROOT = Path(__file__).resolve().parents[2]


class GuardTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.copy = Path(tmp.name)
        for folder in ['scripts','database']:
            shutil.copytree(ROOT/folder,self.copy/folder)
        self.dir = self.copy/'database/migrations/common'

    def migration(self,*args,fail=''):
        result = subprocess.run([sys.executable,'scripts/migrations.py',*args],
                                cwd=self.copy,capture_output=True,text=True)
        if fail:
            self.assertNotEqual(result.returncode,0)
            self.assertIn(fail,result.stderr)
        else:
            self.assertEqual(result.returncode,0,result.stderr)
        return result.stdout.strip()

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

    def test_illegal_artifact(self):
        with zipfile.ZipFile(self.copy/'bad.jar','w') as f:
            f.writestr('BOOT-INF/classes/demo/seed.sql','SELECT 1;')
        self.migration('check','--jar','bad.jar',fail='禁止打包')

    def test_nonlocal_seed(self):
        result=subprocess.run([sys.executable,'scripts/seed.py','demo'],cwd=self.copy,
            env={**os.environ,'COMPOSE_PROJECT_NAME':'production'},capture_output=True,text=True)
        self.assertNotEqual(result.returncode,0)
        self.assertIn('仅允许本地',result.stderr)


if __name__=='__main__':
    unittest.main()
