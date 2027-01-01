import json
import subprocess
import sys
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from generate import ROOT, generate
from increment import apply, LOCK


class AggregateTest(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.out = Path(temp.name)/'project'
        spec = json.loads((ROOT/'examples/v5-project.json').read_text())
        generate(dict(spec, database='postgresql'), self.out, v5=True)
        self.base = {p.relative_to(self.out).as_posix(): p.read_text()
                     for p in self.out.rglob('*') if p.is_file()}
        self.op = dict(operation='aggregate', module='heating_station', entity='HeatingStation',
                       table='biz_heating_station', database='postgresql', apiPrefix='/api/v1/heating-stations',
                       fields=[dict(name='stationCode', column='station_code', sqlType='VARCHAR(64)',
                                    javaType='String', nullable=False),
                               dict(name='ratedLoadMw', column='rated_load_mw', sqlType='NUMERIC(12,2)',
                                    javaType='BigDecimal', nullable=True),
                               dict(name='status', column='status', sqlType='VARCHAR(32)', javaType='String',
                                    nullable=False, default="'ACTIVE'")],
                       partialUniqueIndexes=[dict(name='uq_station', columns=['tenant_id', 'station_code'],
                                                  where='deleted_at IS NULL')],
                       operations=['list', 'detail', 'create', 'update', 'transition'])

    def test_aggregate(self):
        patch = apply(self.base, self.op)
        self.assertEqual(patch, apply(self.base, self.op))
        sql = ''.join(v for k, v in patch.items() if k.endswith('.sql'))
        self.assertIn("biz_heating_station (\n    tenant_id", sql)
        self.assertIn('(tenant_id, station_code) WHERE deleted_at IS NULL', sql)
        for suffix in ('Mapper.java', 'Mapper.xml', 'Controller.java', 'Service.java', 'Test.java'):
            self.assertTrue(any(k.endswith('HeatingStation'+suffix) for k in patch))
        subprocess.run([sys.executable, ROOT/'scripts/increment.py', '--spec', '-'], cwd=self.out,
                       input=json.dumps(self.op), text=True, check=True)
        subprocess.run([sys.executable, 'scripts/migrations.py', 'check'], cwd=self.out, check=True)
        for p, body in patch.items():
            self.assertEqual((self.out/p).read_text(), body)

    def test_module(self):
        second = dict(self.op, entity='Meter', table='biz_meter', apiPrefix='/api/meters', partialUniqueIndexes=[])
        patch = apply(self.base, dict(operation='module', entities=[self.op, second]))
        self.assertEqual(len(json.loads(patch[LOCK])), len(json.loads(self.base[LOCK]))+3)
        transitions = dict(self.op, transitions=[{'from': 'ACTIVE', 'to': 'OFFLINE'}])
        service = next(v for k, v in apply(self.base, transitions).items() if k.endswith('StationService.java'))
        self.assertIn('ACTIVE->OFFLINE', service)
        self.assertIn('.eq("status", from).set("status", to)', service)
        for bad in [dict(module='../outside'), dict(module='class'), dict(fields=[dict(self.op['fields'][0], default="1; DROP TABLE x")])]:
            with self.assertRaises(ValueError):
                apply(self.base, dict(self.op, **bad))
        with self.assertRaises(ValueError):
            apply({**self.base, **patch}, self.op)
