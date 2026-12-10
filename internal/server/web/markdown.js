/* 极简 Markdown 渲染器（无依赖，~200 行）
 *
 * 设计取舍：
 *  1. 先整体 HTML 转义，再做行内替换 —— 任何模型输出都不可能注入标签；
 *  2. 链接只放行 http/https/mailto/#，其它（javascript: data:）原样显示为文本；
 *  3. 面向流式输出：未闭合的 ``` 也会渲染成代码块，下一次渲染自动修正。
 */
(function () {
  const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
  const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ESC[c]);

  const SAFE_URL = /^(https?:\/\/|mailto:|#|\/)/i;

  function inline(text) {
    let s = esc(text);

    // 行内代码先挖出来，避免里面的 * _ 被当成强调
    const codes = [];
    s = s.replace(/`([^`]+)`/g, (_, c) => {
      codes.push(c);
      return '\u0000' + (codes.length - 1) + '\u0000';
    });

    // 图片
    s = s.replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, (m, alt, url) =>
      SAFE_URL.test(url) ? `<img class="md-img" src="${url}" alt="${alt}" loading="lazy">` : m);

    // 链接
    s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (m, label, url) =>
      SAFE_URL.test(url)
        ? `<a href="${url}" target="_blank" rel="noopener noreferrer">${label}</a>`
        : m);

    // 粗体 / 斜体 / 删除线
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/__([^_]+)__/g, '<strong>$1</strong>');
    s = s.replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>');
    s = s.replace(/~~([^~]+)~~/g, '<del>$1</del>');

    // 还原行内代码
    s = s.replace(/\u0000(\d+)\u0000/g, (_, i) => `<code>${codes[+i]}</code>`);
    return s;
  }

  function renderTable(rows) {
    const cells = (line) =>
      line.replace(/^\s*\|/, '').replace(/\|\s*$/, '').split('|').map((c) => c.trim());
    const head = cells(rows[0]);
    const align = cells(rows[1]).map((c) =>
      /^:-+:$/.test(c) ? 'center' : /^-+:$/.test(c) ? 'right' : 'left');
    const body = rows.slice(2).map(cells);

    const th = head.map((c, i) => `<th style="text-align:${align[i] || 'left'}">${inline(c)}</th>`).join('');
    const tr = body.map((r) =>
      '<tr>' + head.map((_, i) => `<td style="text-align:${align[i] || 'left'}">${inline(r[i] || '')}</td>`).join('') + '</tr>'
    ).join('');
    return `<div class="md-table"><table><thead><tr>${th}</tr></thead><tbody>${tr}</tbody></table></div>`;
  }

  function renderList(lines, start) {
    const ordered = /^\s*\d+\.\s+/.test(lines[start]);
    const re = ordered ? /^\s*\d+\.\s+(.*)$/ : /^\s*[-*+]\s+(.*)$/;
    const items = [];
    let i = start;
    while (i < lines.length) {
      const m = lines[i].match(re);
      if (m) {
        items.push(m[1]);
        i++;
      } else if (/^\s{2,}\S/.test(lines[i]) && items.length) {
        // 续行
        items[items.length - 1] += ' ' + lines[i].trim();
        i++;
      } else {
        break;
      }
    }
    const tag = ordered ? 'ol' : 'ul';
    return { html: `<${tag}>${items.map((t) => `<li>${inline(t)}</li>`).join('')}</${tag}>`, next: i };
  }

  function render(src) {
    const lines = String(src || '').replace(/\r\n?/g, '\n').split('\n');
    const out = [];
    let i = 0;

    while (i < lines.length) {
      const line = lines[i];

      // 代码块
      const fence = line.match(/^\s*```\s*([\w+-]*)\s*$/);
      if (fence) {
        const lang = fence[1] || 'text';
        const buf = [];
        i++;
        while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) {
          buf.push(lines[i]);
          i++;
        }
        i++; // 跳过结束 fence（流式时可能没有）
        out.push(
          `<div class="code-block"><div class="code-head"><span class="lang">${esc(lang)}</span>` +
          `<button class="code-copy" type="button">copy</button></div>` +
          `<pre><code>${esc(buf.join('\n'))}</code></pre></div>`
        );
        continue;
      }

      // 空行
      if (!line.trim()) {
        i++;
        continue;
      }

      // 分隔线
      if (/^\s*([-*_])\s*(\1\s*){2,}$/.test(line)) {
        out.push('<hr>');
        i++;
        continue;
      }

      // 标题
      const h = line.match(/^(#{1,6})\s+(.*)$/);
      if (h) {
        const lv = Math.min(h[1].length, 6);
        out.push(`<h${lv}>${inline(h[2].trim())}</h${lv}>`);
        i++;
        continue;
      }

      // 引用
      if (/^\s*>\s?/.test(line)) {
        const buf = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          buf.push(lines[i].replace(/^\s*>\s?/, ''));
          i++;
        }
        out.push(`<blockquote>${render(buf.join('\n'))}</blockquote>`);
        continue;
      }

      // 表格：header 行 + 分隔行
      if (line.includes('|') && i + 1 < lines.length && /^\s*\|?[\s:-]+\|[\s:|-]*$/.test(lines[i + 1])) {
        const buf = [lines[i], lines[i + 1]];
        i += 2;
        while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
          buf.push(lines[i]);
          i++;
        }
        out.push(renderTable(buf));
        continue;
      }

      // 列表
      if (/^\s*(?:[-*+]|\d+\.)\s+/.test(line)) {
        const r = renderList(lines, i);
        out.push(r.html);
        i = r.next;
        continue;
      }

      // 段落：连续非空、且不是块级起始
      const para = [];
      while (
        i < lines.length &&
        lines[i].trim() &&
        !/^\s*```/.test(lines[i]) &&
        !/^(#{1,6})\s+/.test(lines[i]) &&
        !/^\s*>\s?/.test(lines[i]) &&
        !/^\s*(?:[-*+]|\d+\.)\s+/.test(lines[i]) &&
        !/^\s*([-*_])\s*(\1\s*){2,}$/.test(lines[i])
      ) {
        para.push(lines[i]);
        i++;
      }
      out.push(`<p>${para.map(inline).join('<br>')}</p>`);
    }

    return out.join('\n');
  }

  /* ---------- 工具名人性化 ----------
   * 用户不该看到 computer_observe / {"index":22} 这种东西。
   * 正文里出现就把整段(含参数和反引号)换成一句人话；代码块内原样保留。
   */

  const TOOL_LABELS = {
    computer_observe: '截图观察',
    computer_click: '点击',
    computer_type: '输入文字',
    computer_press: '按键',
    computer_scroll: '滚动',
    computer_launch: '打开应用',
    computer_find_app: '查找应用',
    computer_list_apps: '查看应用列表',
  };

  function label(name, args) {
    if (name === 'computer_observe' && args && /screenshot["\s:]*true/.test(args)) {
      return '截图';
    }
    if (TOOL_LABELS[name]) return TOOL_LABELS[name];
    if (name.startsWith('mcp_')) return '外部工具';
    return '工具';
  }

  const TOOL_CALL_RE = /`?\b(computer_[a-z_]+|mcp_[a-z0-9_]+)\b\s*(?:\{[^{}]*\})?`?/g;

  function humanizeText(text) {
    let out = text
      .replace(TOOL_CALL_RE, (m, name) => label(name, m))
      .replace(/`{2,}/g, '');

    // 中文字符紧邻中文标签时，去掉替换留下的空格（"让我 截图 拿" → "让我截图拿"）
    for (const l of ['截图观察', '截图', '点击', '输入文字', '按键', '滚动',
      '打开应用', '查找应用', '查看应用列表', '外部工具']) {
      out = out.replace(new RegExp('([\u4e00-\u9fa5])[ \t]+' + l, 'g'), '$1' + l);
      out = out.replace(new RegExp(l + '[ \t]+([\u4e00-\u9fa5])', 'g'), l + '$1');
    }
    return out;
  }

  // 只处理代码块之外的部分
  function humanize(src) {
    const parts = String(src || '').split(/(```[\s\S]*?```)/g);
    return parts.map((seg, i) => (i % 2 ? seg : humanizeText(seg))).join('');
  }

  /* 把工具参数压成一句人话：点击 #22 / 输入「你好」/ 打开 网易云音乐 */
  function summary(name, args) {
    let a = {};
    try {
      a = typeof args === 'string' ? JSON.parse(args || '{}') : (args || {});
    } catch {
      return '';
    }
    switch (name) {
      case 'computer_observe':
        return '';
      case 'computer_click':
        return a.index != null ? '#' + a.index : (a.x != null ? '(' + a.x + ', ' + a.y + ')' : '');
      case 'computer_type':
        return a.text ? '「' + String(a.text).slice(0, 16) + (String(a.text).length > 16 ? '…' : '') + '」' : '';
      case 'computer_press':
        return a.key || '';
      case 'computer_scroll':
        return (a.direction || '') + (a.distance ? ' ×' + a.distance : '');
      case 'computer_find_app':
        return a.query || '';
      case 'computer_launch':
        return '';
      default:
        return '';
    }
  }

  window.DeniaMD = { render, humanize, label, summary };
})();
