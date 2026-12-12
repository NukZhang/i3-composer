import { createServer } from 'node:http';
import { Service } from './domain/service.js';
import { FileRepository, resolveDataDir } from './filestore/store.js';
import { handler } from './httpapi/handler.js';

const repository = await FileRepository.open(resolveDataDir());
const addr = /^(127\.0\.0\.1|0\.0\.0\.0):(\d+)$/.exec(process.env.ADDR ?? '127.0.0.1:0');
if (!addr) throw new Error('ADDR 必须是 127.0.0.1:<port> 或 0.0.0.0:<port>');
const server = createServer(handler(new Service(repository)));
server.listen(Number(addr[2]), addr[1], () => {
  const actual = server.address();
  if (actual && typeof actual !== 'string') console.error('listen=' + addr[1] + ':' + actual.port);
});

let shuttingDown = false;
function gracefulShutdown(signal: NodeJS.Signals): void {
  if (shuttingDown) return;
  shuttingDown = true;
  console.error(`收到 ${signal}，开始优雅停机...`);
  const timer = setTimeout(() => {
    console.error('优雅停机达到 5s 超时，退出进程');
    process.exit(0);
  }, 5000);
  timer.unref();
  server.close(() => {
    clearTimeout(timer);
    process.exit(0);
  });
}

process.on('SIGINT', () => gracefulShutdown('SIGINT'));
process.on('SIGTERM', () => gracefulShutdown('SIGTERM'));
