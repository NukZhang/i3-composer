import { randomBytes } from 'node:crypto';
import { mkdir, readdir, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import {
  CURRENT_SCHEMA_VERSION,
  DaprRepository,
  decodeRecordDocument,
  extractSchemaVersion,
  isDaprEnabled,
  resolveDataDir,
  resolveLegacyDataDir,
  type BootstrapMeta,
} from '../daprstore/store.js';
import type { Fields, RecordData, Repository } from '../domain/service.js';

export { CURRENT_SCHEMA_VERSION, resolveDataDir } from '../daprstore/store.js';

const BOOTSTRAP_META_FILE = 'bootstrap_meta.json';
const ID_PATTERN = /^[a-f0-9]{32}$/;

/**
 * 按运行环境自动选择持久化实现：检测到 DAPR_HTTP_ENDPOINT / DAPR_HTTP_PORT 时走
 * Dapr State Store HTTP API（并执行一次性 file->dapr 迁移），否则回退本地文件目录。
 */
export async function openRepository(dir: string): Promise<Repository> {
  if (isDaprEnabled()) {
    const repo = DaprRepository.openFromEnv();
    await repo.initialize(dir.trim() || resolveLegacyDataDir());
    return repo;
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
    const chosen = dir.trim() || resolveDataDir();
    if (!chosen) throw new Error('必须配置 I3_SPEC_DATA_DIR 或 I3_DATA_DIR');
    const target = resolve(chosen);
    await mkdir(target, { mode: 0o700, recursive: true });
    const repo = new FileRepository(target);
    await repo.verifyAndBootstrap();
    return repo;
  }

  /**
   * 启动时严格校验本地既有状态文件与 bootstrap_meta.json（Fail-Closed），
   * 绝不因损坏 JSON 静默清空或覆写回默认种子。
   */
  private async verifyAndBootstrap(): Promise<void> {
    const metaPath = join(this.dir, BOOTSTRAP_META_FILE);
    let hasMeta = false;
    try {
      const rawMetaText = (await readFile(metaPath, 'utf8')).trim();
      const parsed = JSON.parse(rawMetaText) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error(`${BOOTSTRAP_META_FILE} 必须为 JSON 对象`);
      }
      const ver = extractSchemaVersion(parsed as Record<string, unknown>);
      if (ver < 0 || ver > CURRENT_SCHEMA_VERSION) {
        throw new Error(`${BOOTSTRAP_META_FILE} 包含不兼容的 schemaVersion=${ver}`);
      }
      hasMeta = true;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT') {
        throw new Error(`解析 ${BOOTSTRAP_META_FILE} 失败（Fail-Closed，拒绝清空覆写）: ${String(error)}`);
      }
    }

    const entries = await readdir(this.dir, { withFileTypes: true });
    let existingCount = 0;
    for (const entry of entries) {
      if (entry.isDirectory()) continue;
      const name = entry.name;
      if (
        name === BOOTSTRAP_META_FILE ||
        name.startsWith('.') ||
        name.includes('.migrated.') ||
        !name.endsWith('.json')
      ) {
        continue;
      }
      const text = (await readFile(join(this.dir, name), 'utf8')).trim();
      let parsed: unknown;
      try {
        parsed = JSON.parse(text) as unknown;
      } catch (error) {
        throw new Error(`解析本地文件 ${name} 失败（Fail-Closed，拒绝清空覆写）: ${String(error)}`);
      }
      if (name === 'state.json' || name === 'records.json') {
        existingCount++;
        continue;
      }
      const id = name.slice(0, -5);
      if (!ID_PATTERN.test(id)) continue;
      decodeRecordDocument(id, parsed);
      existingCount++;
    }

    if (!hasMeta) {
      const now = new Date().toISOString();
      const meta: BootstrapMeta = {
        schemaVersion: CURRENT_SCHEMA_VERSION,
        seeded: true,
        initializedAt: now,
        ...(existingCount > 0 ? { migratedFrom: 'legacy-v0', migratedAt: now } : {}),
      };
      const tmp = join(this.dir, `.${BOOTSTRAP_META_FILE}.${randomBytes(6).toString('hex')}.tmp`);
      await writeFile(tmp, JSON.stringify(meta), { flag: 'wx', mode: 0o600, flush: true });
      try {
        await rename(tmp, metaPath);
      } catch (error) {
        await rm(tmp, { force: true });
        throw error;
      }
    }
  }

  async create(fields: Fields): Promise<RecordData> {
    const id = randomBytes(16).toString('hex');
    const record: RecordData = { id, fields: { ...fields } };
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
    if (!ID_PATTERN.test(id)) return undefined;
    try {
      const text = await readFile(join(this.dir, id + '.json'), 'utf8');
      const parsed = JSON.parse(text) as unknown;
      return decodeRecordDocument(id, parsed);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') return undefined;
      throw error;
    }
  }
}
