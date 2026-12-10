// Mermaid 统一异步渲染器：供 DocmostEditor（MermaidCodeBlock）与源码预览（CodeRepoBrowser）共用。
// 按需动态加载 mermaid，串行执行 initialize + render 防止并发踩全局主题状态，
// 始终开启 securityLevel='strict' 与 suppressErrorRendering=true，渲染失败安全回退源码。

const MERMAID_HEADER_RE = /^\s*(?:%%\{[\s\S]*?\}%%\s*)?(?:flowchart|graph|sequenceDiagram|classDiagram|stateDiagram(?:-v2)?|erDiagram|gantt|pie|journey|gitGraph|mindmap|timeline|quadrantChart|xychart-beta)\b/i;

let mermaidLoader = null;
let renderQueue = Promise.resolve();
let diagramIdSeq = 0;

export function isMermaidCode(language, code) {
  const lang = String(language || '').trim().toLowerCase();
  if (lang === 'mermaid') return true;
  if (lang && lang !== 'text' && lang !== 'plaintext' && lang !== 'plain') return false;
  return MERMAID_HEADER_RE.test(String(code || ''));
}

function loadMermaid() {
  if (!mermaidLoader) {
    mermaidLoader = import('mermaid').then((mod) => mod.default || mod);
  }
  return mermaidLoader;
}

function detectDiagramLabel(source) {
  const first = String(source || '')
    .split('\n')
    .map((line) => line.trim())
    .find((line) => line && !line.startsWith('%%'));
  if (!first) return 'Mermaid 图表';
  if (/^(flowchart|graph)\b/i.test(first)) return '流程图 · Mermaid';
  if (/^sequenceDiagram\b/i.test(first)) return '时序图 · Mermaid';
  if (/^erDiagram\b/i.test(first)) return 'ER 关系图 · Mermaid';
  if (/^stateDiagram\b/i.test(first)) return '状态图 · Mermaid';
  if (/^classDiagram\b/i.test(first)) return '类图 · Mermaid';
  if (/^gantt\b/i.test(first)) return '甘特图 · Mermaid';
  if (/^pie\b/i.test(first)) return '饼图 · Mermaid';
  if (/^mindmap\b/i.test(first)) return '思维导图 · Mermaid';
  return 'Mermaid 图表';
}

/**
 * 将单段 Mermaid 源码渲染为安全 SVG 字符串。
 * 供 TipTap NodeView（MermaidCodeBlock.vue）及批量 Markdown 预览共用。
 */
export function renderMermaidSVG(code, isLight = true) {
  const src = String(code || '').trim();
  if (!src) return Promise.resolve('');
  const theme = isLight ? 'default' : 'dark';
  const task = renderQueue.then(async () => {
    const mermaid = await loadMermaid();
    const id = `i3-mmd-${++diagramIdSeq}`;
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      suppressErrorRendering: true,
      theme,
      flowchart: { htmlLabels: true, useMaxWidth: true, curve: 'basis' },
      sequence: { useMaxWidth: true },
      er: { useMaxWidth: true },
      fontFamily: '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif',
    });
    try {
      const result = await mermaid.render(id, src);
      return result?.svg || '';
    } finally {
      // Mermaid 渲染失败或完成时可能在 body 遗留临时节点，统一清理。
      document.getElementById(id)?.remove();
      document.getElementById(`d${id}`)?.remove();
    }
  });
  // 单个图语法错误不能卡死后续图表的串行队列。
  renderQueue = task.catch(() => {});
  return task;
}

function createCodePre(source) {
  const pre = document.createElement('pre');
  pre.className = 'md-mermaid-src';
  const code = document.createElement('code');
  code.textContent = source;
  pre.appendChild(code);
  return pre;
}

