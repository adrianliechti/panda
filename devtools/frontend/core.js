'use strict';

// The connection to the Inspector, and the building blocks of the panels.

const DevTools = {
  seq: 0,
  pending: new Map(),
  listeners: new Map(),
  connectListeners: [],
  post: null,
  connected: false,

  // call calls a method of the Inspector.
  call(method, params) {
    const id = ++this.seq;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject, method });
      if (!this.post) {
        reject(new Error('not connected'));
        this.pending.delete(id);
        return;
      }
      this.post(JSON.stringify({ id, method, params: params || {} }));
    });
  },

  // on listens to an event of the Inspector.
  on(method, fn) {
    if (!this.listeners.has(method)) this.listeners.set(method, []);
    this.listeners.get(method).push(fn);
  },

  onConnect(fn) { this.connectListeners.push(fn); },

  // receive takes a batch of the Inspector's messages (an array, or its
  // JSON): the host calls it.
  receive(batch) {
    if (typeof batch === 'string') batch = JSON.parse(batch);
    for (const m of batch) {
      if (m.id !== undefined) {
        const p = this.pending.get(m.id);
        if (!p) continue;
        this.pending.delete(m.id);
        if (m.error !== undefined) p.reject(new Error(m.error));
        else p.resolve(m.result);
        continue;
      }
      for (const fn of this.listeners.get(m.method) || []) {
        try { fn(m.params || {}); } catch (e) { console.error(m.method, e); }
      }
    }
  },

  connect() {
    const wk = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.devtools;
    if (wk) {
      this.post = (s) => wk.postMessage(s);
      this.connected = true;
      this.connectListeners.forEach((fn) => fn());
      return;
    }
    if (window.devtoolsHost && typeof window.devtoolsHost.post === 'function') {
      this.post = (s) => window.devtoolsHost.post(s);
      this.connected = true;
      this.connectListeners.forEach((fn) => fn());
      return;
    }
    const url = new URL('ws', location.href);
    url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const ws = new WebSocket(url);
    ws.onopen = () => {
      this.post = (s) => ws.send(s);
      this.connected = true;
      document.body.classList.remove('disconnected');
      this.connectListeners.forEach((fn) => fn());
    };
    ws.onmessage = (e) => this.receive(e.data);
    ws.onclose = () => {
      const was = this.connected;
      this.post = null;
      this.connected = false;
      for (const p of this.pending.values()) p.reject(new Error('disconnected'));
      this.pending.clear();
      document.body.classList.add('disconnected');
      setTimeout(() => this.connect(), was ? 500 : 2000);
    };
  },
};

// ---------------------------------------------------------------------------
// Elements

// h builds an element: h('div.a.b', {title, onclick, ...}, children...).
function h(spec, props, ...children) {
  const [tag, ...classes] = spec.split('.');
  const el = document.createElement(tag || 'div');
  if (classes.length) el.className = classes.join(' ');
  if (props && (typeof props !== 'object' || props instanceof Node || Array.isArray(props))) {
    children.unshift(props);
    props = null;
  }
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className += (el.className ? ' ' : '') + v;
    else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
    else if (k === 'text') el.textContent = v;
    else if (k === 'html') el.innerHTML = v;
    else if (k in el && typeof v !== 'string') el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  append(el, children);
  return el;
}

