package browser

import "testing"

// TestChromeSurface checks the shape of platform objects against Chrome's
// (chromesurface.txt): key order, enumerable attributes, method lengths,
// and that the polyfills' internals do not show.
func TestChromeSurface(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		// order: attributes, constants, operations, then the constructor
		{`Object.getOwnPropertyNames(Event.prototype).slice(0, 3).join()`, "type,target,currentTarget"},
		{`Object.getOwnPropertyNames(Node.prototype).at(-1)`, "constructor"},
		{`Object.getOwnPropertyNames(DOMRect.prototype).join()`, "x,y,width,height,constructor"},
		{`Object.getOwnPropertyNames(Node).slice(0, 4).join()`, "length,name,prototype,ELEMENT_NODE"},
		{`Object.getOwnPropertyNames(window).slice(0, 3).join()`, "Object,Function,Array"},
		{`Object.keys(window).slice(0, 4).join()`, "window,self,document,name"},
		// enumerable members, methods' lengths
		{`Object.getOwnPropertyDescriptor(TreeWalker.prototype, 'nextNode').enumerable`, "true"},
		{`Object.getOwnPropertyDescriptor(TreeWalker.prototype, 'constructor').enumerable`, "false"},
		{`document.createTreeWalker.length + ',' + Element.prototype.animate.length`, "1,1"},
		{`Object.getOwnPropertyDescriptor(Intl, 'DateTimeFormat').enumerable`, "false"},
		// no internals: symbols, double-underscore members, own state
		{`Object.getOwnPropertySymbols(Blob.prototype).map(String).join()`, "Symbol(Symbol.toStringTag)"},
		{`Object.getOwnPropertyNames(Animation.prototype).some(k => k.startsWith('__'))`, "false"},
		{`Object.getOwnPropertyNames(document.createTreeWalker(document)).length`, "0"},
		{`(() => { try { new TreeWalker(); return 'made'; } catch (e) { return e.message; } })()`, "Failed to construct 'TreeWalker': Illegal constructor"},
		{`(() => { const seen = []; const p = new Proxy({}, { get(t, k) { seen.push(typeof k); } });
		   try { structuredClone(p); } catch (e) {} return seen.filter(x => x === 'symbol').length; })()`, "0"},
		{`structuredClone(new DOMRect(1, 2, 3, 4)).width`, "3"},
		// the same functions as Chrome's: @@iterator is entries, values or
		// Array.prototype.values; location's members are Chrome's
		{`FormData.prototype[Symbol.iterator] === FormData.prototype.entries`, "true"},
		{`NodeList.prototype[Symbol.iterator] === Array.prototype.values && NodeList.prototype.forEach === Array.prototype.forEach`, "true"},
		{`HTMLFormElement.prototype[Symbol.iterator] === Array.prototype.values`, "true"},
		{`location.assign.name + location.assign.length + (location.valueOf === Object.prototype.valueOf) + ('username' in location)`, "assign1truefalse"},
		{`Object.getOwnPropertyDescriptor(window, 'name').set.length`, "1"},
		// indexed collections iterate, SVG lists too (and take list[i] = item)
		{`(() => { document.body.innerHTML = '<form><input name=a><select name=s><option>x<option>y</select></form><svg><text x="1 2"/></svg>';
		   const f = document.forms[0], x = document.querySelector('text').x.baseVal;
		   const n = document.querySelector('svg').createSVGLength(); n.value = 7; x[1] = n;
		   return [[...f].length, [...f.s].length, [...x].map(l => l.value).join(' '), document.querySelector('text').getAttribute('x')].join(); })()`, "2,2,1 7,1 7"},
		{`(() => { try { document.querySelector('text').x.baseVal[5] = 1; } catch (e) { return e.message; } })()`,
			"Failed to set an indexed property [5] on 'SVGLengthList': parameter 2 is not of type 'SVGLength'."},
		// no members of other engines and browsers, nor shared functions
		// Chrome keeps apart
		{`[typeof InternalError, 'msMatchesSelector' in Element.prototype, 'lineNumber' in Function.prototype].join()`, "undefined,false,false"},
		{`[console.groupCollapsed === console.group, HTMLFormElement.prototype.reportValidity === HTMLFormElement.prototype.checkValidity].join()`, "false,false"},
		{`[typeof NodeFilter, NodeFilter.SHOW_ALL, Object.getOwnPropertyDescriptor(NodeFilter, 'SHOW_ALL').writable].join()`, "function,4294967295,false"},
		{`(() => { const d = Object.getOwnPropertyDescriptor(Function.prototype, 'caller'); return [d.get.name, d.set.name, d.get === d.set, d.get.call(function () {})].join(); })()`, "get caller,set caller,false,"},
		// V8's and Blink's messages
		{`(() => { try { new HTMLOptionsCollection(); } catch (e) { return e.message; } })()`, "Failed to construct 'HTMLOptionsCollection': Illegal constructor"},
		{`(() => { try { new IDBOpenDBRequest(); } catch (e) { return e.message; } })()`, "Failed to construct 'IDBOpenDBRequest': Illegal constructor"},
		{`(() => { try { Date.prototype.toISOString.call(new (class Foo {})()); } catch (e) { return e.message; } })()`, "Method Date.prototype.toISOString called on incompatible receiver #<Foo>"},
		{`(() => { try { ({}) instanceof { prototype: 1, [Symbol.hasInstance]: undefined }; } catch (e) { return e.message; } })()`, "Right-hand side of 'instanceof' is not callable"},
		{`[Number.prototype.toLocaleString.length, new Date(NaN).toLocaleString()].join()`, "0,Invalid Date"},
		// the window's attributes: [LegacyUnforgeable], [Replaceable]
		{`['window', 'top', 'document', 'location'].map(k => Object.getOwnPropertyDescriptor(window, k).configurable).join()`, "false,false,false,false"},
		{`(() => { performance = 5; const d = Object.getOwnPropertyDescriptor(window, 'performance'); return [d.value, d.writable, typeof d.get].join(); })()`, "5,true,undefined"},
		{`[Object.prototype.toString.call(visualViewport), Object.prototype.toString.call(trustedTypes), typeof Object.getOwnPropertyDescriptor(window, 'crypto').get].join()`,
			"[object VisualViewport],[object TrustedTypePolicyFactory],function"},
		{`(() => { const h = trustedTypes.createPolicy('t', { createHTML: (s) => s + '!' }).createHTML('<b>'); return [String(h), trustedTypes.isHTML(h), h instanceof TrustedHTML].join(); })()`, "<b>!,true,true"},
		// an interface object called without new
		{`[Node, Event, DOMMatrix, SVGPoint, Map, Promise, BigInt, class Foo {}].map(f => { try { f(); } catch (e) { return e.message; } }).join('|')`,
			"Illegal constructor|Failed to construct 'Event': Please use the 'new' operator, this DOM object constructor cannot be called as a function." +
				"|Failed to construct 'DOMMatrix': Please use the 'new' operator, this DOM object constructor cannot be called as a function." +
				"|Illegal constructor|Constructor Map requires 'new'|Promise constructor cannot be invoked without 'new'" +
				"|Cannot convert undefined to a BigInt|Class constructor Foo cannot be invoked without 'new'"},
		// setlike CustomStateSet, FontFace's state, setters Chrome has
		{`[Object.getPrototypeOf(CustomStateSet.prototype) === Object.prototype, CustomStateSet.prototype[Symbol.iterator] === CustomStateSet.prototype.values].join()`, "true,true"},
		{`[new FontFace('a', 'url(x)').status, new FontFace('b', new ArrayBuffer(4)).status, new FontFace('c', 'url(x)').display].join()`, "unloaded,error,auto"},
		{`(() => { try { document.createElement('video').srcObject = {}; } catch (e) { return e.message; } })()`,
			"Failed to set the 'srcObject' property on 'HTMLMediaElement': The provided value is not of type '(MediaSourceHandle or MediaStream)'."},
		{`(() => { const s = document.createElement('style'); s.textContent = 'p { color: red } @counter-style x { system: cyclic; symbols: a }'; document.head.append(s);
		   const [r, cs] = s.sheet.cssRules; r.style = 'color: blue'; cs.system = 'fixed'; cs.name = 'none'; cs.name = 'y'; return [r.style.cssText, cs.system, cs.name].join('|'); })()`, "color: blue;|fixed|y"},
		// SVGPoint and SVGMatrix are interfaces of their own
		{`(() => { const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg'), p = svg.createSVGPoint(), m = svg.createSVGMatrix().translate(1, 2);
		   p.x = 3; const q = p.matrixTransform(m);
		   return [p instanceof DOMPoint, m instanceof DOMMatrix, Object.prototype.toString.call(q), q.x, q.y, 'z' in p, typeof m.flipX].join(); })()`, "false,false,[object SVGPoint],4,2,false,function"},
		{`(() => { try { document.createElementNS('http://www.w3.org/2000/svg', 'svg').createSVGPoint().matrixTransform(new DOMMatrix()); } catch (e) { return e.message; } })()`,
			"Failed to execute 'matrixTransform' on 'SVGPoint': parameter 1 is not of type 'SVGMatrix'."},
		// Too few arguments throw, with Chrome's message.
		{`[() => document.querySelector(), () => document.body.setAttribute('a'), () => document.querySelectorAll('p').item()].map(f => { try { f(); return 'ok' } catch (e) { return e.message } }).join(' | ')`,
			"Failed to execute 'querySelector' on 'Document': 1 argument required, but only 0 present. | " +
				"Failed to execute 'setAttribute' on 'Element': 2 arguments required, but only 1 present. | " +
				"Failed to execute 'item' on 'NodeList': 1 argument required, but only 0 present."},
		// Each document has its own DOMImplementation, whose doctypes it owns.
		{`(() => { const d = document.implementation.createHTMLDocument('x');
		   return [d.implementation !== document.implementation, d.implementation.createDocumentType('a', '', '').ownerDocument === d,
		     document.implementation.createDocumentType('b', '', '').ownerDocument === document].join(); })()`, "true,true,true"},
		// createElementNS validates and extracts the qualified name (DOM
		// 2025 name rules): prefixes need a namespace, xml and xmlns their own.
		{`['f:oo', ':foo', 'a:0', '0:a', 'xml:a', 'xmlns'].map(q => [null, 'urn:x'].map(ns => { try { document.createElementNS(ns, q); return 'ok' } catch (e) { return e.name } }).join('/')).join(' ')`,
			"NamespaceError/ok InvalidCharacterError/InvalidCharacterError InvalidCharacterError/InvalidCharacterError NamespaceError/ok NamespaceError/NamespaceError NamespaceError/NamespaceError"},
		// SVGScriptElement exists: chloe.com's script guard tests nodes with
		// instanceof against it, and an undefined right-hand side throws.
		{`(() => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'script');
		   return [typeof SVGScriptElement, s instanceof SVGScriptElement, s instanceof SVGElement, document.createElement('script') instanceof SVGScriptElement, Object.prototype.toString.call(s)].join(); })()`,
			"function,true,true,false,[object SVGScriptElement]"},
		// SVG presentation attributes are in the cascade; paints compute
		{`(() => { document.body.innerHTML = '<svg><g stroke-width="3"><rect width=10 height=5 fill="red" fill-rule="evenodd" stroke-dasharray="5 3"/></g></svg>';
		   const r = document.querySelector('rect'), cs = getComputedStyle(r);
		   return [cs.fill, cs.fillRule, cs.strokeWidth, cs.strokeDasharray, cs.width, r.isPointInFill({ x: 5, y: 2 }), r.isPointInFill({ x: 11, y: 2 }), r.isPointInStroke({ x: 11, y: 2 })].join('|'); })()`,
			"rgb(255, 0, 0)|evenodd|3px|5px, 3px|10px|true|false|true"},
		{`getComputedStyle(document.body).fontFamily`, `"Times New Roman"`},
	})
	// MutationRecord attributes are accessors on its prototype.
	eval(t, p, `new MutationObserver(rs => window.rec = [Object.getOwnPropertyNames(rs[0]).length, rs[0].type, rs[0].attributeName, rs[0].addedNodes.length].join()).observe(document.body, { attributes: true }); document.body.setAttribute('x', 1)`)
	expectEval(t, p, [][2]string{{`window.rec`, "0,attributes,x,0"}})
}
