import assert from 'node:assert/strict';
import { once } from 'node:events';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test, type TestContext } from 'node:test';
import { Service, type Fields, type RecordData } from '../src/domain/service.js';
import { FileRepository } from '../src/filestore/store.js';
import { handler } from '../src/httpapi/handler.js';

type Scenario = {
  test: string; id: string; title: string; given: string; when: string; then: string;
  action: string; lookupExisting?: boolean; input: Fields; expectedStatus: number;
};
const scenarios: Scenario[] = /* SPEC_CASES */ [];

async function listen(context: TestContext, directory: string): Promise<string> {
  const server = createServer(handler(new Service(await FileRepository.open(directory))));
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  context.after(() => new Promise<void>((resolve, reject) => {
    server.close(error => error ? reject(error) : resolve());
  }));
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  return 'http://127.0.0.1:' + address.port;
}

async function register(base: string, fields: Fields): Promise<Response> {
  return fetch(base + '/records', { method: 'POST', body: JSON.stringify(fields) });
}

for (const scenario of scenarios) {
  test(scenario.test, async context => {
    const dir = await mkdtemp(join(tmpdir(), 'spec-node-'));
    context.after(() => rm(dir, { recursive: true, force: true }));
    let base = await listen(context, dir);
    let response: Response;
    let expectedID: string | undefined;
    if (scenario.action === 'register') {
      response = await register(base, scenario.input);
    } else {
      let id = '00000000000000000000000000000000';
      if (scenario.lookupExisting) {
        const created = await register(base, scenario.input);
        assert.equal(created.status, 201);
        id = (await created.json() as RecordData).id;
        expectedID = id;
        assert.ok(await readFile(join(dir, id + '.json')));
        base = await listen(context, dir);
      }
      response = await fetch(base + '/records/' + id);
    }
    assert.equal(response.status, scenario.expectedStatus, scenario.id + ' ' + scenario.then);
    if (response.ok) {
      const record = await response.json() as RecordData;
      assert.match(record.id, /^[a-f0-9]{32}$/);
      if (expectedID !== undefined) assert.equal(record.id, expectedID);
      assert.deepEqual(record.fields, scenario.input);
    } else {
      await response.text();
    }
  });
}