function append(el, children) {
  for (const c of children) {
    if (c === null || c === undefined || c === false) continue;
    if (Array.isArray(c)) append(el, c);
    else el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

function clear(el) {
  while (el.firstChild) el.firstChild.remove();
  return el;
}

const ICONS = {
  picker: '<path d="M3 3h10v4h-1.3V4.3H4.3v7.4H7V13H3z"/><path d="M8 7.5l7.5 3.2-3.1 1 2.3 2.6-1 .9-2.3-2.6-1.6 2.8z"/>',
  clear: '<circle cx="8" cy="8" r="5.5" fill="none" stroke="currentColor" stroke-width="1.4"/><path d="M4.2 11.8l7.6-7.6" stroke="currentColor" stroke-width="1.4"/>',
  refresh: '<path d="M12.6 5.2A5 5 0 1 0 13 9h-1.5a3.6 3.6 0 1 1-.9-3.1L8.8 7.6H13V3.4z"/>',
  close: '<path d="M4.3 3.3L8 7l3.7-3.7 1 1L9 8l3.7 3.7-1 1L8 9l-3.7 3.7-1-1L7 8 3.3 4.3z"/>',
  error: '<circle cx="8" cy="8" r="6"/><path d="M5.8 5l-.8.8L7.2 8 5 10.2l.8.8L8 8.8l2.2 2.2.8-.8L8.8 8 11 5.8l-.8-.8L8 7.2z" fill="var(--icon-on)"/>',
  warning: '<path d="M8 1.8l7 12.4H1z"/><path d="M7.3 6h1.4v4.2H7.3zM7.3 11.2h1.4v1.4H7.3z" fill="var(--icon-on)"/>',
  info: '<circle cx="8" cy="8" r="6"/><path d="M7.3 7h1.4v4.5H7.3zM7.3 4.5h1.4v1.4H7.3z" fill="var(--icon-on)"/>',
  trash: '<path d="M6 2h4l.6 1H13v1.4H3V3h2.4zM4 5.5h8l-.7 8.5H4.7z"/>',
  plus: '<path d="M7.3 3h1.4v4.3H13v1.4H8.7V13H7.3V8.7H3V7.3h4.3z"/>',
  up: '<path d="M8 5l4.5 4.6-1 1L8 7.1l-3.5 3.5-1-1z"/>',
  down: '<path d="M8 11L3.5 6.4l1-1L8 8.9l3.5-3.5 1 1z"/>',
  prompt: '<path d="M5.5 4l4 4-4 4-1-1 3-3-3-3z"/>',
  result: '<path d="M10.5 4l1 1-3 3 3 3-1 1-4-4z"/><circle cx="4.5" cy="8" r="1"/>',
  file: '<path d="M4 1.5h5L12.5 5v9.5h-8.5z" fill="none" stroke="currentColor" stroke-width="1.1"/><path d="M8.6 1.8V5.4h3.6" fill="none" stroke="currentColor" stroke-width="1.1"/>',
  folder: '<path d="M1.5 3.5h4.5l1.2 1.3h7.3v8.7h-13z" fill="none" stroke="currentColor" stroke-width="1.1"/>',
  database: '<ellipse cx="8" cy="4" rx="5" ry="2" fill="none" stroke="currentColor" stroke-width="1.1"/><path d="M3 4v8c0 1.1 2.2 2 5 2s5-.9 5-2V4M3 8c0 1.1 2.2 2 5 2s5-.9 5-2" fill="none" stroke="currentColor" stroke-width="1.1"/>',
  table: '<path d="M2 3h12v10H2z M2 6.3h12M2 9.6h12M6 3v10" fill="none" stroke="currentColor" stroke-width="1.1"/>',
  cookie: '<path d="M8 2a6 6 0 1 0 6 6 2 2 0 0 1-2.4-2.2A2.2 2.2 0 0 1 9.3 3.4 2 2 0 0 1 8 2z" fill="none" stroke="currentColor" stroke-width="1.1"/><circle cx="6" cy="7" r=".9"/><circle cx="9" cy="10.5" r=".9"/><circle cx="5.6" cy="10.6" r=".7"/>',
  storage: '<path d="M2.5 3h11v4h-11zM2.5 9h11v4h-11z" fill="none" stroke="currentColor" stroke-width="1.1"/><circle cx="11" cy="5" r=".8"/><circle cx="11" cy="11" r=".8"/>',
  download: '<path d="M7.3 2h1.4v6.6l2.3-2.3 1 1L8 11.3 4 7.3l1-1 2.3 2.3zM3 12.5h10V14H3z"/>',
};

function icon(name, cls) {
  const span = h('span.icon' + (cls ? '.' + cls : ''));
  span.innerHTML = '<svg viewBox="0 0 16 16" width="16" height="16" fill="currentColor">' + (ICONS[name] || '') + '</svg>';
  return span;
}

// ---------------------------------------------------------------------------
// Formatting

function formatBytes(n) {
  if (n === undefined || n === null) return '';
  if (n < 1000) return n + ' B';
  if (n < 1000 * 1000) return (n / 1000).toFixed(n < 10000 ? 1 : 0) + ' kB';
  return (n / 1000 / 1000).toFixed(1) + ' MB';
}

function formatMs(ms) {
  if (ms === undefined || ms === null || isNaN(ms)) return '';
  if (ms < 1000) return Math.round(ms) + ' ms';
  return (ms / 1000).toFixed(ms < 10000 ? 2 : 1) + ' s';
}

function formatDate(ms) {
  if (!ms) return '';
  const d = new Date(ms);
  return d.toISOString().replace('T', ' ').replace(/\.\d+Z$/, '');
}

function debounce(fn, ms) {
  let t = 0;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}

function copyText(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).catch(() => copyFallback(text));
  } else {
    copyFallback(text);
  }
}

