package browser

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// TestSiteCompat covers what www.blick.ch needed (found comparing it with
// Chrome through tools/pagecompare): the expected values are Chrome's.
func TestSiteCompat(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
		:root { --light: initial; --dark: ; }
		#sp { color: var(--light, #121010) var(--dark, #f5f5f5); background-color: var(--dark, #f5f5f5) var(--light, #e20000) }
		#g { display: grid; grid-template-areas: 'a b' }
		</style>
		<p id=sp></p>
		<div id=g>
		<div id=d1 style="grid-area: hdr"></div><div id=d2 style="grid-area: 1 / 2"></div><div id=d3></div>
		<div id=d4 style="grid-column: 2"></div><div id=d5 style="grid-column: a / b; grid-row: span 2 / 3"></div>
		<div id=d6 style="grid-area: a / b / c"></div><div id=d7 style="grid-area: 1 / 2 / 3 / 4"></div>
		<div id=d8 style="grid-row: foo 2"></div>
		</div>
		<picture><source media="(max-width: 10px)" srcset="https://example.test/small.png">
		<source srcset="https://example.test/big.png 1x, https://example.test/big2.png 2x"><img id=pic alt=""></picture>
		<div id=cb style="position:relative;width:600px;height:400px;padding:10px">
		<div id=r2 style="position:relative;right:5%;bottom:7px"></div>
		<div id=a2 style="position:absolute;right:15px;bottom:5px;width:50px;height:30px;margin:3px"></div>
		<div id=st style="position:sticky;top:0"></div>
		<div id=m1 style="width:200px;margin:0 auto"></div>
		<div id=g1 style="display:grid;grid-template-columns:100px 1fr 2fr;gap:10px;font:16px Arial"><div>a</div><div>b</div><div>c</div><div>d</div></div>
		<div id=g3 style="display:grid;grid-template-columns:[a] 100px [b] 1fr"></div>
		</div>`); err != nil {
		t.Fatal(err)
	}
	grid := func(id string) string {
		return `(() => { const c = getComputedStyle(` + id + `); return [c.gridArea, c.gridRow, c.gridColumn, c.gridRowStart, c.gridColumnStart, c.gridRowEnd, c.gridColumnEnd].join(' | ') })()`
	}
	cases := []struct{ src, want string }{
		// The "space toggle": an empty custom property substitutes nothing
		// (only the guaranteed-invalid value takes the fallback).
		{`getComputedStyle(sp).color`, "rgb(18, 16, 16)"},
		{`getComputedStyle(sp).backgroundColor`, "rgb(226, 0, 0)"},
		// Grid placement shorthands: a lone <custom-ident> fills the lines
		// left out, others are auto; serialized without the lines that
		// follow from the others.
		{grid("d1"), "hdr | hdr | hdr | hdr | hdr | hdr | hdr"},
		{grid("d2"), "1 / 2 | 1 | 2 | 1 | 2 | auto | auto"},
		{grid("d3"), "auto | auto | auto | auto | auto | auto | auto"},
		{grid("d4"), "auto / 2 | auto | 2 | auto | 2 | auto | auto"},
		{grid("d5"), "span 2 / a / 3 / b | span 2 / 3 | a / b | span 2 | a | 3 | b"},
		{grid("d6"), "a / b / c | a / c | b | a | b | c | b"},
		{grid("d7"), "1 / 2 / 3 / 4 | 1 / 3 | 2 / 4 | 1 | 2 | 3 | 4"},
		{grid("d8"), "2 foo | 2 foo | auto | 2 foo | auto | auto | auto"},
		// A <picture>'s img with neither src nor srcset uses its sources.
		{`pic.currentSrc`, "https://example.test/big.png"},
		// Chrome 159 computes flex-start and flex-end to flow-start and
		// flow-end, which it also accepts.
		{`sp.style.alignItems = 'safe flex-end'; sp.style.alignItems + ' / ' + getComputedStyle(sp).alignItems`, "safe flex-end / safe flow-end"},
		{`sp.style.cssText = 'display: flex; place-content: flex-start'; getComputedStyle(sp).justifyContent`, "flow-start"},
		{`CSS.supports('justify-self', 'unsafe flow-end')`, "true"},
		// Resolved values (getComputedStyle) are used values: the insets of
		// relatively, absolutely and fixed positioned boxes, auto margins
		// and the tracks of grid containers, implicit ones included.
		{`(() => { const c = getComputedStyle(r2); return [c.top, c.right, c.bottom, c.left].join(' ') })()`, "-7px 30px 7px -30px"},
		{`(() => { const c = getComputedStyle(a2); return [c.top, c.right, c.bottom, c.left].join(' ') })()`, "379px 15px 5px 549px"},
		{`(() => { const c = getComputedStyle(st); return [c.top, c.right].join(' ') })()`, "0px auto"},
		{`getComputedStyle(m1).marginLeft`, "200px"},
		{`(() => { const c = getComputedStyle(g1); return c.gridTemplateColumns + ' / ' + c.gridTemplateRows })()`, "100px 160px 320px / 18px 18px"},
		{`getComputedStyle(g3).gridTemplateColumns`, "[a] 100px [b] 500px"},
		// Intl: formatToParts types its parts; a few locales.
		{`JSON.stringify(new Intl.DateTimeFormat('en-GB', {timeZone: 'Europe/Zurich', year: 'numeric', month: 'numeric', day: 'numeric'}).formatToParts(new Date(Date.UTC(2026, 11, 5, 8))))`,
			`[{"type":"day","value":"05"},{"type":"literal","value":"/"},{"type":"month","value":"12"},{"type":"literal","value":"/"},{"type":"year","value":"2026"}]`},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleDateString('de-CH', {timeZone: 'Europe/Zurich'})`, "5.12.2026"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleString('de-CH', {timeZone: 'Europe/Zurich', dateStyle: 'long'})`, "5. Dezember 2026"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleDateString('fr-CH', {timeZone: 'Europe/Zurich'})`, "05.12.2026"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleTimeString('de', {timeZone: 'Europe/Zurich', hour: '2-digit', minute: '2-digit'})`, "09:07"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleString('en-US', {timeZone: 'Europe/Zurich', month: 'long', year: 'numeric'})`, "December 2026"},
		{`new Intl.DateTimeFormat('de', {timeZone: 'Europe/Zurich', dateStyle: 'medium'}).resolvedOptions().locale`, "de"},
		{`JSON.stringify(new Intl.NumberFormat('en-US', {style: 'currency', currency: 'USD'}).formatToParts(-1234.5).map(p => p.type))`,
			`["minusSign","currency","integer","group","integer","decimal","fraction"]`},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestLineClamp: a vertical -webkit-box with -webkit-line-clamp is a block
