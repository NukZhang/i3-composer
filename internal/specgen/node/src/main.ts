import { createServer } from 'node:http';
import { Service } from './domain/service.js';
import { FileRepository } from './filestore/store.js';
import { handler } from './httpapi/handler.js';

const repository = await FileRepository.open(process.env.I3_SPEC_DATA_DIR ?? '');
const addr = /^(127\.0\.0\.1|0\.0\.0\.0):(\d+)$/.exec(process.env.ADDR ?? '127.0.0.1:0');
if (!addr) throw new Error('ADDR 必须是 127.0.0.1:<port> 或 0.0.0.0:<port>');
const server = createServer(handler(new Service(repository)));
server.listen(Number(addr[2]), addr[1], () => {
  const actual = server.address();
  if (actual && typeof actual !== 'string') console.error('listen=' + addr[1] + ':' + actual.port);
});
