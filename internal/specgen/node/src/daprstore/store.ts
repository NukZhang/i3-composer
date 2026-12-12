import { randomBytes } from 'node:crypto';
import { existsSync, statSync, type Stats } from 'node:fs';
import { readdir, readFile, rename, stat } from 'node:fs/promises';
import { join } from 'node:path';
import type { Fields, RecordData, Repository } from '../domain/service.js';

export const CURRENT_SCHEMA_VERSION = 1;

const DEFAULT_STORE_NAME = 'statestore';
const INDEX_KEY = 'records:index';
const RECORD_KEY_PREFIX = 'record:';
const DEFAULT_BOOTSTRAP_META_KEY = 'bootstrap:meta';
const BOOTSTRAP_META_FILE = 'bootstrap_meta.json';
const ID_PATTERN = /^[a-f0-9]{32}$/;

export interface BootstrapMeta {
  schemaVersion: number;
  seeded: boolean;
  migratedFrom?: string;
  migratedAt?: string;
  initializedAt?: string;
}

export interface StoredRecord {
  schemaVersion: number;
  id: string;
  fields: Fields;
}

export interface StoredIndex {
  schemaVersion: number;
  ids: string[];
}

export interface DaprStoreConfig {
  endpoint: string;
  storeName?: string;
  legacyDataDir?: string;
  unitId?: string;
}

interface StateItem {
  key: string;
  value: unknown;
}

/** 判断运行环境是否启用了 Dapr Sidecar（配置了 DAPR_HTTP_ENDPOINT 或 DAPR_HTTP_PORT）。 */
export function isDaprEnabled(env: Record<string, string | undefined> = process.env): boolean {
  return Boolean(env.DAPR_HTTP_ENDPOINT?.trim() || env.DAPR_HTTP_PORT?.trim());
}

/**
 * 按稳定优先级解析本地数据目录：优先 I3_SPEC_DATA_DIR，其次 I3_DATA_DIR。
 * 目录与 Key 中严禁混入版本号、commit 或 tag，避免升级后路径漂移。
 */
export function resolveDataDir(env: Record<string, string | undefined> = process.env): string {
  return env.I3_SPEC_DATA_DIR?.trim() || env.I3_DATA_DIR?.trim() || '';
}

/** 解析一次性 file->dapr 迁移的候选本地目录（优先显式环境变量，兜底既有本地目录）。 */
export function resolveLegacyDataDir(env: Record<string, string | undefined> = process.env): string {
  const configured = resolveDataDir(env);
  if (configured) {
    return configured;
  }
  for (const candidate of ['/data', './data']) {
    if (existsSync(candidate)) {
      try {
        if (statSync(candidate).isDirectory()) {
          return candidate;
        }
      } catch {
        // 忽略无权访问的候选目录
      }
    }
  }
  return '';
}

/** 返回独立于业务数据键的 bootstrap 哨兵键名（<unit>:bootstrap_meta 或 bootstrap:meta）。 */
export function bootstrapMetaKey(unitId?: string): string {
  const clean = unitId?.trim();
  return clean ? `${clean}:bootstrap_meta` : DEFAULT_BOOTSTRAP_META_KEY;
}

/**
 * 将持久化状态文档从历史 schemaVersion 演进到目标版本。
 * 遇到损坏结构或高于当前支持的版本时抛错（Fail-Closed），绝不静默清空或覆写种子。
 */
export function migrateState(
  raw: Record<string, unknown>,
  fromVer: number,
  toVer: number = CURRENT_SCHEMA_VERSION,
): Record<string, unknown> {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    throw new Error('持久化状态文档必须为 JSON 对象');
  }
  if (!Number.isInteger(fromVer) || fromVer < 0) {
    throw new Error(`非法的 schemaVersion=${String(fromVer)}`);
  }
  if (fromVer > toVer) {
    throw new Error(`不兼容的持久化版本 schemaVersion=${fromVer}（当前最高支持 ${toVer}）`);
  }
  const cur: Record<string, unknown> = { ...raw };
  for (let v = fromVer; v < toVer; v++) {
    if (v === 0) {
      if (cur.fields === undefined) {
        cur.fields = {};
      }
      cur.schemaVersion = 1;
    } else {
      throw new Error(`缺少从 schemaVersion=${v} 到 ${v + 1} 的迁移路径`);
    }
  }
  cur.schemaVersion = toVer;
  return cur;
}

