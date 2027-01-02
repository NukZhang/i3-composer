export const MAX_SOURCE_DRAFT_BYTES = 2 * 1024 * 1024;

export function validSourcePath(name) {
  return !/[\\:\x00\r\n\t]/.test(name) && name.split('/').every((part) =>
    part && part !== '.' && part !== '..' && part.toLowerCase() !== '.git');
}

export const DEFAULT_SOURCE_MANIFESTS = [
  'backend/pom.xml',
  'pom.xml',
  'build.gradle',
  'build.gradle.kts',
  'go.mod',
  'package.json',
];

export async function readSourceFolder(selection, manifest = DEFAULT_SOURCE_MANIFESTS) {
  const files = Object.create(null);
  const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
  const entries = [];
  let size = 0;
  for (const file of selection) {
    const relative = file.webkitRelativePath;
    const name = relative.slice(relative.indexOf('/') + 1);
    if (relative === name) throw new Error('请选择源码目录');
    if (name.split('/').some((part) => part.toLowerCase() === '.git' || part === '.DS_Store')) continue;
    if (!validSourcePath(name) || Object.hasOwn(files, name)) throw new Error(`源码文件路径无效或重复：${name}`);
    size += file.size;
    if (size > MAX_SOURCE_DRAFT_BYTES) throw new Error('源码超过 2 MiB，请缩小导入目录');
    files[name] = '';
    entries.push([name, file]);
  }
  const candidates = Array.isArray(manifest) ? manifest : (manifest ? [manifest] : []);
  if (candidates.length && !candidates.some((m) => Object.hasOwn(files, m))) {
    throw new Error(candidates.length === 1
      ? `所选目录根层缺少 ${candidates[0]}`
      : `所选目录缺少工程入口文件（需包含 ${candidates.join(' / ')} 之一）`);
  }
  for (const [name, file] of entries) {
    try {
      files[name] = decoder.decode(await file.arrayBuffer());
      if (files[name].includes('\x00')) throw new Error('invalid text');
    } catch {
      throw new Error(`源码文件必须为 UTF-8 文本：${name}`);
    }
  }
  return files;
}