// container (display computes to flow-root) whose height ends after that
// many lines, counted through its block children (Chrome's values).
func TestLineClamp(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}
		.c{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;width:200px}</style>
		<div class=c id=c1>Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore.</div>
		<div class=c id=c2 style="padding:5px">Short text</div>
		<div class=c id=c3><span>Lorem ipsum dolor sit amet, consectetur adipiscing elit</span>, sed do eiusmod tempor</div>
		<div class=c id=c4 style="display:-webkit-inline-box">Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do</div>
		<div class=c id=c5><p style="margin:0">Para one is long enough to wrap around lines.</p><p style="margin:0">Para two</p></div>
		<div id=c6 style="display:-webkit-box;-webkit-line-clamp:2;width:200px">horizontal: no clamp</div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`getComputedStyle(c1).display`, "flow-root"},
		{`getComputedStyle(c4).display`, "inline-block"},
		{`getComputedStyle(c6).display`, "-webkit-box"},
		{`[c1, c2, c3, c4, c5].map(e => e.getBoundingClientRect().height).join(' ')`, "36 28 36 36 36"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestEmptyInlineRects: inline boxes on a line without content have no
// height; an inline split by a block spans the block; a <use> that
// references nothing has an empty box (Chrome's values).
func TestEmptyInlineRects(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}</style>
		<div id=a><span id=s1></span></div>
		<picture id=p><source id=s3 srcset="x.png"><img id=i style="display:block;width:50px;height:50px"></picture>
		<div id=c>text <source id=s4> more</div>
		<svg width=24 height=24><use id=u href="#nope"/></svg>
		<svg width=24 height=24><symbol id=sym viewBox="0 0 10 10"><rect width=10 height=10 /></symbol><use id=u2 href="#sym" width=24 height=24 /></svg>`); err != nil {
		t.Fatal(err)
	}
	const src = `["a","s1","p","s3","i","s4","u","u2"].map(id => {
		const r = document.getElementById(id).getBoundingClientRect();
		return id + " " + [r.x, r.y, r.width, r.height].map(v => Math.round(v * 10) / 10).join(",");
	}).join("; ")`
	want := "a 0,0,1920,0; s1 0,0,0,0; p 0,0,1920,50; s3 0,0,0,0; i 0,0,50,50; s4 30.2,50,0,17; u 0,68,0,0; u2 28.5,68,24,24"
	if got := eval(t, p, src); got != want {
		t.Errorf("rects:\n got %s\nwant %s", got, want)
	}
}

// TestViewportOverflow: the root's overflow, or the body's when the root's
// is visible, is the viewport's, and that element doesn't clip (neowin.net:
// body{height:100%;overflow-x:hidden} must not stop the page scrolling).
// Scripts scroll a hidden viewport; the wheel doesn't. Chrome's values.
func TestViewportOverflow(t *testing.T) {
	cases := []struct{ html, body, want string }{
		{"", "overflow-x:hidden", "sh=3000 | html visible | body hidden auto | y=300 | bst=0"},
		{"", "overflow:hidden", "sh=3000 | html visible | body hidden | y=300 | bst=0"},
		{"overflow:hidden", "", "sh=3000 | html hidden | body visible | y=300 | bst=0"},
		{"overflow:auto", "overflow:hidden", "sh=900 | html auto | body hidden | y=0 | bst=100"},
		{"overflow:clip", "overflow:auto", "sh=900 | html clip | body auto | y=0 | bst=100"},
		{"", "overflow:clip", "sh=3000 | html visible | body clip | y=300 | bst=0"},
	}
	for _, tc := range cases {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.SetContent(ctx, `<!DOCTYPE html><style>html{height:100%;`+tc.html+`} body{margin:0;height:100%;`+tc.body+`} #tall{height:3000px}</style><div id=tall></div>`); err != nil {
			t.Fatal(err)
		}
		cancel()
		p.SetViewport(800, 900)
		got := eval(t, p, `(() => {
			const h = document.documentElement, b = document.body;
			const r = ["sh=" + h.scrollHeight, "html " + getComputedStyle(h).overflow, "body " + getComputedStyle(b).overflow];
			scrollBy(0, 300); r.push("y=" + scrollY);
			b.scrollTop = 100; r.push("bst=" + b.scrollTop);
			return r.join(" | ");
		})()`)
		if got != tc.want {
			t.Errorf("html{%s} body{%s}:\n got %s\nwant %s", tc.html, tc.body, got, tc.want)
		}
	}
	// the wheel scrolls the viewport unless its overflow is hidden
	for _, tc := range []struct{ body, want string }{{"overflow-x:hidden", "200"}, {"overflow:hidden", "0"}} {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;`+tc.body+`} #tall{height:3000px}</style><div id=tall></div>`); err != nil {
			t.Fatal(err)
		}
		cancel()
		_ = p.Do(func(c *Context) { c.MouseEvent("mouseWheel", MouseInit{X: 100, Y: 100, DeltaY: 200}) })
		if got := eval(t, p, "String(scrollY)"); got != tc.want {
			t.Errorf("wheel with body{%s}: scrollY = %s, want %s", tc.body, got, tc.want)
		}
	}
}

