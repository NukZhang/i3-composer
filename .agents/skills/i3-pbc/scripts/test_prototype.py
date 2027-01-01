import json
import runpy
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from generate import ROOT, generate
from prototype import extract_semantic_spec


class PrototypeTest(unittest.TestCase):
    def test_semantic_guards(self):
        with TemporaryDirectory() as tmp:
            out = Path(tmp)/'app'
            source = Path(tmp)/'prototype'
            source.mkdir()
            html = source/'index.html'
            html.write_text('''<style>:root{--bg:#fff}.theme-dark{--bg:#000}</style>
            <main data-page="P2-01" data-route="/monitor"><h1>监测</h1>
            <input name="stationCode"><select id="alarmLevel"></select>
            <div data-drawer="station"><div data-drawer="detail">
            <b data-metric="progress" data-unit="%">进度</b></div></div></main>''')
            (source/'second.html').write_text('<h1>详情</h1>')
            spec = json.loads((ROOT/'examples/projects.json').read_text())
            generate(spec,out,source,v5=True)
            doc = json.loads((out/'docs/prototype/semantic-spec.json').read_text())
            self.assertTrue((out/'docs/prototype/mapping.json').exists())
            self.assertTrue(doc['zeroCdnPassed'])
            self.assertEqual(len(doc['pages']),2)
            page = doc['pages'][0]
            self.assertEqual(page['drawerDepth'],2)
            self.assertEqual(page['filters'],['stationCode','alarmLevel'])
            self.assertTrue(page['metricFields'][0]['requireDataComplete'])
            front = out/'frontend'
            self.assertIn('--bg: #000',(front/'src/styles/theme-tokens.css').read_text())
            self.assertIn('progress',(front/'src/shared/metrics.ts').read_text())
            guards = runpy.run_path(str(out/'tests/integration/check_guards.py'))
            guards['FrontendGuards']('test_frontend').test_frontend()
            bad = front/'src/bad.vue'
            bad.write_text('<script src="https://cdn.example/x"></script>\nconst a = supplyTemp ?? 0; const b = progress || 0; const offset = page || 0')
            self.assertEqual(len(guards['check_g05_no_fake_zero'](front)),2)
            self.assertTrue(guards['check_zero_cdn'](front))
            self.assertFalse(extract_semantic_spec(bad)['zeroCdnPassed'])
