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
		{`(() => { try { new TreeWalker(); return 'made'; } catch (e) { return e.message; } })()`, "Illegal constructor"},
		{`(() => { const seen = []; const p = new Proxy({}, { get(t, k) { seen.push(typeof k); } });
		   try { structuredClone(p); } catch (e) {} return seen.filter(x => x === 'symbol').length; })()`, "0"},
		{`structuredClone(new DOMRect(1, 2, 3, 4)).width`, "3"},
	})
	// MutationRecord attributes are accessors on its prototype.
	eval(t, p, `new MutationObserver(rs => window.rec = [Object.getOwnPropertyNames(rs[0]).length, rs[0].type, rs[0].attributeName, rs[0].addedNodes.length].join()).observe(document.body, { attributes: true }); document.body.setAttribute('x', 1)`)
	expectEval(t, p, [][2]string{{`window.rec`, "0,attributes,x,0"}})
}
