// Docmost 风格的 `/` 斜杠命令清单。
// 只保留能无损往返为标准 Markdown 的块类型（不引入私有二进制块），
// 确保落进账本的始终是干净可读的 .md 正文。

export const SLASH_GROUPS = ['基础块', '列表与结构', '交付模板'];

export const SLASH_COMMANDS = [
  {
    id: 'h1',
    group: '基础块',
    badge: 'H1',
    title: '一级标题',
    desc: '文档主标题（# ）',
    keywords: ['h1', 'heading', 'title', '标题', '一级'],
    run: (editor) => editor.chain().focus().toggleHeading({ level: 1 }).run(),
  },
  {
    id: 'h2',
    group: '基础块',
    badge: 'H2',
    title: '二级标题',
    desc: '章节标题（## ）',
    keywords: ['h2', 'heading', 'section', '标题', '二级', '章节'],
    run: (editor) => editor.chain().focus().toggleHeading({ level: 2 }).run(),
  },
  {
    id: 'h3',
    group: '基础块',
    badge: 'H3',
    title: '三级标题',
    desc: '三级子节标题（### ）',
    keywords: ['h3', 'heading', 'sub', '标题', '三级'],
    run: (editor) => editor.chain().focus().toggleHeading({ level: 3 }).run(),
  },
  {
    id: 'paragraph',
    group: '基础块',
    badge: 'T',
    title: '正文段落',
    desc: '恢复普通文本段落',
    keywords: ['p', 'text', 'paragraph', '正文', '段落'],
    run: (editor) => editor.chain().focus().setParagraph().run(),
  },
  {
    id: 'bullet',
    group: '列表与结构',
    badge: '•',
    title: '无序列表',
    desc: '项目符号清单（- ）',
    keywords: ['ul', 'bullet', 'list', '无序', '列表'],
    run: (editor) => editor.chain().focus().toggleBulletList().run(),
  },
  {
    id: 'ordered',
    group: '列表与结构',
    badge: '1.',
    title: '有序列表',
    desc: '编号步骤清单（1. ）',
    keywords: ['ol', 'ordered', 'number', '有序', '编号', '步骤'],
    run: (editor) => editor.chain().focus().toggleOrderedList().run(),
  },
  {
    id: 'task',
    group: '列表与结构',
    badge: '☑',
    title: '任务清单',
    desc: '可勾选待办事项（- [ ] ）',
    keywords: ['todo', 'task', 'check', '任务', '待办', '清单', '勾选'],
    run: (editor) => editor.chain().focus().toggleTaskList().run(),
  },
  {
    id: 'table',
    group: '列表与结构',
    badge: '⊞',
    title: '表格',
    desc: '插入 3×3 表格，支持可视化增删行列',
    keywords: ['table', 'grid', '表格', '字段'],
    run: (editor) => editor.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run(),
  },
  {
    id: 'code',
    group: '列表与结构',
    badge: '{}',
    title: '代码块',
    desc: '带语法高亮的代码块（```）',
    keywords: ['code', 'fence', 'snippet', '代码', '脚本'],
    run: (editor) => editor.chain().focus().toggleCodeBlock().run(),
  },
  {
    id: 'mermaid',
    group: '列表与结构',
    badge: '◇',
    title: '流程图（Mermaid）',
    desc: '插入可实时渲染的 Mermaid 流程图/时序图/架构图',
    keywords: ['mermaid', 'flow', 'flowchart', 'diagram', 'graph', '流程', '流程图', '架构图', '时序图'],
    run: (editor) =>
      editor
        .chain()
        .focus()
        .insertContent('```mermaid\nflowchart LR\n  A["开始"] --> B["处理"] --> C["结束"]\n```\n', { contentType: 'markdown' })
        .run(),
  },
  {
    id: 'quote',
    group: '列表与结构',
    badge: '❝',
    title: '引用块',
    desc: '强调口径说明或背景引用（> ）',
    keywords: ['quote', 'blockquote', '引用', '备注'],
    run: (editor) => editor.chain().focus().toggleBlockquote().run(),
  },
  {
    id: 'callout',
    group: '列表与结构',
    badge: '!',
    title: '提示块（Note）',
    desc: '以标准 > [!NOTE] 落盘，纯 MD 兼容',
    keywords: ['callout', 'note', 'alert', 'tip', '提示', '注意'],
    run: (editor) =>
      editor
        .chain()
        .focus()
        .insertContent('> [!NOTE]\n> 在这里补充关键约束或边界说明。\n', { contentType: 'markdown' })
        .run(),
  },
  {
    id: 'hr',
    group: '列表与结构',
    badge: '—',
    title: '分割线',
    desc: '水平分隔线（---）',
    keywords: ['hr', 'divider', 'line', '分割线', '横线'],
    run: (editor) => editor.chain().focus().setHorizontalRule().run(),
  },
  {
    id: 'ac-template',
    group: '交付模板',
    badge: 'AC',
    title: '验收标准条目（AC）',
    desc: '插入 ### AC-01 + Given / When / Then 结构',
    keywords: ['ac', 'at', 'accept', 'given', 'when', 'then', '验收', '用例'],
    run: (editor) =>
      editor
        .chain()
        .focus()
        .insertContent(
          '### AC-01 验收场景名称\n- Given：前置条件\n- When：触发操作\n- Then：预期结果\n',
          { contentType: 'markdown' },
        )
        .run(),
  },
  {
    id: 'api-table',
    group: '交付模板',
    badge: 'API',
    title: '接口字段定义表',
    desc: '插入字段 / 类型 / 必填 / 说明四列表',
    keywords: ['api', 'schema', 'field', '接口', '字段表'],
    run: (editor) =>
      editor
        .chain()
        .focus()
        .insertContent(
          '| 字段 | 类型 | 必填 | 说明 |\n| --- | --- | --- | --- |\n| id | string | 是 | 业务唯一标识 |\n| status | string | 是 | 当前状态 |\n',
          { contentType: 'markdown' },
        )
        .run(),
  },
];

export function filterSlashCommands(query) {
  const q = String(query || '').trim().toLowerCase();
  if (!q) return SLASH_COMMANDS;
  const score = (cmd) => {
    const badge = cmd.badge.toLowerCase();
    const title = cmd.title.toLowerCase();
    const desc = cmd.desc.toLowerCase();
    const kws = cmd.keywords.map((k) => k.toLowerCase());
    if (badge === q || kws.includes(q)) return 4;
    if (badge.startsWith(q) || kws.some((k) => k.startsWith(q)) || title.startsWith(q)) return 3;
    if (title.includes(q) || kws.some((k) => k.includes(q))) return 2;
    if (desc.includes(q)) return 1;
    return 0;
  };
  return SLASH_COMMANDS
    .map((cmd, idx) => ({ cmd, s: score(cmd), idx }))
    .filter((x) => x.s > 0)
    .sort((a, b) => b.s - a.s || a.idx - b.idx)
    .map((x) => x.cmd);
}