function copyFallback(text) {
  const ta = h('textarea', { style: { position: 'fixed', left: '-1000px' } });
  ta.value = text;
  document.body.append(ta);
  ta.select();
  try { document.execCommand('copy'); } catch (e) { /* not allowed */ }
  ta.remove();
}

// store keeps the frontend's settings, where it may.
const store = {
  get(key, def) {
    try {
      const v = localStorage.getItem('devtools.' + key);
      return v === null ? def : JSON.parse(v);
    } catch (e) { return def; }
  },
  set(key, v) {
    try { localStorage.setItem('devtools.' + key, JSON.stringify(v)); } catch (e) { /* no storage */ }
  },
};

// ---------------------------------------------------------------------------
// Toolbars

// toolbar builds a toolbar of items: buttons {icon, title, onclick,
// toggle}, checkboxes {checkbox, label, checked, onchange}, filters
// {filter, placeholder, oninput}, '|' (a separator), '->' (the rest at the
// right), or elements.
function toolbar(items) {
  const bar = h('div.toolbar');
  for (const it of items) {
    if (it === '|') bar.append(h('div.toolbar-sep'));
    else if (it === '->') bar.append(h('div.toolbar-spacer'));
    else if (it instanceof Node) bar.append(it);
    else if (it.filter) {
      const input = h('input.toolbar-filter', { type: 'search', placeholder: it.placeholder || 'Filter', spellcheck: false });
      input.addEventListener('input', () => it.oninput(input.value));
      if (it.ref) it.ref(input);
      bar.append(input);
    } else if (it.checkbox) {
      const cb = h('input', { type: 'checkbox' });
      cb.checked = !!it.checked;
      cb.addEventListener('change', () => it.onchange(cb.checked));
      if (it.ref) it.ref(cb);
      bar.append(h('label.toolbar-check', { title: it.title }, cb, it.label));
    } else {
      const b = h('button.toolbar-button', { title: it.title, onclick: it.onclick, 'aria-label': it.title });
      if (it.icon) b.append(icon(it.icon));
      if (it.label) b.append(h('span', it.label));
      if (it.ref) it.ref(b);
      bar.append(b);
    }
  }
  return bar;
}

// ---------------------------------------------------------------------------
// Split views

