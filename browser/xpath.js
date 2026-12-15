(function (X) {
  'use strict';
  // DOM XPath interfaces (https://dom.spec.whatwg.org/#xpath). X holds the
  // native helpers of js_xpath.go: evaluate, compile, version, isNode.
  const G = globalThis;
  const KEY = {};
  const TYPES = ['ANY_TYPE', 'NUMBER_TYPE', 'STRING_TYPE', 'BOOLEAN_TYPE', 'UNORDERED_NODE_ITERATOR_TYPE',
    'ORDERED_NODE_ITERATOR_TYPE', 'UNORDERED_NODE_SNAPSHOT_TYPE', 'ORDERED_NODE_SNAPSHOT_TYPE',
    'ANY_UNORDERED_NODE_TYPE', 'FIRST_ORDERED_NODE_TYPE'];
  const illegal = () => new TypeError('Illegal constructor');
  const need = (args, n, method, iface) => {
    if (args.length < n) {
      throw new TypeError(`Failed to execute '${method}' on '${iface}': ${n} argument${n > 1 ? 's' : ''} required, but only ${args.length} present.`);
    }
  };
  // WebIDL members are enumerable; class syntax makes them not.
  const idl = (cls, name) => {
    const p = cls.prototype;
    for (const k of Object.getOwnPropertyNames(p)) {
      if (k === 'constructor') continue;
      const d = Object.getOwnPropertyDescriptor(p, k);
      d.enumerable = true;
      Object.defineProperty(p, k, d);
    }
    Object.defineProperty(p, Symbol.toStringTag, { value: name, configurable: true });
    Object.defineProperty(G, name, { value: cls, writable: true, configurable: true, enumerable: false });
  };
  const notType = (what) => new TypeError(`The result type is not ${what}.`);

  class XPathResult {
    #r; #pos = 0;
    constructor() {
      if (arguments[0] !== KEY) throw illegal();
      this.#r = arguments[1];
    }
    get resultType() { return this.#r.type; }
    get numberValue() {
      if (this.#r.type !== 1) throw notType('a number');
      return this.#r.value;
    }
    get stringValue() {
      if (this.#r.type !== 2) throw notType('a string');
      return this.#r.value;
    }
    get booleanValue() {
      if (this.#r.type !== 3) throw notType('a boolean');
      return this.#r.value;
    }
    get singleNodeValue() {
      const r = this.#r;
      if (r.type !== 8 && r.type !== 9) throw notType('a single node');
      return r.length ? r.item(0) : null;
    }
    get invalidIteratorState() {
      const r = this.#r;
      return (r.type === 4 || r.type === 5) && r.version !== X.version();
    }
    get snapshotLength() {
      const r = this.#r;
      if (r.type !== 6 && r.type !== 7) throw notType('a snapshot');
      return r.length;
    }
    iterateNext() {
      const r = this.#r;
      if (r.type !== 4 && r.type !== 5) throw notType('an iterator');
      if (r.version !== X.version()) {
        throw new DOMException('The document has mutated since the result was returned.', 'InvalidStateError');
      }
      if (this.#pos >= r.length) return null;
      return r.item(this.#pos++);
    }
    snapshotItem(index) {
      need(arguments, 1, 'snapshotItem', 'XPathResult');
      const r = this.#r;
      if (r.type !== 6 && r.type !== 7) throw notType('a snapshot');
      const i = Number(index) >>> 0;
      return i < r.length ? r.item(i) : null;
    }
  }
  TYPES.forEach((name, i) => {
    Object.defineProperty(XPathResult, name, { value: i, enumerable: true });
    Object.defineProperty(XPathResult.prototype, name, { value: i, enumerable: true });
  });
  idl(XPathResult, 'XPathResult');
  const result = (rec) => new XPathResult(KEY, rec);

  class XPathExpression {
    #run;
    constructor() {
      if (arguments[0] !== KEY) throw illegal();
      this.#run = arguments[1];
    }
    evaluate(contextNode, type = 0, res = null) {
      need(arguments, 1, 'evaluate', 'XPathExpression');
      return result(this.#run(contextNode, type));
    }
  }
  idl(XPathExpression, 'XPathExpression');

  // The XPathEvaluatorBase mixin, shared by Document and XPathEvaluator.
  const mixin = (iface) => ({
    createExpression(expression, resolver = null) {
      need(arguments, 1, 'createExpression', iface);
      return new XPathExpression(KEY, X.compile(String(expression), resolver, 'createExpression', iface));
    },
    createNSResolver(nodeResolver) {
      need(arguments, 1, 'createNSResolver', iface);
      if (!X.isNode(nodeResolver)) {
        throw new TypeError(`Failed to execute 'createNSResolver' on '${iface}': parameter 1 is not of type 'Node'.`);
      }
      return nodeResolver;
    },
    evaluate(expression, contextNode, resolver = null, type = 0, res = null) {
      need(arguments, 2, 'evaluate', iface);
      return result(X.evaluate(String(expression), contextNode, resolver, type, 'evaluate', iface));
    },
  });

  class XPathEvaluator {}
  const install = (proto, methods) => {
    for (const k of Object.keys(methods)) {
      Object.defineProperty(proto, k, { value: methods[k], writable: true, configurable: true, enumerable: true });
    }
  };
  install(XPathEvaluator.prototype, mixin('XPathEvaluator'));
  idl(XPathEvaluator, 'XPathEvaluator');
  install(G.Document.prototype, mixin('Document'));
});