function buildDiagramCard(block, source, svgMarkup) {
  const label = detectDiagramLabel(source);
  const head = document.createElement('div');
  head.className = 'md-mermaid-head';

  const title = document.createElement('span');
  title.className = 'md-mermaid-label';
  title.textContent = label;
  head.appendChild(title);

  const actions = document.createElement('div');
  actions.className = 'md-mermaid-actions';

  const zoomBtn = document.createElement('button');
  zoomBtn.type = 'button';
  zoomBtn.className = 'md-mermaid-btn';
  zoomBtn.textContent = '原始尺寸';
  zoomBtn.title = '切换适应宽度或原始尺寸滚动查看';

  const toggleBtn = document.createElement('button');
  toggleBtn.type = 'button';
  toggleBtn.className = 'md-mermaid-btn';
  toggleBtn.textContent = '源码';
  toggleBtn.title = '在流程图与 Mermaid 源码之间切换';

  actions.append(zoomBtn, toggleBtn);
  head.appendChild(actions);

  const canvas = document.createElement('div');
  canvas.className = 'md-mermaid-canvas fit';
  canvas.innerHTML = svgMarkup;

  const svg = canvas.querySelector('svg');
  let naturalWidth = 0;
  if (svg) {
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', label);
    const vb = svg.getAttribute('viewBox');
    if (vb) {
      const parts = vb.trim().split(/[\s,]+/).map(Number);
      if (parts.length === 4 && Number.isFinite(parts[2]) && parts[2] > 0) {
        naturalWidth = Math.ceil(parts[2]);
      }
    }
    svg.removeAttribute('height');
  }

  let showingSource = false;
  let naturalSize = false;
  let codeEl = null;

  zoomBtn.addEventListener('click', () => {
    naturalSize = !naturalSize;
    canvas.classList.toggle('fit', !naturalSize);
    canvas.classList.toggle('natural', naturalSize);
    if (svg) {
      svg.style.width = naturalSize && naturalWidth ? `${naturalWidth}px` : '';
      svg.style.maxWidth = naturalSize ? 'none' : '100%';
    }
    zoomBtn.textContent = naturalSize ? '适应宽度' : '原始尺寸';
  });

  toggleBtn.addEventListener('click', () => {
    showingSource = !showingSource;
    toggleBtn.textContent = showingSource ? '图表' : '源码';
    zoomBtn.hidden = showingSource;
    if (showingSource) {
      if (!codeEl) codeEl = createCodePre(source);
      canvas.replaceWith(codeEl);
    } else if (codeEl) {
      codeEl.replaceWith(canvas);
    }
  });

  block.replaceChildren(head, canvas);
  block.dataset.mermaidBlock = 'rendered';
}

function buildFallbackCard(block, source, err) {
  const head = document.createElement('div');
  head.className = 'md-mermaid-head error';

  const title = document.createElement('span');
  title.className = 'md-mermaid-label';
  title.textContent = 'Mermaid 渲染失败 · 已回退显示源码';
  if (err?.message) title.title = String(err.message);
  head.appendChild(title);

  block.replaceChildren(head, createCodePre(source));
  block.dataset.mermaidBlock = 'error';
}

/**
 * 扫描容器内所有 .md-mermaid 块并按当前主题渲染为 SVG。
 * 重复调用（如切换明暗主题）会从 dataset.mermaidSource 重绘，不会丢失源码。
 */
export async function renderMermaidBlocks(container, options = {}) {
  if (!container) return;
  const blocks = Array.from(container.querySelectorAll('.md-mermaid[data-mermaid-block]'));
  if (!blocks.length) return;

  const theme = options.theme === 'dark' ? 'dark' : 'light';
  const isLight = theme !== 'dark';
  const isStale = typeof options.isStale === 'function' ? options.isStale : () => false;

  for (const block of blocks) {
    if (isStale() || !container.contains(block)) return;
    const source = block.dataset.mermaidSource ?? (block.querySelector('code')?.textContent || '');
    block.dataset.mermaidSource = source;
    if (!source.trim()) continue;
    if (block.dataset.mermaidBlock === 'rendered' && block.dataset.mermaidTheme === theme) {
      continue;
    }
    try {
      const svg = await renderMermaidSVG(source, isLight);
      if (isStale() || !container.contains(block)) return;
      if (!svg) throw new Error('empty svg output');
      buildDiagramCard(block, source, svg);
      block.dataset.mermaidTheme = theme;
    } catch (err) {
      if (isStale() || !container.contains(block)) return;
      buildFallbackCard(block, source, err);
      block.dataset.mermaidTheme = theme;
    }
  }
}
