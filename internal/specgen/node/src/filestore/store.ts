import { randomBytes } from 'node:crypto';
import { mkdir, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { DaprRepository, isDaprEnabled } from '../daprstore/store.js';
import type { Fields, RecordData, Repository } from '../domain/service.js';

/**
 * 按运行环境自动选择持久化实现：检测到 DAPR_HTTP_ENDPOINT / DAPR_HTTP_PORT 时走
 * Dapr State Store HTTP API，否则无缝回退本地文件目录以兼容离线单测与无 Sidecar 预览。
 */
export async function openRepository(dir: string): Promise<Repository> {
  if (isDaprEnabled()) {
    return DaprRepository.openFromEnv();
  }
  return FileRepository.openLocal(dir);
}

export class FileRepository implements Repository {
  private readonly dir: string;

  private constructor(dir: string) {
    this.dir = dir;
  }

  static async open(dir: string): Promise<Repository> {
    return openRepository(dir);
  }

  static async openLocal(dir: string): Promise<FileRepository> {
    if (!dir.trim()) throw new Error('必须配置 I3_SPEC_DATA_DIR');
    const target = resolve(dir);
    await mkdir(target, { mode: 0o700, recursive: true });
    return new FileRepository(target);
  }

  async create(fields: Fields): Promise<RecordData> {
    const id = randomBytes(16).toString('hex');
    const record = { id, fields };
    const temporary = join(this.dir, id + '.tmp');
    await writeFile(temporary, JSON.stringify(record), { flag: 'wx', mode: 0o600, flush: true });
    try {
      await rename(temporary, join(this.dir, id + '.json'));
    } catch (error) {
      await rm(temporary, { force: true });
      throw error;
    }
    return record;
  }

  async find(id: string): Promise<RecordData | undefined> {
    if (!/^[a-f0-9]{32}$/.test(id)) return undefined;
    try {
      return JSON.parse(await readFile(join(this.dir, id + '.json'), 'utf8')) as RecordData;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') return undefined;
      throw error;
    }
  }
}