// splitView puts a and b side by side (or one above the other, vertical),
// with a divider to drag. b keeps its size (px), or a with first; key
// remembers it.
function splitView(a, b, opts) {
  const vertical = !!opts.vertical;
  const el = h('div.split' + (vertical ? '.split-v' : '.split-h') + (opts.first ? '.split-first' : ''));
  const divider = h('div.split-divider');
  const sized = opts.first ? a : b;
  let size = store.get('split.' + opts.key, opts.size || 300);
  const apply = () => { sized.style.flexBasis = size + 'px'; };
  a.classList.add('split-a');
  b.classList.add('split-b');
  el.append(a, divider, b);
  apply();
  divider.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    divider.setPointerCapture(e.pointerId);
    const rect = el.getBoundingClientRect();
    const move = (ev) => {
      const total = vertical ? rect.height : rect.width;
      const pos = vertical ? ev.clientY - rect.top : ev.clientX - rect.left;
      const min = opts.min || 120;
      size = Math.max(min, Math.min(total - min, opts.first ? pos : total - pos));
      apply();
    };
    const up = () => {
      divider.removeEventListener('pointermove', move);
      divider.removeEventListener('pointerup', up);
      store.set('split.' + opts.key, size);
    };
    divider.addEventListener('pointermove', move);
    divider.addEventListener('pointerup', up);
  });
  el.setSecond = (show) => {
    b.style.display = show ? '' : 'none';
    divider.style.display = show ? '' : 'none';
  };
  return el;
}

// ---------------------------------------------------------------------------
// Tabs

// tabbedPane shows one of tabs [{id, title, el}] at a time.
function tabbedPane(tabs, opts = {}) {
  const header = h('div.tabbar' + (opts.small ? '.tabbar-small' : ''));
  const body = h('div.tabbody');
  const el = h('div.tabbed', header, body);
  const buttons = new Map();
  let current = null;
  el.select = (id) => {
    const t = tabs.find((x) => x.id === id) || tabs[0];
    if (!t) return;
    if (current === t.id) return;
    current = t.id;
    for (const [tid, b] of buttons) b.classList.toggle('selected', tid === t.id);
    for (const x of tabs) x.el.style.display = x.id === t.id ? '' : 'none';
    if (opts.key) store.set('tab.' + opts.key, t.id);
    if (opts.onselect) opts.onselect(t.id);
    if (t.onshow) t.onshow();
  };
  el.current = () => current;
  for (const t of tabs) {
    const b = h('div.tab', { onclick: () => el.select(t.id), title: t.title }, t.title);
    buttons.set(t.id, b);
    header.append(b);
    t.el.style.display = 'none';
    body.append(t.el);
  }
  if (opts.extra) header.append(h('div.toolbar-spacer'), opts.extra);
  el.select(opts.key ? store.get('tab.' + opts.key, tabs[0].id) : tabs[0].id);
  return el;
}

// ---------------------------------------------------------------------------
// Context menus

const ContextMenu = {
  el: null,
  // show shows items [{label, action, disabled} | '-'] at the event.
  show(e, items) {
    e.preventDefault();
    this.hide();
    const menu = h('div.context-menu');
    for (const it of items) {
      if (it === '-') {
        if (menu.lastChild && !menu.lastChild.classList.contains('context-sep')) menu.append(h('div.context-sep'));
        continue;
      }
      if (!it) continue;
      const row = h('div.context-item' + (it.disabled ? '.disabled' : ''), it.label);
      if (!it.disabled) {
        row.addEventListener('click', () => { this.hide(); it.action(); });
      }
      menu.append(row);
    }
    if (menu.lastChild && menu.lastChild.classList.contains('context-sep')) menu.lastChild.remove();
    if (!menu.firstChild) return;
    document.body.append(menu);
    const r = menu.getBoundingClientRect();
    menu.style.left = Math.min(e.clientX, innerWidth - r.width - 4) + 'px';
    menu.style.top = Math.min(e.clientY, innerHeight - r.height - 4) + 'px';
    this.el = menu;
    setTimeout(() => document.addEventListener('mousedown', this.away = (ev) => {
      if (!menu.contains(ev.target)) this.hide();
    }), 0);
  },
  hide() {
    if (this.el) this.el.remove();
    this.el = null;
    if (this.away) document.removeEventListener('mousedown', this.away);
  },
};
addEventListener('keydown', (e) => { if (e.key === 'Escape') ContextMenu.hide(); });
addEventListener('blur', () => ContextMenu.hide());

// ---------------------------------------------------------------------------
// Inline editing