export function extractSchemaVersion(raw: Record<string, unknown>): number {
  const val = raw.schemaVersion;
  if (val === undefined || val === null) {
    return 0;
  }
  if (typeof val !== 'number' || !Number.isInteger(val)) {
    throw new Error(`schemaVersion 必须为整数，实际 ${typeof val}`);
  }
  return val;
}

export function decodeRecordDocument(expectedId: string, raw: unknown): RecordData {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    throw new Error(`记录 ${expectedId || '(unknown)'} JSON 结构无效`);
  }
  const obj = raw as Record<string, unknown>;
  const fromVer = extractSchemaVersion(obj);
  const migrated = migrateState(obj, fromVer, CURRENT_SCHEMA_VERSION);
  const id = migrated.id;
  const rawFields = migrated.fields;
  if (typeof id !== 'string' || !ID_PATTERN.test(id) || (expectedId && id !== expectedId)) {
    throw new Error(`记录编号 ${String(id)} 无效或不匹配`);
  }
  if (!rawFields || typeof rawFields !== 'object' || Array.isArray(rawFields)) {
    throw new Error(`记录 ${id} 缺少有效的 fields 对象`);
  }
  const fields: Fields = {};
  for (const [k, v] of Object.entries(rawFields as Record<string, unknown>)) {
    if (typeof v !== 'string') {
      throw new Error(`记录 ${id} 字段 ${k} 值非字符串`);
    }
    fields[k] = v;
  }
  return { id, fields };
}

/** 从标准 Dapr 环境变量解析 HTTP 端点与状态组件名称。 */
export function resolveDaprConfig(env: Record<string, string | undefined> = process.env): DaprStoreConfig {
  const rawEndpoint = env.DAPR_HTTP_ENDPOINT?.trim();
  const rawPort = env.DAPR_HTTP_PORT?.trim();
  const endpoint = rawEndpoint
    ? rawEndpoint.replace(/\/+$/, '')
    : rawPort
      ? `http://127.0.0.1:${rawPort}`
      : '';
  if (!endpoint) {
    throw new Error('必须配置 DAPR_HTTP_ENDPOINT 或 DAPR_HTTP_PORT');
  }
  const storeName = env.DAPR_STATE_STORE?.trim() || DEFAULT_STORE_NAME;
  return {
    endpoint,
    storeName,
    legacyDataDir: resolveLegacyDataDir(env),
    unitId: env.I3_UNIT_ID?.trim(),
  };
}

/**
 * 通过 Node 内置 fetch 对接 Dapr State Store HTTP API（/v1.0/state/{store}）。
 * 零外部依赖，支持一次性 file->dapr 自动迁移、schemaVersion 演进与 Fail-Closed 保护。
 */
export class DaprRepository implements Repository {
  private readonly endpoint: string;
  private readonly storeName: string;
  private readonly metaKey: string;
  private readonly defaultLegacyDir: string;
  private initPromise: Promise<void> | undefined;

  constructor(config: DaprStoreConfig) {
    const endpoint = config.endpoint.trim().replace(/\/+$/, '');
    if (!endpoint) {
      throw new Error('必须配置 Dapr HTTP 地址');
    }
    this.endpoint = endpoint;
    this.storeName = config.storeName?.trim() || DEFAULT_STORE_NAME;
    this.metaKey = bootstrapMetaKey(config.unitId);
    this.defaultLegacyDir = config.legacyDataDir?.trim() || '';
  }

  static openFromEnv(env: Record<string, string | undefined> = process.env): DaprRepository {
    return new DaprRepository(resolveDaprConfig(env));
  }

  static async openAndInitialize(
    env: Record<string, string | undefined> = process.env,
    legacyDataDir?: string,
  ): Promise<DaprRepository> {
    const repo = DaprRepository.openFromEnv(env);
    await repo.initialize(legacyDataDir);
    return repo;
  }

