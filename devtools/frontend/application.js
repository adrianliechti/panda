'use strict';

// The Application panel: what the page stores. Cookies of its site, and
// localStorage, sessionStorage, IndexedDB and the origin private file
// system of its origin.

const Application = {
  origin: '',
  view: null,
  item: store.get('application.item', 'local'),

  create() {
    this.side = h('div.app-side');
    this.main = h('div.app-main');
    this.el = h('div.panel-application', splitView(this.side, this.main, { key: 'application', first: true, size: 220, min: 140 }));
    DevTools.on('Page.navigated', () => { if (App.current === 'application') this.refreshAll(); else this.stale = true; });
    setInterval(() => this.poll(), 2000);
    return this.el;
  },

  onshow() {
    if (!this.built || this.stale) this.refreshAll();
    else this.refreshView();
  },

  reset() {
    this.built = false;
    this.stale = true;
  },

  refreshAll() {
    this.stale = false;
    DevTools.call('Storage.getOrigin').then((o) => {
      this.origin = o.origin;
      this.host = o.host;
      return DevTools.call('Storage.getIndexedDB');
    }).then((r) => {
      this.databases = r.databases;
      this.buildSide();
      this.open(this.item);
    }).catch((e) => {
      clear(this.main);
      this.main.append(emptyState(e.message));
    });
  },

  buildSide() {
    this.built = true;
    clear(this.side);
    const origin = this.origin === 'null' ? '(opaque origin)' : this.origin;
    const item = (id, label, ic, depth = 1) => {
      const el = h('div.side-item' + (this.item === id ? '.selected' : ''), { style: { paddingLeft: (8 + depth * 14) + 'px' }, title: label },
        icon(ic), h('span', label));
      el.dataset.item = id;
      el.addEventListener('click', () => this.open(id));
      return el;
    };
    const group = (label) => h('div.side-group', label);
    this.side.append(
      group('Storage'),
      item('local', 'Local storage', 'storage', 0),
      item('local', origin, 'table', 1),
      item('session', 'Session storage', 'storage', 0),
      item('session', origin, 'table', 1),
      item('idb', 'IndexedDB', 'database', 0),
    );
    for (const db of this.databases || []) {
      this.side.append(item('idb:' + db.name, db.name + (db.version ? ' (v' + db.version + ')' : ''), 'database', 1));
      for (const s of db.stores) this.side.append(item('idb:' + db.name + ':' + s.name, s.name, 'table', 2));
    }
    this.side.append(
      item('cookies', 'Cookies', 'cookie', 0),
      item('cookies', this.host ? (this.origin.split('://')[0] + '://' + this.host) : origin, 'cookie', 1),
      item('fs', 'Private file system', 'folder', 0),
    );
    // a heading's item: the first child's view
    for (const el of this.side.querySelectorAll('.side-item')) el.classList.toggle('selected', el.dataset.item === this.item);
  },

  open(id) {
    this.item = id;
    store.set('application.item', id);
    for (const el of this.side.querySelectorAll('.side-item')) el.classList.toggle('selected', el.dataset.item === id);
    clear(this.main);
    if (id === 'local' || id === 'session') this.view = new StorageView(id === 'session');
    else if (id === 'cookies') this.view = new CookiesView();
    else if (id === 'fs') this.view = new FileSystemView();
    else if (id === 'idb') this.view = new DatabasesView(this.databases || []);
    else if (id.startsWith('idb:')) {
      const [, db, st] = id.split(':');
      this.view = st === undefined ? new DatabaseView((this.databases || []).find((d) => d.name === db)) : new ObjectStoreView(db, st);
    }
    if (this.view) {
      this.main.append(this.view.el);
      this.view.refresh();
    }
  },

  refreshView() {
    if (this.view) this.view.refresh();
  },

  // poll refreshes a view that may change under it while it is shown.
  poll() {
    if (App.current !== 'application' || !this.view || !this.view.live || document.hidden) return;
    const a = document.activeElement;
    if (a && (a.isContentEditable || a.tagName === 'INPUT' && a.type !== 'checkbox' || a.tagName === 'TEXTAREA')) return;
    this.view.refresh(true);
  },
};

