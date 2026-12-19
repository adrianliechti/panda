'use strict';

// Script values (the Inspector's remote objects): inline, as a console
// shows them, and as trees of their properties.

// functionSignature shortens a function's source to ƒ name(params).
function functionSignature(desc) {
  const s = desc || '';
  let m = /^(async\s+)?function\s*(\*?)\s*([\w$]*)\s*\(([^)]*)\)/.exec(s);
  if (m) return (m[1] ? 'async ' : '') + 'ƒ' + m[2] + ' ' + m[3] + '(' + m[4].replace(/\s+/g, ' ').trim() + ')';
  m = /^class\s*([\w$]*)/.exec(s);
  if (m) return 'class ' + m[1];
  m = /^(async\s+)?(\([^)]*\)|[\w$]+)\s*=>/.exec(s);
  if (m) return (m[1] || '') + m[2].replace(/\s+/g, ' ') + ' => {…}';
  m = /^ƒ .*/.exec(s);
  if (m) return s;
  m = /^(async\s+)?(get\s+|set\s+)?([\w$]+)\s*\(([^)]*)\)/.exec(s);
  if (m) return 'ƒ ' + m[3] + '(' + m[4].trim() + ')';
  return 'ƒ ' + (s.split('\n')[0].slice(0, 60));
}

// valueSpan renders a value of a preview (type, subtype, value text).
function previewSpan(p) {
  switch (p.type) {
    case 'string': return h('span.v-string', JSON.stringify(p.value));
    case 'number': case 'bigint': return h('span.v-number', p.value);
    case 'boolean': return h('span.v-boolean', p.value);
    case 'null': case 'undefined': return h('span.v-null', p.value);
    case 'symbol': return h('span.v-symbol', p.value);
    case 'function': return h('span.v-function', 'ƒ');
    case 'accessor': return h('span.v-getter', '(...)');
  }
  if (p.subtype === 'node') return h('span.v-node', p.value);
  if (p.subtype === 'regexp') return h('span.v-regexp', p.value);
  if (p.subtype === 'date') return h('span.v-date', p.value);
  if (p.subtype === 'error') return h('span.v-error', p.value);
  return h('span.v-object', p.value);
}

function propertyName(name) {
  return /^[A-Za-z_$][\w$]*$/.test(name) || /^\d+$/.test(name) ? name : JSON.stringify(name);
}

// inlineValue renders a remote object on one line: primitives as they are
// (strings quoted unless bare), objects with their preview.
function inlineValue(ro, opts = {}) {
  switch (ro.type) {
    case 'string':
      if (opts.bare) return h('span.v-text', ro.description);
      return h('span.v-string', JSON.stringify(ro.description));
    case 'number': case 'bigint': return h('span.v-number', ro.description);
    case 'boolean': return h('span.v-boolean', ro.description);
    case 'undefined': case 'null': return h('span.v-null', ro.description);
    case 'symbol': return h('span.v-symbol', ro.description);
    case 'function': return h('span.v-function', functionSignature(ro.description));
  }
  if (ro.subtype === 'node') return nodeLink(ro);
  if (ro.subtype === 'error') {
    const first = (ro.description || '').split('\n')[0];
    return h('span.v-error', first);
  }
  if (ro.subtype === 'regexp') return h('span.v-regexp', ro.description);
  if (ro.subtype === 'date') return h('span.v-date', ro.description);
  const p = ro.preview;
  if (!p) {
    if (ro.subtype || ro.className !== 'Object') return h('span.v-object', ro.description);
    return h('span.v-object', '{…}');
  }
  const span = h('span.v-preview');
  if (ro.subtype === 'array' || ro.subtype === 'typedarray') {
    const m = /\((\d+)\)$/.exec(ro.description);
    if (ro.className !== 'Array') span.append(ro.className + ' ');
    if (m) span.append(h('span.v-dim', '(' + m[1] + ') '));
    span.append('[');
    (p.properties || []).forEach((q, i) => {
      if (i) span.append(', ');
      if (!/^\d+$/.test(q.name)) span.append(h('span.v-name', q.name), ': ');
      span.append(previewSpan(q));
    });
    if (p.overflow) span.append(', …');
    span.append(']');
    return span;
  }
  if (p.entries) {
    span.append(ro.description + ' {');
    p.entries.forEach((e, i) => {
      if (i) span.append(', ');
      if (e.key) span.append(previewSpan(e.key), ' => ');
      span.append(previewSpan(e.value));
    });
    if (p.overflow) span.append(', …');
    span.append('}');
    return span;
  }
  if (ro.className && ro.className !== 'Object') span.append(h('span.v-class', ro.className), ' ');
  span.append('{');
  (p.properties || []).forEach((q, i) => {
    if (i) span.append(', ');
    span.append(h('span.v-name', propertyName(q.name)), ': ', previewSpan(q));
  });
  if (p.overflow) span.append(', …');
  span.append('}');
  return span;
}