  /**
   * 执行启动初始化：严格校验既有 Dapr 哨兵与数据（Fail-Closed），
   * 当 Dapr 为空且无哨兵且本地目录存在历史 JSON 文件时，执行一次性 file->dapr 迁移并重命名留痕。
   */
  async initialize(legacyDataDir?: string): Promise<void> {
    if (!this.initPromise) {
      const targetDir = legacyDataDir?.trim() || this.defaultLegacyDir;
      this.initPromise = this.bootstrap(targetDir).catch((error: unknown) => {
        this.initPromise = undefined;
        throw error;
      });
    }
    return this.initPromise;
  }

  private async ensureInitialized(): Promise<void> {
    if (!this.initPromise) {
      await this.initialize();
    } else {
      await this.initPromise;
    }
  }

  private async bootstrap(legacyDir: string): Promise<void> {
    const meta = await this.readBootstrapMetaRaw();
    const indexState = await this.readIndexRaw();

    if (meta !== undefined) {
      for (const id of indexState.ids) {
        await this.findRaw(id);
      }
      return;
    }

    if (indexState.exists && indexState.ids.length > 0) {
      for (const id of indexState.ids) {
        await this.findRaw(id);
      }
      const now = new Date().toISOString();
      await this.saveItems([
        {
          key: this.metaKey,
          value: {
            schemaVersion: CURRENT_SCHEMA_VERSION,
            seeded: true,
            initializedAt: now,
          } satisfies BootstrapMeta,
        },
      ]);
      return;
    }

    if (legacyDir) {
      const loaded = await loadLegacyLocalFiles(legacyDir);
      if (loaded.sourceFiles.length > 0) {
        const now = new Date();
        const iso = now.toISOString();
        const items: StateItem[] = [];
        const migratedIds: string[] = [];
        for (const rec of loaded.records) {
          migratedIds.push(rec.id);
          items.push({
            key: RECORD_KEY_PREFIX + rec.id,
            value: {
              schemaVersion: CURRENT_SCHEMA_VERSION,
              id: rec.id,
              fields: { ...rec.fields },
            } satisfies StoredRecord,
          });
        }
        items.push(
          {
            key: INDEX_KEY,
            value: {
              schemaVersion: CURRENT_SCHEMA_VERSION,
              ids: migratedIds,
            } satisfies StoredIndex,
          },
          {
            key: this.metaKey,
            value: {
              schemaVersion: CURRENT_SCHEMA_VERSION,
              seeded: true,
              migratedFrom: 'file',
              migratedAt: iso,
              initializedAt: iso,
            } satisfies BootstrapMeta,
          },
        );
        await this.saveItems(items);
        const suffix = `.migrated.${Math.floor(now.getTime() / 1000)}`;
        for (const srcPath of loaded.sourceFiles) {
          await rename(srcPath, srcPath + suffix);
        }
        console.error(`daprstore: 已完成一次性 file->dapr 自动迁移，共导入 ${loaded.records.length} 条记录（来源目录 ${legacyDir}）`);
        return;
      }
    }

    const now = new Date().toISOString();
    await this.saveItems([
      {
        key: this.metaKey,
        value: {
          schemaVersion: CURRENT_SCHEMA_VERSION,
          seeded: true,
          initializedAt: now,
        } satisfies BootstrapMeta,
      },
    ]);
  }

  private stateURL(key?: string): string {
    const base = `${this.endpoint}/v1.0/state/${encodeURIComponent(this.storeName)}`;
    return key === undefined ? base : `${base}/${encodeURIComponent(key)}`;
  }

