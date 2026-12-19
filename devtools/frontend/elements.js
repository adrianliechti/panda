'use strict';

// The Elements panel: the page's DOM as a tree the Inspector keeps up to
// date, and the styles of the element selected.

const VOID_ELEMENTS = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'source', 'track', 'wbr']);

const Elements = {
  nodes: new Map(), // id → model
  root: null,
  selected: null,
  loaded: false,
  loading: null,
  stale: false,

  create() {
    this.tree = h('div.dom-tree', { tabIndex: 0 });
    this.tree.addEventListener('keydown', (e) => this.key(e));
    this.tree.addEventListener('mouseleave', () => this.hover(null));
    this.crumbs = h('div.breadcrumbs');
    this.searchBar = this.makeSearch();
    const left = h('div.dom-pane', this.searchBar, this.tree, this.crumbs);

    this.styles = h('div.styles-pane');
    this.computed = h('div.computed-pane');
    this.styleFilter = '';
    this.computedFilter = '';
    this.showAll = store.get('computed.all', false);
    const sidebar = tabbedPane([
      { id: 'styles', title: 'Styles', el: h('div.side-view', toolbar([{ filter: true, placeholder: 'Filter', oninput: (v) => { this.styleFilter = v.toLowerCase(); this.renderStyles(); } }]), this.styles) },
      { id: 'computed', title: 'Computed', el: h('div.side-view', toolbar([
        { filter: true, placeholder: 'Filter', oninput: (v) => { this.computedFilter = v.toLowerCase(); this.renderComputed(); } },
        { checkbox: true, label: 'Show all', checked: this.showAll, onchange: (v) => { this.showAll = v; store.set('computed.all', v); this.renderComputed(); } },
      ]), this.computed) },
    ], { key: 'elements.sidebar', small: true });
    this.el = splitView(left, sidebar, { key: 'elements', size: 340, min: 160 });
    this.el.classList.add('panel-elements');

    DevTools.on('DOM.documentUpdated', () => this.documentUpdated());
    DevTools.on('DOM.childrenUpdated', (p) => this.childrenUpdated(p.id, p.children));
    DevTools.on('DOM.childCountUpdated', (p) => {
      const m = this.nodes.get(p.id);
      if (m) { m.childCount = p.count; this.renderLine(m); }
    });
    DevTools.on('DOM.attributesUpdated', (p) => {
      const m = this.nodes.get(p.id);
      if (!m) return;
      m.attrs = p.attrs || [];
      this.renderLine(m);
      this.flash(m);
      this.stylesChanged();
    });
    DevTools.on('DOM.valueUpdated', (p) => {
      const m = this.nodes.get(p.id);
      if (!m) return;
      m.value = p.value;
      this.renderLine(m);
      if (m.parent) this.renderLine(m.parent);
      this.flash(m);
    });
    DevTools.on('DOM.inspect', (p) => {
      App.show('elements');
      this.selectNode(p.id, true);
    });
    DevTools.on('DOM.inspectPending', () => this.ensureLoaded());
    return this.el;
  },

  // ---------------------------------------------------------------------
  // The document

  reset() {
    this.nodes.clear();
    this.root = null;
    this.selected = null;
    this.loaded = false;
    this.loading = null;
    clear(this.tree);
    clear(this.crumbs);
    this.renderStylesEmpty();
  },

  ensureLoaded() {
    if (this.loaded) return Promise.resolve();
    if (this.loading) return this.loading;
    this.loading = DevTools.call('DOM.getDocument').then((r) => {
      this.nodes.clear();
      clear(this.tree);
      this.root = this.model(r.root, null, 0);
      this.tree.append(this.root.el);
      this.loaded = true;
      this.loading = null;
      this.stale = false;
      // open the document, its root element and its body, as a browser's
      // inspector does, and select the body
      const open = (m) => { if (m && m.children) this.expand(m); };
      open(this.root);
      let body = null;
      for (const k of this.kids(this.root)) {
        if (k.type === 1) {
          open(k);
          for (const kk of this.kids(k)) if (kk.name === 'body') { open(kk); body = kk; }
        }
      }
      if (!this.selected) this.select(body || this.root, false);
    }).catch((e) => {
      this.loading = null;
      clear(this.tree);
      this.tree.append(emptyState(e.message));
    });
    return this.loading;
  },

  onshow() {
    if (!this.loaded || this.stale) {
      this.loaded = false;
      this.ensureLoaded();
    } else if (this.stylesStale) {
      this.loadStyles();
    }
  },

  documentUpdated() {
    const wasShown = App.current === 'elements';
    this.reset();
    if (wasShown) this.ensureLoaded();
    else this.stale = true;
  },

  kids(m) { return (m.children || []).map((id) => this.nodes.get(id)).filter(Boolean); },

  // model makes (or updates) the model of a node the Inspector sent.
  model(p, parent, depth) {
    let m = this.nodes.get(p.id);
    if (!m) {
      m = { id: p.id, expanded: false, children: null };
      this.nodes.set(p.id, m);
      m.el = h('div.tn');
      m.line = h('div.tn-line');
      m.line.model = m;
      m.kidsEl = h('div.tn-kids');
      m.close = h('div.tn-line.tn-close');
      m.close.model = m;
      m.el.append(m.line, m.kidsEl, m.close);
      this.wire(m);
    }
    Object.assign(m, { type: p.type, name: p.name, attrs: p.attrs || [], value: p.value, mode: p.mode, childCount: p.childCount });
    m.parent = parent;
    m.depth = depth;
    if (p.children) this.setChildren(m, p.children);
    this.renderLine(m);
    return m;
  },

  setChildren(m, list) {
    const old = new Set(m.children || []);
    m.children = list.map((p) => this.model(p, m, m.depth + 1).id);
    m.childCount = m.children.length;
    for (const id of m.children) old.delete(id);
    for (const id of old) this.forget(id);
    const kids = this.kids(m);
    // the elements in order, the ones there kept
    kids.forEach((k, i) => {
      if (m.kidsEl.children[i] !== k.el) m.kidsEl.insertBefore(k.el, m.kidsEl.children[i] || null);
    });
    while (m.kidsEl.children.length > kids.length) m.kidsEl.lastChild.remove();
    this.renderLine(m);
  },

  forget(id) {
    const m = this.nodes.get(id);
    if (!m) return;
    if (m.el.parentNode && m.parent && !(m.parent.children || []).includes(id)) m.el.remove();
    for (const k of m.children || []) this.forget(k);
    this.nodes.delete(id);
    if (this.selected === m) this.selected = null;
  },

  childrenUpdated(id, children) {
    const m = this.nodes.get(id);
    if (!m) return;
    this.setChildren(m, children);
    this.stylesChanged();
  },

  // inline reports whether an element shows its only child, a short text,
  // on its own line.
  inline(m) {
    if (m.type !== 1 || !m.children || m.children.length !== 1) return null;
    const k = this.nodes.get(m.children[0]);
    if (!k || k.type !== 3 || (k.value || '').length > 80 || /\n/.test(k.value)) return null;
    return k;
  },

  // ---------------------------------------------------------------------
  // Rendering

  renderLine(m) {
    const line = m.line;
    clear(line);
    const indent = 12 * m.depth + 4;
    line.style.paddingLeft = indent + 'px';
    m.close.style.paddingLeft = indent + 'px';
    const inl = this.inline(m);
    const expandable = !inl && m.childCount > 0;
    line.classList.toggle('expandable', expandable);
    m.el.classList.toggle('expanded', expandable && m.expanded);
    m.el.classList.toggle('no-close', m.type !== 1); // (only elements have closing tags)
    line.append(h('span.disclosure' + (expandable ? '' : '.none')));
    const markup = h('span.tn-markup');
    line.append(markup);
    switch (m.type) {
      case 1: {
        markup.append(this.openTag(m));
        if (inl) {
          markup.append(h('span.tn-text', inl.value), this.closeTag(m));
        } else if (VOID_ELEMENTS.has(m.name)) {
          // no closing tag
        } else if (m.childCount === 0) {
          markup.append(this.closeTag(m));
        } else {
          markup.append(h('span.tn-ellipsis', '…'), this.closeTag(m));
        }
        clear(m.close);
        m.close.append(h('span.disclosure.none'), this.closeTag(m));
        break;
      }
      case 3:
        markup.append(h('span.tn-text', '"' + truncateText(m.value || '', 500) + '"'));
        break;
      case 8:
        markup.append(h('span.tn-comment', '<!--' + truncateText(m.value || '', 500) + '-->'));
        break;
      case 10:
        markup.append(h('span.tn-doctype', '<!DOCTYPE ' + (m.value || 'html') + '>'));
        break;
      case 9:
        markup.append(h('span.tn-meta', '#document'));
        break;
      default:
        markup.append(h('span.tn-meta', m.name === '#shadow-root' ? '#shadow-root (' + m.mode + ')' : m.name));
    }
    if (m === this.selected) line.append(h('span.tn-dollar', ' == $0'));
    line.classList.toggle('selected', m === this.selected);
  },

  openTag(m) {
    const s = h('span.tn-tag');
    s.append('<', h('span.tn-name', m.name));
    for (let i = 0; i < m.attrs.length; i += 2) {
      const name = m.attrs[i], value = m.attrs[i + 1];
      const attr = h('span.tn-attr');
      attr.dataset.name = name;
      attr.append(' ', h('span.tn-attr-name', name));
      if (value !== '' || !/^(hidden|disabled|checked|selected|async|defer|autofocus|required|readonly|multiple|open)$/.test(name)) {
        const shown = value.length > 120 ? value.slice(0, 60) + '…' + value.slice(-40) : value;
        attr.append('="', h('span.tn-attr-value', { title: value.length > 120 ? value : null }, shown), '"');
      }
      s.append(attr);
    }
    s.append('>');
    return s;
  },

  closeTag(m) {
    return h('span.tn-tag', '</', h('span.tn-name', m.name), '>');
  },

  flash(m) {
    m.line.classList.remove('flash');
    void m.line.offsetWidth;
    m.line.classList.add('flash');
  },

  wire(m) {
    const onLine = (e) => e.currentTarget.model;
    for (const line of [m.line, m.close]) {
      line.addEventListener('mousedown', (e) => {
        if (e.button !== 0 || e.target.closest('.editing')) return;
        if (e.target.classList.contains('disclosure')) {
          this.toggle(m);
          e.preventDefault();
          return;
        }
        this.select(onLine(e), true);
      });
      line.addEventListener('mousemove', () => this.hover(m));
      line.addEventListener('dblclick', (e) => this.dblclick(m, e));
      line.addEventListener('contextmenu', (e) => { this.select(m, true); this.menu(m, e); });
    }
  },

  // ---------------------------------------------------------------------
  // Expanding and selecting

  toggle(m) { if (m.expanded) this.collapse(m); else this.expand(m); },

  expand(m) {
    if (this.inline(m) || !m.childCount) return Promise.resolve();
    m.expanded = true;
    this.renderLine(m);
    if (m.children) return Promise.resolve();
    return DevTools.call('DOM.getChildren', { id: m.id }).then((r) => {
      if (r && r.children) this.setChildren(m, r.children);
    }).catch(() => {});
  },

  collapse(m) {
    m.expanded = false;
    this.renderLine(m);
  },

  expandAll(m, depth = 0) {
    if (depth > 12) return Promise.resolve();
    return this.expand(m).then(() => Promise.all(this.kids(m).map((k) => this.expandAll(k, depth + 1))));
  },

  // markSelected shows which line is selected, without building it anew
  // (a double click's target stays).
  markSelected(m, on) {
    m.line.classList.toggle('selected', on);
    const dollar = m.line.querySelector('.tn-dollar');
    if (on && !dollar) m.line.append(h('span.tn-dollar', ' == $0'));
    if (!on && dollar) dollar.remove();
  },

  select(m, user) {
    const old = this.selected;
    this.selected = m;
    if (old && old !== m) this.markSelected(old, false);
    if (!m) return;
    this.markSelected(m, true);
    // the ancestors open
    for (let p = m.parent; p; p = p.parent) {
      if (!p.expanded) { p.expanded = true; this.renderLine(p); }
    }
    if (user !== false) this.tree.focus({ preventScroll: true });
    m.line.scrollIntoView({ block: 'nearest' });
    this.renderCrumbs();
    DevTools.call('DOM.setSelected', { id: m.id }).catch(() => {});
    this.loadStyles();
  },

  selectNode(id, focus) {
    return this.ensureLoaded().then(() => {
      const m = this.nodes.get(id);
      if (!m) return;
      this.select(m, focus);
      m.line.scrollIntoView({ block: 'center' });
    });
  },

  hover(m) {
    if (m === this.hovered) return;
    this.hovered = m;
    for (const x of this.tree.querySelectorAll('.tn-line.hovered')) x.classList.remove('hovered');
    if (m) {
      m.line.classList.add('hovered');
      if (m.expanded) m.close.classList.add('hovered');
      DevTools.call('DOM.highlight', { id: m.id }).catch(() => {});
    } else {
      DevTools.call('DOM.hideHighlight').catch(() => {});
    }
  },

  visibleLines() {
    return [...this.tree.querySelectorAll('.tn-line')].filter((l) => l.offsetParent !== null);
  },

  key(e) {
    const m = this.selected;
    if ((e.metaKey || e.ctrlKey) && e.key === 'f') {
      e.preventDefault();
      this.openSearch();
      return;
    }
    if (!m || e.target !== this.tree) return;
    const lines = this.visibleLines();
    const i = lines.indexOf(m.line);
    switch (e.key) {
      case 'ArrowDown': case 'ArrowUp': {
        e.preventDefault();
        const next = lines[i + (e.key === 'ArrowDown' ? 1 : -1)];
        if (next) this.select(next.model);
        break;
      }
      case 'ArrowRight':
        e.preventDefault();
        if (!m.expanded && m.childCount && !this.inline(m)) this.expand(m);
        else if (m.expanded && m.children && m.children.length) this.select(this.nodes.get(m.children[0]));
        break;
      case 'ArrowLeft':
        e.preventDefault();
        if (m.expanded) this.collapse(m);
        else if (m.parent) this.select(m.parent);
        break;
      case 'Delete': case 'Backspace':
        e.preventDefault();
        this.remove(m);
        break;
      case 'Enter':
        e.preventDefault();
        if (m.type === 1) this.editAttribute(m, null);
        break;
      case 'F2':
        e.preventDefault();
        this.editHTML(m);
        break;
    }
  },

  // ---------------------------------------------------------------------
  // Editing

  dblclick(m, e) {
    const attr = e.target.closest('.tn-attr');
    if (attr && m.type === 1) {
      this.editAttribute(m, attr.dataset.name, attr);
      return;
    }
    if (m.type === 3 || m.type === 8) {
      const span = m.line.querySelector('.tn-text, .tn-comment');
      editInline(span, { text: m.value, multiline: true, commitOnBlur: true, onCommit: (t) => this.call('DOM.setValue', { id: m.id, value: t }) });
      return;
    }
    const text = this.inline(m);
    if (text && e.target.classList.contains('tn-text')) {
      editInline(e.target, { text: text.value, commitOnBlur: true, onCommit: (t) => this.call('DOM.setValue', { id: text.id, value: t }) });
      return;
    }
    if (m.type === 1 && e.target.closest('.tn-tag')) this.editAttribute(m, null);
  },

  // editAttribute edits attribute name (null: adds one) as text, such as
  // class="a b" hidden.
  editAttribute(m, name, el) {
    let target = el;
    let text = '';
    if (!target) {
      // a new attribute: an empty one before the tag's end
      const tag = m.line.querySelector('.tn-tag');
      target = h('span.tn-attr', ' ');
      tag.insertBefore(target, tag.lastChild);
    } else {
      const i = m.attrs.indexOf(name);
      text = name + '="' + (m.attrs[i + 1] || '').replace(/"/g, '&quot;') + '"';
    }
    editInline(target, {
      text,
      commitOnBlur: true,
      onCommit: (t) => this.call('DOM.setAttributesText', { id: m.id, text: t.trim(), name: name || '' }),
      onCancel: () => this.renderLine(m),
    });
  },

  editHTML(m) {
    if (m.type !== 1) return;
    DevTools.call('DOM.getOuterHTML', { id: m.id }).then((r) => {
      const ta = h('textarea.html-editor', { spellcheck: false });
      ta.value = r.html;
      ta.rows = Math.min(30, r.html.split('\n').length + 1);
      ta.style.marginLeft = (12 * m.depth + 18) + 'px';
      const wrap = h('div.html-edit', ta, h('div.html-edit-hint', '⌘↩ to apply, Esc to cancel'));
      m.el.insertBefore(wrap, m.kidsEl);
      m.line.style.display = 'none';
      m.kidsEl.style.display = 'none';
      m.close.style.display = 'none';
      ta.focus();
      let done = false;
      const finish = (commit) => {
        if (done) return;
        done = true;
        wrap.remove();
        m.line.style.display = '';
        m.kidsEl.style.display = '';
        m.close.style.display = '';
        if (commit && ta.value !== r.html) this.call('DOM.setOuterHTML', { id: m.id, html: ta.value });
      };
      ta.addEventListener('keydown', (e) => {
        e.stopPropagation();
        if (e.key === 'Escape') finish(false);
        if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); finish(true); }
      });
      ta.addEventListener('blur', () => finish(true));
    }).catch((e) => App.toast(e.message));
  },

  remove(m) {
    if (!m.parent || m.type === 9 || m.type === 10) return;
    const lines = this.visibleLines();
    const i = lines.indexOf(m.line);
    const next = lines[i + 1 + (m.expanded ? 0 : 0)];
    this.call('DOM.remove', { id: m.id }).then(() => {
      const after = next && next.model && next.model !== m && this.nodes.has(next.model.id) ? next.model : m.parent;
      this.select(after);
    });
  },

  call(method, params) {
    return DevTools.call(method, params).catch((e) => { App.toast(e.message); throw e; });
  },

  menu(m, e) {
    const el = m.type === 1;
    ContextMenu.show(e, [
      el && { label: 'Add attribute', action: () => this.editAttribute(m, null) },
      el && { label: 'Edit as HTML', action: () => this.editHTML(m) },
      el && m.parent && { label: 'Delete element', action: () => this.remove(m) },
      '-',
      el && { label: 'Copy element', action: () => DevTools.call('DOM.getOuterHTML', { id: m.id }).then((r) => copyText(r.html)) },
      el && { label: 'Copy selector', action: () => copyText(this.selector(m)) },
      el && { label: 'Copy JS path', action: () => copyText('document.querySelector(' + JSON.stringify(this.selector(m)) + ')') },
      '-',
      { label: 'Log in console', action: () => DevTools.call('DOM.resolveNode', { id: m.id }).then((r) => { Console.appendResult(r.object); App.show('console'); }) },
      m.childCount ? { label: 'Expand recursively', action: () => this.expandAll(m) } : null,
      m.expanded ? { label: 'Collapse children', action: () => { for (const k of this.kids(m)) this.collapseAll(k); } } : null,
    ].filter((x) => x !== false && x !== null && x !== undefined && x !== '' && x !== 0));
  },

  collapseAll(m) {
    for (const k of this.kids(m)) this.collapseAll(k);
    if (m.expanded) this.collapse(m);
  },

  // selector is a CSS selector for an element: its id, or its path of
  // tag names with positions among its siblings.
  selector(m) {
    const parts = [];
    for (let n = m; n && n.type === 1; n = n.parent) {
      const i = n.attrs.indexOf('id');
      if (i >= 0 && i % 2 === 0 && /^[A-Za-z][\w-]*$/.test(n.attrs[i + 1])) {
        parts.unshift('#' + n.attrs[i + 1]);
        break;
      }
      let part = n.name;
      const siblings = n.parent ? this.kids(n.parent).filter((k) => k.type === 1) : [];
      if (siblings.filter((k) => k.name === n.name).length > 1) part += ':nth-child(' + (siblings.indexOf(n) + 1) + ')';
      parts.unshift(part);
      if (n.name === 'html') break;
    }
    return parts.join(' > ');
  },

  // ---------------------------------------------------------------------
  // Breadcrumbs and search

  renderCrumbs() {
    clear(this.crumbs);
    const chain = [];
    for (let n = this.selected; n; n = n.parent) if (n.type === 1) chain.unshift(n);
    for (const n of chain) {
      const label = nodeCrumb(n);
      const c = h('span.crumb' + (n === this.selected ? '.selected' : ''), { onclick: () => this.select(n), onmouseenter: () => this.hover(n), onmouseleave: () => this.hover(null) }, label);
      this.crumbs.append(c);
    }
    const last = this.crumbs.lastChild;
    if (last) last.scrollIntoView({ inline: 'end', block: 'nearest' });
  },

  makeSearch() {
    this.searchInput = h('input.search-input', { type: 'search', placeholder: 'Find by string or selector', spellcheck: false });
    this.searchCount = h('span.search-count');
    const bar = h('div.search-bar', this.searchInput, this.searchCount,
      h('button.toolbar-button', { title: 'Previous', onclick: () => this.searchStep(-1) }, icon('up')),
      h('button.toolbar-button', { title: 'Next', onclick: () => this.searchStep(1) }, icon('down')),
      h('button.toolbar-button', { title: 'Close', onclick: () => this.closeSearch() }, icon('close')));
    bar.style.display = 'none';
    const run = debounce(() => this.search(), 250);
    this.searchInput.addEventListener('input', run);
    this.searchInput.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); this.searchStep(e.shiftKey ? -1 : 1); }
      if (e.key === 'Escape') this.closeSearch();
    });
    return bar;
  },

  openSearch() {
    this.searchBar.style.display = '';
    this.searchInput.focus();
    this.searchInput.select();
  },

  closeSearch() {
    this.searchBar.style.display = 'none';
    this.results = null;
    this.tree.focus();
  },

  search() {
    const q = this.searchInput.value;
    this.results = null;
    this.searchCount.textContent = '';
    if (!q.trim()) return;
    DevTools.call('DOM.search', { query: q }).then((r) => {
      this.results = r.ids;
      this.resultIndex = -1;
      this.searchStep(1);
    }).catch(() => {});
  },

  searchStep(d) {
    if (!this.results) { this.search(); return; }
    const n = this.results.length;
    if (!n) { this.searchCount.textContent = '0 results'; return; }
    this.resultIndex = (this.resultIndex + d + n) % n;
    this.searchCount.textContent = (this.resultIndex + 1) + ' of ' + n;
    const id = this.results[this.resultIndex];
    DevTools.call('DOM.reveal', { id }).then(() => this.selectNode(id, false)).catch(() => {});
  },

  // ---------------------------------------------------------------------
  // Styles

  stylesChanged: debounce(function () {
    if (App.current === 'elements') Elements.loadStyles();
    else Elements.stylesStale = true;
  }, 150),

  loadStyles() {
    const m = this.selected;
    this.stylesStale = false;
    if (!m || m.type !== 1) {
      this.styleData = null;
      this.renderStylesEmpty();
      return;
    }
    const id = m.id;
    DevTools.call('CSS.getStyles', { id }).then((r) => {
      if (!this.selected || this.selected.id !== id) return;
      this.styleData = r;
      this.renderStyles();
      this.renderComputed();
    }).catch(() => {});
  },

  renderStylesEmpty() {
    clear(this.styles);
    clear(this.computed);
    this.styles.append(emptyState('Select an element to see its styles'));
  },

  renderStyles() {
    clear(this.styles);
    const d = this.styleData;
    if (!d) return;
    const f = this.styleFilter;
    const show = (dl) => !f || dl.name.includes(f) || dl.value.toLowerCase().includes(f);
    const rule = (r, inherited) => {
      const decls = r.decls.filter(show);
      if (f && !decls.length && !r.editable) return null;
      const block = h('div.rule' + (r.origin === 'user-agent' ? '.rule-ua' : ''));
      for (const c of r.conditions || []) block.append(h('div.rule-condition', c));
      const head = h('div.rule-head');
      if (r.source) {
        const src = h('span.rule-source', { title: r.sourceURL || r.source }, r.source);
        if (r.owner) src.addEventListener('click', () => this.selectNode(r.owner, true));
        head.append(src);
      }
      head.append(h('span.rule-selector', r.selector), ' {');
      block.append(head);
      const body = h('div.rule-body');
      for (const dl of decls) {
        const line = h('div.decl' + (dl.overridden ? '.overridden' : ''));
        line.append(h('span.decl-name', dl.name), ': ', valueWithSwatches(dl.value));
        if (dl.important) line.append(h('span.decl-important', ' !important'));
        line.append(';');
        body.append(line);
      }
      if (r.editable && !inherited) {
        body.classList.add('editable');
        if (!decls.length) body.append(h('div.decl.placeholder', ' '));
        body.title = 'Click to edit';
        body.addEventListener('click', () => this.editInlineStyle(body, r));
      }
      block.append(body, h('div.rule-end', '}'));
      return block;
    };
    for (const r of d.rules || []) {
      const b = rule(r, false);
      if (b) this.styles.append(b);
    }
    for (const inh of d.inherited || []) {
      const blocks = inh.rules.map((r) => rule(r, true)).filter(Boolean);
      if (!blocks.length) continue;
      const from = h('span.inherited-from', inh.from);
      from.addEventListener('click', () => this.selectNode(inh.id, true));
      this.styles.append(h('div.inherited', 'Inherited from ', from), ...blocks);
    }
  },

  editInlineStyle(body, r) {
    if (body.classList.contains('editing')) return;
    const text = r.decls.map((d) => d.name + ': ' + d.value + (d.important ? ' !important' : '') + ';').join('\n');
    const m = this.selected;
    editInline(body, {
      text,
      multiline: true,
      commitOnBlur: true,
      always: true,
      onCommit: (t) => {
        const v = t.split('\n').map((s) => s.trim()).filter(Boolean).map((s) => (s.endsWith(';') ? s : s + ';')).join(' ');
        if (v) this.call('DOM.setAttribute', { id: m.id, name: 'style', value: v });
        else this.call('DOM.removeAttribute', { id: m.id, name: 'style' });
      },
      onCancel: () => this.renderStyles(),
    });
  },

  renderComputed() {
    clear(this.computed);
    const d = this.styleData;
    if (!d) return;
    if (d.box) this.computed.append(boxDiagram(d.box));
    const set = new Set();
    for (const r of (d.rules || [])) {
      if (r.origin === 'user-agent') continue;
      for (const dl of r.decls) set.add(dl.name);
    }
    for (const inh of d.inherited || []) for (const r of inh.rules) if (r.origin !== 'user-agent') for (const dl of r.decls) set.add(dl.name);
    const relevant = (name) => set.has(name) || [...set].some((s) => name.startsWith(s + '-') || s.startsWith(name + '-'));
    const list = h('div.computed-list');
    const f = this.computedFilter;
    for (const [name, value] of d.computed || []) {
      if (!this.showAll && !relevant(name)) continue;
      if (f && !name.includes(f) && !value.toLowerCase().includes(f)) continue;
      list.append(h('div.computed-row', h('span.decl-name', name), ': ', valueWithSwatches(value), ';'));
    }
    if (!list.firstChild) list.append(emptyState(this.showAll ? 'No properties' : 'No properties set: check “Show all”'));
    this.computed.append(list);
  },
};