// editInline makes el editable text: Enter commits (onCommit(text)),
// Escape or leaving cancels, unless commitOnBlur.
function editInline(el, opts) {
  const old = el.textContent;
  if (opts.text !== undefined) el.textContent = opts.text;
  el.contentEditable = 'plaintext-only';
  if (el.contentEditable !== 'plaintext-only') el.contentEditable = 'true';
  el.classList.add('editing');
  el.spellcheck = false;
  el.focus();
  const range = document.createRange();
  range.selectNodeContents(el);
  const sel = getSelection();
  sel.removeAllRanges();
  sel.addRange(range);
  let done = false;
  const finish = (commit) => {
    if (done) return;
    done = true;
    el.contentEditable = 'false';
    el.removeAttribute('contenteditable');
    el.classList.remove('editing');
    el.removeEventListener('keydown', key);
    el.removeEventListener('blur', blur);
    const text = el.textContent;
    if (commit && (text !== (opts.text !== undefined ? opts.text : old) || opts.always)) {
      opts.onCommit(text);
    } else {
      el.textContent = old;
      if (opts.onCancel) opts.onCancel();
    }
  };
  const key = (e) => {
    e.stopPropagation();
    if (e.key === 'Enter' && !e.shiftKey && !opts.multiline) { e.preventDefault(); finish(true); }
    if (e.key === 'Enter' && opts.multiline && (e.metaKey || e.ctrlKey)) { e.preventDefault(); finish(true); }
    if (e.key === 'Escape') { e.preventDefault(); finish(false); }
    if (e.key === 'Tab' && opts.onTab) { e.preventDefault(); finish(true); opts.onTab(e.shiftKey); }
  };
  const blur = () => finish(!!opts.commitOnBlur);
  el.addEventListener('keydown', key);
  el.addEventListener('blur', blur);
}

// ---------------------------------------------------------------------------
// Data grids

// DataGrid is a table of rows with sortable columns, a selection and,
// for editable columns, cells edited in place.
//
//   columns: [{key, title, width, sort: (a, b) => n, render(row) => node|string,
//              editable, className}]
//   opts: {onselect(row), onedit(row, key, value) (row null: a new row),
//          ondelete(row), creatable, rowClass(row), empty}
class DataGrid {
  constructor(columns, opts = {}) {
    this.columns = columns;
    this.opts = opts;
    this.rows = [];
    this.sortKey = null;
    this.sortDir = 1;
    this.selected = null;
    this.el = h('div.grid', { tabIndex: 0 });
    this.table = h('table.grid-table');
    this.colgroup = h('colgroup');
    this.thead = h('thead');
    this.tbody = h('tbody');
    this.table.append(this.colgroup, this.thead, this.tbody);
    this.el.append(this.table);
    const tr = h('tr');
    for (const c of columns) {
      this.colgroup.append(h('col', { style: c.width ? { width: c.width } : null }));
      const th = h('th', { title: c.title }, c.title);
      if (c.sort !== false) {
        th.classList.add('sortable');
        th.addEventListener('click', () => {
          if (this.sortKey === c.key) this.sortDir = -this.sortDir;
          else { this.sortKey = c.key; this.sortDir = 1; }
          this.render();
        });
      }
      tr.append(th);
    }
    this.thead.append(tr);
    this.el.addEventListener('keydown', (e) => this.key(e));
  }

  setRows(rows) {
    this.rows = rows;
    this.render();
  }

  sorted() {
    const rows = this.rows.slice();
    const c = this.columns.find((x) => x.key === this.sortKey);
    if (c) {
      const cmp = c.sort || ((a, b) => {
        const x = a[c.key], y = b[c.key];
        if (typeof x === 'number' && typeof y === 'number') return x - y;
        return String(x === undefined ? '' : x).localeCompare(String(y === undefined ? '' : y));
      });
      rows.sort((a, b) => cmp(a, b) * this.sortDir);
    }
    return rows;
  }

