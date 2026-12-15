(function (N) {
  'use strict';
  // Intersection Observer (https://w3c.github.io/IntersectionObserver/).
  // Geometry comes from getBoundingClientRect, so it is as good as layout.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const rAF = G.requestAnimationFrame;
  const setTimeout_ = G.setTimeout;
  const reportError_ = G.reportError;
  const report = (e) => {
    if (typeof reportError_ === 'function') reportError_.call(G, e);
    else setTimeout_(() => { throw e; }, 0);
  };
  const now = () => (G.performance ? G.performance.now() : Date.now());
  const ctorName = "Failed to construct 'IntersectionObserver': ";

  // A margin: one to four <length>s in px or <percentage>s, expanded like
  // the margin shorthand. Returns [[value, unit] x4].
  const numRe = /^([+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:[eE][+-]?\d+)?)(px|%)$/i;
  function parseMargin(value, what) {
    const s = String(value).replace(/\/\*[\s\S]*?(?:\*\/|$)/g, ' ');
    const toks = s.split(/[\t\n\f\r ]+/).filter(Boolean);
    const bad = () => new DOMException(`${ctorName}${what} must be specified in pixels or percent.`, 'SyntaxError');
    if (toks.length > 4) throw bad();
    const vals = toks.map((t) => {
      const m = numRe.exec(t);
      if (!m) throw bad();
      const v = Number(m[1]);
      return [v === 0 ? 0 : v, m[2] === '%' ? '%' : 'px'];
    });
    if (vals.length === 0) return [[0, 'px'], [0, 'px'], [0, 'px'], [0, 'px']];
    if (vals.length === 1) return [vals[0], vals[0], vals[0], vals[0]];
    if (vals.length === 2) return [vals[0], vals[1], vals[0], vals[1]];
    if (vals.length === 3) return [vals[0], vals[1], vals[2], vals[1]];
    return vals;
  }
  const marginString = (m) => m.map(([v, u]) => v + u).join(' ');
  const restrictedDouble = (v) => {
    const n = Number(v);
    if (!Number.isFinite(n)) throw new TypeError(`${ctorName}The provided double value is non-finite.`);
    return n;
  };

  // ---------------------------------------------------------------- entries
  const ES = new WeakMap();
  const entryRec = (o) => ES.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const rectOf = (r) => (r == null ? null : DOMRectReadOnly.fromRect(r));
  class IntersectionObserverEntry {
    constructor(init) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'IntersectionObserverEntry': 1 argument required, but only 0 present.");
      if (!isObject(init)) throw new TypeError("Failed to construct 'IntersectionObserverEntry': The provided value is not of type 'IntersectionObserverEntryInit'.");
      for (const k of ['boundingClientRect', 'intersectionRect', 'rootBounds', 'target', 'time']) {
        if (!(k in init)) throw new TypeError(`Failed to construct 'IntersectionObserverEntry': required member ${k} is undefined.`);
      }
      const ratio = init.intersectionRatio === undefined ? 0 : Number(init.intersectionRatio);
      ES.set(this, {
        time: Number(init.time), rootBounds: rectOf(init.rootBounds), boundingClientRect: rectOf(init.boundingClientRect),
        intersectionRect: rectOf(init.intersectionRect), isIntersecting: !!init.isIntersecting,
        isVisible: !!init.isVisible, intersectionRatio: ratio, target: init.target,
      });
    }
  }
  for (const k of ['time', 'rootBounds', 'boundingClientRect', 'intersectionRect', 'isIntersecting', 'isVisible', 'intersectionRatio', 'target']) {
    Object.defineProperty(IntersectionObserverEntry.prototype, k, { get() { return entryRec(this)[k]; }, enumerable: true, configurable: true });
  }
  tag(IntersectionObserverEntry, 'IntersectionObserverEntry');
  const newEntry = (r) => { const e = Object.create(IntersectionObserverEntry.prototype); ES.set(e, r); return e; };

  // ---------------------------------------------------------------- observers
  const OS = new WeakMap();
  const obs = (o) => OS.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const live = []; // observers with targets, in creation order
  const created = new WeakMap();
  let seq = 0;
  let frameQueued = false, taskQueued = false;

  const zero = () => ({ x: 0, y: 0, width: 0, height: 0 });
  const plain = (r) => ({ x: r.left, y: r.top, width: Math.max(0, r.right - r.left), height: Math.max(0, r.bottom - r.top) });
  const box = (r) => ({ left: r.left, top: r.top, right: r.right, bottom: r.bottom });
  const intersect = (a, b) => ({ left: Math.max(a.left, b.left), top: Math.max(a.top, b.top), right: Math.min(a.right, b.right), bottom: Math.min(a.bottom, b.bottom) });
  const touches = (r) => r.right >= r.left && r.bottom >= r.top;
  const area = (r) => Math.max(0, r.right - r.left) * Math.max(0, r.bottom - r.top);
  const clipping = (el) => {
    try {
      const cs = G.getComputedStyle(el);
      return (cs.overflowX && cs.overflowX !== 'visible') || (cs.overflowY && cs.overflowY !== 'visible') ||
        (cs.overflow && cs.overflow !== 'visible' && cs.overflow !== '');
    } catch (e) { return false; }
  };

  function rootBox(s) {
    let r;
    if (s.root === null || s.root === document) {
      const de = document.documentElement;
      const w = de ? de.clientWidth || G.innerWidth : G.innerWidth;
      const h = de ? de.clientHeight || G.innerHeight : G.innerHeight;
      r = { left: 0, top: 0, right: w, bottom: h };
    } else {
      r = box(s.root.getBoundingClientRect());
    }
    const w = r.right - r.left, h = r.bottom - r.top;
    const px = ([v, u], base) => (u === '%' ? (v * base) / 100 : v);
    const [t, rt, b, l] = s.margin;
    return { left: r.left - px(l, w), top: r.top - px(t, h), right: r.right + px(rt, w), bottom: r.bottom + px(b, h) };
  }

  // Computes the observation of target: { isIntersecting, ratio, rects }.
  function compute(s, target) {
    const explicit = s.root !== null && s.root !== document;
    if (!target.isConnected || (explicit && !s.root.isConnected) || !N.visible(target) ||
        (explicit && !(s.root !== target && s.root.contains(target)))) {
      return { hit: false, ratio: 0, bounding: target.isConnected ? plain(box(target.getBoundingClientRect())) : zero(), inter: zero(), root: target.isConnected ? plain(rootBox(s)) : zero() };
    }
    const t = box(target.getBoundingClientRect());
    let r = t;
    for (let p = target.parentElement; p && p !== s.root; p = p.parentElement) {
      if (p === document.documentElement || p === document.body) continue;
      if (clipping(p)) r = intersect(r, box(p.getBoundingClientRect()));
    }
    const rb = rootBox(s);
    r = intersect(r, rb);
    const hit = touches(r);
    const ta = area(t);
    const ratio = hit ? (ta > 0 ? area(r) / ta : 1) : 0;
    return { hit, ratio, bounding: plain(t), inter: hit ? plain(r) : zero(), root: plain(rb) };
  }

  function update() {
    frameQueued = false;
    let queued = false;
    const time = now();
    for (const o of live.slice()) {
      const s = OS.get(o);
      for (const [target, reg] of s.targets) {
        if (target.ownerDocument !== document) continue; // not rendered here
        const c = compute(s, target);
        let index = 0;
        if (c.hit) for (const th of s.thresholds) if (c.ratio >= th) index++;
        const isIntersecting = c.hit && index > 0;
        if (index !== reg.index || isIntersecting !== reg.intersecting) {
          reg.index = index;
          reg.intersecting = isIntersecting;
          s.queue.push(newEntry({
            time, rootBounds: DOMRectReadOnly.fromRect(c.root), boundingClientRect: DOMRectReadOnly.fromRect(c.bounding),
            intersectionRect: DOMRectReadOnly.fromRect(isIntersecting ? c.inter : zero()), isIntersecting,
            isVisible: false, intersectionRatio: isIntersecting ? Math.min(1, c.ratio) : 0, target,
          }));
          queued = true;
        }
      }
    }
    if (queued) queueTask();
    watchChanges();
  }
  // Observations are recomputed at the next frame after anything that may
  // move a target: new targets, DOM or attribute changes, scrolling, resizing.
  let mo = null, listening = false;
  const dirty = () => { if (live.length) scheduleFrame(); };
  function watchChanges() {
    if (!live.length) {
      if (mo) { mo.disconnect(); mo = null; }
      return;
    }
    if (!mo && typeof G.MutationObserver === 'function' && document.documentElement) {
      mo = new G.MutationObserver(dirty);
      mo.observe(document, { childList: true, subtree: true, attributes: true, characterData: true });
    }
    if (!listening) {
      listening = true;
      G.addEventListener('scroll', dirty, true);
      G.addEventListener('resize', dirty);
      G.addEventListener('load', dirty);
    }
  }
  function scheduleFrame() {
    if (frameQueued) return;
    frameQueued = true;
    rAF.call(G, update);
  }
  function queueTask() {
    if (taskQueued) return;
    taskQueued = true;
    setTimeout_(() => {
      taskQueued = false;
      for (const o of live.slice()) {
        const s = OS.get(o);
        if (!s.queue.length) continue;
        const entries = s.queue;
        s.queue = [];
        try { s.cb.call(o, entries, o); } catch (e) { report(e); }
      }
    }, 0);
  }
  const unregister = (o) => { const i = live.indexOf(o); if (i >= 0) live.splice(i, 1); };

  class IntersectionObserver {
    constructor(callback, options) {
      if (arguments.length < 1) throw new TypeError(ctorName + '1 argument required, but only 0 present.');
      if (typeof callback !== 'function') throw new TypeError(ctorName + "The callback provided as parameter 1 is not a function.");
      if (options !== undefined && options !== null && !isObject(options)) throw new TypeError(ctorName + "The provided value is not of type 'IntersectionObserverInit'.");
      const o = options || {};
      // dictionary members, in order: delay, root, rootMargin, scrollMargin, threshold, trackVisibility
      let delay = o.delay === undefined ? 0 : Math.trunc(Number(o.delay)) || 0;
      let root = o.root === undefined ? null : o.root;
      if (root !== null && !(root instanceof Element) && !(root instanceof Document)) throw new TypeError(ctorName + "The provided value is not of type '(Element or Document)'.");
      const rootMargin = o.rootMargin === undefined ? '0px' : String(o.rootMargin);
      const scrollMargin = o.scrollMargin === undefined ? '0px' : String(o.scrollMargin);
      let thresholds;
      const th = o.threshold;
      if (th === undefined) thresholds = [0];
      else if (isObject(th) && typeof th[Symbol.iterator] === 'function') thresholds = Array.from(th, restrictedDouble);
      else thresholds = [restrictedDouble(th)];
      const trackVisibility = !!o.trackVisibility;
      const margin = parseMargin(rootMargin, 'rootMargin');
      const sMargin = parseMargin(scrollMargin, 'scrollMargin');
      for (const t of thresholds) if (t < 0 || t > 1) throw new RangeError(ctorName + 'Threshold values must be numbers between 0 and 1');
      thresholds.sort((a, b) => a - b);
      if (!thresholds.length) thresholds.push(0);
      if (trackVisibility && delay < 100) delay = 100;
      OS.set(this, {
        cb: callback, root, margin, sMargin, thresholds: Object.freeze(thresholds), delay, trackVisibility,
        targets: new Map(), queue: [],
      });
      created.set(this, seq++);
    }
    get root() { return obs(this).root; }
    get rootMargin() { return marginString(obs(this).margin); }
    get scrollMargin() { return marginString(obs(this).sMargin); }
    get thresholds() { return obs(this).thresholds; }
    get delay() { return obs(this).delay; }
    get trackVisibility() { return obs(this).trackVisibility; }
    observe(target) {
      const s = obs(this);
      if (!(target instanceof Element)) throw new TypeError("Failed to execute 'observe' on 'IntersectionObserver': parameter 1 is not of type 'Element'.");
      if (s.targets.has(target)) return;
      s.targets.set(target, { index: -1, intersecting: false });
      if (!live.includes(this)) {
        // keep creation order
        let i = live.length;
        while (i > 0 && created.get(live[i - 1]) > created.get(this)) i--;
        live.splice(i, 0, this);
      }
      scheduleFrame();
    }
    unobserve(target) {
      const s = obs(this);
      if (!(target instanceof Element)) throw new TypeError("Failed to execute 'unobserve' on 'IntersectionObserver': parameter 1 is not of type 'Element'.");
      s.targets.delete(target);
      if (!s.targets.size) unregister(this);
    }
    disconnect() {
      const s = obs(this);
      s.targets.clear();
      s.queue = [];
      unregister(this);
    }
    takeRecords() {
      const s = obs(this);
      const out = s.queue;
      s.queue = [];
      return out;
    }
  }
  tag(IntersectionObserver, 'IntersectionObserver');
  defineGlobal('IntersectionObserver', IntersectionObserver);
  defineGlobal('IntersectionObserverEntry', IntersectionObserverEntry);
})