  private async saveItems(items: StateItem[]): Promise<void> {
    const response = await fetch(this.stateURL(), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(items),
    });
    if (!response.ok) {
      const detail = (await response.text()).trim();
      throw new Error(`Dapr POST 返回 ${response.status}: ${detail}`);
    }
  }

  private async getRaw(key: string): Promise<unknown> {
    const response = await fetch(this.stateURL(key), { method: 'GET' });
    if (response.status === 204 || response.status === 404) {
      return undefined;
    }
    const text = (await response.text()).trim();
    if (!response.ok) {
      throw new Error(`Dapr GET 返回 ${response.status}: ${text}`);
    }
    if (!text) {
      return undefined;
    }
    try {
      return JSON.parse(text) as unknown;
    } catch (error) {
      throw new Error(`Dapr 状态键 ${key} JSON 解析失败（Fail-Closed）: ${String(error)}`);
    }
  }

  private async readBootstrapMetaRaw(): Promise<BootstrapMeta | undefined> {
    const keys = this.metaKey === DEFAULT_BOOTSTRAP_META_KEY
      ? [this.metaKey]
      : [this.metaKey, DEFAULT_BOOTSTRAP_META_KEY];
    for (const key of keys) {
      const raw = await this.getRaw(key);
      if (raw === undefined) {
        continue;
      }
      if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
        throw new Error(`Dapr 哨兵键 ${key} 结构损坏（Fail-Closed）`);
      }
      const obj = raw as Record<string, unknown>;
      const ver = extractSchemaVersion(obj);
      if (ver < 0 || ver > CURRENT_SCHEMA_VERSION) {
        throw new Error(`Dapr 哨兵键 ${key} schemaVersion=${ver} 不兼容（当前最高支持 ${CURRENT_SCHEMA_VERSION}）`);
      }
      return obj as unknown as BootstrapMeta;
    }
    return undefined;
  }

  private async readIndexRaw(): Promise<{ exists: boolean; ids: string[] }> {
    const raw = await this.getRaw(INDEX_KEY);
    if (raw === undefined) {
      return { exists: false, ids: [] };
    }
    // 兼容旧版 v0 裸数组与新版 v1 带 schemaVersion 的对象；遇到损坏结构直接 Fail-Closed 抛错。
    if (Array.isArray(raw)) {
      const ids: string[] = [];
      for (const item of raw) {
        if (typeof item !== 'string') {
          throw new Error(`Dapr 索引键 ${INDEX_KEY} 包含非字符串元素（Fail-Closed）`);
        }
        if (ID_PATTERN.test(item)) {
          ids.push(item);
        }
      }
      return { exists: true, ids };
    }
    if (!raw || typeof raw !== 'object') {
      throw new Error(`Dapr 索引键 ${INDEX_KEY} 结构损坏（Fail-Closed）`);
    }
    const obj = raw as Record<string, unknown>;
    const ver = extractSchemaVersion(obj);
    if (ver < 0 || ver > CURRENT_SCHEMA_VERSION) {
      throw new Error(`Dapr 索引键 ${INDEX_KEY} schemaVersion=${ver} 不兼容（Fail-Closed）`);
    }
    if (!Array.isArray(obj.ids)) {
      throw new Error(`Dapr 索引键 ${INDEX_KEY} 缺少有效 ids 数组（Fail-Closed）`);
    }
    const ids: string[] = [];
    for (const item of obj.ids) {
      if (typeof item !== 'string') {
        throw new Error(`Dapr 索引键 ${INDEX_KEY} 包含非字符串元素（Fail-Closed）`);
      }
      if (ID_PATTERN.test(item)) {
        ids.push(item);
      }
    }
    return { exists: true, ids };
  }

  private async findRaw(id: string): Promise<RecordData | undefined> {
    if (!ID_PATTERN.test(id)) {
      return undefined;
    }
    const raw = await this.getRaw(RECORD_KEY_PREFIX + id);
    if (raw === undefined) {
      return undefined;
    }
    return decodeRecordDocument(id, raw);
  }

  async create(fields: Fields): Promise<RecordData> {
    await this.ensureInitialized();
    const id = randomBytes(16).toString('hex');
    const record: RecordData = { id, fields: { ...fields } };
    const { ids } = await this.readIndexRaw();
    if (!ids.includes(id)) {
      ids.push(id);
    }
    await this.saveItems([
      {
        key: RECORD_KEY_PREFIX + id,
        value: {
          schemaVersion: CURRENT_SCHEMA_VERSION,
          id: record.id,
          fields: record.fields,
        } satisfies StoredRecord,
      },
      {
        key: INDEX_KEY,
        value: {
          schemaVersion: CURRENT_SCHEMA_VERSION,
          ids,
        } satisfies StoredIndex,
      },
    ]);
    return record;
  }

  async find(id: string): Promise<RecordData | undefined> {
    await this.ensureInitialized();
    return this.findRaw(id);
  }

  async update(id: string, fields: Fields): Promise<RecordData | undefined> {
    await this.ensureInitialized();
    const existing = await this.findRaw(id);
    if (!existing) {
      return undefined;
    }
    const record: RecordData = { id, fields: { ...fields } };
    await this.saveItems([
      {
        key: RECORD_KEY_PREFIX + id,
        value: {
          schemaVersion: CURRENT_SCHEMA_VERSION,
          id: record.id,
          fields: record.fields,
        } satisfies StoredRecord,
      },
    ]);
    return record;
  }

  async delete(id: string): Promise<boolean> {
    await this.ensureInitialized();
    const existing = await this.findRaw(id);
    if (!existing) {
      return false;
    }
    const response = await fetch(this.stateURL(RECORD_KEY_PREFIX + id), { method: 'DELETE' });
    if (!response.ok && response.status !== 404) {
      const detail = (await response.text()).trim();
      throw new Error(`Dapr DELETE 返回 ${response.status}: ${detail}`);
    }
    const { ids } = await this.readIndexRaw();
    const remaining = ids.filter(item => item !== id);
    await this.saveItems([
      {
        key: INDEX_KEY,
        value: {
          schemaVersion: CURRENT_SCHEMA_VERSION,
          ids: remaining,
        } satisfies StoredIndex,
      },
    ]);
    return true;
  }

  async list(): Promise<RecordData[]> {
    await this.ensureInitialized();
    const { ids } = await this.readIndexRaw();
    const records: RecordData[] = [];
    for (const id of ids) {
      const record = await this.findRaw(id);
      if (record) {
        records.push(record);
      }
    }
    return records;
  }
}

