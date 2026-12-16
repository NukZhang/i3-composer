import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from generate import ROOT, generate


class GeneratorTest(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name) / 'app'
        self.spec = json.loads((ROOT/'examples/projects.json').read_text(encoding='utf8'))

    def test_does_not_replace_existing_project(self):
        self.out.mkdir()
        source = self.out / 'custom.java'
        source.write_text('keep')
        with self.assertRaises(FileExistsError):
            generate(self.spec, self.out)
        self.assertEqual(source.read_text(), 'keep')

    def test_read_only_has_no_dispatcher_or_broker(self):
        generate(self.spec, self.out)
        self.assertFalse((self.out/'dapr/components/pubsub.yaml').exists())
        self.assertFalse(list(self.out.rglob('Outbox.java')))
        self.assertEqual(json.loads((self.out/'pbc.json').read_text()), self.spec)

    def test_deployment_components_follow_feature_scope(self):
        for name, expected in [('projects', {'cache.yaml'}), ('tickets', {'cache.yaml', 'pubsub.yaml'})]:
            spec = json.loads((ROOT/'examples'/f'{name}.json').read_text())
            deploy = self.out / name / 'deploy'
            generate(spec, deploy.parent)
            self.assertEqual({p.name for p in (deploy/'components').glob('*.yaml') if p.name != 'kustomization.yaml'}, expected)
            for file in deploy.rglob('*'):
                if file.is_file():
                    self.assertNotIn('@@', file.read_text())

    def test_rejects_unsupported_or_unsafe_inputs(self):
        for patch in [{'approval': True}, {'slug':'../x'}, {'entity':'../../x'},
                      {'writers':['unknown']}, {'fields':[['x','X','float']]},
                      {'title':'<script>'}, {'cases':[]}, {'fixtures':self.spec['fixtures'][:1]}]:
            with self.subTest(patch=patch), self.assertRaises(ValueError):
                generate({**self.spec, **patch}, self.out)
            self.assertFalse(self.out.exists())

    def test_unique_is_opt_in(self):
        spec = json.loads((ROOT/'examples/suppliers.json').read_text())
        for field in ['rating','unknown']:
            with self.assertRaises(ValueError):
                generate({**spec,'unique':field}, self.out)
        generate({**spec,'unique':'name'},self.out)
        self.assertIn('biz_suppliers (f_name)',(self.out/'database/migrations/common/V004__unique_key.sql').read_text())
        self.assertIn('409',json.loads((self.out/'contracts/openapi/api.json').read_text())['paths']['/api/suppliers']['post']['responses'])

    def test_project_contract_matches_api_and_scope(self):
        spec = json.loads((ROOT/'examples/project-management.json').read_text())
        generate(spec,self.out)
        api = json.loads((self.out/'contracts/openapi/api.json').read_text())
        self.assertEqual(set(api['paths']['/api/projects']), {'get','post'})
        create = api['components']['schemas']['Create']
        self.assertEqual(create['properties']['progress']['maximum'],100)
        self.assertNotIn('scope',create['properties'])
        self.assertTrue((self.out/'contracts/events/projects.created.json').exists())

    def test_v4_opt_in_and_skill_bundle(self):
        generate(self.spec,self.out)
        self.assertEqual(len(list(self.out.glob('.agents/skills/*/SKILL.md'))),18)
        self.assertEqual(json.loads((self.out/'integrations.yaml').read_text())['dependencies'],[])
        self.assertFalse(list(self.out.rglob('*Approval*.java')))
        self.assertTrue((self.out/'.specify/scripts/bash/check-prerequisites.sh').is_file())
        with self.assertRaises(ValueError):
            generate(dict(self.spec,integrationProfile='project-approval'),self.out.parent/'unsafe')

    def test_approval_declares_real_files(self):
        generate(json.loads((ROOT/'examples/project-management.json').read_text()),self.out)
        dep=json.loads((self.out/'integrations.yaml').read_text())['dependencies'][0]
        for field in ['contract','webhook','adapter','port','callback','verification']:
            self.assertTrue((self.out/dep[field]).is_file())
        self.assertEqual(json.loads((self.out/'.specify/feature.json').read_text())['feature_directory'],
                         'specs/002-project-approval')

    def test_invalid_aggregation_and_ranges(self):
        for patch in [{'summary':'name'}, {'ranges':{'progress':[0,10]}}, {'scopes':{'east':'<tag>'}}]:
            with self.subTest(patch=patch), self.assertRaises(ValueError):
                generate({**self.spec,**patch},self.out)
            self.assertFalse(self.out.exists())

    def test_new_domain_does_not_inherit_example_entities(self):
        spec = dict(self.spec, entity='Warehouse', slug='warehouses', title='仓库',
                    fields=[['area','面积','int']], fixtures=[['A','east',2],['B','west',3]])
        generate(spec, self.out)
        self.assertTrue((self.out/'backend/src/main/java/pbc/modules/warehouse/domain/Warehouse.java').exists())
        self.assertFalse(list(self.out.rglob('Project*.java')))
        for path in self.out.rglob('*'):
            if path.is_file():
                self.assertNotIn('@@', path.read_text(encoding='utf8'))


if __name__ == '__main__':
    unittest.main()
