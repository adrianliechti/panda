package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// cssBenchPage is a page with about 3000 elements and 3000 style rules:
// classes, descendant and child selectors, sibling and structural
// selectors, media queries and display rules.
func cssBenchPage() string {
	var sb strings.Builder
	sb.WriteString("<!DOCTYPE html><html><head><style>\n")
	for i := 0; i < 3000; i++ {
		switch i % 10 {
		case 0:
			fmt.Fprintf(&sb, ".c%d { color: rgb(%d, 0, 0); margin: %dpx; }\n", i%400, i%255, i%9)
		case 1:
			fmt.Fprintf(&sb, ".sec%d .c%d span { padding: %dpx; }\n", i%30, i%400, i%7)
		case 2:
			fmt.Fprintf(&sb, "div.c%d > p.k%d { font-weight: bold; }\n", i%400, i%7)
		case 3:
			fmt.Fprintf(&sb, "@media (min-width: %dpx) { .c%d { display: block; } }\n", 300+i%900, i%400)
		case 4:
			fmt.Fprintf(&sb, ".c%d:hover a, .c%d:focus-within a { text-decoration: underline; }\n", i%400, i%400)
		case 5:
			fmt.Fprintf(&sb, ".c%d + .c%d { border-top: 1px solid red; }\n", i%400, (i+1)%400)
		case 6:
			fmt.Fprintf(&sb, "ul.l%d li:nth-child(2n+1) { background: #eee; }\n", i%50)
		case 7:
			fmt.Fprintf(&sb, ".hide%d, .sec%d .x%d { display: none; }\n", i%300, i%30, i%300)
		case 8:
			fmt.Fprintf(&sb, "#id%d .c%d b { font-style: italic; }\n", i%500, i%400)
		case 9:
			fmt.Fprintf(&sb, "[data-k=\"%d\"] i:not(.c%d) { opacity: .5; }\n", i%100, i%400)
		}
	}
	sb.WriteString("</style></head><body>\n")
	for s := 0; s < 30; s++ {
		fmt.Fprintf(&sb, "<section class=\"sec%d\" id=\"id%d\">\n", s, s)
		for i := 0; i < 20; i++ {
			k := s*20 + i
			fmt.Fprintf(&sb, "<div class=\"c%d row\" data-k=\"%d\"><p class=\"k%d\">para <span>s</span> <b>b</b> <i>i</i> <a href=\"#\">a</a></p>", k%400, k%100, k%7)
			if i%5 == 0 {
				fmt.Fprintf(&sb, "<ul class=\"l%d\"><li>1</li><li>2</li><li>3</li></ul>", k%50)
			}
			sb.WriteString("</div>\n")
		}
		sb.WriteString("</section>\n")
	}
	sb.WriteString("<div id=\"target\"></div></body></html>")
	return sb.String()
}

const cssBenchScript = `(() => {
	const target = document.getElementById('target');
	const probe = document.querySelector('.sec7 .row:nth-child(5) span');
	let sum = 0;
	for (let i = 0; i < 500; i++) {
		const d = document.createElement('div');
		d.className = 'c' + (i % 400) + ' row';
		d.textContent = 'x';
		target.appendChild(d);
		sum += d.offsetWidth + probe.offsetWidth;
		sum += getComputedStyle(d).display.length;
	}
	return sum;
})()`

const cssBenchRectScript = `(() => {
	const target = document.getElementById('target');
	let sum = 0;
	for (let i = 0; i < 100; i++) {
		const d = document.createElement('div');
		d.className = 'c' + (i % 400);
		target.appendChild(d);
		sum += d.getBoundingClientRect().top;
	}
	return sum;
})()`

