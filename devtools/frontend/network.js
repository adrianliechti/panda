'use strict';

// The Network panel: the page's requests, with their headers, payloads,
// responses and timing.

const TYPE_FILTERS = [
  { id: 'all', label: 'All' },
  { id: 'xhr', label: 'Fetch/XHR', types: ['Fetch', 'XHR'] },
  { id: 'doc', label: 'Doc', types: ['Document'] },
  { id: 'css', label: 'CSS', types: ['Stylesheet'] },
  { id: 'js', label: 'JS', types: ['Script'] },
  { id: 'img', label: 'Img', types: ['Image'] },
  { id: 'other', label: 'Other', types: ['Ping', 'Other'] },
];

const Network = {
  entries: new Map(),
  typeFilter: 'all',
  filter: '',
  navStart: 0,
  lifecycle: {},

  create() {
    this.grid = new DataGrid([
      { key: 'name', title: 'Name', width: '34%', render: (q) => this.nameCell(q) },
      { key: 'status', title: 'Status', width: '8%', render: (q) => statusText(q), sort: (a, b) => (a.status || 0) - (b.status || 0) },
      { key: 'type', title: 'Type', width: '10%', render: (q) => typeName(q) },
      { key: 'size', title: 'Size', width: '9%', className: 'num', render: (q) => (q.finished && !q.error ? formatBytes(q.size) : ''), sort: (a, b) => a.size - b.size },
      { key: 'time', title: 'Time', width: '9%', className: 'num', render: (q) => (q.end ? formatMs(q.end - q.start) : 'Pending'), sort: (a, b) => duration(a) - duration(b) },
      { key: 'waterfall', title: 'Waterfall', render: (q) => this.waterfall(q), sort: (a, b) => a.start - b.start },
    ], {
      onselect: (q) => this.showDetails(q),
      rowClass: (q) => (q.error || q.status >= 400 ? 'row-error' : ''),
      empty: 'Recording network activity… Reload the page to see its requests.',
    });
    this.details = h('div.net-details');
    this.split = splitView(h('div.net-list', this.grid.el), this.details, { key: 'network', size: 480, min: 200 });
    this.split.setSecond(false);
    this.summary = h('div.statusbar');
    const chips = h('div.toolbar.chips');
    for (const f of TYPE_FILTERS) {
      const b = h('button.chip' + (f.id === this.typeFilter ? '.on' : ''), { onclick: () => {
        this.typeFilter = f.id;
        for (const x of chips.children) x.classList.toggle('on', x === b);
        this.render();
      } }, f.label);
      chips.append(b);
    }
    const bar = toolbar([
      { icon: 'clear', title: 'Clear network log', onclick: () => { DevTools.call('Network.clear').catch(() => {}); this.clear(); } },
      '|',
      { checkbox: true, label: 'Preserve log', checked: store.get('network.preserve', false), ref: (cb) => (this.preserveBox = cb), onchange: (v) => {
        store.set('network.preserve', v);
        DevTools.call('Network.setPreserveLog', { enabled: v }).catch(() => {});
      } },
      '|',
      { filter: true, placeholder: 'Filter', oninput: (v) => { this.filter = v.toLowerCase(); this.render(); } },
      '->',
      { icon: 'refresh', title: 'Reload page', onclick: () => DevTools.call('Page.reload').catch(() => {}) },
    ]);
    this.el = h('div.panel-network', bar, chips, this.split, this.summary);

    DevTools.on('Network.updated', (q) => {
      this.entries.set(q.id, q);
      if (this.selected && this.selected.id === q.id) {
        this.selected = q;
        if (this.detailsTabs) this.refreshDetails();
      }
      this.renderSoon();
    });
    DevTools.on('Page.navigationStarted', (p) => {
      if (!this.preserveBox.checked) this.clear();
      this.navStart = p.time;
      this.lifecycle = {};
    });
    DevTools.on('Page.lifecycle', (p) => {
      this.lifecycle[p.name] = p.time;
      this.renderSoon();
    });
    return this.el;
  },

  reset(entries, navStart, lifecycle) {
    this.entries.clear();
    for (const q of entries || []) this.entries.set(q.id, q);
    this.navStart = navStart || 0;
    this.lifecycle = lifecycle || {};
    this.selected = null;
    this.split.setSecond(false);
    this.render();
    DevTools.call('Network.setPreserveLog', { enabled: this.preserveBox.checked }).catch(() => {});
  },

  clear() {
    this.entries.clear();
    this.selected = null;
    this.split.setSecond(false);
    this.render();
  },

  renderSoon() {
    if (this.pendingRender) return;
    this.pendingRender = true;
    setTimeout(() => { this.pendingRender = false; this.render(); }, 100);
  },

  visible() {
    const f = TYPE_FILTERS.find((x) => x.id === this.typeFilter);
    return [...this.entries.values()].filter((q) => {
      if (f.types && !f.types.includes(q.type)) return false;
      if (this.filter && !q.url.toLowerCase().includes(this.filter)) return false;
      return true;
    });
  },

  render() {
    const rows = this.visible();
    rows.forEach((q) => { q.name = nameOf(q.url); });
    // the waterfall's range
    let min = Infinity, max = 0;
    for (const q of this.entries.values()) {
      min = Math.min(min, q.start);
      max = Math.max(max, q.end || q.response || q.start);
    }
    for (const t of Object.values(this.lifecycle)) max = Math.max(max, t);
    this.range = { min, max: Math.max(max, min + 1) };
    const sel = this.selected;
    this.grid.selected = sel ? rows.find((q) => q.id === sel.id) || null : null;
    this.grid.setRows(rows);
    this.renderSummary(rows);
  },

  renderSummary(rows) {
    const all = [...this.entries.values()];
    let bytes = 0, finish = 0;
    for (const q of all) {
      bytes += q.size || 0;
      if (q.end) finish = Math.max(finish, q.end);
    }
    const parts = [];
    parts.push(rows.length === all.length ? all.length + ' requests' : rows.length + ' / ' + all.length + ' requests');
    parts.push(formatBytes(bytes) + ' transferred');
    const base = this.navStart || this.range.min;
    if (finish && isFinite(base)) parts.push('Finish: ' + formatMs(finish - base));
    const dcl = this.lifecycle.DOMContentLoaded, load = this.lifecycle.load;
    clear(this.summary);
    this.summary.append(parts.join(' | '));
    if (dcl && base) this.summary.append(' | ', h('span.dcl', 'DOMContentLoaded: ' + formatMs(dcl - base)));
    if (load && base) this.summary.append(' | ', h('span.load', 'Load: ' + formatMs(load - base)));
  },

  nameCell(q) {
    const name = h('span.net-name', { title: q.url }, q.name);
    if (q.type === 'Document') name.classList.add('net-doc');
    return name;
  },

  waterfall(q) {
    const r = this.range;
    const span = r.max - r.min;
    const left = ((q.start - r.min) / span) * 100;
    const resp = q.response || q.end || q.start;
    const end = q.end || Math.max(resp, r.max);
    const wait = ((resp - q.start) / span) * 100;
    const dl = ((end - resp) / span) * 100;
    const box = h('div.waterfall');
    const bar = h('div.wf-bar' + (q.error ? '.wf-error' : ''), { style: { left: left + '%' } },
      h('div.wf-wait', { style: { width: Math.max(wait, 0.3) + '%' } }),
      h('div.wf-download', { style: { width: Math.max(dl, 0.3) + '%' } }));
    // (the segments' widths are of the whole range: the bar holds them)
    bar.style.width = Math.max(wait + dl, 0.6) + '%';
    bar.firstChild.style.width = (wait / Math.max(wait + dl, 0.001)) * 100 + '%';
    bar.lastChild.style.width = (dl / Math.max(wait + dl, 0.001)) * 100 + '%';
    box.append(bar);
    for (const [name, t] of Object.entries(this.lifecycle)) {
      if (t >= r.min && t <= r.max) box.append(h('div.wf-line.wf-' + (name === 'load' ? 'load' : 'dcl'), { style: { left: ((t - r.min) / span) * 100 + '%' } }));
    }
    box.title = 'Waiting ' + formatMs(resp - q.start) + (q.end ? ', download ' + formatMs(q.end - resp) : '');
    return box;
  },

  selectURL(url) {
    this.grid.selectWhere((q) => q.url === url);
  },

  // ---------------------------------------------------------------------
  // Details

  showDetails(q) {
    this.selected = q;
    if (!q) { this.split.setSecond(false); return; }
    this.split.setSecond(true);
    clear(this.details);
    this.body = null;
    const tabs = [
      { id: 'headers', title: 'Headers', el: h('div.net-tab'), render: (el) => this.renderHeaders(el) },
      q.postData ? { id: 'payload', title: 'Payload', el: h('div.net-tab'), render: (el) => this.renderPayload(el) } : null,
      { id: 'preview', title: 'Preview', el: h('div.net-tab'), render: (el) => this.renderBody(el, true) },
      { id: 'response', title: 'Response', el: h('div.net-tab'), render: (el) => this.renderBody(el, false) },
      { id: 'timing', title: 'Timing', el: h('div.net-tab'), render: (el) => this.renderTiming(el) },
    ].filter(Boolean);
    for (const t of tabs) t.onshow = () => { clear(t.el); t.render(t.el); };
    this.detailsTabs = tabs;
    const close = h('button.toolbar-button', { title: 'Close', onclick: () => { this.grid.select(null); } }, icon('close'));
    const pane = tabbedPane(tabs, { key: 'network.details', small: true, extra: close });
    this.details.append(pane);
    this.pane = pane;
  },

  refreshDetails() {
    const t = this.detailsTabs.find((x) => x.id === this.pane.current());
    if (t && (t.id === 'headers' || t.id === 'timing')) { clear(t.el); t.render(t.el); }
  },

  renderHeaders(el) {
    const q = this.selected;
    const section = (title, rows) => {
      const sec = h('div.hsec.open');
      const head = h('div.hsec-head', h('span.disclosure'), title);
      head.addEventListener('click', () => sec.classList.toggle('open'));
      const body = h('div.hsec-body', rows.map(([k, v]) => h('div.hrow', h('span.hname', k), h('span.hvalue', v))));
      sec.append(head, body);
      return sec;
    };
    const general = [['Request URL', q.url], ['Request Method', q.method]];
    if (q.status) general.push(['Status Code', q.status + ' ' + (q.statusText || '')]);
    if (q.error) general.push(['Error', q.error]);
    general.push(['Type', q.type]);
    el.append(section('General', general));
    if (q.responseHeaders) el.append(section('Response Headers (' + q.responseHeaders.length + ')', q.responseHeaders));
    el.append(section('Request Headers (' + (q.requestHeaders || []).length + ')', q.requestHeaders || []));
  },

  renderPayload(el) {
    const q = this.selected;
    const ct = ((q.requestHeaders || []).find(([k]) => k.toLowerCase() === 'content-type') || [])[1] || '';
    if (/json/.test(ct) || /^\s*[[{]/.test(q.postData)) {
      try {
        el.append(h('div.net-json', jsonTree(JSON.parse(q.postData), true)));
        return;
      } catch (e) { /* not JSON */ }
    }
    if (/x-www-form-urlencoded/.test(ct)) {
      const rows = [...new URLSearchParams(q.postData)];
      el.append(h('div.hsec-body', rows.map(([k, v]) => h('div.hrow', h('span.hname', k), h('span.hvalue', v)))));
      return;
    }
    el.append(h('pre.net-text', q.postData));
  },

  loadBody() {
    const q = this.selected;
    if (this.body && this.body.id === q.id) return Promise.resolve(this.body);
    return DevTools.call('Network.getBody', { id: q.id }).then((b) => {
      b.id = q.id;
      this.body = b;
      return b;
    });
  },

  renderBody(el, preview) {
    const q = this.selected;
    if (!q.finished) { el.append(emptyState('The request has not finished.')); return; }
    if (!q.hasBody) { el.append(emptyState(q.error ? 'The request failed: ' + q.error : 'This request has no response data available.')); return; }
    el.append(emptyState('Loading…'));
    this.loadBody().then((b) => {
      clear(el);
      const mime = b.mimeType || q.mimeType || '';
      if (preview && b.base64 !== undefined && /^image\//.test(mime)) {
        el.append(h('div.net-image', h('img', { src: 'data:' + mime + ';base64,' + b.base64 }), h('div.net-image-info', formatBytes(b.size) + ' · ' + mime)));
        return;
      }
      if (b.base64 !== undefined) {
        el.append(h('pre.net-text', hexDump(atob(b.base64).slice(0, 8192))));
        return;
      }
      if (preview && (/json/.test(mime) || /^\s*[[{]/.test(b.text))) {
        try {
          el.append(h('div.net-json', jsonTree(JSON.parse(b.text), true)));
          return;
        } catch (e) { /* not JSON */ }
      }
      if (preview && /html/.test(mime)) {
        const frame = h('iframe.net-html', { sandbox: '' });
        frame.srcdoc = b.text;
        el.append(frame);
        return;
      }
      el.append(h('pre.net-text', b.text.length > 2e6 ? b.text.slice(0, 2e6) + '\n…' : b.text));
    }).catch((e) => { clear(el); el.append(emptyState(e.message)); });
  },

  renderTiming(el) {
    const q = this.selected;
    const base = this.navStart || q.start;
    const rows = [['Started at', formatMs(q.start - base)]];
    if (q.response) rows.push(['Waiting for the server (TTFB)', formatMs(q.response - q.start)]);
    if (q.end && q.response) rows.push(['Content download', formatMs(q.end - q.response)]);
    if (q.end) rows.push(['Total', formatMs(q.end - q.start)]);
    el.append(h('table.timing', rows.map(([k, v]) => h('tr', h('td', k), h('td.num', v)))));
  },
};

function duration(q) { return q.end ? q.end - q.start : Infinity; }

function nameOf(u) {
  try {
    const x = new URL(u);
    if (x.protocol === 'data:') return u.slice(0, 40) + (u.length > 40 ? '…' : '');
    const seg = x.pathname.split('/').filter(Boolean).pop();
    return (seg ? decodeURIComponent(seg) : x.host) + x.search;
  } catch (e) { return u; }
}

function statusText(q) {
  if (q.error) return '(failed)';
  if (!q.status) return '(pending)';
  return String(q.status);
}

function typeName(q) {
  const t = { Document: 'document', Stylesheet: 'stylesheet', Script: 'script', Image: 'image', Fetch: 'fetch', XHR: 'xhr', Ping: 'ping' }[q.type];
  return t || (q.type || 'other').toLowerCase();
}

function hexDump(s) {
  const lines = [];
  for (let i = 0; i < s.length; i += 16) {
    const chunk = s.slice(i, i + 16);
    const hex = [...chunk].map((c) => c.charCodeAt(0).toString(16).padStart(2, '0')).join(' ');
    const ascii = [...chunk].map((c) => (c.charCodeAt(0) >= 32 && c.charCodeAt(0) < 127 ? c : '.')).join('');
    lines.push(i.toString(16).padStart(8, '0') + '  ' + hex.padEnd(48) + ' ' + ascii);
  }
  return lines.join('\n');
}

// jsonTree renders a JSON value (of the frontend) as an expandable tree.
function jsonTree(v, open, label) {
  const el = h('div.otree');
  const isObj = v !== null && typeof v === 'object';
  const inline = (x) => {
    if (x === null) return h('span.v-null', 'null');
    if (typeof x === 'string') return h('span.v-string', JSON.stringify(x));
    if (typeof x === 'number') return h('span.v-number', String(x));
    if (typeof x === 'boolean') return h('span.v-boolean', String(x));
    if (Array.isArray(x)) return h('span.v-object', 'Array(' + x.length + ')');
    const keys = Object.keys(x);
    const s = h('span.v-preview', '{');
    keys.slice(0, 5).forEach((k, i) => {
      if (i) s.append(', ');
      const val = x[k];
      s.append(h('span.v-name', propertyName(k)), ': ', val !== null && typeof val === 'object' ? (Array.isArray(val) ? '[…]' : '{…}') : inline(val));
    });
    if (keys.length > 5) s.append(', …');
    s.append('}');
    return s;
  };
  if (!isObj) {
    if (label) el.append(label);
    el.append(inline(v));
    return el;
  }
  const line = h('div.otree-line', h('span.disclosure'), label || null, inline(v));
  const kids = h('div.otree-children');
  el.append(line, kids);
  let built = false;
  const toggle = () => {
    el.classList.toggle('open');
    if (!built) {
      built = true;
      const keys = Object.keys(v);
      for (const k of keys.slice(0, 1000)) kids.append(jsonTree(v[k], false, h('span', h('span.v-name', Array.isArray(v) ? k : propertyName(k)), ': ')));
      if (keys.length > 1000) kids.append(h('div.otree-more', '… ' + (keys.length - 1000) + ' more'));
    }
  };
  line.addEventListener('click', toggle);
  if (open) toggle();
  return el;
}
