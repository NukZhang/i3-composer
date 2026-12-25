// 极简 Markdown 渲染：只支持 PRD/AD/AT/BRD 与指南文档用到的子集。
// 不用第三方库：产出的 HTML 会直接进 v-html，任何多余能力都是注入面。
function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

const CALLOUT_META = {
  TIP: { kind: 'tip', label: '提示' },
  IMPORTANT: { kind: 'important', label: '重要提示' },
  NOTE: { kind: 'note', label: '说明' },
  WARNING: { kind: 'warning', label: '注意' },
  CAUTION: { kind: 'warning', label: '注意' },
};

function detectBoldCalloutKind(firstLine) {
  const s = String(firstLine || '').trim();
  if (/^\*\*重要提示\*\*[：:]/.test(s)) return 'important';
  if (/^\*\*提示\*\*[：:]/.test(s)) return 'tip';
  if (/^\*\*说明\*\*[：:]/.test(s)) return 'note';
  if (/^\*\*注意\*\*[：:]/.test(s)) return 'warning';
  return '';
}

function renderQuoteLines(lines, inl) {
  const parts = [];
  let idx = 0;
  while (idx < lines.length) {
    const line = lines[idx];
    if (/^\s*$/.test(line)) {
      idx++;
      continue;
    }
    if (/^\s*[-*]\s+/.test(line)) {
      const items = [];
      while (idx < lines.length && /^\s*[-*]\s+/.test(lines[idx])) {
        items.push('<li>' + inl(lines[idx].replace(/^\s*[-*]\s+/, '')) + '</li>');
        idx++;
      }
      parts.push('<ul>' + items.join('') + '</ul>');
      continue;
    }
    const para = [];
    while (idx < lines.length && !/^\s*$/.test(lines[idx]) && !/^\s*[-*]\s+/.test(lines[idx])) {
      para.push(inl(lines[idx]));
      idx++;
    }
    parts.push('<p>' + para.join('<br>') + '</p>');
  }
  return parts.join('');
}

export function md2html(src) {
  const lines = String(src || '').replace(/\r\n/g, '\n').split('\n');
  const out = [];
  let i = 0;
  const inl = (s) => {
    let x = esc(s);
    x = x.replace(/`([^`]+)`/g, '<code>$1</code>');
    x = x.replace(/\*\*([^*]+)\*\*/g, '<b>$1</b>');
    x = x.replace(/(^|[^*])\*([^*]+)\*/g, '$1<i>$2</i>');
    return x;
  };
  while (i < lines.length) {
    const l = lines[i];
    if (/^```/.test(l)) {
      const lang = l.slice(3).trim().split(/\s+/)[0].toLowerCase();
      const buf = [];
      i++;
      while (i < lines.length && !/^```/.test(lines[i])) buf.push(esc(lines[i++]));
      i++;
      if (lang === 'mermaid') {
        out.push('<div class="md-mermaid" data-mermaid-block="pending"><pre class="md-mermaid-src"><code>' + buf.join('\n') + '</code></pre></div>');
      } else {
        out.push('<pre><code>' + buf.join('\n') + '</code></pre>');
      }
      continue;
    }
    if (/^\s*$/.test(l)) { i++; continue; }
    if (/^\s*(?:---+|\*\*\*+|___+)\s*$/.test(l)) {
      out.push('<hr>');
      i++;
      continue;
    }
    const hh = /^(#{1,4})\s+(.*)$/.exec(l);
    if (hh) {
      const lv = hh[1].length;
      out.push('<h' + lv + '>' + inl(hh[2]) + '</h' + lv + '>');
      i++;
      continue;
    }
    if (/^\s*\d+\.\s+/.test(l)) {
      const its = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        let li = inl(lines[i].replace(/^\s*\d+\.\s+/, ''));
        i++;
        // 支持有序列表项下紧跟的缩进无序子列表（如端点列表或步骤说明）。
        if (i < lines.length && /^\s{2,}[-*]\s+/.test(lines[i])) {
          const subs = [];
          while (i < lines.length && /^\s{2,}[-*]\s+/.test(lines[i])) {
            subs.push('<li>' + inl(lines[i].replace(/^\s*[-*]\s+/, '')) + '</li>');
            i++;
          }
          li += '<ul>' + subs.join('') + '</ul>';
        }
        its.push('<li>' + li + '</li>');
      }
      out.push('<ol>' + its.join('') + '</ol>');
      continue;
    }
    if (/^\s*[-*]\s+/.test(l)) {
      const its = [];
      while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
        its.push('<li>' + inl(lines[i].replace(/^\s*[-*]\s+/, '')) + '</li>');
        i++;
      }
      out.push('<ul>' + its.join('') + '</ul>');
      continue;
    }
    if (/^>/.test(l)) {
      const raw = [];
      while (i < lines.length && /^>/.test(lines[i])) raw.push(lines[i++].replace(/^>\s?/, ''));
      const first = (raw[0] || '').trim();
      const gh = /^\[!(TIP|IMPORTANT|NOTE|WARNING|CAUTION)\]\s*(.*)$/i.exec(first);
      if (gh) {
        const meta = CALLOUT_META[gh[1].toUpperCase()] || CALLOUT_META.NOTE;
        const rest = gh[2] ? [gh[2], ...raw.slice(1)] : raw.slice(1);
        out.push(
          '<blockquote class="md-callout md-callout-' + meta.kind + '">' +
          '<div class="md-callout-title">' + meta.label + '</div>' +
          '<div class="md-callout-body">' + renderQuoteLines(rest, inl) + '</div>' +
          '</blockquote>',
        );
        continue;
      }
      const boldKind = detectBoldCalloutKind(first);
      if (boldKind) {
        out.push(
          '<blockquote class="md-callout md-callout-' + boldKind + '">' +
          '<div class="md-callout-body">' + renderQuoteLines(raw, inl) + '</div>' +
          '</blockquote>',
        );
        continue;
      }
      out.push('<blockquote>' + raw.map((q) => inl(q)).join('<br>') + '</blockquote>');
      continue;
    }
    if (/^\|/.test(l)) {
      const rows = [];
      while (i < lines.length && /^\|/.test(lines[i])) rows.push(lines[i++]);
      const body = rows
        .filter((r) => !/^\|[\s\-:|]+\|?\s*$/.test(r))
        .map((r) => r.replace(/^\||\|$/g, '').split('|').map((x) => x.trim()));
      let tb = '<div class="md-table-wrap"><table>';
      body.forEach((c, ri) => {
        const tag = ri === 0 ? 'th' : 'td';
        tb += '<tr>' + c.map((x) => '<' + tag + '>' + inl(x) + '</' + tag + '>').join('') + '</tr>';
      });
      out.push(tb + '</table></div>');
      continue;
    }
    out.push('<p>' + inl(l) + '</p>');
    i++;
  }
  return out.join('');
}

export function plainTitle(md, fallback) {
  const first = String(md || '').split('\n')[0] || '';
  return first.replace(/^#+\s*/, '') || fallback;
}
