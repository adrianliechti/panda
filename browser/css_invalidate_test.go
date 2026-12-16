package browser

import (
	"context"
	"testing"
	"time"
)

// TestCSSInvalidationPrecise checks that mutations drop only the styles
// they may change, and that the styles they change are right.
func TestCSSInvalidationPrecise(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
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
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	// kept reports whether the style of the element with the id is still
	// cached after js (it was not dropped)
	kept := func(id, js string) bool {
		var ok bool
		p.Do(func(c *Context) {
			c.Evaluate(`document.body.offsetWidth`)
			n := findByID(c.doc, id)
			before := c.css.styles[n]
			c.Evaluate(js)
			ok = before != nil && c.css.styles[n] == before && !c.css.dropAll
		})
		return ok
	}
	drops := []struct {
		id, js string
		kept   bool
	}{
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
	}
	for _, tc := range drops {
		if got := kept(tc.id, tc.js); got != tc.kept {
			t.Errorf("%s: style kept = %v, want %v", tc.js, got, tc.kept)
		}
	}
	cases := []struct{ src, want string }{
		{`a.className = 'icon x-big'; a.offsetWidth`, "50"},
		{`a.className = 'icon x-small'; a.offsetWidth`, "1904"},
		{`b.dataset.state = 'open'; b.offsetWidth`, "60"},
		{`b.dataset.state = 'shut'; b.offsetWidth`, "1904"},
		{`c.dataset.l = 'en'; c.offsetWidth`, "70"},
		{`c.dataset.l = 'english'; c.offsetWidth`, "1904"},
		{`d.title = ''; d.offsetWidth`, "80"},
		{`d.removeAttribute('title'); d.offsetWidth`, "1904"},
		{`e.offsetWidth`, "90"},
		{`e.type = 'Text'; e.offsetWidth`, "90"},
		{`f.dataset.s = 'AB'; f.offsetWidth`, "33"},
		{`f.dataset.s = 'b'; f.offsetWidth`, "1904"},
		{`hi.className = 'z'; h.offsetWidth`, "20"},
		{`hi.className = 'y'; h.offsetWidth`, "1904"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestCSSInvalidationText checks that text changes drop the styles :dir()
// and :empty read, and only those.
func TestCSSInvalidationText(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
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
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	kept := func(id, js string) bool {
		var ok bool
		p.Do(func(c *Context) {
			c.Evaluate(`document.body.offsetWidth`)
			n := findByID(c.doc, id)
			before := c.css.styles[n]
			c.Evaluate(js)
			ok = before != nil && c.css.styles[n] == before && !c.css.dropAll
		})
		return ok
	}
	drops := []struct {
		id, js string
		kept   bool
	}{
		{"pn", `pt.firstChild.data = 'other'`, true},
		{"pt", `pt.firstChild.data = 'more'`, true},
		{"ds", `ds.firstChild.data = 'xyz'`, false},
		{"pre", `ds.firstChild.data = 'xyzw'`, true},
	}
	for _, tc := range drops {
		if got := kept(tc.id, tc.js); got != tc.kept {
			t.Errorf("%s: style of %s kept = %v, want %v", tc.js, tc.id, got, tc.kept)
		}
	}
	cases := []struct{ src, want string }{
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
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}
