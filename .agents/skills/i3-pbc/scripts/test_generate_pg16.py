import json
import os
import subprocess
import sys
import unittest
import zipfile
from pathlib import Path
from tempfile import TemporaryDirectory

from generate import ROOT, generate
from increment import apply


class Postgres16Test(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name)/'project'
        self.spec = json.loads((ROOT/'examples/suppliers.json').read_text())
        self.spec.update(database='postgresql', pgExtensions=['btree_gist'],
            pgColumns=dict(start_at='timestamptz', end_at='timestamptz', deleted_at='timestamptz',
                           approver_id='varchar(64)', submitter_id='varchar(64)', executor_id='varchar(64)',
                           verifier_id='varchar(64)', device_id='varchar(64)', status='varchar(64)'),
            partialUniqueIndexes=[dict(name='uq_active', columns=['f_name'], where='deleted_at IS NULL')],
            exclusionConstraints=[dict(name='excl_device', columns=['device_id'], range=['start_at','end_at'],
                                       where="status <> 'CANCELLED'")],
            checkConstraints=[dict(name='chk_roles', expression='(approver_id IS NULL OR approver_id <> submitter_id)'
                                   ' AND (verifier_id IS NULL OR verifier_id <> executor_id)')])

    def test_project(self):
        generate(self.spec, self.out, v5=True)
        migrations = self.out/'database/migrations'
        files = sorted(migrations.glob('*/*.sql'))
        self.assertEqual([f.name[:4] for f in files], ['V001','V002','V003','V004'])
        self.assertNotIn('VARBINARY', ''.join(f.read_text() for f in files))
        self.assertIn("CREATE TABLE biz_suppliers (\n  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default'", files[0].read_text())
        self.assertIn('(tenant_id, scope_key)', files[0].read_text())
        for clause in ['CREATE EXTENSION IF NOT EXISTS btree_gist', '(tenant_id, f_name) WHERE deleted_at IS NULL',
                       'EXCLUDE USING gist', "tstzrange(start_at, end_at, '[)') WITH &&", 'CHECK ((approver_id',
                       'verifier_id <> executor_id']:
            self.assertIn(clause, files[-1].read_text())
        for path, text in [('compose.yaml','postgres:16-alpine'), ('compose.yaml','pg_isready'),
                           ('backend/pom.xml','flyway-database-postgresql'), ('pbc.yaml','provider: postgresql16')]:
            self.assertIn(text,(self.out/path).read_text())
        lock = json.loads((self.out/'database/migrations.lock.json').read_text())
        self.assertIn('postgresql/V004__pg_constraints.sql', lock)
        cmd = [sys.executable, 'scripts/migrations.py']
        subprocess.run(cmd+['check'], cwd=self.out, check=True)
        with zipfile.ZipFile(self.out/'app.jar','w') as jar:
            for f in files:
                jar.write(f, 'BOOT-INF/classes/db/migration/'+f.relative_to(migrations).as_posix())
        subprocess.run(cmd+['artifact','app.jar'], cwd=self.out, check=True)
        subprocess.run([sys.executable,'tests/integration/check_guards.py'], cwd=self.out, check=True)
        files[-1].write_text(files[-1].read_text().split('\n',1)[1])
        result = subprocess.run(cmd+['record'], cwd=self.out, capture_output=True, text=True)
        self.assertNotEqual(result.returncode,0)
        self.assertIn('btree_gist', result.stderr)

    def test_invalid_inputs(self):
        for patch in [dict(database='mysql'),dict(pgExtensions=[]),dict(pgExtensions=['untrusted']),
                      dict(partialUniqueIndexes=[dict(name='uq',columns=['unknown'],where='id IS NULL')]),
                      dict(checkConstraints=[dict(name='chk',expression='id = id); DROP TABLE biz_suppliers; --')]),
                      dict(checkConstraints=[dict(name='chk',expression='pg_sleep(10)')])]:
            with self.subTest(patch=patch), self.assertRaises(ValueError):
                generate(dict(self.spec,**patch),self.out,v5=True)

    def test_increment_history(self):
        spec = json.loads((ROOT/'examples/v5-project.json').read_text())
        generate(dict(spec,database='postgresql'),self.out,v5=True)
        base = {f.relative_to(self.out).as_posix():f.read_text() for f in self.out.rglob('*') if f.is_file()}
        for op in json.loads((ROOT/'examples/v5-increments.json').read_text()):
            base.update(apply(base,op))
        self.assertIn("tenant_id VARCHAR(64)", next(v for k,v in base.items() if k.endswith('.sql') and 'parent_id' in v))

    @unittest.skipUnless(os.getenv('PBC_PG_TEST_JDBC_URL'), '需要独立 PostgreSQL 16 测试库')
    def test_postgres_flyway(self):
        generate(self.spec,self.out,v5=True)
        resources = self.out/'backend/src/test/resources'
        resources.mkdir(parents=True,exist_ok=True)
        (resources/'pg-constraints.sql').write_text((ROOT/'scripts/pg16_probe.sql').read_text())
        subprocess.run(['mvn','-o','-Dtest=PostgresMigrationTest','test'],cwd=self.out/'backend',check=True)
