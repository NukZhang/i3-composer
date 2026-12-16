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

    def test_amend_latest_text(self):
        op = self.steps[0]
        corrected = dict(op, maxLength=100)
        base = {**self.base, **apply(self.base, op)}
        config = 'backend/src/main/resources/application.yml'
        self.assertIn('shutdown: graceful', base[config])
        # 模拟已安装的旧模板。
        base[config] = base[config].replace('  shutdown: graceful\n','').replace(
            '  lifecycle.timeout-per-shutdown-phase: 30s\n','')
        patch = apply(base, corrected)
        revised = {**base, **patch}
        self.assertIn('shutdown: graceful', patch[config])
        self.assertEqual(revised, {**self.base, **apply({**self.base, config:base[config]}, corrected)})
        self.assertFalse(any(k.startswith(MIG) or k.endswith('migrations.lock.json') for k in patch))
        self.assertIn('maxlength="100"', next(v for k,v in patch.items() if k.endswith('.vue')))
        self.assertIn('value.strip()', next(v for k,v in patch.items() if k.endswith('Controller.java')))
        post = json.loads(patch['contracts/openapi/api.json'])['paths']['/api/projects/{id}/name']['post']
        self.assertEqual(post['requestBody']['content']['application/json']['schema']['properties']['value']['maxLength'],100)
        for limit in [0, 1, -1, 200, True, '100']:
            with self.assertRaises(ValueError):
                apply(base, dict(op, maxLength=limit))
        with self.assertRaises(ValueError):
            apply(base, dict(corrected, title='另一需求'))
        with self.assertRaises(ValueError):
            apply(revised, corrected)
        with self.assertRaises(ValueError):
            apply({**base, **apply(base, self.steps[1])}, corrected)
        controller = next(k for k in patch if k.endswith('Controller.java'))
        with self.assertRaises(ValueError):
            apply({**base, controller:base[controller]+'// 手改'},corrected)

    def test_value_upgrade_requires_exact_predecessor(self):
        from unittest.mock import patch
        from increment import API
        for op in self.steps[2:]:
            with self.subTest(operation=op['operation']):
                # 用升级前同一套模板重建工作台已经提交的原文件。
                with patch('increment.strengthen'):
                    before = {**self.base, **apply(self.base, op)}
                upgrade = apply(before,op)
                actual = {**before, **upgrade}
                fresh = {**self.base, **apply(self.base,op)}
                for k,v in upgrade.items():
                    self.assertFalse(k.startswith('database/'))
                    if not k.endswith('values-upgrade.json'):
                        self.assertEqual(v, fresh[k])
                route = json.loads(actual[INDEX])[op['story']]['path']
                responses = json.loads(actual[API])['paths'][route]['post']['responses']
                self.assertEqual(responses['400']['description'],'INVALID_'+op['name'].upper()+'_VALUE')
                panel = next(k for k in upgrade if k.endswith('.vue'))
                self.assertIn('data-testid="'+op['name']+'-input"',actual[panel])
                for changed in [actual, fresh, {**before,panel:before[panel]+'<!-- 手改 -->'}]:
                    with self.assertRaises(ValueError):
                        apply(changed,op)
                with self.assertRaises(ValueError):
                    apply(before,dict(op,version='20261231010101'))