// nodeLink shows a node of a page: hovering highlights it, clicking shows
// it in the elements panel.
function nodeLink(ro) {
  const a = h('span.v-node', { title: 'Show in the Elements panel' }, ro.description);
  let id = 0;
  const resolve = () => (id ? Promise.resolve(id)
    : DevTools.call('DOM.requestNode', { objectId: ro.objectId }).then((r) => (id = r.id)));
  a.addEventListener('mouseenter', () => {
    if (!Elements.loaded) return;
    resolve().then((i) => DevTools.call('DOM.highlight', { id: i })).catch(() => {});
  });
  a.addEventListener('mouseleave', () => DevTools.call('DOM.hideHighlight').catch(() => {}));
  a.addEventListener('click', (e) => {
    e.stopPropagation();
    Elements.ensureLoaded().then(resolve).then((i) => { App.show('elements'); Elements.selectNode(i, true); }).catch(() => {});
  });
  return a;
}

function isExpandable(ro) {
  return !!ro.objectId && (ro.type === 'object' || ro.type === 'function');
}

// objectTree renders a value that its properties can be listed of: a line
// with a disclosure triangle, and the properties under it once opened.
// receiver is the object a getter of it is called on (its own, or that of
// the object whose prototype it is).
function objectTree(ro, opts = {}) {
  const el = h('div.otree');
  if (!isExpandable(ro)) {
    if (opts.label) el.append(opts.label);
    el.append(inlineValue(ro, opts));
    return el;
  }
  const line = h('div.otree-line', h('span.disclosure'), opts.label || null, inlineValue(ro, opts));
  const kids = h('div.otree-children');
  el.append(line, kids);
  let loaded = false;
  const toggle = () => {
    const open = !el.classList.contains('open');
    el.classList.toggle('open', open);
    if (open && !loaded) {
      loaded = true;
      loadProperties(kids, ro, opts.receiver || ro.objectId);
    }
  };
  line.addEventListener('click', (e) => {
    if (e.target.closest('.v-node')) return;
    if (getSelection().toString()) return;
    toggle();
  });
  el.toggle = toggle;
  if (opts.open) toggle();
  return el;
}

function loadProperties(kids, ro, receiver) {
  kids.append(h('div.otree-loading', 'Loading…'));
  DevTools.call('Runtime.getProperties', { objectId: ro.objectId }).then((r) => {
    clear(kids);
    const props = r.properties || [];
    const internal = props.filter((p) => p.internal);
    const own = props.filter((p) => !p.internal);
    own.sort((a, b) => {
      const ai = /^\d+$/.test(a.name), bi = /^\d+$/.test(b.name);
      if (ai && bi) return Number(a.name) - Number(b.name);
      if (ai !== bi) return ai ? -1 : 1;
      if (a.symbol !== b.symbol) return a.symbol ? 1 : -1;
      if (ro.subtype === 'array' || ro.subtype === 'typedarray') return 0;
      return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
    });
    for (const p of own) kids.append(propertyRow(p, ro, receiver));
    if (r.more) kids.append(h('div.otree-more', '… ' + r.more + ' more'));
    if (r.entries) {
      const entries = { objectId: null };
      const node = h('div.otree.internal');
      const line = h('div.otree-line', h('span.disclosure'), h('span.v-internal', '[[Entries]]'));
      const list = h('div.otree-children');
      r.entries.forEach((e, i) => {
        const label = h('span', h('span.v-name', String(i)), ': ');
        if (e.key) {
          const row = h('div.otree-row', label, '{', inlineValue(e.key), ' => ', inlineValue(e.value), '}');
          list.append(row);
        } else {
          list.append(objectTree(e.value, { label }));
        }
      });
      if (!r.entries.length) list.append(h('div.otree-row.v-dim', 'No properties'));
      line.addEventListener('click', () => node.classList.toggle('open'));
      node.append(line, list);
      kids.append(node);
      void entries;
    }
    for (const p of internal) {
      const label = h('span', h('span.v-internal', p.name), ': ');
      // a prototype's getters are called on the object listed
      const sub = p.name === '[[Prototype]]' ? receiver : p.value.objectId;
      kids.append(objectTree(p.value, { label, receiver: sub }));
    }
    if (!kids.firstChild) kids.append(h('div.otree-row.v-dim', 'No properties'));
  }).catch((e) => {
    clear(kids);
    kids.append(h('div.otree-row.v-error', e.message));
  });
}

function propertyRow(p, holder, receiver) {
  const name = h('span.v-name' + (p.enumerable ? '' : '.v-dim'), propertyName(p.name));
  const label = h('span', name, ': ');
  if (p.getter) {
    const row = h('div.otree-row', label);
    const g = h('span.v-getter', { title: 'Invoke property getter' }, '(...)');
    g.addEventListener('click', (e) => {
      e.stopPropagation();
      DevTools.call('Runtime.invokeGetter', { objectId: holder.objectId, receiverId: receiver, name: p.name }).then((r) => {
        const v = r.result || r.exception;
        row.replaceWith(objectTree(v, { label: h('span', name.cloneNode(true), ': ') }));
      }).catch((err) => { g.textContent = '(' + err.message + ')'; });
    });
    row.append(g);
    return row;
  }
  return objectTree(p.value, { label });
}