// TestReplacedDefaults: Chrome's UA overflow of replaced elements and
// inline SVG (an <svg> shrinks as a flex item), the <svg> size attributes
// as CSS sizes, and the serialization of aspect-ratio.
func TestReplacedDefaults(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0}.f{display:flex;width:100px}</style>
		<div class=f><svg id=a width=200 height=20></svg></div>
		<div class=f><img id=b width=200 height=20 src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='200' height='20'/%3E"></div>
		<div class=f><svg id=c viewBox="0 0 200 20" style="height:20px"></svg></div>
		<div class=f><svg id=d width=200 height=20 style="overflow:visible"></svg></div>
		<div class=f><span>x</span><svg id=e width=200 height=20></svg></div>
		<video id=v></video><canvas id=cv></canvas><input id=i><button id=bt></button><div id=ar></div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`["a","b","c","d"].map(id => { const r = document.getElementById(id).getBoundingClientRect(); return r.width + "x" + r.height }).join(" ")`,
			"100x20 200x20 100x20 200x20"},
		{`getComputedStyle(a).width + " " + getComputedStyle(a).overflow + " " + getComputedStyle(a).overflowClipMargin`, "100px hidden content-box"},
		{`["b","v","cv","i","bt"].map(id => getComputedStyle(document.getElementById(id)).overflow).join(" ")`, "clip clip clip clip visible"},
		{`["1", "1/1", "auto 16/9", "1 / 2 auto", "2.5", "1 2", "-1"].map(v => { ar.style.aspectRatio = ""; ar.style.aspectRatio = v; return ar.style.aspectRatio || "-" }).join(", ")`,
			"1 / 1, 1 / 1, auto 16 / 9, auto 1 / 2, 2.5 / 1, -, -"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestAVIFSize: the natural size of an AVIF image comes from its largest
// ispe property, turned by irot.
func TestAVIFSize(t *testing.T) {
	box := func(typ string, body ...[]byte) []byte {
		var b []byte
		for _, x := range body {
			b = append(b, x...)
		}
		n := 8 + len(b)
		return append([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n), typ[0], typ[1], typ[2], typ[3]}, b...)
	}
	u32 := func(v int) []byte { return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)} }
	ispe := func(w, h int) []byte { return box("ispe", u32(0), u32(w), u32(h)) }
	ftyp := box("ftyp", []byte("avif"), u32(0), []byte("avifmif1"))
	file := func(props ...[]byte) []byte {
		return append(append([]byte{}, ftyp...), box("meta", u32(0), box("hdlr", u32(0), u32(0), []byte("pict")), box("iprp", box("ipco", props...)))...)
	}
	for _, tc := range []struct {
		b    []byte
		w, h int
	}{
		{file(ispe(2016, 1008)), 2016, 1008},
		{file(ispe(256, 128), ispe(2016, 1008)), 2016, 1008}, // a thumbnail first
		{file(ispe(300, 200), box("irot", []byte{1})), 200, 300},
	} {
		w, h, ok := imageSize(tc.b, "image/avif")
		if !ok || w != tc.w || h != tc.h {
			t.Errorf("imageSize = %d, %d, %v; want %d, %d", w, h, ok, tc.w, tc.h)
		}
	}
}

