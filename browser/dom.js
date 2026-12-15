(function (N) {
  'use strict';
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  // ---------------------------------------------------------------- traversal
  const NodeFilter = {
    FILTER_ACCEPT: 1, FILTER_REJECT: 2, FILTER_SKIP: 3,
    SHOW_ALL: 0xFFFFFFFF, SHOW_ELEMENT: 0x1, SHOW_ATTRIBUTE: 0x2, SHOW_TEXT: 0x4, SHOW_CDATA_SECTION: 0x8,
    SHOW_ENTITY_REFERENCE: 0x10, SHOW_ENTITY: 0x20, SHOW_PROCESSING_INSTRUCTION: 0x40, SHOW_COMMENT: 0x80,
    SHOW_DOCUMENT: 0x100, SHOW_DOCUMENT_TYPE: 0x200, SHOW_DOCUMENT_FRAGMENT: 0x400, SHOW_NOTATION: 0x800,
  };
  defineGlobal('NodeFilter', NodeFilter);
  const acceptNode = (w, node) => {
    if (w.__active) throw new DOMException('Recursive filter invocation', 'InvalidStateError');
    const bit = 1 << (node.nodeType - 1);
    if (!(w.whatToShow & bit)) return NodeFilter.FILTER_SKIP;
    const f = w.filter;
    if (!f) return NodeFilter.FILTER_ACCEPT;
    w.__active = true;
    try { return typeof f === 'function' ? f(node) : f.acceptNode(node); } finally { w.__active = false; }
  };
  class TreeWalker {
    constructor(root, whatToShow = 0xFFFFFFFF, filter = null) { this.root = root; this.whatToShow = whatToShow >>> 0; this.filter = filter; this.currentNode = root; define(this, '__active', false); }
    parentNode() { let n = this.currentNode; while (n && n !== this.root) { n = n.parentNode; if (n && acceptNode(this, n) === 1) return (this.currentNode = n); } return null; }
    #child(first) {
      let n = first ? this.currentNode.firstChild : this.currentNode.lastChild;
      while (n) {
        const r = acceptNode(this, n);
        if (r === 1) return (this.currentNode = n);
        if (r === 3) { const c = first ? n.firstChild : n.lastChild; if (c) { n = c; continue; } }
        while (n) {
          const s = first ? n.nextSibling : n.previousSibling;
          if (s) { n = s; break; }
          const p = n.parentNode;
          if (!p || p === this.root || p === this.currentNode) return null;
          n = p;
        }
      }
      return null;
    }
    firstChild() { return this.#child(true); }
    lastChild() { return this.#child(false); }
    #sibling(next) {
      let n = this.currentNode;
      if (n === this.root) return null;
      for (;;) {
        let s = next ? n.nextSibling : n.previousSibling;
        while (s) {
          n = s;
          const r = acceptNode(this, n);
          if (r === 1) return (this.currentNode = n);
          s = next ? n.firstChild : n.lastChild;
          if (r === 2 || !s) s = next ? n.nextSibling : n.previousSibling;
        }
        n = n.parentNode;
        if (!n || n === this.root) return null;
        if (acceptNode(this, n) === 1) return null;
      }
    }
    nextSibling() { return this.#sibling(true); }
    previousSibling() { return this.#sibling(false); }
    previousNode() {
      let n = this.currentNode;
      while (n !== this.root) {
        let s = n.previousSibling;
        while (s) {
          n = s;
          let r = acceptNode(this, n);
          while (r !== 2 && n.lastChild) { n = n.lastChild; r = acceptNode(this, n); }
          if (r === 1) return (this.currentNode = n);
          s = n.previousSibling;
        }
        if (n === this.root || !n.parentNode) return null;
        n = n.parentNode;
        if (acceptNode(this, n) === 1) return (this.currentNode = n);
      }
      return null;
    }
    nextNode() {
      let n = this.currentNode, r = 1;
      for (;;) {
        while (r !== 2 && n.firstChild) { n = n.firstChild; r = acceptNode(this, n); if (r === 1) return (this.currentNode = n); }
        let s = null, t = n;
        while (t) {
          if (t === this.root) return null;
          s = t.nextSibling;
          if (s) break;
          t = t.parentNode;
        }
        if (!s) return null;
        n = s; r = acceptNode(this, n);
        if (r === 1) return (this.currentNode = n);
      }
    }
  }
  defineGlobal('TreeWalker', TreeWalker);
  class NodeIterator {
    constructor(root, whatToShow = 0xFFFFFFFF, filter = null) { this.root = root; this.whatToShow = whatToShow >>> 0; this.filter = filter; this.referenceNode = root; this.pointerBeforeReferenceNode = true; define(this, '__active', false); }
    #following(n) { if (n.firstChild) return n.firstChild; while (n && n !== this.root) { if (n.nextSibling) return n.nextSibling; n = n.parentNode; } return null; }
    #preceding(n) { if (n === this.root) return null; let p = n.previousSibling; if (!p) return n.parentNode; while (p.lastChild) p = p.lastChild; return p; }
    nextNode() {
      let n = this.referenceNode, before = this.pointerBeforeReferenceNode;
      for (;;) {
        if (!before) { n = this.#following(n); if (!n) return null; } else before = false;
        if (acceptNode(this, n) === 1) { this.referenceNode = n; this.pointerBeforeReferenceNode = false; return n; }
      }
    }
    previousNode() {
      let n = this.referenceNode, before = this.pointerBeforeReferenceNode;
      for (;;) {
        if (before) { n = this.#preceding(n); if (!n) return null; } else before = true;
        if (acceptNode(this, n) === 1) { this.referenceNode = n; this.pointerBeforeReferenceNode = true; return n; }
      }
    }
    detach() {}
  }
  defineGlobal('NodeIterator', NodeIterator);
  define(Document.prototype, 'createTreeWalker', function (root, what, filter) { if (!(root instanceof Node)) throw new TypeError("Failed to execute 'createTreeWalker' on 'Document': parameter 1 is not of type 'Node'."); return new TreeWalker(root, what, filter); });
  define(Document.prototype, 'createNodeIterator', function (root, what, filter) { if (!(root instanceof Node)) throw new TypeError("Failed to execute 'createNodeIterator' on 'Document': parameter 1 is not of type 'Node'."); return new NodeIterator(root, what, filter); });

  // ---------------------------------------------------------------- Range & Selection (simplified)
  const indexOf = (n) => { let i = 0; while ((n = n.previousSibling)) i++; return i; };
  const nodeLength = (n) => (n.nodeType === 3 || n.nodeType === 8 || n.nodeType === 4 ? n.data.length : n.childNodes.length);
  class AbstractRange {}
  class Range extends AbstractRange {
    constructor() { super(); this.startContainer = document; this.startOffset = 0; this.endContainer = document; this.endOffset = 0; }
    get collapsed() { return this.startContainer === this.endContainer && this.startOffset === this.endOffset; }
    get commonAncestorContainer() { let a = this.startContainer; while (a && !a.contains(this.endContainer)) a = a.parentNode; return a; }
    setStart(n, o) { if (o > nodeLength(n)) throw new DOMException('The offset is larger than the node length.', 'IndexSizeError'); this.startContainer = n; this.startOffset = o; if (this.#cmp(this.endContainer, this.endOffset) < 0) this.collapse(true); }
    setEnd(n, o) { if (o > nodeLength(n)) throw new DOMException('The offset is larger than the node length.', 'IndexSizeError'); this.endContainer = n; this.endOffset = o; if (this.#cmp(this.startContainer, this.startOffset) > 0) this.collapse(false); }
    #cmp(n, o) {
      if (n === this.startContainer) return o - this.startOffset;
      const pos = this.startContainer.compareDocumentPosition(n);
      return pos & 4 ? 1 : -1;
    }
    setStartBefore(n) { this.setStart(n.parentNode, indexOf(n)); }
    setStartAfter(n) { this.setStart(n.parentNode, indexOf(n) + 1); }
    setEndBefore(n) { this.setEnd(n.parentNode, indexOf(n)); }
    setEndAfter(n) { this.setEnd(n.parentNode, indexOf(n) + 1); }
    collapse(toStart = false) { if (toStart) { this.endContainer = this.startContainer; this.endOffset = this.startOffset; } else { this.startContainer = this.endContainer; this.startOffset = this.endOffset; } }
    selectNode(n) { this.setStart(n.parentNode, indexOf(n)); this.setEnd(n.parentNode, indexOf(n) + 1); }
    selectNodeContents(n) { this.startContainer = n; this.startOffset = 0; this.endContainer = n; this.endOffset = nodeLength(n); }
    cloneRange() { const r = new Range(); r.startContainer = this.startContainer; r.startOffset = this.startOffset; r.endContainer = this.endContainer; r.endOffset = this.endOffset; return r; }
    detach() {}
    #nodes() {
      const out = []; const root = this.commonAncestorContainer;
      const w = document.createTreeWalker(root, NodeFilter.SHOW_ALL);
      let n = w.currentNode;
      while (n) { if (this.intersectsNode(n) && n !== root) out.push(n); n = w.nextNode(); }
      return out;
    }
    intersectsNode(n) {
      if (n === this.startContainer || n === this.endContainer) return true;
      const p = n.parentNode; if (!p) return true;
      const i = indexOf(n);
      const after = (a, ao, b, bo) => { if (a === b) return ao > bo; return (b.compareDocumentPosition(a) & 4) !== 0 && !a.contains(b) || (b.contains(a) && bo <= indexOf(ancestorChild(b, a))); };
      const ancestorChild = (anc, d) => { while (d.parentNode !== anc) d = d.parentNode; return d; };
      return !after(this.startContainer, this.startOffset, p, i + 1) && !after(p, i, this.endContainer, this.endOffset);
    }
    toString() {
      if (this.startContainer === this.endContainer && this.startContainer.nodeType === 3) return this.startContainer.data.slice(this.startOffset, this.endOffset);
      let s = '';
      for (const n of this.#nodes()) {
        if (n.nodeType !== 3) continue;
        let d = n.data;
        if (n === this.endContainer) d = d.slice(0, this.endOffset);
        if (n === this.startContainer) d = d.slice(this.startOffset);
        s += d;
      }
      return s;
    }
    deleteContents() {
      if (this.startContainer === this.endContainer) {
        const c = this.startContainer;
        if (c.nodeType === 3 || c.nodeType === 8) { c.deleteData(this.startOffset, this.endOffset - this.startOffset); }
        else { const kids = Array.from(c.childNodes).slice(this.startOffset, this.endOffset); kids.forEach((k) => k.remove()); }
        this.collapse(true); return;
      }
      for (const n of this.#nodes()) if (!n.contains(this.startContainer) && !n.contains(this.endContainer)) n.remove();
      this.collapse(true);
    }
    extractContents() { const f = this.cloneContents(); this.deleteContents(); return f; }
    cloneContents() {
      const f = document.createDocumentFragment();
      if (this.startContainer === this.endContainer && this.startContainer.nodeType === 3) { f.append(this.toString()); return f; }
      const c = this.startContainer === this.endContainer ? this.startContainer : this.commonAncestorContainer;
      if (this.startContainer === this.endContainer) { Array.from(c.childNodes).slice(this.startOffset, this.endOffset).forEach((k) => f.append(k.cloneNode(true))); return f; }
      f.append(this.toString());
      return f;
    }
    insertNode(n) {
      const c = this.startContainer;
      if (c.nodeType === 3) { const t = c.splitText(this.startOffset); c.parentNode.insertBefore(n, t); }
      else c.insertBefore(n, c.childNodes[this.startOffset] || null);
    }
    surroundContents(n) { const f = this.extractContents(); n.append(f); this.insertNode(n); this.selectNode(n); }
    createContextualFragment(markup) {
      const ctx = this.startContainer.nodeType === 1 ? this.startContainer : this.startContainer.parentNode || document.body;
      const t = document.createElement('template'); t.innerHTML = markup;
      const f = document.createDocumentFragment();
      for (const ch of Array.from(t.content.childNodes)) f.append(ch);
      f.querySelectorAll('script').forEach((s) => { const ns = document.createElement('script'); for (const a of s.attributes) ns.setAttribute(a.name, a.value); ns.text = s.text; s.replaceWith(ns); });
      return f;
    }
    getBoundingClientRect() { return new DOMRect(); }
    getClientRects() { return []; }
    compareBoundaryPoints() { return 0; }
    comparePoint(n, o) { return 0; }
    isPointInRange(n, o) { return this.startContainer.contains(n) || n === this.startContainer; }
  }
  for (const [k, v] of Object.entries({ START_TO_START: 0, START_TO_END: 1, END_TO_END: 2, END_TO_START: 3 })) { Range[k] = v; Range.prototype[k] = v; }
  defineGlobal('AbstractRange', AbstractRange);
  defineGlobal('Range', Range);
  class StaticRange extends AbstractRange { constructor(i) { super(); Object.assign(this, { startContainer: i.startContainer, startOffset: i.startOffset, endContainer: i.endContainer, endOffset: i.endOffset }); } get collapsed() { return this.startContainer === this.endContainer && this.startOffset === this.endOffset; } }
  defineGlobal('StaticRange', StaticRange);
  define(Document.prototype, 'createRange', function () { return new Range(); });
  class Selection {
    #ranges = [];
    get rangeCount() { return this.#ranges.length; }
    get isCollapsed() { return !this.#ranges.length || this.#ranges[0].collapsed; }
    get anchorNode() { return this.#ranges[0] ? this.#ranges[0].startContainer : null; }
    get anchorOffset() { return this.#ranges[0] ? this.#ranges[0].startOffset : 0; }
    get focusNode() { return this.#ranges[0] ? this.#ranges[0].endContainer : null; }
    get focusOffset() { return this.#ranges[0] ? this.#ranges[0].endOffset : 0; }
    get type() { return !this.#ranges.length ? 'None' : this.isCollapsed ? 'Caret' : 'Range'; }
    get direction() { return 'none'; }
    getRangeAt(i) { if (!this.#ranges[i]) throw new DOMException('The index is not in the allowed range.', 'IndexSizeError'); return this.#ranges[i]; }
    addRange(r) { if (!this.#ranges.length) this.#ranges.push(r); }
    removeRange(r) { this.#ranges = this.#ranges.filter((x) => x !== r); }
    removeAllRanges() { this.#ranges = []; }
    empty() { this.#ranges = []; }
    collapse(n, o = 0) { if (!n) { this.#ranges = []; return; } const r = new Range(); r.setStart(n, o); r.collapse(true); this.#ranges = [r]; }
    setPosition(n, o) { this.collapse(n, o); }
    collapseToStart() { if (this.#ranges[0]) this.#ranges[0].collapse(true); }
    collapseToEnd() { if (this.#ranges[0]) this.#ranges[0].collapse(false); }
    extend(n, o = 0) { if (this.#ranges[0]) this.#ranges[0].setEnd(n, o); }
    selectAllChildren(n) { const r = new Range(); r.selectNodeContents(n); this.#ranges = [r]; }
    setBaseAndExtent(a, ao, f, fo) { const r = new Range(); r.setStart(a, ao); r.setEnd(f, fo); this.#ranges = [r]; }
    containsNode(n) { return this.#ranges.some((r) => r.intersectsNode(n)); }
    deleteFromDocument() { if (this.#ranges[0]) this.#ranges[0].deleteContents(); }
    modify() {}
    toString() { return this.#ranges.map((r) => r.toString()).join(''); }
  }
  defineGlobal('Selection', Selection);
  const selection = new Selection();
  defineGlobal('getSelection', function getSelection() { return selection; });
  define(Document.prototype, 'getSelection', function () { return selection; });

  // ---------------------------------------------------------------- DOMParser, XMLSerializer, DOMImplementation
  class DOMParser {
    parseFromString(s, type) {
      s = String(s);
      switch (type) {
        case 'text/html': return N.parseHTMLDocument(s);
        case 'text/xml': case 'application/xml': case 'application/xhtml+xml': case 'image/svg+xml': return N.parseXMLDocument(s, type);
      }
      throw new TypeError(`Failed to execute 'parseFromString' on 'DOMParser': The provided value '${type}' is not a valid enum value of type DOMParserSupportedType.`);
    }
  }
  defineGlobal('DOMParser', DOMParser);
  class XMLSerializer {
    serializeToString(n) {
      if (arguments.length < 1) throw new TypeError("Failed to execute 'serializeToString' on 'XMLSerializer': 1 argument required, but only 0 present.");
      if (n instanceof Attr) return ''; // an Attr serializes to the empty string
      return N.serialize(n);
    }
  }
  defineGlobal('XMLSerializer', XMLSerializer);
  define(DOMImplementation.prototype, 'createHTMLDocument', function (title) {
    const d = N.parseHTMLDocument('<!DOCTYPE html><html><head></head><body></body></html>');
    if (title !== undefined) { const t = d.createElement('title'); t.textContent = String(title); d.head.appendChild(t); }
    return d;
  });
  define(DOMImplementation.prototype, 'createDocument', function (ns, qname, doctype = null) {
    if (arguments.length < 2) throw new TypeError(`Failed to execute 'createDocument' on 'DOMImplementation': 2 arguments required, but only ${arguments.length} present.`);
    ns = ns == null ? null : String(ns);
    qname = qname === null ? '' : String(qname);
    // The content type follows the namespace (DOM "createDocument" step 7).
    const type = ns === 'http://www.w3.org/1999/xhtml' ? 'application/xhtml+xml'
      : ns === 'http://www.w3.org/2000/svg' ? 'image/svg+xml' : 'application/xml';
    const d = N.createDocument(true, type);
    const el = qname !== '' ? d.createElementNS(ns, qname) : null;
    if (doctype) d.appendChild(doctype);
    if (el) d.appendChild(el);
    return d;
  });
  define(DOMImplementation.prototype, 'hasFeature', function () { return true; });

  // ---------------------------------------------------------------- CustomStateSet
  {
    let allow = false;
    class CustomStateSet extends Set {
      constructor() {
        if (!allow) throw new TypeError('Illegal constructor');
        super();
      }
    }
    tag(CustomStateSet, 'CustomStateSet');
    defineGlobal('CustomStateSet', CustomStateSet);
    N.newCustomStateSet = () => {
      allow = true;
      try { return new CustomStateSet(); } finally { allow = false; }
    };
  }
})