function truncateText(s, n) {
  s = s.replace(/\s+/g, ' ');
  return s.length > n ? s.slice(0, n) + '…' : s;
}

function nodeCrumb(n) {
  let s = n.name;
  const i = n.attrs.indexOf('id');
  if (i >= 0 && i % 2 === 0 && n.attrs[i + 1]) s += '#' + n.attrs[i + 1];
  const c = n.attrs.indexOf('class');
  if (c >= 0 && c % 2 === 0) for (const x of n.attrs[c + 1].split(/\s+/).filter(Boolean)) s += '.' + x;
  return s;
}

const COLOR = /(#[0-9a-fA-F]{3,8}\b|rgba?\([^)]*\)|hsla?\([^)]*\)|\b(?:transparent|currentcolor|black|white|red|green|blue|yellow|orange|purple|gray|grey|silver|maroon|navy|teal|olive|lime|aqua|fuchsia|pink)\b)/g;

// valueWithSwatches shows a CSS value with a swatch before each color.
function valueWithSwatches(v) {
  const span = h('span.decl-value');
  let last = 0;
  v.replace(COLOR, (m, _c, off) => {
    span.append(v.slice(last, off));
    const sw = h('span.swatch');
    sw.style.background = m;
    span.append(sw, m);
    last = off + m.length;
    return m;
  });
  span.append(v.slice(last));
  return span;
}

// boxDiagram draws the box model: margin, border, padding, content.
function boxDiagram(b) {
  const n = (x) => (x ? String(+x.toFixed(2)) : '-');
  const layer = (cls, label, edges, inner) => h('div.box.' + cls,
    h('span.box-label', label),
    h('div.box-top', n(edges[0])),
    h('div.box-mid', h('span.box-left', n(edges[3])), inner, h('span.box-right', n(edges[1]))),
    h('div.box-bottom', n(edges[2])));
  const content = h('div.box.box-content', (+b.width.toFixed(2)) + ' × ' + (+b.height.toFixed(2)));
  return h('div.box-model', layer('box-margin', 'margin', b.margin, layer('box-border', 'border', b.border, layer('box-padding', 'padding', b.padding, content))));
}
