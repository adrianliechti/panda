(function (N) {
  'use strict';
  // The screenshot painter supports drawImage and clearRect on HTML canvases.
  // Paths, text, pixel readback and serialization are still approximations.
  // WebGL is disabled (getContext returns null)
  // while its interfaces stay exposed, as in browsers with WebGL turned off.
  const G = globalThis;
  if (typeof G.EventTarget !== 'function') return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = {};
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const domErr = (msg, name) => new DOMException(msg, name);
  const indexSize = () => domErr('Index or size is negative or greater than the allowed amount', 'IndexSizeError');
  const need = (args, n, method, iface) => {
    if (args.length < n) throw new TypeError(`Failed to execute '${method}' on '${iface}': ${n} argument${n > 1 ? 's' : ''} required, but only ${args.length} present.`);
  };
  const finiteAll = (...xs) => xs.every((x) => Number.isFinite(x));
  const parseColor = (s) => (typeof N.canvasColor === 'function' ? N.canvasColor(String(s)) : null);
  const setTimeoutRef = G.setTimeout;

  // A 1x1 transparent PNG (RGBA, fixed-Huffman deflate).
  const BLANK_PNG_B64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAACklEQVR42mMAAQAABQABoIJXOQAAAABJRU5ErkJggg==';
  const blankPNGBytes = () => Uint8Array.from(G.atob(BLANK_PNG_B64), (ch) => ch.charCodeAt(0));
  const blankPNGBlob = () => new G.Blob([blankPNGBytes()], { type: 'image/png' });

  // [EnforceRange] unsigned long long
  const enforceULL = (v, what) => {
    let n = Number(v);
    if (!Number.isFinite(n) || (n = Math.trunc(n)) < 0 || n > Number.MAX_SAFE_INTEGER) {
      throw new TypeError(`${what}: Value is outside the 'unsigned long long' value range.`);
    }
    return n;
  };

  // ---------------------------------------------------------------- CanvasGradient / CanvasPattern
  const GRADIENTS = new WeakMap();
  class CanvasGradient {
    constructor(k) { if (k !== KEY) illegal(); GRADIENTS.set(this, []); }
    addColorStop(offset, color) {
      const stops = GRADIENTS.get(this);
      if (!stops) throw new TypeError('Illegal invocation');
      need(arguments, 2, 'addColorStop', 'CanvasGradient');
      const o = Number(offset);
      if (!Number.isFinite(o)) throw new TypeError("Failed to execute 'addColorStop' on 'CanvasGradient': The provided double value is non-finite.");
      if (o < 0 || o > 1) throw domErr(`Failed to execute 'addColorStop' on 'CanvasGradient': The provided value (${o}) is outside the range (0.0, 1.0).`, 'IndexSizeError');
      const c = parseColor(color);
      if (c === null) throw domErr(`Failed to execute 'addColorStop' on 'CanvasGradient': The value provided ('${String(color)}') could not be parsed as a color.`, 'SyntaxError');
      stops.push([o, c]);
    }
  }
  tag(CanvasGradient, 'CanvasGradient');

  const PATTERNS = new WeakSet();
  class CanvasPattern {
    constructor(k) { if (k !== KEY) illegal(); PATTERNS.add(this); }
    setTransform(transform = undefined) {
      if (!PATTERNS.has(this)) throw new TypeError('Illegal invocation');
      if (transform !== undefined && transform !== null && G.DOMMatrix && typeof G.DOMMatrix.fromMatrix === 'function') G.DOMMatrix.fromMatrix(transform);
    }
  }
  tag(CanvasPattern, 'CanvasPattern');

  // ---------------------------------------------------------------- TextMetrics
  const METRICS = new WeakMap();
  class TextMetrics {
    constructor(k) { if (k !== KEY) illegal(); }
  }
  for (const k of ['width', 'actualBoundingBoxLeft', 'actualBoundingBoxRight', 'fontBoundingBoxAscent', 'fontBoundingBoxDescent',
    'actualBoundingBoxAscent', 'actualBoundingBoxDescent', 'emHeightAscent', 'emHeightDescent', 'hangingBaseline',
    'alphabeticBaseline', 'ideographicBaseline']) {
    Object.defineProperty(TextMetrics.prototype, k, {
      get: Object.getOwnPropertyDescriptor({ get [k]() { const m = METRICS.get(this); if (!m) throw new TypeError('Illegal invocation'); return m[k]; } }, k).get,
      enumerable: true, configurable: true,
    });
  }
  tag(TextMetrics, 'TextMetrics');

  // ---------------------------------------------------------------- fonts
  // The CSS font shorthand, enough to validate it and find the size in px.
  const FONT_KEYWORD_SIZES = { 'xx-small': 9, 'x-small': 10, small: 13, medium: 16, large: 18, 'x-large': 24, 'xx-large': 32, 'xxx-large': 48 };
  const FONT_PREFIX = /^(?:normal|italic|oblique|small-caps|bold|bolder|lighter|[1-9]00|ultra-condensed|extra-condensed|condensed|semi-condensed|semi-expanded|expanded|extra-expanded|ultra-expanded)$/i;
  const UNITS_PX = { px: 1, pt: 4 / 3, pc: 16, in: 96, cm: 96 / 2.54, mm: 96 / 25.4, q: 96 / 101.6 };
  function parseFont(value, currentPx) {
    const s = String(value).trim();
    const m = /^((?:[^\s/]+\s+)*?)((?:[+]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?)(?:[a-z]+|%)|xx-small|x-small|small|medium|large|x-large|xx-large|xxx-large|larger|smaller)(?:\s*\/\s*[^\s]+)?\s+(\S.*)$/i.exec(s);
    if (!m) return null;
    const prefix = m[1].trim();
    if (prefix && !prefix.split(/\s+/).every((t) => FONT_PREFIX.test(t))) return null;
    const family = m[3].trim();
    if (!family || /^[,]|,\s*$|,\s*,/.test(family)) return null;
    for (const part of family.split(',')) {
      const f = part.trim();
      if (!f) return null;
      if (/^["']/.test(f)) { if (!/^(["']).*\1$/.test(f)) return null; } else if (!/^-?[A-Za-z_\u0080-￿][\w\u0080-￿-]*(?:\s+-?[A-Za-z_\u0080-￿][\w\u0080-￿-]*)*$/.test(f)) return null;
    }
    const size = m[2].toLowerCase();
    let px;
    if (size in FONT_KEYWORD_SIZES) px = FONT_KEYWORD_SIZES[size];
    else if (size === 'larger') px = currentPx * 1.2;
    else if (size === 'smaller') px = currentPx / 1.2;
    else {
      const um = /^([+]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?)([a-z]+|%)$/.exec(size);
      if (!um) return null;
      const n = parseFloat(um[1]);
      const unit = um[2];
      if (unit in UNITS_PX) px = n * UNITS_PX[unit];
      else if (unit === 'em' || unit === 'rem') px = n * 10;
      else if (unit === '%') px = n / 10;
      else return null;
    }
    if (!Number.isFinite(px) || px < 0) return null;
    return { font: s, px };
  }

  // ---------------------------------------------------------------- Path2D and the CanvasPath mixin
  const PATHS = new WeakSet();
  // CanvasPath methods: no geometry is kept, but arguments are checked.
  const pathMethods = (iface) => ({
    closePath() {},
    moveTo(x, y) { need(arguments, 2, 'moveTo', iface); },
    lineTo(x, y) { need(arguments, 2, 'lineTo', iface); },
    quadraticCurveTo(cpx, cpy, x, y) { need(arguments, 4, 'quadraticCurveTo', iface); },
    bezierCurveTo(cp1x, cp1y, cp2x, cp2y, x, y) { need(arguments, 6, 'bezierCurveTo', iface); },
    arcTo(x1, y1, x2, y2, radius) {
      need(arguments, 5, 'arcTo', iface);
      const r = Number(radius);
      if (finiteAll(+x1, +y1, +x2, +y2, r) && r < 0) throw domErr(`Failed to execute 'arcTo' on '${iface}': The radius provided (${r}) is negative.`, 'IndexSizeError');
    },
    rect(x, y, w, h) { need(arguments, 4, 'rect', iface); },
    roundRect(x, y, w, h, radii = 0) {
      need(arguments, 4, 'roundRect', iface);
      const list = isObject(radii) && typeof radii[Symbol.iterator] === 'function' ? Array.from(radii) : [radii];
      if (list.length < 1 || list.length > 4) throw new RangeError(`Failed to execute 'roundRect' on '${iface}': ${list.length} radii provided. Between one and four radii are necessary.`);
      for (const r of list) {
        if (isObject(r)) {
          const rx = Number(r.x === undefined ? 0 : r.x), ry = Number(r.y === undefined ? 0 : r.y);
          if (finiteAll(rx, ry) && (rx < 0 || ry < 0)) throw new RangeError(`Failed to execute 'roundRect' on '${iface}': Radius value ${rx < 0 ? rx : ry} is negative.`);
        } else {
          const n = Number(r);
          if (Number.isFinite(n) && n < 0) throw new RangeError(`Failed to execute 'roundRect' on '${iface}': Radius value ${n} is negative.`);
        }
      }
    },
    arc(x, y, radius, startAngle, endAngle, counterclockwise = false) {
      need(arguments, 5, 'arc', iface);
      const r = Number(radius);
      if (finiteAll(+x, +y, r, +startAngle, +endAngle) && r < 0) throw domErr(`Failed to execute 'arc' on '${iface}': The radius provided (${r}) is negative.`, 'IndexSizeError');
    },
    ellipse(x, y, radiusX, radiusY, rotation, startAngle, endAngle, counterclockwise = false) {
      need(arguments, 7, 'ellipse', iface);
      const rx = Number(radiusX), ry = Number(radiusY);
      if (finiteAll(+x, +y, rx, ry, +rotation, +startAngle, +endAngle)) {
        if (rx < 0) throw domErr(`Failed to execute 'ellipse' on '${iface}': The major-axis radius provided (${rx}) is negative.`, 'IndexSizeError');
        if (ry < 0) throw domErr(`Failed to execute 'ellipse' on '${iface}': The minor-axis radius provided (${ry}) is negative.`, 'IndexSizeError');
      }
    },
  });
  const installMethods = (proto, methods, brand) => {
    for (const [name, fn] of Object.entries(methods)) {
      const wrapped = {
        [name](...args) {
          if (!brand(this)) throw new TypeError('Illegal invocation');
          return fn.apply(this, args);
        },
      }[name];
      Object.defineProperty(wrapped, 'length', { value: fn.length, configurable: true });
      define(proto, name, wrapped);
    }
  };

  class Path2D {
    constructor(path = undefined) {
      if (path !== undefined && !PATHS.has(path)) String(path); // an SVG path string; invalid data makes an empty path
      PATHS.add(this);
    }
    addPath(path, transform = undefined) {
      if (!PATHS.has(this)) throw new TypeError('Illegal invocation');
      need(arguments, 1, 'addPath', 'Path2D');
      if (!PATHS.has(path)) throw new TypeError("Failed to execute 'addPath' on 'Path2D': parameter 1 is not of type 'Path2D'.");
      if (transform !== undefined && transform !== null) {
        if (!isObject(transform)) throw new TypeError("Failed to execute 'addPath' on 'Path2D': parameter 2 is not of type 'DOMMatrix2DInit'.");
        if (G.DOMMatrix && typeof G.DOMMatrix.fromMatrix === 'function') G.DOMMatrix.fromMatrix(transform);
      }
    }
  }
  installMethods(Path2D.prototype, pathMethods('Path2D'), (o) => PATHS.has(o));
  tag(Path2D, 'Path2D');

  // ---------------------------------------------------------------- 2D context state
  const COMPOSITE = ['source-over', 'source-in', 'source-out', 'source-atop', 'destination-over', 'destination-in', 'destination-out',
    'destination-atop', 'lighter', 'copy', 'xor', 'multiply', 'screen', 'overlay', 'darken', 'lighten', 'color-dodge', 'color-burn',
    'hard-light', 'soft-light', 'difference', 'exclusion', 'hue', 'saturation', 'color', 'luminosity'];
  const ENUMS = {
    lineCap: ['butt', 'round', 'square'],
    lineJoin: ['round', 'bevel', 'miter'],
    textAlign: ['start', 'end', 'left', 'right', 'center'],
    textBaseline: ['top', 'hanging', 'middle', 'alphabetic', 'ideographic', 'bottom'],
    direction: ['ltr', 'rtl', 'inherit'],
    fontKerning: ['auto', 'normal', 'none'],
    fontStretch: ['ultra-condensed', 'extra-condensed', 'condensed', 'semi-condensed', 'normal', 'semi-expanded', 'expanded', 'extra-expanded', 'ultra-expanded'],
    fontVariantCaps: ['normal', 'small-caps', 'all-small-caps', 'petite-caps', 'all-petite-caps', 'unicase', 'titling-caps'],
    textRendering: ['auto', 'optimizeSpeed', 'optimizeLegibility', 'geometricPrecision'],
    imageSmoothingQuality: ['low', 'medium', 'high'],
  };
  const defaultState = () => ({
    fillStyle: '#000000', strokeStyle: '#000000', globalAlpha: 1, globalCompositeOperation: 'source-over',
    imageSmoothingEnabled: true, imageSmoothingQuality: 'low', lineWidth: 1, lineCap: 'butt', lineJoin: 'miter',
    miterLimit: 10, lineDash: [], lineDashOffset: 0, shadowOffsetX: 0, shadowOffsetY: 0, shadowBlur: 0,
    shadowColor: 'rgba(0, 0, 0, 0)', filter: 'none', font: '10px sans-serif', fontPx: 10, textAlign: 'start',
    textBaseline: 'alphabetic', direction: 'inherit', letterSpacing: '0px', wordSpacing: '0px', fontKerning: 'auto',
    fontStretch: 'normal', fontVariantCaps: 'normal', textRendering: 'auto', matrix: [1, 0, 0, 1, 0, 0],
  });
  const copyState = (s) => Object.assign({}, s, { lineDash: s.lineDash.slice(), matrix: s.matrix.slice() });

  const CTX = new WeakMap();
  const ctxOf = (o) => { const c = CTX.get(o); if (!c) throw new TypeError('Illegal invocation'); return c; };
  const isImageSource = (v) => isObject(v) && (
    (G.HTMLImageElement && v instanceof G.HTMLImageElement) || (G.HTMLCanvasElement && v instanceof G.HTMLCanvasElement) ||
    (G.HTMLVideoElement && v instanceof G.HTMLVideoElement) || (G.SVGImageElement && v instanceof G.SVGImageElement) ||
    (G.ImageBitmap && v instanceof G.ImageBitmap) || OFFSCREEN.has(v) || (G.VideoFrame && v instanceof G.VideoFrame));
  const fillRuleArg = (v, method, iface) => {
    if (v === undefined) return 'nonzero';
    const s = String(v);
    if (s !== 'nonzero' && s !== 'evenodd') throw new TypeError(`Failed to execute '${method}' on '${iface}': The provided value '${s}' is not a valid enum value of type CanvasFillRule.`);
    return s;
  };
  const styleGetter = (k) => function () { return ctxOf(this).state[k]; };
  const multiply = (m, [a, b, c, d, e, f]) => [
    m[0] * a + m[2] * b, m[1] * a + m[3] * b,
    m[0] * c + m[2] * d, m[1] * c + m[3] * d,
    m[0] * e + m[2] * f + m[4], m[1] * e + m[3] * f + m[5],
  ];

  function blit(ctx, src, sx, sy, sw, sh, dx, dy, dw, dh) {
    const canvas = ctx.canvas, st = ctx.state;
    if (OFFSCREEN.has(canvas) || !finiteAll(sx, sy, sw, sh, dx, dy, dw, dh) || !sw || !sh || !dw || !dh) return;
    if (src && st.globalCompositeOperation !== 'source-over') return;
    if (sw < 0) { sx += sw; sw = -sw; }
    if (sh < 0) { sy += sh; sh = -sh; }
    if (dw < 0) { dx += dw; dw = -dw; }
    if (dh < 0) { dy += dh; dh = -dh; }
    const x = dw / sw, y = dh / sh;
    const m = multiply(st.matrix, [x, 0, 0, y, dx - x * sx, dy - y * sy]);
    if (finiteAll(...m) && m[0] * m[3] !== m[1] * m[2]) {
      N.canvasBlit(canvas, canvas.width, canvas.height, src, sx, sy, sx + sw, sy + sh, ...m, st.globalAlpha, st.imageSmoothingEnabled);
    }
  }

  function contextMembers(iface) {
    const props = {
      canvas: { get() { return ctxOf(this).canvas; } },
      fillStyle: {
        get: styleGetter('fillStyle'),
        set(v) {
          const st = ctxOf(this).state;
          if (GRADIENTS.has(v) || PATTERNS.has(v)) { st.fillStyle = v; return; }
          const c = parseColor(v);
          if (c !== null) st.fillStyle = c;
        },
      },
      strokeStyle: {
        get: styleGetter('strokeStyle'),
        set(v) {
          const st = ctxOf(this).state;
          if (GRADIENTS.has(v) || PATTERNS.has(v)) { st.strokeStyle = v; return; }
          const c = parseColor(v);
          if (c !== null) st.strokeStyle = c;
        },
      },
      shadowColor: {
        get: styleGetter('shadowColor'),
        set(v) { const st = ctxOf(this).state; const s = String(v); if (parseColor(s) !== null) st.shadowColor = s; },
      },
      globalAlpha: {
        get: styleGetter('globalAlpha'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n >= 0 && n <= 1) st.globalAlpha = n; },
      },
      globalCompositeOperation: {
        get: styleGetter('globalCompositeOperation'),
        set(v) { const st = ctxOf(this).state; const s = String(v); if (COMPOSITE.includes(s)) st.globalCompositeOperation = s; },
      },
      imageSmoothingEnabled: { get: styleGetter('imageSmoothingEnabled'), set(v) { ctxOf(this).state.imageSmoothingEnabled = !!v; } },
      lineWidth: {
        get: styleGetter('lineWidth'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n > 0) st.lineWidth = n; },
      },
      miterLimit: {
        get: styleGetter('miterLimit'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n > 0) st.miterLimit = n; },
      },
      shadowBlur: {
        get: styleGetter('shadowBlur'),
        set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n) && n >= 0) st.shadowBlur = n; },
      },
      filter: { get: styleGetter('filter'), set(v) { ctxOf(this).state.filter = String(v); } },
      font: {
        get: styleGetter('font'),
        set(v) {
          const st = ctxOf(this).state;
          const f = parseFont(v, st.fontPx);
          if (f) { st.font = f.font; st.fontPx = f.px; }
        },
      },
      letterSpacing: { get: styleGetter('letterSpacing'), set(v) { const st = ctxOf(this).state; const s = String(v).trim(); if (/^-?(?:\d+(?:\.\d+)?|\.\d+)(?:px|em|rem|pt)$|^0$/.test(s)) st.letterSpacing = s === '0' ? '0px' : s; } },
      wordSpacing: { get: styleGetter('wordSpacing'), set(v) { const st = ctxOf(this).state; const s = String(v).trim(); if (/^-?(?:\d+(?:\.\d+)?|\.\d+)(?:px|em|rem|pt)$|^0$/.test(s)) st.wordSpacing = s === '0' ? '0px' : s; } },
    };
    for (const k of ['lineDashOffset', 'shadowOffsetX', 'shadowOffsetY']) {
      props[k] = { get: styleGetter(k), set(v) { const st = ctxOf(this).state; const n = Number(v); if (Number.isFinite(n)) st[k] = n; } };
    }
    for (const [k, values] of Object.entries(ENUMS)) {
      props[k] = { get: styleGetter(k), set(v) { const st = ctxOf(this).state; const s = String(v); if (values.includes(s)) st[k] = s; } };
    }

    const methods = Object.assign(pathMethods(iface), {
      save() { const c = ctxOf(this); c.stack.push(copyState(c.state)); },
      restore() { const c = ctxOf(this); if (c.stack.length) c.state = c.stack.pop(); },
      reset() {
        const c = ctxOf(this); c.state = defaultState(); c.stack = [];
        blit(c, null, 0, 0, 1, 1, 0, 0, c.canvas.width, c.canvas.height);
      },
      isContextLost() { return false; },
      getContextAttributes() { return { alpha: true, colorSpace: 'srgb', desynchronized: false, willReadFrequently: false }; },
      scale(x, y) {
        need(arguments, 2, 'scale', iface);
        const st = ctxOf(this).state;
        if (finiteAll(+x, +y)) st.matrix = multiply(st.matrix, [+x, 0, 0, +y, 0, 0]);
      },
      rotate(angle) {
        need(arguments, 1, 'rotate', iface);
        const st = ctxOf(this).state;
        const a = +angle;
        if (Number.isFinite(a)) st.matrix = multiply(st.matrix, [Math.cos(a), Math.sin(a), -Math.sin(a), Math.cos(a), 0, 0]);
      },
      translate(x, y) {
        need(arguments, 2, 'translate', iface);
        const st = ctxOf(this).state;
        if (finiteAll(+x, +y)) st.matrix = multiply(st.matrix, [1, 0, 0, 1, +x, +y]);
      },
      transform(a, b, c, d, e, f) {
        need(arguments, 6, 'transform', iface);
        const st = ctxOf(this).state;
        const m = [+a, +b, +c, +d, +e, +f];
        if (finiteAll(...m)) st.matrix = multiply(st.matrix, m);
      },
      getTransform() {
        const m = ctxOf(this).state.matrix;
        return new G.DOMMatrix(m);
      },
      setTransform(...args) {
        const st = ctxOf(this).state;
        if (args.length === 0 || (args.length === 1 && (args[0] === undefined || args[0] === null))) { st.matrix = [1, 0, 0, 1, 0, 0]; return; }
        if (args.length === 1) {
          if (!isObject(args[0])) throw new TypeError(`Failed to execute 'setTransform' on '${iface}': The provided value is not of type 'DOMMatrix2DInit'.`);
          const m = G.DOMMatrix.fromMatrix(args[0]);
          const v = [m.a, m.b, m.c, m.d, m.e, m.f];
          if (finiteAll(...v)) st.matrix = v;
          return;
        }
        need(args, 6, 'setTransform', iface);
        const v = args.slice(0, 6).map(Number);
        if (finiteAll(...v)) st.matrix = v;
      },
      resetTransform() { ctxOf(this).state.matrix = [1, 0, 0, 1, 0, 0]; },
      setLineDash(segments) {
        need(arguments, 1, 'setLineDash', iface);
        const st = ctxOf(this).state;
        if (!isObject(segments) || typeof segments[Symbol.iterator] !== 'function') throw new TypeError(`Failed to execute 'setLineDash' on '${iface}': The provided value cannot be converted to a sequence.`);
        const list = Array.from(segments, Number);
        if (list.some((n) => !Number.isFinite(n) || n < 0)) return;
        st.lineDash = list.length % 2 ? list.concat(list) : list;
      },
      getLineDash() { return ctxOf(this).state.lineDash.slice(); },
      createLinearGradient(x0, y0, x1, y1) {
        need(arguments, 4, 'createLinearGradient', iface);
        ctxOf(this);
        if (!finiteAll(+x0, +y0, +x1, +y1)) throw new TypeError(`Failed to execute 'createLinearGradient' on '${iface}': The provided double value is non-finite.`);
        return new CanvasGradient(KEY);
      },
      createRadialGradient(x0, y0, r0, x1, y1, r1) {
        need(arguments, 6, 'createRadialGradient', iface);
        ctxOf(this);
        if (!finiteAll(+x0, +y0, +r0, +x1, +y1, +r1)) throw new TypeError(`Failed to execute 'createRadialGradient' on '${iface}': The provided double value is non-finite.`);
        if (+r0 < 0 || +r1 < 0) throw domErr(`Failed to execute 'createRadialGradient' on '${iface}': The ${+r0 < 0 ? 'r0' : 'r1'} provided is less than 0.`, 'IndexSizeError');
        return new CanvasGradient(KEY);
      },
      createConicGradient(startAngle, x, y) {
        need(arguments, 3, 'createConicGradient', iface);
        ctxOf(this);
        if (!finiteAll(+startAngle, +x, +y)) throw new TypeError(`Failed to execute 'createConicGradient' on '${iface}': The provided double value is non-finite.`);
        return new CanvasGradient(KEY);
      },
      createPattern(image, repetition) {
        need(arguments, 2, 'createPattern', iface);
        ctxOf(this);
        if (!isImageSource(image)) throw new TypeError(`Failed to execute 'createPattern' on '${iface}': The provided value is not of type '(CSSImageValue or HTMLCanvasElement or HTMLImageElement or HTMLVideoElement or ImageBitmap or OffscreenCanvas or SVGImageElement or VideoFrame)'.`);
        let rep = repetition === null ? '' : String(repetition);
        if (rep === '') rep = 'repeat';
        if (!['repeat', 'repeat-x', 'repeat-y', 'no-repeat'].includes(rep)) throw domErr(`Failed to execute 'createPattern' on '${iface}': The provided type ('${rep}') is not one of 'repeat', 'no-repeat', 'repeat-x', or 'repeat-y'.`, 'SyntaxError');
        if (((G.HTMLCanvasElement && image instanceof G.HTMLCanvasElement) || OFFSCREEN.has(image)) && (image.width === 0 || image.height === 0)) {
          throw domErr(`Failed to execute 'createPattern' on '${iface}': The image argument is a canvas element with a width or height of 0.`, 'InvalidStateError');
        }
        return new CanvasPattern(KEY);
      },
      clearRect(x, y, w, h) { need(arguments, 4, 'clearRect', iface); blit(ctxOf(this), null, 0, 0, 1, 1, +x, +y, +w, +h); },
      fillRect(x, y, w, h) { need(arguments, 4, 'fillRect', iface); ctxOf(this); },
      strokeRect(x, y, w, h) { need(arguments, 4, 'strokeRect', iface); ctxOf(this); },
      beginPath() { ctxOf(this); },
      fill(a = undefined, b = undefined) {
        ctxOf(this);
        if (PATHS.has(a)) fillRuleArg(b, 'fill', iface);
        else if (isObject(a) && arguments.length > 1) throw new TypeError(`Failed to execute 'fill' on '${iface}': parameter 1 is not of type 'Path2D'.`);
        else fillRuleArg(a, 'fill', iface);
      },
      stroke(path = undefined) {
        ctxOf(this);
        if (arguments.length && !PATHS.has(path)) throw new TypeError(`Failed to execute 'stroke' on '${iface}': parameter 1 is not of type 'Path2D'.`);
      },
      clip(a = undefined, b = undefined) {
        ctxOf(this);
        if (PATHS.has(a)) fillRuleArg(b, 'clip', iface);
        else if (isObject(a) && arguments.length > 1) throw new TypeError(`Failed to execute 'clip' on '${iface}': parameter 1 is not of type 'Path2D'.`);
        else fillRuleArg(a, 'clip', iface);
      },
      isPointInPath(...args) {
        ctxOf(this);
        if (PATHS.has(args[0])) { need(args, 3, 'isPointInPath', iface); fillRuleArg(args[3], 'isPointInPath', iface); } else { need(args, 2, 'isPointInPath', iface); fillRuleArg(args[2], 'isPointInPath', iface); }
        return false;
      },
      isPointInStroke(...args) {
        ctxOf(this);
        need(args, PATHS.has(args[0]) ? 3 : 2, 'isPointInStroke', iface);
        return false;
      },
      fillText(text, x, y, maxWidth = undefined) { need(arguments, 3, 'fillText', iface); ctxOf(this); },
      strokeText(text, x, y, maxWidth = undefined) { need(arguments, 3, 'strokeText', iface); ctxOf(this); },
      measureText(text) {
        need(arguments, 1, 'measureText', iface);
        const st = ctxOf(this).state;
        // No font rasterizer: every glyph is 0.6em wide, ascent 0.8em, descent 0.2em.
        const px = st.fontPx;
        const width = [...String(text)].length * px * 0.6;
        const m = new TextMetrics(KEY);
        METRICS.set(m, {
          width, actualBoundingBoxLeft: 0, actualBoundingBoxRight: width,
          fontBoundingBoxAscent: px * 0.8, fontBoundingBoxDescent: px * 0.2,
          actualBoundingBoxAscent: px * 0.8, actualBoundingBoxDescent: px * 0.2,
          emHeightAscent: px * 0.8, emHeightDescent: px * 0.2,
          hangingBaseline: px * 0.64, alphabeticBaseline: 0, ideographicBaseline: -px * 0.2,
        });
        return m;
      },
      drawImage(image, ...rest) {
        const ctx = ctxOf(this);
        const n = arguments.length;
        if (n !== 3 && n !== 5 && n !== 9) throw new TypeError(`Failed to execute 'drawImage' on '${iface}': Valid arities are: [3, 5, 9], but ${n} arguments provided.`);
        if (!isImageSource(image)) throw new TypeError(`Failed to execute 'drawImage' on '${iface}': The provided value is not of type '(CSSImageValue or HTMLCanvasElement or HTMLImageElement or HTMLVideoElement or ImageBitmap or OffscreenCanvas or SVGImageElement or VideoFrame)'.`);
        if (((G.HTMLCanvasElement && image instanceof G.HTMLCanvasElement) || OFFSCREEN.has(image)) && (image.width === 0 || image.height === 0)) {
          throw domErr(`Failed to execute 'drawImage' on '${iface}': The image argument is a canvas element with a width or height of 0.`, 'InvalidStateError');
        }
        if (!(G.HTMLImageElement && image instanceof G.HTMLImageElement) && !(G.HTMLCanvasElement && image instanceof G.HTMLCanvasElement)) return;
        const w = image.naturalWidth ?? image.width, h = image.naturalHeight ?? image.height;
        const args = rest.map(Number);
        if (n === 3) blit(ctx, image, 0, 0, w, h, args[0], args[1], w, h);
        else if (n === 5) blit(ctx, image, 0, 0, w, h, ...args);
        else blit(ctx, image, ...args);
      },
      createImageData(a, b, settings = undefined) {
        ctxOf(this);
        need(arguments, 1, 'createImageData', iface);
        if (arguments.length === 1) {
          if (!(a instanceof G.ImageData)) throw new TypeError(`Failed to execute 'createImageData' on '${iface}': parameter 1 is not of type 'ImageData'.`);
          return new G.ImageData(a.width, a.height);
        }
        const sw = Math.trunc(Number(a)), sh = Math.trunc(Number(b));
        if (!Number.isFinite(sw) || !Number.isFinite(sh)) throw new TypeError(`Failed to execute 'createImageData' on '${iface}': The provided value is non-finite.`);
        if (sw === 0 || sh === 0) throw indexSize();
        return settings === undefined ? new G.ImageData(Math.abs(sw), Math.abs(sh)) : new G.ImageData(Math.abs(sw), Math.abs(sh), settings);
      },
      getImageData(sx, sy, sw, sh, settings = undefined) {
        need(arguments, 4, 'getImageData', iface);
        ctxOf(this);
        const w = Math.trunc(Number(sw)), h = Math.trunc(Number(sh));
        if (!finiteAll(+sx, +sy, w, h)) throw new TypeError(`Failed to execute 'getImageData' on '${iface}': The provided value is non-finite.`);
        if (w <= 0 || h <= 0) throw indexSize();
        return settings === undefined ? new G.ImageData(w, h) : new G.ImageData(w, h, settings);
      },
      putImageData(imagedata, dx, dy) {
        need(arguments, 3, 'putImageData', iface);
        ctxOf(this);
        if (!(imagedata instanceof G.ImageData)) throw new TypeError(`Failed to execute 'putImageData' on '${iface}': parameter 1 is not of type 'ImageData'.`);
      },
    });
    return { props, methods };
  }

  const installContext = (cls, iface, extra) => {
    const { props, methods } = contextMembers(iface);
    for (const [k, d] of Object.entries(props)) {
      const desc = { enumerable: true, configurable: true };
      if (d.get) desc.get = Object.getOwnPropertyDescriptor({ get [k]() { return d.get.call(this); } }, k).get;
      if (d.set) desc.set = Object.getOwnPropertyDescriptor({ set [k](v) { d.set.call(this, v); } }, k).set;
      Object.defineProperty(cls.prototype, k, desc);
    }
    installMethods(cls.prototype, Object.assign(methods, extra || {}), (o) => CTX.has(o));
    tag(cls, iface);
  };

  class CanvasRenderingContext2D { constructor(k) { if (k !== KEY) illegal(); } }
  installContext(CanvasRenderingContext2D, 'CanvasRenderingContext2D', {
    drawFocusIfNeeded(a, b = undefined) { need(arguments, 1, 'drawFocusIfNeeded', 'CanvasRenderingContext2D'); },
    scrollPathIntoView(path = undefined) {},
  });
  class OffscreenCanvasRenderingContext2D { constructor(k) { if (k !== KEY) illegal(); } }
  installContext(OffscreenCanvasRenderingContext2D, 'OffscreenCanvasRenderingContext2D', {
    commit() {},
  });
  const newContext = (cls, canvas) => {
    const ctx = new cls(KEY);
    CTX.set(ctx, { canvas, state: defaultState(), stack: [] });
    return ctx;
  };

  // ---------------------------------------------------------------- OffscreenCanvas
  const OFFSCREEN = new WeakMap();
  const offState = (o) => { const s = OFFSCREEN.get(o); if (!s) throw new TypeError('Illegal invocation'); return s; };
  const OFFSCREEN_IDS = ['2d', 'bitmaprenderer', 'webgl', 'webgl2', 'webgpu'];
  class OffscreenCanvas extends EventTarget {
    constructor(width, height) {
      if (arguments.length < 2) throw new TypeError(`Failed to construct 'OffscreenCanvas': 2 arguments required, but only ${arguments.length} present.`);
      const w = enforceULL(width, "Failed to construct 'OffscreenCanvas'");
      const h = enforceULL(height, "Failed to construct 'OffscreenCanvas'");
      super();
      OFFSCREEN.set(this, { width: w, height: h, context: null, kind: null, detached: false });
    }
    get width() { return offState(this).width; }
    set width(v) { const s = offState(this); s.width = enforceULL(v, "Failed to set the 'width' property on 'OffscreenCanvas'"); if (s.context) resetCtx(s.context); }
    get height() { return offState(this).height; }
    set height(v) { const s = offState(this); s.height = enforceULL(v, "Failed to set the 'height' property on 'OffscreenCanvas'"); if (s.context) resetCtx(s.context); }
    getContext(contextId, options = undefined) {
      const s = offState(this);
      need(arguments, 1, 'getContext', 'OffscreenCanvas');
      const id = String(contextId);
      if (!OFFSCREEN_IDS.includes(id)) throw new TypeError(`Failed to execute 'getContext' on 'OffscreenCanvas': The provided value '${id}' is not a valid enum value of type OffscreenRenderingContextType.`);
      if (s.detached) throw domErr("Failed to execute 'getContext' on 'OffscreenCanvas': OffscreenCanvas object is detached.", 'InvalidStateError');
      if (id !== '2d') return null;
      if (s.kind === null) { s.kind = '2d'; s.context = newContext(OffscreenCanvasRenderingContext2D, this); }
      return s.kind === '2d' ? s.context : null;
    }
    convertToBlob(options = undefined) {
      try {
        const s = offState(this);
        if (s.detached) throw domErr("Failed to execute 'convertToBlob' on 'OffscreenCanvas': OffscreenCanvas object is detached.", 'InvalidStateError');
        if (s.width === 0 || s.height === 0) throw domErr("Failed to execute 'convertToBlob' on 'OffscreenCanvas': The size of the OffscreenCanvas is zero.", 'IndexSizeError');
        return Promise.resolve(blankPNGBlob());
      } catch (e) {
        return Promise.reject(e);
      }
    }
  }
  if (typeof N.defineEventHandler === 'function') {
    for (const t of ['contextlost', 'contextrestored']) N.defineEventHandler(OffscreenCanvas.prototype, t);
  }
  tag(OffscreenCanvas, 'OffscreenCanvas');
  const resetCtx = (ctx) => { const c = CTX.get(ctx); if (c) { c.state = defaultState(); c.stack = []; } };

  // ---------------------------------------------------------------- HTMLCanvasElement
  const CP = typeof G.HTMLCanvasElement === 'function' ? G.HTMLCanvasElement.prototype : null;
  if (CP) {
    const ELSTATE = new WeakMap();
    const isCanvas = (o) => o instanceof G.HTMLCanvasElement;
    const elState = (el) => {
      let s = ELSTATE.get(el);
      if (!s) ELSTATE.set(el, (s = { context: null, kind: null, offscreen: false }));
      return s;
    };
    const method = (name, fn) => {
      const wrapped = {
        [name](...args) {
          if (!isCanvas(this)) throw new TypeError('Illegal invocation');
          return fn.apply(this, args);
        },
      }[name];
      Object.defineProperty(wrapped, 'length', { value: fn.length, configurable: true });
      define(CP, name, wrapped);
    };
    method('getContext', function (contextId, options = undefined) {
      need(arguments, 1, 'getContext', 'HTMLCanvasElement');
      const s = elState(this);
      const id = String(contextId);
      if (s.offscreen) throw domErr("Failed to execute 'getContext' on 'HTMLCanvasElement': Cannot get context from a canvas that has transferred its control to offscreen.", 'InvalidStateError');
      if (id !== '2d') return null;
      if (s.kind === null) { s.kind = '2d'; s.context = newContext(CanvasRenderingContext2D, this); }
      return s.kind === '2d' ? s.context : null;
    });
    method('toDataURL', function (type = undefined, quality = undefined) {
      const s = elState(this);
      if (s.offscreen) throw domErr("Failed to execute 'toDataURL' on 'HTMLCanvasElement': Cannot read from a canvas that has transferred its control to offscreen.", 'InvalidStateError');
      if (this.width === 0 || this.height === 0) return 'data:,';
      return 'data:image/png;base64,' + BLANK_PNG_B64;
    });
    method('toBlob', function (callback, type = undefined, quality = undefined) {
      need(arguments, 1, 'toBlob', 'HTMLCanvasElement');
      if (typeof callback !== 'function') throw new TypeError("Failed to execute 'toBlob' on 'HTMLCanvasElement': The callback provided as parameter 1 is not a function.");
      const s = elState(this);
      if (s.offscreen) throw domErr("Failed to execute 'toBlob' on 'HTMLCanvasElement': Cannot read from a canvas that has transferred its control to offscreen.", 'InvalidStateError');
      const blob = this.width === 0 || this.height === 0 ? null : blankPNGBlob();
      setTimeoutRef(() => { callback(blob); }, 0);
    });
    method('transferControlToOffscreen', function () {
      const s = elState(this);
      if (s.kind !== null || s.offscreen) throw domErr("Failed to execute 'transferControlToOffscreen' on 'HTMLCanvasElement': Cannot transfer control from a canvas that has a rendering context or has already transferred.", 'InvalidStateError');
      s.offscreen = true;
      return new OffscreenCanvas(this.width, this.height);
    });
    method('captureStream', function (frameRequestRate = undefined) {
      throw domErr("Failed to execute 'captureStream' on 'HTMLCanvasElement': Media capture is not supported.", 'NotSupportedError');
    });
    // Resizing a canvas resets its context's state.
    for (const k of ['width', 'height']) {
      const d = Object.getOwnPropertyDescriptor(CP, k);
      if (d && d.set) {
        const set = d.set;
        Object.defineProperty(CP, k, Object.assign({}, d, {
          set: Object.getOwnPropertyDescriptor({ set [k](v) { set.call(this, v); const s = ELSTATE.get(this); if (s && s.context) resetCtx(s.context); } }, k).set,
        }));
      }
    }
  }

  // ---------------------------------------------------------------- WebGL interfaces (contexts disabled)
  for (const name of ['WebGLRenderingContext', 'WebGL2RenderingContext', 'WebGLBuffer', 'WebGLFramebuffer', 'WebGLProgram',
    'WebGLRenderbuffer', 'WebGLShader', 'WebGLTexture', 'WebGLUniformLocation', 'WebGLActiveInfo', 'WebGLShaderPrecisionFormat',
    'WebGLQuery', 'WebGLSampler', 'WebGLSync', 'WebGLTransformFeedback', 'WebGLVertexArrayObject']) {
    if (name in G) continue;
    const cls = { [name]: class { constructor() { illegal(); } } }[name];
    tag(cls, name);
    defineGlobal(name, cls);
  }

  for (const [name, cls] of [['CanvasGradient', CanvasGradient], ['CanvasPattern', CanvasPattern], ['TextMetrics', TextMetrics],
    ['Path2D', Path2D], ['CanvasRenderingContext2D', CanvasRenderingContext2D],
    ['OffscreenCanvasRenderingContext2D', OffscreenCanvasRenderingContext2D], ['OffscreenCanvas', OffscreenCanvas]]) {
    defineGlobal(name, cls);
  }
})
