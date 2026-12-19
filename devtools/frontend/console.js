'use strict';

// The Console panel: the page's messages, and a prompt to evaluate
// JavaScript in the page.

const Console = {
  levels: store.get('console.levels', { error: true, warning: true, info: true, verbose: false }),
  filter: '',
  counts: { error: 0, warning: 0 },
  history: store.get('console.history', []),
  groups: [],

  create() {
    this.list = h('div.console-messages');
    this.input = h('textarea.console-input', { rows: 1, spellcheck: false, autocapitalize: 'off', autocomplete: 'off', placeholder: '' });
    this.prompt = h('div.console-prompt', icon('prompt', 'prompt-icon'), this.input);
    this.scroller = h('div.console-scroll', this.list, this.prompt);
    this.scroller.addEventListener('mouseup', (e) => {
      if (!getSelection().toString() && !e.target.closest('.otree-line, .v-node, a, .msg-source, input, textarea')) this.input.focus();
    });
    this.hiddenCount = h('span.toolbar-note');
    const levelButton = (key, label) => {
      const b = h('button.toolbar-toggle' + (this.levels[key] ? '.on' : ''), { title: 'Show ' + label.toLowerCase(), onclick: () => {
        this.levels[key] = !this.levels[key];
        b.classList.toggle('on', this.levels[key]);
        store.set('console.levels', this.levels);
        this.applyFilter();
      } }, label);
      return b;
    };
    const bar = toolbar([
      { icon: 'clear', title: 'Clear console (⌘K)', onclick: () => DevTools.call('Console.clear').catch(() => this.clear()) },
      '|',
      { filter: true, placeholder: 'Filter', oninput: (v) => { this.filter = v; this.applyFilter(); } },
      levelButton('error', 'Errors'), levelButton('warning', 'Warnings'), levelButton('info', 'Info'), levelButton('verbose', 'Verbose'),
      '|',
      { checkbox: true, label: 'Preserve log', checked: store.get('console.preserve', false), ref: (cb) => (this.preserveBox = cb), onchange: (v) => this.setPreserve(v) },
      '->', this.hiddenCount,
    ]);
    this.el = h('div.panel-console', bar, this.scroller);
    this.input.addEventListener('keydown', (e) => this.key(e));
    this.input.addEventListener('input', () => this.autosize());
    this.historyPos = this.history.length;

    DevTools.on('Console.messageAdded', (m) => this.add(m));
    DevTools.on('Console.cleared', () => this.clear());
    DevTools.on('Console.copy', (p) => copyText(p.text));
    DevTools.on('Page.navigated', (p) => {
      if (!this.preserveBox.checked) this.clear();
    });
    return this.el;
  },

  onshow() {
    setTimeout(() => this.input.focus(), 0);
    this.scrollToEnd();
  },

  reset(messages) {
    this.clear();
    for (const m of messages || []) this.add(m);
    DevTools.call('Console.setPreserveLog', { enabled: this.preserveBox.checked }).catch(() => {});
  },

  setPreserve(v) {
    store.set('console.preserve', v);
    DevTools.call('Console.setPreserveLog', { enabled: v }).catch(() => {});
  },

  clear() {
    clear(this.list);
    this.groups = [];
    this.last = null;
    this.counts = { error: 0, warning: 0 };
    App.updateCounts();
    this.applyFilter();
  },

  // ---------------------------------------------------------------------
  // Messages

  container() {
    return this.groups.length ? this.groups[this.groups.length - 1] : this.list;
  },

  atEnd() {
    const s = this.scroller;
    return s.scrollHeight - s.scrollTop - s.clientHeight < 30;
  },

  scrollToEnd() {
    this.scroller.scrollTop = this.scroller.scrollHeight;
  },

  add(m) {
    const pinned = this.atEnd();
    if (m.type === 'endGroup') {
      this.groups.pop();
      this.last = null;
      return;
    }
    if (m.type === 'clear') return;
    if (m.level === 'error') this.counts.error++;
    if (m.level === 'warning') this.counts.warning++;
    App.updateCounts();
    // a message like the one before: a count on it
    const key = m.source + '|' + m.level + '|' + m.type + '|' + m.text;
    const simple = !(m.args || []).some((a) => a.objectId) && m.type !== 'startGroup' && m.type !== 'startGroupCollapsed' && !m.table;
    if (simple && this.last && this.last.key === key && this.last.el.parentNode === this.container()) {
      this.last.count++;
      let badge = this.last.el.querySelector('.msg-count');
      if (!badge) {
        badge = h('span.msg-count');
        this.last.el.insertBefore(badge, this.last.el.firstChild);
      }
      badge.textContent = this.last.count;
      if (pinned) this.scrollToEnd();
      return;
    }
    const el = this.render(m);
    this.container().append(el);
    this.last = simple ? { key, el, count: 1 } : null;
    if (m.type === 'startGroup' || m.type === 'startGroupCollapsed') {
      const kids = h('div.msg-group');
      if (m.type === 'startGroupCollapsed') el.classList.add('collapsed');
      el.after(kids);
      el.addEventListener('click', () => {
        el.classList.toggle('collapsed');
        kids.style.display = el.classList.contains('collapsed') ? 'none' : '';
      });
      if (m.type === 'startGroupCollapsed') kids.style.display = 'none';
      this.groups.push(kids);
    }
    this.filterOne(el);
    if (pinned) this.scrollToEnd();
  },

  render(m) {
    const levelClass = { error: 'msg-error', warning: 'msg-warning', info: 'msg-info', debug: 'msg-verbose' }[m.level] || 'msg-log';
    const el = h('div.msg.' + levelClass);
    el.msg = m;
    if (m.source === 'navigation') {
      el.classList.add('msg-navigation');
      el.append(h('div.msg-body', m.text));
      return el;
    }
    const iconName = { error: 'error', warning: 'warning' }[m.level];
    el.append(iconName ? icon(iconName, 'msg-icon') : h('span.msg-icon'));
    const body = h('div.msg-body');
    if (m.source === 'network' && m.url) {
      el.append(h('a.msg-source', { title: m.url, onclick: () => { App.show('network'); Network.selectURL(m.url); } }, shortURL(m.url)));
    }
    if (m.type === 'startGroup' || m.type === 'startGroupCollapsed') {
      el.classList.add('msg-group-head');
      body.append(h('span.disclosure'));
    }
    if (m.source === 'exception') {
      const text = h('span.msg-text', m.text);
      if (m.stack) {
        const stack = h('div.msg-stack', m.stack.split('\n').map((l) => h('div', l.trim())));
        const head = h('div.msg-exception', h('span.disclosure'), text);
        const box = h('div.msg-exception-box.open', head, stack);
        head.addEventListener('click', () => box.classList.toggle('open'));
        body.append(box);
      } else {
        body.append(text);
      }
      for (const a of m.args || []) body.append(' ', objectTree(a));
    } else if (m.table) {
      body.append(formatArgs(m.args && m.args.length && m.args[0].type === 'string' ? [m.args[0]] : []), consoleTable(m.table));
    } else if (m.type === 'dir' && m.args && m.args.length) {
      body.append(objectTree(m.args[0]));
    } else if (m.args && m.args.length) {
      body.append(formatArgs(m.args));
    } else {
      body.append(h('span.msg-text', m.text));
    }
    el.append(body);
    return el;
  },

  // appendResult shows a value the frontend got, as a result.
  appendResult(ro) {
    const el = h('div.msg.msg-result', icon('result', 'msg-icon'), h('div.msg-body', objectTree(ro)));
    this.list.append(el);
    this.scrollToEnd();
  },

  // ---------------------------------------------------------------------
  // Filtering

  applyFilter() {
    let hidden = 0;
    for (const el of this.list.querySelectorAll('.msg')) if (!this.filterOne(el)) hidden++;
    this.hiddenCount.textContent = hidden ? hidden + ' hidden' : '';
  },

  filterOne(el) {
    const m = el.msg;
    if (!m) return true;
    let show = true;
    const level = m.level === 'debug' ? 'verbose' : m.level === 'log' ? 'info' : m.level;
    if (level in this.levels && !this.levels[level]) show = false;
    if (show && this.filter) {
      const f = this.filter;
      let re = null;
      if (/^\/.+\/[a-z]*$/.test(f)) {
        try { re = new RegExp(f.slice(1, f.lastIndexOf('/')), f.slice(f.lastIndexOf('/') + 1)); } catch (e) { re = null; }
      }
      const text = (m.text || '') + ' ' + (m.url || '');
      show = re ? re.test(text) : text.toLowerCase().includes(f.toLowerCase());
    }
    el.classList.toggle('filtered', !show);
    return show;
  },

  // ---------------------------------------------------------------------
  // The prompt

  autosize() {
    this.input.rows = Math.min(12, this.input.value.split('\n').length);
  },

  key(e) {
    const ta = this.input;
    if ((e.metaKey && e.key === 'k') || (e.ctrlKey && e.key === 'l')) {
      e.preventDefault();
      DevTools.call('Console.clear').catch(() => this.clear());
      return;
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      if (unbalanced(ta.value)) return; // a newline: more to type
      e.preventDefault();
      this.run(ta.value);
      return;
    }
    const before = ta.value.slice(0, ta.selectionStart);
    const after = ta.value.slice(ta.selectionEnd);
    if (e.key === 'ArrowUp' && !before.includes('\n') && this.historyPos > 0) {
      e.preventDefault();
      if (this.historyPos === this.history.length) this.draft = ta.value;
      this.historyPos--;
      this.setInput(this.history[this.historyPos]);
    } else if (e.key === 'ArrowDown' && !after.includes('\n') && this.historyPos < this.history.length) {
      e.preventDefault();
      this.historyPos++;
      this.setInput(this.historyPos === this.history.length ? this.draft || '' : this.history[this.historyPos]);
    }
  },

  setInput(v) {
    this.input.value = v;
    this.autosize();
    this.input.selectionStart = this.input.selectionEnd = v.length;
  },

  run(src) {
    if (!src.trim()) return;
    if (this.history[this.history.length - 1] !== src) this.history.push(src);
    if (this.history.length > 200) this.history.splice(0, this.history.length - 200);
    store.set('console.history', this.history);
    this.historyPos = this.history.length;
    this.draft = '';
    this.setInput('');
    const cmd = h('div.msg.msg-command', icon('prompt', 'msg-icon'), h('div.msg-body', h('pre.msg-code', src)));
    this.list.append(cmd);
    this.last = null;
    this.scrollToEnd();
    DevTools.call('Console.evaluate', { expression: src }).then((r) => {
      let el;
      if (r.exception) {
        const ex = r.exception;
        el = h('div.msg.msg-error.msg-result', icon('error', 'msg-icon'), h('div.msg-body'));
        const body = el.lastChild;
        if (ex.subtype === 'error') {
          const lines = (ex.description || '').split('\n');
          const head = h('div.msg-exception', h('span.disclosure'), h('span.msg-text', 'Uncaught ' + lines[0]));
          const box = h('div.msg-exception-box.open', head, h('div.msg-stack', lines.slice(1).map((l) => h('div', l.trim()))));
          head.addEventListener('click', () => box.classList.toggle('open'));
          body.append(box);
        } else {
          body.append(h('span.msg-text', 'Uncaught '), objectTree(ex));
        }
        el.msg = { level: 'error', text: ex.description };
      } else {
        el = h('div.msg.msg-result', icon('result', 'msg-icon'), h('div.msg-body', objectTree(r.result)));
      }
      cmd.after(el);
      this.scrollToEnd();
    }).catch((e) => {
      cmd.after(h('div.msg.msg-error', icon('error', 'msg-icon'), h('div.msg-body', e.message)));
    });
  },
};

