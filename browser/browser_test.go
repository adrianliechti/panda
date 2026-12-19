package browser

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestPage(t *testing.T) (*Browser, *Page) {
	t.Helper()
	b := New(Options{})
	t.Cleanup(b.Close)
	return b, b.NewPage()
}

func eval(t *testing.T, p *Page, src string) string {
	t.Helper()
	var out string
	err := p.Do(func(c *Context) {
		v, err := c.Evaluate(src)
		if err != nil {
			out = "ERR: " + err.Error()
			return
		}
		out = v.String()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBasicDOM(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	html := `<!DOCTYPE html><html><head><title>Hi</title></head><body>
<div id="a" class="x y">hello <b>world</b></div>
<ul><li>1</li><li>2</li><li>3</li></ul>
<script>(async () => { let s = 0; for await (const x of (async function*(){ yield 1; yield 2 })()) s += x; window.agen = s })()</script>
<button id=btn onclick="window.clicked = (window.clicked||0) + 1">b</button>
<script>
const mo = new MutationObserver(recs => { window.mo = recs[0].type + ':' + recs[0].addedNodes.length });
mo.observe(document.body, {childList: true});
document.body.appendChild(document.createElement('span'));
document.getElementById('btn').click();
</script>
<script>document.getElementById('a').dataset.ok = 'yes'; window.sum = [...document.querySelectorAll('li')].map(l => +l.textContent).reduce((a,b)=>a+b)</script>
</body></html>`
	if err := p.SetContent(ctx, html); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		`document.title`: "Hi",
		`sum`:            "6",
		`document.querySelector('#a').dataset.ok`:              "yes",
		`document.querySelector('#a').classList.contains('y')`: "true",
		`document.querySelector('b').textContent`:              "world",
		`new URL('../x?a=1#h', 'https://e.com/a/b/c').href`:    "https://e.com/a/x?a=1#h",
		`typeof fetch`:        "function",
		`document.readyState`: "complete",
		`(() => { const d = document.createElement('p'); d.innerHTML = '<i>x</i>'; document.body.append(d); return document.body.lastElementChild.outerHTML })()`: "<p><i>x</i></p>",
		`JSON.stringify(structuredClone({a:[1,{b:2}]}))`: `{"a":[1,{"b":2}]}`,
		`window.agen`:    "3",
		`window.mo`:      "childList:1",
		`window.clicked`: "1",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

func TestNavigateHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "vis", Value: "2"})
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<html><body><div id=out></div><script src="/app.js"></script></body></html>`))
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			w.Write([]byte(`fetch('/data').then(r => r.json()).then(d => { document.getElementById('out').textContent = d.msg })`))
		case "/data":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"msg":"loaded"}`))
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.getElementById('out').textContent`); got != "loaded" {
		t.Errorf("out = %q", got)
	}
	if got := eval(t, p, `document.cookie`); got != "vis=2" {
		t.Errorf("cookie = %q", got)
	}
	h := p.HTML()
	if !strings.Contains(h, "loaded") {
		t.Errorf("html = %s", h)
	}
}

func TestFormsAndInput(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<form id=f action="/submit"><input name=q id=q required><select name=s><option>a<option selected>b</select>
<input type=checkbox name=c id=c><textarea name=t>x</textarea></form>
<script>window.log = []; document.getElementById('q').addEventListener('input', e => log.push(e.target.value))</script>`)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) {
		q, _ := c.QuerySelector(c.Document(), "#q")
		c.Focus(q)
		c.InsertText("hi")
		cb, _ := c.QuerySelector(c.Document(), "#c")
		c.Click(cb)
	})
	cases := map[string]string{
		`document.getElementById('q').value`:                        "hi",
		`log.join(",")`:                                             "hi",
		`document.getElementById('c').checked`:                      "true",
		`[...new FormData(document.getElementById('f'))].join('|')`: "q,hi|s,b|c,on|t,x",
		`document.getElementById('f').checkValidity()`:              "true",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
	if got := eval(t, p, `(document.getElementById('q').value = '', document.getElementById('f').checkValidity())`); got != "false" {
		t.Errorf("validity after clearing = %q", got)
	}
}

