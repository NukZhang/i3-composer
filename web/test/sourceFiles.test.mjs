import test from 'node:test';
import assert from 'node:assert/strict';
import { DEFAULT_SOURCE_MANIFESTS, readSourceFolder } from '../src/sourceFiles.js';

function fakeFile(relativePath, text) {
  const bytes = new TextEncoder().encode(text);
  return {
    webkitRelativePath: relativePath,
    size: bytes.byteLength,
    async arrayBuffer() {
      return bytes.buffer;
    },
  };
}

test('readSourceFolder 支持导入 Java V5 (backend/pom.xml)、根 pom.xml、Go 与 Node 目录', async () => {
  const javaV5 = await readSourceFolder([
    fakeFile('my-pbc/pbc.yaml', 'version: v5\n'),
    fakeFile('my-pbc/backend/pom.xml', '<project/>'),
    fakeFile('my-pbc/frontend/package.json', '{"name":"ui"}'),
  ], DEFAULT_SOURCE_MANIFESTS);
  assert.equal(javaV5['backend/pom.xml'], '<project/>');
  assert.equal(javaV5['pbc.yaml'], 'version: v5\n');

  const rootPom = await readSourceFolder([
    fakeFile('svc/pom.xml', '<project/>'),
    fakeFile('svc/src/main/java/App.java', 'class App {}'),
  ], DEFAULT_SOURCE_MANIFESTS);
  assert.equal(rootPom['pom.xml'], '<project/>');

  const goRepo = await readSourceFolder([
    fakeFile('go-svc/go.mod', 'module demo\n'),
    fakeFile('go-svc/main.go', 'package main\n'),
  ], DEFAULT_SOURCE_MANIFESTS);
  assert.equal(goRepo['go.mod'], 'module demo\n');

  await assert.rejects(
    () => readSourceFolder([fakeFile('empty/README.md', '# hi')], DEFAULT_SOURCE_MANIFESTS),
    /缺少工程入口文件/,
  );
});