// TestContainerQueries: cq* units and @container rules read the size of
// the element's query container (digitec.ch sizes its cards with
// round(up, 50cqw - 24.5px, 1px)), also after a script resizes it.
// Chrome's values.
func TestContainerQueries(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.SetViewport(1440, 900)
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}
		.c{container-type:inline-size;width:400px}
		.c2{container:card / inline-size;width:250px}
		.s{container-type:size;width:300px;height:120px}
		.u{height:round(up, 50cqw - 24.5px, 1px)}
		.h{height:10cqh;width:50cqmin}
		.q{color:red}
		@container (min-width: 300px) { .q{color:green} }
		@container card (width < 300px) { .q{background:rgb(0, 0, 255)} }
		@container (inline-size > 350px) { .q{font-size:20px} }
		@container (orientation: landscape) { .q{text-decoration:underline} }
		@container (min-width: 100px) { @container (max-width: 500px) { .nest{color:rgb(1, 2, 3)} } }
		</style>
		<div class=c id=c1><div class=u id=u1></div><span class=q id=q1>a</span><span class=nest id=n1>n</span></div>
		<div class=c2><div class=u id=u2></div><span class=q id=q2>b</span></div>
		<div class=s><div class=h id=h1></div><span class=q id=q3>c</span></div>
		<div class=u id=u3></div><span class=q id=q4>d</span>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`["u1","u2","u3","h1"].map(id => { const r = document.getElementById(id).getBoundingClientRect(); return r.width + "x" + r.height }).join(" ")`,
			"400x176 250x101 1440x696 60x12"},
		{`["q1","q2","q3","q4","n1"].map(id => { const c = getComputedStyle(document.getElementById(id)); return [c.color, c.backgroundColor, c.fontSize, c.textDecorationLine].join(",") }).join("; ")`,
			"rgb(0, 128, 0),rgba(0, 0, 0, 0),20px,none; rgb(255, 0, 0),rgb(0, 0, 255),16px,none; " +
				"rgb(0, 128, 0),rgba(0, 0, 0, 0),16px,underline; rgb(255, 0, 0),rgba(0, 0, 0, 0),16px,none; rgb(1, 2, 3),rgba(0, 0, 0, 0),16px,none"},
		{`(() => { c1.style.width = "200px"; const r = [getComputedStyle(q1).color, u1.getBoundingClientRect().height];
			c1.style.width = "600px"; r.push(u1.getBoundingClientRect().height, getComputedStyle(q1).color); return r.join(" ") })()`,
			"rgb(255, 0, 0) 76 276 rgb(0, 128, 0)"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}

