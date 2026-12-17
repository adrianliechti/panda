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
	})
	// MutationRecord attributes are accessors on its prototype.
	eval(t, p, `new MutationObserver(rs => window.rec = [Object.getOwnPropertyNames(rs[0]).length, rs[0].type, rs[0].attributeName, rs[0].addedNodes.length].join()).observe(document.body, { attributes: true }); document.body.setAttribute('x', 1)`)
	expectEval(t, p, [][2]string{{`window.rec`, "0,attributes,x,0"}})
}