  render() {
    const scroll = this.el.scrollTop;
    clear(this.tbody);
    for (const th of this.thead.querySelectorAll('th')) th.classList.remove('asc', 'desc');
    const ci = this.columns.findIndex((x) => x.key === this.sortKey);
    if (ci >= 0) this.thead.querySelectorAll('th')[ci].classList.add(this.sortDir > 0 ? 'asc' : 'desc');
    this.view = this.sorted();
    for (const row of this.view) this.tbody.append(this.rowElement(row));
    if (this.opts.creatable) this.tbody.append(this.rowElement(null));
    if (!this.view.length && this.opts.empty && !this.opts.creatable) {
      this.tbody.append(h('tr.grid-empty', h('td', { colSpan: this.columns.length }, this.opts.empty)));
    }
    this.tbody.append(h('tr.grid-filler', this.columns.map(() => h('td'))));
    this.el.scrollTop = scroll;
  }

  rowElement(row) {
    const tr = h('tr' + (row ? '' : '.grid-new'));
    tr.row = row;
    if (row && this.opts.rowClass) {
      const cls = this.opts.rowClass(row);
      if (cls) tr.className = cls;
    }
    if (row && row === this.selected) tr.classList.add('selected');
    for (const c of this.columns) {
      const td = h('td' + (c.className ? '.' + c.className : ''));
      if (row) {
        const v = c.render ? c.render(row) : row[c.key];
        if (v instanceof Node) td.append(v);
        else td.textContent = v === undefined || v === null ? '' : String(v);
        if (typeof v === 'string' || typeof v === 'number') td.title = String(v);
      }
      if (c.editable && (row || c.key === this.columns.find((x) => x.editable).key)) {
        td.addEventListener('dblclick', () => this.edit(tr, c));
      }
      tr.append(td);
    }
    tr.addEventListener('mousedown', () => this.select(row, tr));
    if (this.opts.oncontextmenu) tr.addEventListener('contextmenu', (e) => { this.select(row, tr); this.opts.oncontextmenu(e, row); });
    return tr;
  }

  select(row, tr) {
    this.selected = row;
    for (const x of this.tbody.querySelectorAll('tr.selected')) x.classList.remove('selected');
    if (tr && row) tr.classList.add('selected');
    if (this.opts.onselect) this.opts.onselect(row);
  }

  // selectWhere selects the first row for which fn holds.
  selectWhere(fn) {
    const i = (this.view || []).findIndex(fn);
    if (i < 0) { this.select(null); return; }
    this.select(this.view[i], this.tbody.children[i]);
  }

  edit(tr, c) {
    const td = tr.children[this.columns.indexOf(c)];
    const row = tr.row;
    editInline(td, {
      text: row ? String(row[c.key] === undefined ? '' : row[c.key]) : '',
      commitOnBlur: true,
      onCommit: (text) => this.opts.onedit && this.opts.onedit(row, c.key, text),
      onTab: (back) => {
        const editable = this.columns.filter((x) => x.editable);
        const next = editable[editable.indexOf(c) + (back ? -1 : 1)];
        if (next && row) setTimeout(() => this.edit(this.tbody.children[this.view.indexOf(row)] || tr, next), 0);
      },
    });
  }

  key(e) {
    if (e.target !== this.el) return;
    const i = this.view ? this.view.indexOf(this.selected) : -1;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const j = Math.max(0, Math.min(this.view.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)));
      const tr = this.tbody.children[j];
      if (tr) { this.select(this.view[j], tr); tr.scrollIntoView({ block: 'nearest' }); }
    } else if ((e.key === 'Delete' || e.key === 'Backspace') && this.selected && this.opts.ondelete) {
      e.preventDefault();
      this.opts.ondelete(this.selected);
    } else if (e.key === 'Enter' && this.selected) {
      const c = this.columns.find((x) => x.editable);
      if (c) { e.preventDefault(); this.edit(this.tbody.children[i], c); }
    }
  }
}

// emptyState is the message a view shows when it has nothing.
function emptyState(text) {
  return h('div.empty-state', text);
}