// unbalanced reports whether source has open brackets or strings, so that
// Enter goes to a new line.
function unbalanced(src) {
  let depth = 0, quote = null;
  for (let i = 0; i < src.length; i++) {
    const c = src[i];
    if (quote) {
      if (c === '\\') i++;
      else if (c === quote) quote = null;
      continue;
    }
    if (c === '"' || c === "'" || c === '`') quote = c;
    else if (c === '(' || c === '[' || c === '{') depth++;
    else if (c === ')' || c === ']' || c === '}') depth--;
  }
  return depth > 0 || quote === '`';
}

// formatArgs renders console arguments: a format string's substitutions
// (%s %d %i %f %o %O %c), then the rest separated by spaces.
function formatArgs(args) {
  const out = h('span.msg-text');
  let rest = args;
  let target = out;
  if (args.length > 1 && args[0].type === 'string' && args[0].description.includes('%')) {
    const fmt = args[0].description;
    let ai = 1;
    let text = '';
    const flush = () => { if (text) { target.append(text); text = ''; } };
    for (let i = 0; i < fmt.length; i++) {
      const c = fmt[i];
      if (c !== '%' || i + 1 >= fmt.length) { text += c; continue; }
      const k = fmt[i + 1];
      if (k === '%') { text += '%'; i++; continue; }
      if (!'sdifoOc'.includes(k) || ai >= args.length) { text += c; continue; }
      const a = args[ai++];
      i++;
      flush();
      switch (k) {
        case 's':
          target.append(a.type === 'string' ? a.description : inlineValue(a, { bare: true }));
          break;
        case 'd': case 'i': {
          const n = a.type === 'number' ? Math.trunc(Number(a.description)) : NaN;
          target.append(h('span.v-number', isNaN(n) ? 'NaN' : String(n)));
          break;
        }
        case 'f':
          target.append(h('span.v-number', a.type === 'number' ? a.description : 'NaN'));
          break;
        case 'o': case 'O':
          target.append(objectTree(a));
          break;
        case 'c': {
          const span = h('span.styled');
          span.style.cssText = (a.description || '').replace(/url\s*\(/gi, '');
          out.append(span);
          target = span;
          break;
        }
      }
    }
    flush();
    rest = args.slice(ai);
  }
  rest.forEach((a, i) => {
    if (i || out.childNodes.length) out.append(' ');
    if (a.type === 'string') out.append(a.description);
    else out.append(objectTree(a));
  });
  return out;
}

// consoleTable renders console.table's table.
function consoleTable(t) {
  const table = h('table.console-table');
  table.append(h('thead', h('tr', t.columns.map((c) => h('th', c)))));
  const body = h('tbody');
  for (const row of t.rows || []) {
    body.append(h('tr', row.map((cell, i) => h('td', cell ? (i === 0 ? cell.value : previewSpan(cell)) : ''))));
  }
  table.append(body);
  return h('div.console-table-wrap', table);
}

function shortURL(u) {
  try {
    const x = new URL(u);
    const name = x.pathname.split('/').filter(Boolean).pop() || x.host;
    return name + (x.search.length > 1 && x.search.length < 30 ? x.search : '');
  } catch (e) { return u; }
}
