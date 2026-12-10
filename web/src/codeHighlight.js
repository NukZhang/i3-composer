import hljs from 'highlight.js/lib/core';
import xml from 'highlight.js/lib/languages/xml';
import java from 'highlight.js/lib/languages/java';
import javascript from 'highlight.js/lib/languages/javascript';
import typescript from 'highlight.js/lib/languages/typescript';
import json from 'highlight.js/lib/languages/json';
import yaml from 'highlight.js/lib/languages/yaml';
import css from 'highlight.js/lib/languages/css';
import go from 'highlight.js/lib/languages/go';
import markdown from 'highlight.js/lib/languages/markdown';
import bash from 'highlight.js/lib/languages/bash';
import sql from 'highlight.js/lib/languages/sql';
import properties from 'highlight.js/lib/languages/properties';

hljs.registerLanguage('xml', xml);
hljs.registerLanguage('java', java);
hljs.registerLanguage('javascript', javascript);
hljs.registerLanguage('typescript', typescript);
hljs.registerLanguage('json', json);
hljs.registerLanguage('yaml', yaml);
hljs.registerLanguage('css', css);
hljs.registerLanguage('go', go);
hljs.registerLanguage('markdown', markdown);
hljs.registerLanguage('bash', bash);
hljs.registerLanguage('sql', sql);
hljs.registerLanguage('properties', properties);

const EXT_META = {
  xml: { id: 'xml', label: 'XML', badge: '<>', tone: 'xml' },
  html: { id: 'xml', label: 'HTML', badge: '5', tone: 'html' },
  htm: { id: 'xml', label: 'HTML', badge: '5', tone: 'html' },
  svg: { id: 'xml', label: 'SVG', badge: '◇', tone: 'xml' },
  vue: { id: 'xml', label: 'Vue', badge: 'V', tone: 'vue' },
  java: { id: 'java', label: 'Java', badge: 'J', tone: 'java' },
  kt: { id: 'java', label: 'Kotlin', badge: 'K', tone: 'java' },
  js: { id: 'javascript', label: 'JavaScript', badge: 'JS', tone: 'js' },
  mjs: { id: 'javascript', label: 'JavaScript', badge: 'JS', tone: 'js' },
  cjs: { id: 'javascript', label: 'JavaScript', badge: 'JS', tone: 'js' },
  jsx: { id: 'javascript', label: 'JSX', badge: 'JX', tone: 'js' },
  ts: { id: 'typescript', label: 'TypeScript', badge: 'TS', tone: 'ts' },
  tsx: { id: 'typescript', label: 'TSX', badge: 'TX', tone: 'ts' },
  json: { id: 'json', label: 'JSON', badge: '{}', tone: 'json' },
  yml: { id: 'yaml', label: 'YAML', badge: 'Y', tone: 'yml' },
  yaml: { id: 'yaml', label: 'YAML', badge: 'Y', tone: 'yml' },
  css: { id: 'css', label: 'CSS', badge: '#', tone: 'css' },
  scss: { id: 'css', label: 'SCSS', badge: '#', tone: 'css' },
  go: { id: 'go', label: 'Go', badge: 'Go', tone: 'go' },
  mod: { id: 'go', label: 'Go Mod', badge: 'Go', tone: 'go' },
  md: { id: 'markdown', label: 'Markdown', badge: 'M↓', tone: 'md' },
  markdown: { id: 'markdown', label: 'Markdown', badge: 'M↓', tone: 'md' },
  sh: { id: 'bash', label: 'Shell', badge: '$', tone: 'sh' },
  bash: { id: 'bash', label: 'Shell', badge: '$', tone: 'sh' },
  sql: { id: 'sql', label: 'SQL', badge: 'DB', tone: 'sql' },
  properties: { id: 'properties', label: 'Properties', badge: '⚙', tone: 'yml' },
  conf: { id: 'properties', label: 'Config', badge: '⚙', tone: 'yml' },
};