async function loadLegacyLocalFiles(legacyDir: string): Promise<{ records: RecordData[]; sourceFiles: string[] }> {
  let info: Stats;
  try {
    info = await stat(legacyDir);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === 'ENOENT') {
      return { records: [], sourceFiles: [] };
    }
    throw error;
  }
  if (!info.isDirectory()) {
    throw new Error(`本地数据路径 ${legacyDir} 不是目录`);
  }

  const entries = (await readdir(legacyDir, { withFileTypes: true }))
    .filter(entry => !entry.isDirectory())
    .map(entry => entry.name)
    .filter(name =>
      name !== BOOTSTRAP_META_FILE &&
      !name.startsWith('.') &&
      !name.includes('.migrated.') &&
      name.endsWith('.json') &&
      (name === 'state.json' || name === 'records.json' || ID_PATTERN.test(name.slice(0, -5))),
    )
    .sort();

  const byId = new Map<string, RecordData>();
  const order: string[] = [];
  const sourceFiles: string[] = [];

  for (const name of entries) {
    const fullPath = join(legacyDir, name);
    const text = (await readFile(fullPath, 'utf8')).trim();
    if (!text) {
      throw new Error(`历史文件 ${name} 内容为空（Fail-Closed）`);
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(text) as unknown;
    } catch (error) {
      throw new Error(`解析历史文件 ${name} JSON 失败（Fail-Closed）: ${String(error)}`);
    }

    const recs = name === 'state.json' || name === 'records.json'
      ? decodeAggregateLegacyJSON(name, parsed)
      : [decodeRecordDocument(name.slice(0, -5), parsed)];

    sourceFiles.push(fullPath);
    for (const rec of recs) {
      if (!byId.has(rec.id)) {
        order.push(rec.id);
      }
      byId.set(rec.id, rec);
    }
  }

  return {
    records: order.map(id => byId.get(id)!),
    sourceFiles,
  };
}

function decodeAggregateLegacyJSON(fileName: string, parsed: unknown): RecordData[] {
  if (Array.isArray(parsed)) {
    return parsed.map(item => decodeRecordDocument('', item));
  }
  if (!parsed || typeof parsed !== 'object') {
    throw new Error(`${fileName} 结构无效（Fail-Closed）`);
  }
  const obj = parsed as Record<string, unknown>;
  const ver = extractSchemaVersion(obj);
  if (ver < 0 || ver > CURRENT_SCHEMA_VERSION) {
    throw new Error(`${fileName} 包含不兼容的 schemaVersion=${ver}（Fail-Closed）`);
  }
  if (Array.isArray(obj.records)) {
    return obj.records.map(item => decodeRecordDocument('', item));
  }
  if (Array.isArray(obj.items)) {
    return obj.items.map(item => decodeRecordDocument('', item));
  }
  if (typeof obj.id === 'string') {
    return [decodeRecordDocument('', obj)];
  }
  throw new Error(`${fileName} 缺少可识别的 records/items 结构（Fail-Closed）`);
}
