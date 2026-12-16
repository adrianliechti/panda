package browser

import (
	"context"
	"testing"
	"time"
)

// An invalidation test loads src, then runs drops, each a mutation and
// whether the style of the element with the id stays cached (is not
// dropped), and cases, each a script and its result.
type cssDropCase struct {
	id, js string
	kept   bool
}

type cssEvalCase struct{ src, want string }

func testCSSInvalidation(t *testing.T, src string, drops []cssDropCase, cases []cssEvalCase) {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	for _, tc := range drops {
		var kept bool
		p.Do(func(c *Context) {
			c.Evaluate(`document.body.offsetWidth`)
			n := findByID(c.doc, tc.id)
			before := c.css.styles[n]
			c.Evaluate(tc.js)
			kept = before != nil && c.css.styles[n] == before && !c.css.dropAll
		})
		if kept != tc.kept {
			t.Errorf("%s: style of %s kept = %v, want %v", tc.js, tc.id, kept, tc.kept)
		}
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// Attribute changes drop styles only when an attribute selector's result
// changes.
func TestCSSInvalidationAttributes(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
.icon[class*="-big"] { width: 50px }
[data-state=open] { width: 60px }
[data-l|=en] { width: 70px }
[title] { width: 80px }
input[type=text] { width: 90px }
[data-s^=a i] { width: 33px }
.h:has(.z) { width: 20px }
.icon, [data-state], [data-l], [data-s], .t, .h { display: block; height: 1px }
</style><body>
<div id=a class=icon></div><div id=b data-state=closed></div><div id=c data-l=de></div>
<div id=d class=t></div><input id=e type=TEXT><div id=f data-s=x></div>
<div id=h class=h><i id=hi></i></div>
</body>`, []cssDropCase{
		{"a", `a.className = 'icon x-small'`, true},
		{"a", `a.className = 'icon x-big'`, false},
		{"a", `a.className = 'icon'`, false},
		{"b", `b.dataset.state = 'half'`, true},
		{"b", `b.dataset.state = 'open'`, false},
		{"c", `c.dataset.l = 'fr'`, true},
		{"c", `c.dataset.l = 'en-GB'`, false},
		{"d", `d.title = 'x'`, false},
		{"d", `d.title = 'y'`, true},
		{"d", `d.removeAttribute('title')`, false},
		{"f", `f.dataset.s = 'y'`, true},
		{"f", `f.dataset.s = 'Ab'`, false},
		// in a :has() argument
		{"h", `hi.className = 'y'`, true},
		{"h", `hi.className = 'z'`, false},
		{"h", `hi.className = ''`, false},
	}, []cssEvalCase{
		{`a.className = 'icon x-big'; a.offsetWidth`, "50"},
		{`a.className = 'icon x-small'; a.offsetWidth`, "1904"},
		{`b.dataset.state = 'open'; b.offsetWidth`, "60"},
		{`b.dataset.state = 'shut'; b.offsetWidth`, "1904"},
		{`c.dataset.l = 'en'; c.offsetWidth`, "70"},
		{`c.dataset.l = 'english'; c.offsetWidth`, "1904"},
		{`d.title = ''; d.offsetWidth`, "80"},
		{`d.removeAttribute('title'); d.offsetWidth`, "1904"},
		{`getComputedStyle(e).width`, "90px"},
		{`e.type = 'Text'; getComputedStyle(e).width`, "90px"},
		{`f.dataset.s = 'AB'; f.offsetWidth`, "33"},
		{`f.dataset.s = 'b'; f.offsetWidth`, "1904"},
		{`hi.className = 'z'; h.offsetWidth`, "20"},
		{`hi.className = 'y'; h.offsetWidth`, "1904"},
	})
}

// Text changes drop the styles :dir() and :empty read, and only those.
func TestCSSInvalidationText(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
span:dir(rtl) { color: rgb(255, 0, 0) }
div:empty { color: rgb(0, 0, 255) }
.x:has(:empty) { color: rgb(0, 128, 0) }
.k ~ .k, .h:has(b:dir(rtl)) { color: rgb(1, 2, 3) }
</style><body>
<i id=pre></i><div dir=auto id=da><span id=ds>abc</span></div>
<p class=k id=pt>text</p><p class=k id=pn>next</p>
<div id=em></div>
<div class=x id=hx><i id=hi></i></div>
<bdi id=bd><span id=bs>abc</span></bdi>
<div class=h id=hd><p dir=auto><b id=hb>abc</b></p></div>
</body>`, []cssDropCase{
		{"pn", `pt.firstChild.data = 'other'`, true},
		{"pt", `pt.firstChild.data = 'more'`, true},
		{"ds", `ds.firstChild.data = 'xyz'`, false},
		{"pre", `ds.firstChild.data = 'xyzw'`, true},
	}, []cssEvalCase{
		{`getComputedStyle(ds).color`, "rgb(0, 0, 0)"},
		{`ds.firstChild.data = 'שלום'; getComputedStyle(ds).color`, "rgb(255, 0, 0)"},
		{`ds.firstChild.data = 'abc'; getComputedStyle(ds).color`, "rgb(0, 0, 0)"},
		{`bs.firstChild.data = 'שלום'; getComputedStyle(bs).color`, "rgb(255, 0, 0)"},
		{`hb.firstChild.data = 'שלום'; getComputedStyle(hd).color`, "rgb(1, 2, 3)"},
		{`hb.firstChild.data = 'abc'; getComputedStyle(hd).color`, "rgb(0, 0, 0)"},
		{`getComputedStyle(em).color`, "rgb(0, 0, 255)"},
		{`em.append(''); getComputedStyle(em).color`, "rgb(0, 0, 255)"},
		{`em.firstChild.data = 'x'; getComputedStyle(em).color`, "rgb(0, 0, 0)"},
		{`em.firstChild.data = ''; getComputedStyle(em).color`, "rgb(0, 0, 255)"},
		{`hi.append(''); getComputedStyle(hx).color`, "rgb(0, 128, 0)"},
		{`hi.firstChild.data = 'x'; getComputedStyle(hx).color`, "rgb(0, 0, 0)"},
		{`hi.firstChild.data = ''; getComputedStyle(hx).color`, "rgb(0, 128, 0)"},
	})
}

// Insertions and removals drop the parent's subtree for :empty only when
// its emptiness changes.
func TestCSSInvalidationEmpty(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
div:empty { color: rgb(0, 0, 255) }
</style><body>
<div id=ep><b id=eb></b></div><div id=ee></div>
</body>`, []cssDropCase{
		{"eb", `ep.append(document.createElement('i'))`, true},
		{"eb", `ep.lastChild.remove()`, true},
		{"ee", `ee.append(document.createElement('i'))`, false},
	}, []cssEvalCase{
		{`getComputedStyle(ee).color`, "rgb(0, 0, 0)"},
		{`ee.firstChild.remove(); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
		{`ee.append(''); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
		{`ee.append('x'); getComputedStyle(ee).color`, "rgb(0, 0, 0)"},
		{`ee.lastChild.remove(); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
		{`ee.replaceChildren(document.createElement('i')); getComputedStyle(ee).color`, "rgb(0, 0, 0)"},
		{`ee.replaceChildren(); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
	})
}

// The *-of-type pseudo-classes follow insertions and removals.
func TestCSSInvalidationOfType(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
li:last-of-type, li:nth-of-type(2) { color: rgb(255, 0, 0) }
</style><body>
<ul id=ul><li id=o1>1</li><li id=o2>2</li><span id=o3></span></ul>
</body>`, []cssDropCase{
		{"o2", `ul.append(document.createElement('li'))`, false},
	}, []cssEvalCase{
		{`ul.lastElementChild.remove(); getComputedStyle(o2).color`, "rgb(255, 0, 0)"},
		{`ul.append(document.createElement('li')); getComputedStyle(o2).color`, "rgb(255, 0, 0)"},
		{`ul.prepend(document.createElement('li')); getComputedStyle(o2).color + getComputedStyle(o1).color`, "rgb(0, 0, 0)rgb(255, 0, 0)"},
		{`ul.firstElementChild.remove(); getComputedStyle(o2).color`, "rgb(255, 0, 0)"},
	})
}

// Sibling :has() anchors are dropped when a change is within the reach of
// their relative selectors.
func TestCSSInvalidationHas(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
.r:has(+ .s) { color: rgb(0, 128, 0) }
.ga:has(+ .gx > .gy) { color: rgb(0, 128, 0) }
</style><body>
<section><b class=r id=r1></b><b id=r2></b><b id=r3></b></section>
<section><b class=ga id=ga></b><b class=gx id=gx></b></section>
</body>`, []cssDropCase{
		// :has(+ .s) reaches one sibling
		{"r1", `r3.after(document.createElement('b'))`, true},
		{"r1", `r2.after(document.createElement('b'))`, true},
		{"r1", `r2.className = 's'`, false},
		{"r1", `r3.className = 's'`, true},
		{"r1", `r1.after(document.createElement('b'))`, false},
	}, []cssEvalCase{
		{`getComputedStyle(r1).color`, "rgb(0, 0, 0)"},
		{`(() => { const e = document.createElement('b'); e.className = 's'; r1.after(e); return getComputedStyle(r1).color })()`, "rgb(0, 128, 0)"},
		{`r1.nextElementSibling.className = ''; getComputedStyle(r1).color`, "rgb(0, 0, 0)"},
		{`r1.nextElementSibling.className = 's'; getComputedStyle(r1).color`, "rgb(0, 128, 0)"},
		{`r1.nextElementSibling.remove(); getComputedStyle(r1).color`, "rgb(0, 0, 0)"},
		// an insertion into the anchor's next sibling
		{`getComputedStyle(ga).color`, "rgb(0, 0, 0)"},
		{`(() => { const e = document.createElement('i'); e.className = 'gy'; gx.append(e); return getComputedStyle(ga).color })()`, "rgb(0, 128, 0)"},
		{`gx.firstChild.remove(); getComputedStyle(ga).color`, "rgb(0, 0, 0)"},
	})
}
