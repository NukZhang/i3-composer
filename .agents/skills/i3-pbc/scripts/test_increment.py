import json
import unittest
from tempfile import TemporaryDirectory
from pathlib import Path
from generate import ROOT, generate
from increment import apply, MIG, INDEX
from preview import preview


class IncrementTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.out = self.root/'project'
        initial = json.loads((ROOT/'examples/v5-project.json').read_text())
        self.steps = json.loads((ROOT/'examples/v5-increments.json').read_text())
        generate(initial,self.out,v5=True)
        self.base = {p.relative_to(self.out).as_posix():p.read_text()
                     for p in self.out.rglob('*') if p.is_file()}

    def test_preserve_history_and_dependencies(self):
        base = self.base.copy()
        for op in self.steps:
            patch = apply(base,op)
            self.assertFalse(any(k.startswith(MIG) and k in base for k in patch))
            self.assertNotIn('backend/pom.xml',patch)
            self.assertEqual(patch,apply(base,op))
            base.update(patch)
            with self.assertRaises(ValueError):
                apply(base,op)
        self.assertEqual(len(json.loads(base[INDEX])),4)
        self.assertEqual(base['pbc.json'], self.base['pbc.json'])
        self.assertIn('mybatis-plus',base['backend/pom.xml'])
        self.assertEqual(len([p for p in base if p.endswith('Repository.xml')]),4)

    def test_conflicts(self):
        op = self.steps[0]
        for replacement in [dict(dependsOn=['US-99']),dict(name='code'),dict(name='../x'),
                            dict(mode='extend'),dict(operation='drop'),dict(sql='untrusted')]:
            with self.assertRaises(ValueError):
                apply(self.base,dict(op,**replacement))
        expanded = dict(self.base,**apply(self.base,op))
        with self.assertRaises(ValueError):
            apply(expanded,dict(self.steps[1],version=op['version']))
        self.base[MIG+'V001__business.sql'] += ' '
        with self.assertRaises(ValueError):
            apply(self.base,op)

    def test_preview_preserves_custom_source(self):
        view = self.out/'frontend/src/modules/project/views/ProjectList.vue'
        original = '<!-- 保留 -->\n'+view.read_text()
        view.write_text(original)
        contract = self.root/'op.json'
        contract.write_text(json.dumps(self.steps[0]))
        target = self.root/'diff'
        preview(self.out,contract,target)
        self.assertEqual(view.read_text(),original)
        self.assertIn('保留',(target/view.relative_to(self.out)).read_text())
        with self.assertRaises(ValueError):
            preview(self.out,contract,target)
        view.write_text('custom')
        with self.assertRaises(ValueError):
            preview(self.out,contract,self.root/'again')