// valuePreview shows a stored value: as a tree when it is JSON.
function valuePreview(v) {
  if (v === undefined || v === null) return emptyState('Select a value to preview');
  if (/^\s*[[{]/.test(v)) {
    try { return h('div.value-preview', jsonTree(JSON.parse(v), true)); } catch (e) { /* not JSON */ }
  }
  return h('pre.value-preview', v);
}

// StorageView is localStorage or sessionStorage.
class StorageView {
  constructor(session) {
    this.session = session;
    this.live = true;
    this.filter = '';
    this.preview = h('div.preview-pane');
    this.grid = new DataGrid([
      { key: 'key', title: 'Key', width: '35%', editable: true },
      { key: 'value', title: 'Value', editable: true },
    ], {
      creatable: true,
      onselect: (r) => { clear(this.preview); this.preview.append(valuePreview(r ? r.value : null)); },
      onedit: (r, key, text) => this.edit(r, key, text),
      ondelete: (r) => this.call('Storage.removeItem', { key: r.key }),
    });
    const bar = toolbar([
      { icon: 'refresh', title: 'Refresh', onclick: () => this.refresh() },
      { filter: true, oninput: (v) => { this.filter = v.toLowerCase(); this.show(); } },
      '|',
      { icon: 'clear', title: 'Clear all', onclick: () => this.call('Storage.clearItems', {}) },
      { icon: 'close', title: 'Delete selected', onclick: () => this.grid.selected && this.call('Storage.removeItem', { key: this.grid.selected.key }) },
    ]);
    this.el = h('div.app-view', bar, splitView(this.grid.el, this.preview, { key: 'storage.preview', vertical: true, size: 160, min: 60 }));
  }

  call(method, params) {
    return DevTools.call(method, Object.assign({ session: this.session }, params)).then(() => this.refresh()).catch((e) => App.toast(e.message));
  }

  edit(r, key, text) {
    if (!r) {
      if (key === 'key' && text) this.call('Storage.setItem', { key: text, value: '' });
      return;
    }
    if (key === 'key') {
      if (text && text !== r.key) this.call('Storage.setItem', { key: text, value: r.value, oldKey: r.key });
    } else {
      this.call('Storage.setItem', { key: r.key, value: text });
    }
  }

  refresh(quiet) {
    DevTools.call('Storage.getItems', { session: this.session }).then((r) => {
      const json = JSON.stringify(r.items);
      if (quiet && json === this.json) return;
      this.json = json;
      this.items = r.items.map(([key, value]) => ({ key, value }));
      this.show();
    }).catch(() => {});
  }

  show() {
    const sel = this.grid.selected && this.grid.selected.key;
    const f = this.filter;
    this.grid.setRows(this.items.filter((r) => !f || r.key.toLowerCase().includes(f) || r.value.toLowerCase().includes(f)));
    if (sel !== undefined && sel !== null) this.grid.selectWhere((r) => r.key === sel);
  }
}

// CookiesView is the cookies of the page's site.
class CookiesView {
  constructor() {
    this.live = true;
    this.filter = '';
    const flag = (name) => (r) => {
      const cb = h('input', { type: 'checkbox' });
      cb.checked = !!r[name];
      cb.addEventListener('change', () => this.set(r, { [name]: cb.checked }));
      return cb;
    };
    this.preview = h('div.preview-pane');
    this.grid = new DataGrid([
      { key: 'name', title: 'Name', width: '16%', editable: true },
      { key: 'value', title: 'Value', width: '24%', editable: true },
      { key: 'domain', title: 'Domain', width: '13%', editable: true },
      { key: 'path', title: 'Path', width: '7%', editable: true },
      { key: 'expires', title: 'Expires / Max-Age', width: '15%', editable: true, render: (r) => (r.expires ? new Date(r.expires).toISOString() : 'Session') },
      { key: 'size', title: 'Size', width: '5%', className: 'num' },
      { key: 'httpOnly', title: 'HttpOnly', width: '6%', render: flag('httpOnly') },
      { key: 'secure', title: 'Secure', width: '6%', render: flag('secure') },
      { key: 'sameSite', title: 'SameSite', editable: true },
    ], {
      creatable: true,
      onselect: (r) => { clear(this.preview); this.preview.append(valuePreview(r ? decodeCookie(r.value) : null)); },
      onedit: (r, key, text) => this.edit(r, key, text),
      ondelete: (r) => this.remove(r),
      empty: 'No cookies',
    });
    const bar = toolbar([
      { icon: 'refresh', title: 'Refresh', onclick: () => this.refresh() },
      { filter: true, oninput: (v) => { this.filter = v.toLowerCase(); this.show(); } },
      '|',
      { icon: 'clear', title: 'Clear all cookies', onclick: () => DevTools.call('Storage.clearCookies').then(() => this.refresh()).catch((e) => App.toast(e.message)) },
      { icon: 'close', title: 'Delete selected', onclick: () => this.grid.selected && this.remove(this.grid.selected) },
    ]);
    this.el = h('div.app-view', bar, splitView(this.grid.el, this.preview, { key: 'cookies.preview', vertical: true, size: 120, min: 60 }));
  }

  remove(r) {
    DevTools.call('Storage.deleteCookie', { name: r.name, domain: r.domain, path: r.path }).then(() => this.refresh()).catch((e) => App.toast(e.message));
  }

  set(r, changes) {
    const c = Object.assign({}, r, changes);
    const params = { name: c.name, value: c.value, domain: c.domain, path: c.path, expires: c.expires, httpOnly: c.httpOnly, secure: c.secure, sameSite: c.sameSite };
    if (r.name) params.old = { name: r.name, domain: r.domain, path: r.path };
    DevTools.call('Storage.setCookie', params).then(() => this.refresh()).catch((e) => { App.toast(e.message); this.refresh(); });
  }

  edit(r, key, text) {
    if (!r) {
      if (key === 'name' && text) this.set({ name: '', value: '', path: '/' }, { name: text });
      return;
    }
    if (key === 'expires') {
      const t = text.trim();
      const ms = !t || /^session$/i.test(t) ? 0 : Date.parse(t);
      if (isNaN(ms)) { App.toast('Not a date: ' + t); this.refresh(); return; }
      this.set(r, { expires: ms });
      return;
    }
    this.set(r, { [key]: text });
  }

  refresh(quiet) {
    DevTools.call('Storage.getCookies').then((r) => {
      const json = JSON.stringify(r.cookies);
      if (quiet && json === this.json) return;
      this.json = json;
      this.cookies = r.cookies;
      this.show();
    }).catch(() => {});
  }

  show() {
    const sel = this.grid.selected;
    const f = this.filter;
    this.grid.setRows(this.cookies.filter((c) => !f || (c.name + ' ' + c.value + ' ' + c.domain).toLowerCase().includes(f)));
    if (sel) this.grid.selectWhere((c) => c.name === sel.name && c.domain === sel.domain && c.path === sel.path);
  }
}

function decodeCookie(v) {
  try { return decodeURIComponent(v); } catch (e) { return v; }
}

// DatabasesView lists the origin's IndexedDB databases.
class DatabasesView {
  constructor(dbs) {
    this.el = h('div.app-view');
    const list = h('div.app-info');
    if (!dbs.length) list.append(emptyState('No IndexedDB databases'));
    for (const db of dbs) {
      list.append(h('div.info-row', h('span.info-key', db.name), 'version ' + db.version + ', ' + db.stores.length + ' object store' + (db.stores.length === 1 ? '' : 's')));
    }
    this.el.append(toolbar([{ icon: 'refresh', title: 'Refresh', onclick: () => Application.refreshAll() }]), list);
  }

  refresh() {}
}

// DatabaseView is an IndexedDB database.
class DatabaseView {
  constructor(db) {
    this.el = h('div.app-view');
    if (!db) { this.el.append(emptyState('The database is gone')); return; }
    const info = h('div.app-info',
      h('div.info-row', h('span.info-key', 'Name'), db.name),
      h('div.info-row', h('span.info-key', 'Version'), String(db.version)),
      h('div.info-row', h('span.info-key', 'Object stores'), String(db.stores.length)));
    for (const s of db.stores) {
      info.append(h('div.info-row', h('span.info-key', s.name),
        (s.keyPath ? 'key path ' + s.keyPath : 'out-of-line keys') + (s.autoIncrement ? ', auto-increment' : '') + ', ' + s.records + ' record' + (s.records === 1 ? '' : 's') +
        (s.indexes.length ? ', indexes: ' + s.indexes.map((i) => i.name + (i.unique ? ' (unique)' : '')).join(', ') : '')));
    }
    const del = h('button.button-danger', { onclick: () => {
      if (!confirm('Delete the database “' + db.name + '”?')) return;
      DevTools.call('Storage.deleteIndexedDB', { db: db.name }).then(() => { Application.item = 'idb'; Application.refreshAll(); }).catch((e) => App.toast(e.message));
    } }, 'Delete database');
    this.el.append(toolbar([{ icon: 'refresh', title: 'Refresh', onclick: () => Application.refreshAll() }]), info, h('div.app-actions', del));
  }

  refresh() {}
}

// ObjectStoreView is the records of an object store.
class ObjectStoreView {
  constructor(db, store) {
    this.db = db;
    this.store = store;
    this.live = true;
    this.count = 100;
    this.preview = h('div.preview-pane');
    this.grid = new DataGrid([
      { key: 'index', title: '#', width: '50px', className: 'num' },
      { key: 'key', title: 'Key', width: '30%' },
      { key: 'value', title: 'Value' },
    ], {
      onselect: (r) => { clear(this.preview); this.preview.append(r ? h('pre.value-preview', r.value) : emptyState('Select a record to preview')); },
      empty: 'No records',
    });
    this.total = h('span.toolbar-note');
    this.more = h('button.toolbar-button', { onclick: () => { this.count += 100; this.refresh(); } }, 'Load more');
    const bar = toolbar([{ icon: 'refresh', title: 'Refresh', onclick: () => this.refresh() }, '->', this.total, this.more]);
    this.el = h('div.app-view', bar, splitView(this.grid.el, this.preview, { key: 'idb.preview', vertical: true, size: 160, min: 60 }));
  }

  refresh(quiet) {
    DevTools.call('Storage.getIndexedDBRecords', { db: this.db, store: this.store, skip: 0, count: this.count }).then((r) => {
      const json = JSON.stringify(r);
      if (quiet && json === this.json) return;
      this.json = json;
      const sel = this.grid.selected && this.grid.selected.key;
      this.grid.setRows(r.records.map((x, i) => ({ index: i, key: x.key, value: x.value })));
      if (sel) this.grid.selectWhere((x) => x.key === sel);
      this.total.textContent = 'Total entries: ' + r.total;
      this.more.style.display = r.total > r.records.length ? '' : 'none';
    }).catch((e) => { this.grid.setRows([]); App.toast(e.message); });
  }
}

// FileSystemView is the origin private file system.
class FileSystemView {
  constructor() {
    this.live = true;
    this.open = new Set(['']);
    this.preview = h('div.preview-pane');
    this.grid = new DataGrid([
      { key: 'name', title: 'Name', width: '50%', sort: false, render: (r) => this.nameCell(r) },
      { key: 'size', title: 'Size', width: '15%', className: 'num', sort: false, render: (r) => formatBytes(r.size) },
      { key: 'modified', title: 'Modified', sort: false, render: (r) => formatDate(r.modified) },
    ], {
      onselect: (r) => this.select(r),
      ondelete: (r) => this.remove(r),
      empty: 'The file system is empty',
    });
    const bar = toolbar([
      { icon: 'refresh', title: 'Refresh', onclick: () => this.refresh() },
      '|',
      { icon: 'close', title: 'Delete selected', onclick: () => this.grid.selected && this.remove(this.grid.selected) },
      '->', this.usage = h('span.toolbar-note'),
    ]);
    this.el = h('div.app-view', bar, splitView(this.grid.el, this.preview, { key: 'fs.preview', vertical: true, size: 200, min: 60 }));
  }

  nameCell(r) {
    const dir = r.kind === 'directory';
    const cell = h('span.fs-name', { style: { paddingLeft: (r.depth * 16) + 'px' } },
      h('span.disclosure' + (dir ? (this.open.has(r.path.join('/')) ? '.open' : '') : '.none')), icon(dir ? 'folder' : 'file'), h('span', r.name));
    if (dir) {
      cell.firstChild.addEventListener('mousedown', (e) => {
        e.stopPropagation();
        const k = r.path.join('/');
        if (this.open.has(k)) this.open.delete(k); else this.open.add(k);
        this.show();
      });
    }
    return cell;
  }

  refresh(quiet) {
    DevTools.call('Storage.getFileSystem').then((r) => {
      const json = JSON.stringify(r.root);
      if (quiet && json === this.json) return;
      this.json = json;
      this.root = r.root;
      this.usage.textContent = r.root ? formatBytes(r.root.size) + ' used' : '';
      this.show();
    }).catch((e) => { App.toast(e.message); });
  }

  show() {
    const rows = [];
    const walk = (e, path, depth) => {
      for (const k of e.children || []) {
        const p = path.concat(k.name);
        rows.push(Object.assign({}, k, { path: p, depth }));
        if (k.kind === 'directory' && this.open.has(p.join('/'))) walk(k, p, depth + 1);
      }
    };
    if (this.root) walk(this.root, [], 0);
    const sel = this.grid.selected && this.grid.selected.path.join('/');
    this.grid.setRows(rows);
    if (sel) this.grid.selectWhere((r) => r.path.join('/') === sel);
    if (!this.root) { clear(this.preview); this.preview.append(emptyState('The page has no file system (an opaque origin)')); }
  }

  remove(r) {
    const what = r.kind === 'directory' ? 'the directory “' + r.name + '” and its contents' : '“' + r.name + '”';
    if (!confirm('Delete ' + what + '?')) return;
    DevTools.call('Storage.removeFile', { path: r.path }).then(() => this.refresh()).catch((e) => App.toast(e.message));
  }

  select(r) {
    clear(this.preview);
    if (!r) { this.preview.append(emptyState('Select a file to preview')); return; }
    const info = h('div.fs-info', h('b', r.path.join('/')), ' · ' + formatBytes(r.size) + ' · modified ' + formatDate(r.modified));
    this.preview.append(info);
    if (r.kind === 'directory') return;
    const key = r.path.join('/');
    DevTools.call('Storage.readFile', { path: r.path }).then((f) => {
      if (!this.grid.selected || this.grid.selected.path.join('/') !== key) return;
      const mime = f.mimeType || '';
      if (f.base64 !== undefined && /^image\//.test(mime)) {
        this.preview.append(h('div.net-image', h('img', { src: 'data:' + mime + ';base64,' + f.base64 })));
      } else if (f.base64 !== undefined) {
        this.preview.append(h('pre.value-preview', hexDump(atob(f.base64).slice(0, 8192))));
      } else {
        this.preview.append(valuePreview(f.text));
      }
      if (f.truncated) this.preview.append(h('div.toolbar-note', 'Showing the first 4 MB'));
    }).catch((e) => this.preview.append(emptyState(e.message)));
  }
}