func TestTimersAndLoad(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<script>
window.order = [];
document.addEventListener('DOMContentLoaded', () => order.push('dcl'));
window.addEventListener('load', () => order.push('load'));
setTimeout(() => order.push('t0'), 0);
setTimeout(() => order.push('t50'), 50);
Promise.resolve().then(() => order.push('micro'));
order.push('sync');
</script>`)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	got := eval(t, p, `order.join(',')`)
	if !strings.HasPrefix(got, "sync,micro,dcl") || !strings.Contains(got, "t50") || !strings.Contains(got, "load") {
		t.Errorf("order = %q", got)
	}
}

func TestModulesTLA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<script type=module>
import { dep, later } from './dep.js';
import * as ns from './dep.js';
const v = await new Promise(r => setTimeout(() => r(dep + 1), 5));
const dyn = await import('./dyn.js');
window.result = [v, ns.dep, dyn.default, later(), ` + "`${'import('}x`" + `].join(',');
</script>`))
		case "/dep.js":
			w.Write([]byte(`export const dep = 41; export function later() { return 'L' }`))
		case "/dyn.js":
			w.Write([]byte(`await null; export default 'D';`))
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `window.result`); got != "42,41,D,L,import(x" {
		t.Errorf("result = %q", got)
	}
}

// Fragments scroll to what they name (HTML "scroll to the fragment"): a
// URL loaded with one, a clicked link, location.hash, <a name>, and "#"
// back to the top; href="#" resolves without the current fragment.
func TestScrollToFragment(t *testing.T) {
	page := `<!DOCTYPE html><body style="margin:0">
		<a id=go href="#target">go</a> <a id=up href="#">up</a> <a id=named href="#old">named</a> <a id=enc href="#caf%C3%A9">enc</a>
		<div style="height:3000px"></div><h2 id=target style="margin:0;height:20px">T</h2>
		<div style="height:1000px"></div><a name=old>N</a>
		<div style="height:1000px"></div><p id="café" style="margin:0">C</p>
		<div style="height:3000px"></div></body>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(page))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/#target"); err != nil {
		t.Fatal(err)
	}
	near := func(what, src string, want float64) {
		t.Helper()
		got := eval(t, p, src)
		var f float64
		if _, err := fmt.Sscan(got, &f); err != nil || math.Abs(f-want) > 1 {
			t.Errorf("%s: %s = %s, want %g", what, src, got, want)
		}
	}
	// the indicated element is at the top of the viewport
	atTop := func(what, sel string) {
		t.Helper()
		near(what, `scrollY > 2000 ? document.querySelector(`+"`"+sel+"`"+`).getBoundingClientRect().top : 'not scrolled: ' + scrollY`, 0)
	}
	atTop("loaded with #target", "#target")
	if got := eval(t, p, `document.querySelector(':target')?.id`); got != "target" {
		t.Errorf(":target after load = %q", got)
	}
	if got := eval(t, p, `up.href.endsWith('/#') + ' ' + document.createElement('a').href`); got != "true " {
		t.Errorf(`href="#" and no href: %q`, got)
	}
	eval(t, p, `up.click()`)
	near(`clicked href="#"`, `scrollY`, 0)
	eval(t, p, `go.click()`)
	atTop(`clicked href="#target"`, "#target")
	eval(t, p, `named.click()`)
	atTop(`<a name>`, "a[name=old]")
	eval(t, p, `scrollTo(0, 0); location.hash = 'target'`)
	atTop(`location.hash`, "#target")
	eval(t, p, `enc.click()`)
	atTop(`percent-encoded fragment`, "p")
	eval(t, p, `scrollTo(0, 100); location.hash = 'nowhere'`)
	near(`an unknown fragment leaves the scroll`, `scrollY`, 100)
}
