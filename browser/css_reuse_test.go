package browser

import (
	"context"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// TestCSSStyleReuse checks that styles dropped by mutations and state
// changes are reused only while their inputs hold: the same matched
// declarations and the same inherited style.
func TestCSSStyleReuse(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
.unused .nothing { color: red }
body.on .a { width: 50px }
.a { display: block; width: 20px; height: 10px }
.big { font-size: 20px }
.em { display: block; width: 2em; height: 1px }
.vw { display: block; width: 10vw; height: 1px; margin-left: 1vw }
.p::before { content: attr(data-x) }
.p { display: inline-block }
li::before { content: counter(list-item) ". " }
ul { list-style: none }
li { display: inline-block }
</style><body>
<div class=a id=a></div>
<div id=box><span class=em id=em></span></div><div class=big id=big></div>
<span class=vw id=vw></span>
<span class=p id=pp data-x="x"></span>
<details id=det><summary>s</summary><div id=dc>content</div></details>
<ul id=ul><li id=li1>a</li><li id=li2>a</li></ul>
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	same := func(js string) bool {
		var ok bool
		p.Do(func(c *Context) {
			n := findByID(c.doc, "a")
			c.Evaluate(`document.body.offsetWidth`) // sheets parsed, styles settled
			before := c.cssStyleOf(n, "")
			c.Evaluate(js)
			ok = c.cssStyleOf(n, "") == before
		})
		return ok
	}
	// a class some selector names drops the subtree: the styles come back
	if !same(`document.body.className = 'unused'; document.body.offsetWidth`) {
		t.Error("style not reused after an unrelated class change")
	}
	// a class that changes the matched rules gives a new style
	if same(`document.body.className = 'on'; document.body.offsetWidth`) {
		t.Error("style reused although its rules changed")
	}
	cases := []struct{ src, want string }{
		{`a.offsetWidth`, "50"},
		{`document.body.className = ''; a.offsetWidth`, "20"},
		{`document.body.className = 'on'; a.offsetWidth`, "50"},
		{`document.body.className = 'unused'; a.offsetWidth`, "20"},
		// the style attribute is a declaration block of its own
		{`a.style.width = '30px'; a.offsetWidth`, "30"},
		{`a.removeAttribute('style'); a.offsetWidth`, "20"},
		// a CSSOM edit changes a block in place: no reuse
		{`document.styleSheets[0].cssRules[2].style.width = '70px'; a.offsetWidth`, "70"},
		{`document.styleSheets[0].cssRules[2].style.width = '20px'; a.offsetWidth`, "20"},
		{`getComputedStyle(a).paddingLeft`, "0px"},
		{`document.styleSheets[0].cssRules[2].style.paddingLeft = '7px'; getComputedStyle(a).paddingLeft`, "7px"},
		// moved under another parent: the inherited font size changes
		{`em.offsetWidth`, "32"},
		{`big.appendChild(em); em.offsetWidth`, "40"},
		{`box.appendChild(em); em.offsetWidth`, "32"},
		// generated content follows attributes and list positions
		{`pp.dataset.x = 'xxxxxxxx'; pp.offsetWidth > 30`, "true"},
		{`pp.dataset.x = ''; pp.offsetWidth`, "0"},
		{`li2.offsetWidth === li1.offsetWidth`, "true"},
		{`const w = li2.offsetWidth; for (let i = 0; i < 9; i++) ul.prepend(document.createElement('li')); li2.offsetWidth > w`, "true"},
		// the content of a closed <details> is not rendered
		{`dc.offsetHeight`, "0"},
		{`det.open = true; dc.offsetHeight > 0`, "true"},
		{`det.open = false; dc.offsetHeight`, "0"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
	// another viewport: no reuse of viewport-relative values
	if got := eval(t, p, `vw.offsetWidth === Math.round(innerWidth / 10) && getComputedStyle(vw).marginLeft === innerWidth / 100 + 'px'`); got != "true" {
		t.Errorf("vw: not 10vw wide or a 1vw margin")
	}
	p.SetViewport(800, 600)
	if got := eval(t, p, `document.body.className = 'x'; vw.offsetWidth + ' ' + getComputedStyle(vw).marginLeft`); got != "80 8px" {
		t.Errorf("after resize: vw width and margin = %q, want 80 8px", got)
	}
}

func findByID(n *html.Node, id string) *html.Node {
	if n.Type == html.ElementNode && attr(n, "id") == id {
		return n
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if e := findByID(ch, id); e != nil {
			return e
		}
	}
	return nil
}