// TestIntrinsicSizes: an image with a percentage height in a fixed-height
// box is as wide as its ratio makes it (watson.ch's logo, a flex item);
// spaces before the end of an inline box still hang at the end of an
// inline-block's line; ::before and ::after compute like children.
// Chrome's values.
func TestIntrinsicSizes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:14px Arial} li{display:inline-block}
		.a li::after{content:" | ";margin-right:3px} .f{display:flex} .g{display:grid}
		.f::before,.g::after{content:"x"} .ab::before{content:"y";position:absolute}</style>
		<div class=f style="height:48px"><a id=logo style="display:block;height:28px"><img style="height:100%;width:auto;max-width:100%;display:block"
			width=610 height=164 src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='610' height='164'/%3E"></a></div>
		<ul class=a><li id=a1>Auto</li></ul>
		<ul><li id=d1>Auto<span> | </span></li></ul>
		<ul><li id=e1>Auto | </li></ul>
		<div class=g id=g></div><div class=ab id=ab></div><div id=e></div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`logo.getBoundingClientRect().width.toFixed(1)`, "104.1"},
		{`[a1, d1, e1].map(e => e.getBoundingClientRect().width.toFixed(1)).join(" ")`, "39.3 36.3 36.3"},
		{`[[logo.parentElement, "::before"], [g, "::after"], [ab, "::before"], [e, "::before"], [e, ""]].map(([n, ps]) => {
			const c = getComputedStyle(n, ps); return c.display + "/" + c.content }).join(" ")`,
			`block/"x" block/"x" block/"y" inline/none block/normal`},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestLogicalBorders: the logical border shorthands Tailwind v4 emits
// (watson.ch: border-inline-width in a media query) and border widths
// that default to medium. Chrome's values.
func TestLogicalBorders(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
		.a{border-style:solid;border-inline-width:0}
		@media (width >= 768px){.a{border-inline-width:1rem}}
		</style><div class=a id=a></div><div id=d></div>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `getComputedStyle(a).borderLeftWidth + " " + getComputedStyle(a).borderRightWidth + " " + getComputedStyle(a).borderTopWidth`); got != "16px 16px 3px" {
		t.Errorf("media border-inline-width: %s", got)
	}
	cases := map[string]string{
		"border-style:solid":                "3px,3px,3px,3px,solid,solid,solid,rgb(0, 0, 0),rgb(0, 0, 0),rgb(0, 0, 0)",
		"border-inline:1rem solid":          "0px,16px,0px,16px,none,solid,solid,rgb(0, 0, 0),rgb(0, 0, 0),rgb(0, 0, 0)",
		"border-block:2px dashed red":       "2px,0px,2px,0px,dashed,none,none,rgb(0, 0, 0),rgb(0, 0, 0),rgb(255, 0, 0)",
		"border-inline-start:1rem solid":    "0px,0px,0px,16px,none,none,solid,rgb(0, 0, 0),rgb(0, 0, 0),rgb(0, 0, 0)",
		"border-inline-end:4px dotted blue": "0px,4px,0px,0px,none,dotted,none,rgb(0, 0, 0),rgb(0, 0, 255),rgb(0, 0, 0)",
		"border-inline-width:1rem 2px;border-inline-style:dashed dotted;border-inline-color:red blue": "0px,2px,0px,16px,none,dotted,dashed,rgb(255, 0, 0),rgb(0, 0, 255),rgb(0, 0, 0)",
	}
	for css, want := range cases {
		got := eval(t, p, `(() => { d.style.cssText = `+strconv.Quote(css)+`; const c = getComputedStyle(d);
			return [c.borderTopWidth, c.borderRightWidth, c.borderBottomWidth, c.borderLeftWidth, c.borderTopStyle, c.borderRightStyle,
				c.borderLeftStyle, c.borderLeftColor, c.borderRightColor, c.borderTopColor].join(",") })()`)
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", css, got, want)
		}
	}
}