func benchCSSScript(b *testing.B, script string) {
	page := cssBenchPage()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		br := New(Options{})
		p := br.NewPage()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if err := p.SetContent(ctx, page); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		err := p.Do(func(c *Context) {
			if _, err := c.Evaluate(script); err != nil {
				b.Error(err)
			}
		})
		b.StopTimer()
		cancel()
		br.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCSSMutateRead interleaves DOM insertions with offsetWidth and
// getComputedStyle reads (500 iterations).
func BenchmarkCSSMutateRead(b *testing.B) { benchCSSScript(b, cssBenchScript) }

// BenchmarkCSSMutateRect interleaves insertions with getBoundingClientRect
// (100 iterations), which needs the position of every rendered element.
func BenchmarkCSSMutateRect(b *testing.B) { benchCSSScript(b, cssBenchRectScript) }

func TestCSSStyleInvalidation(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
.a + .b { display: none }
ul li:first-child { color: red }
.p .q { visibility: hidden }
div:empty { display: inline }
.h:has(.z) { display: flex }
[data-x=on] span { display: none }
#ul2 li:last-child { color: red }
.s:has(+ .t) { display: flex }
.m .n { color: blue }
</style><body>
<div class=a id=a></div><div class=b id=b>b</div>
<ul id=ul><li id=l1>1</li><li id=l2>2</li></ul>
<div id=p class=p><span class=q id=q>q</span></div>
<div id=e></div>
<div class=h id=h><i></i></div>
<div id=dx><span id=sx>s</span></div>
<ul id=ul2><li id=m1>1</li><li id=m2>2</li></ul>
<div class=s id=s1>s</div><div id=t1>t</div>
<div class=m id=mm>m</div><div id=nn class=n>n</div>
<div id=host></div>
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`getComputedStyle(b).display`, "none"},
		{`a.className = ''; getComputedStyle(b).display`, "block"},
		{`a.className = 'a'; getComputedStyle(b).display`, "none"},
		{`b.before(document.createElement('p')); getComputedStyle(b).display`, "block"},
		{`getComputedStyle(l1).color`, "rgb(255, 0, 0)"},
		{`ul.prepend(document.createElement('li')); getComputedStyle(l1).color`, "rgb(0, 0, 0)"},
		{`getComputedStyle(q).visibility`, "hidden"},
		{`p.className = 'x'; getComputedStyle(q).visibility`, "visible"},
		{`p.className = 'p'; getComputedStyle(q).visibility`, "hidden"},
		{`getComputedStyle(e).display`, "inline"},
		{`e.textContent = 'x'; getComputedStyle(e).display`, "block"},
		{`e.firstChild.remove(); getComputedStyle(e).display`, "inline"},
		{`getComputedStyle(h).display`, "block"},
		{`h.firstChild.className = 'z'; getComputedStyle(h).display`, "flex"},
		{`getComputedStyle(sx).display + (sx.offsetWidth > 0)`, "inlinetrue"},
		{`dx.dataset.x = 'on'; getComputedStyle(sx).display + sx.offsetWidth`, "none0"},
		{`dx.style.display = 'none'; dx.removeAttribute('data-x'); getComputedStyle(sx).display + sx.offsetWidth`, "inline0"},
		{`dx.style.display = ''; sx.offsetWidth > 0`, "true"},
		{`getComputedStyle(m2).color`, "rgb(255, 0, 0)"},
		{`ul2.append(document.createElement('li')); getComputedStyle(m2).color`, "rgb(0, 0, 0)"},
		{`getComputedStyle(s1).display`, "block"},
		{`t1.className = 't'; getComputedStyle(s1).display`, "flex"},
		{`t1.className = ''; getComputedStyle(s1).display`, "block"},
		{`getComputedStyle(nn).color`, "rgb(0, 0, 0)"},
		{`mm.append(nn); getComputedStyle(nn).color`, "rgb(0, 0, 255)"},
		{`document.body.append(nn); getComputedStyle(nn).color`, "rgb(0, 0, 0)"},
		{`(() => { const st = document.createElement('style'); st.id = 'late'; st.textContent = '#nn { color: rgb(1, 2, 3) }'; document.head.append(st); return getComputedStyle(nn).color })()`, "rgb(1, 2, 3)"},
		{`late.textContent = '#nn { color: rgb(4, 5, 6) }'; getComputedStyle(nn).color`, "rgb(4, 5, 6)"},
		{`late.media = 'print'; getComputedStyle(nn).color`, "rgb(0, 0, 0)"},
		{`late.remove(); getComputedStyle(nn).color`, "rgb(0, 0, 0)"},
		{`(() => { const sh = new CSSStyleSheet(); sh.replaceSync('#nn { color: rgb(7, 8, 9) }'); document.adoptedStyleSheets = [sh]; return getComputedStyle(nn).color })()`, "rgb(7, 8, 9)"},
		{`document.adoptedStyleSheets = []; getComputedStyle(nn).color`, "rgb(0, 0, 0)"},
		{`(() => { const r = host.attachShadow({mode: 'open'}); r.innerHTML = '<style>:host(.on) b { display: none } b { color: rgb(9, 9, 9) }</style><b id=sb>b</b><slot></slot>'; host.innerHTML = '<i id=si>i</i>'; return getComputedStyle(r.getElementById('sb')).display + ' ' + getComputedStyle(r.getElementById('sb')).color })()`, "inline rgb(9, 9, 9)"},
		{`host.className = 'on'; getComputedStyle(host.shadowRoot.getElementById('sb')).display`, "none"},
		{`host.className = ''; getComputedStyle(host.shadowRoot.getElementById('sb')).display`, "inline"},
		{`host.shadowRoot.querySelector('style').textContent += ' slot { color: rgb(3, 3, 3) }'; getComputedStyle(si).color`, "rgb(3, 3, 3)"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}