export function detectFileMeta(filePath) {
  const base = String(filePath || '').split('/').pop() || '';
  const dot = base.lastIndexOf('.');
  const ext = dot >= 0 ? base.slice(dot + 1).toLowerCase() : '';
  return EXT_META[ext] || { id: '', label: ext ? ext.toUpperCase() : 'Text', badge: '≡', tone: 'plain' };
}

function escapeHTML(str) {
  return String(str || '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

// 大于 250 KiB 的单文件（如超大内嵌原型 HTML）不做全量语法分词，避免阻塞主线程。
const MAX_HIGHLIGHT_CHARS = 250 * 1024;

export function highlightSource(code, filePath) {
  const text = String(code ?? '');
  if (!text) return '';
  if (text.length > MAX_HIGHLIGHT_CHARS) return escapeHTML(text);
  const { id } = detectFileMeta(filePath);
  try {
    if (id && hljs.getLanguage(id)) {
      return hljs.highlight(text, { language: id, ignoreIllegals: true }).value;
    }
    return escapeHTML(text);
  } catch {
    return escapeHTML(text);
  }
}

export function formatFileSize(text) {
  const bytes = new TextEncoder().encode(String(text ?? '')).length;
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(2)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

// 按 GitLab 规则过滤路径：支持子串或简单通配符（如 *.vue、*.java、backend/*）。
export function matchFileQuery(filePath, rawQuery) {
  const q = String(rawQuery || '').trim().toLowerCase();
  if (!q) return true;
  const target = String(filePath || '').toLowerCase();
  if (!q.includes('*')) return target.includes(q);
  const escaped = q.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*');
  const re = new RegExp(escaped);
  const base = target.split('/').pop() || '';
  return re.test(target) || re.test(base);
}

// 构造类似 GitLab 的嵌套目录树并展平为可见节点列表（目录在前、文件在后，均按字典序）。
export function buildVisibleTreeRows(paths, expandedMap, query) {
  const filtering = !!String(query || '').trim();
  const filtered = (paths || []).filter((p) => matchFileQuery(p, query));
  const root = { name: '', path: '', dirs: new Map(), files: [] };

  for (const fullPath of filtered) {
    const parts = String(fullPath).split('/').filter(Boolean);
    if (!parts.length) continue;
    let node = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      const nextPath = node.path ? `${node.path}/${seg}` : seg;
      if (!node.dirs.has(seg)) {
        node.dirs.set(seg, { name: seg, path: nextPath, dirs: new Map(), files: [] });
      }
      node = node.dirs.get(seg);
    }
    node.files.push({ name: parts[parts.length - 1], path: fullPath });
  }

  const rows = [];
  function walk(node, depth) {
    const dirs = [...node.dirs.values()].sort((a, b) => a.name.localeCompare(b.name));
    for (let dir of dirs) {
      // 合并单子目录链（如 java/com/gzw/supervision），避免 Java 深层包名把文件名挤出左侧树宽。
      let label = dir.name;
      while (dir.files.length === 0 && dir.dirs.size === 1) {
        const onlyChild = [...dir.dirs.values()][0];
        // 保留顶层根目录（如 backend、frontend）独立展示，仅折叠深层单链目录。
        if (depth === 0) break;
        dir = onlyChild;
        label = `${label}/${dir.name}`;
      }
      const expanded = filtering ? true : expandedMap[dir.path] !== false;
      rows.push({
        kind: 'dir',
        path: dir.path,
        name: label,
        depth,
        expanded,
      });
      if (expanded) walk(dir, depth + 1);
    }
    const files = [...node.files].sort((a, b) => a.name.localeCompare(b.name));
    for (const file of files) {
      rows.push({
        kind: 'file',
        path: file.path,
        name: file.name,
        depth,
        meta: detectFileMeta(file.path),
      });
    }
  }
  walk(root, 0);
  return { rows, matchedCount: filtered.length, dirPaths: rows.filter((r) => r.kind === 'dir').map((r) => r.path) };
}

function collectDirPaths(node, out = []) {
  for (const dir of node.dirs.values()) {
    out.push(dir.path);
    collectDirPaths(dir, out);
  }
  return out;
}
