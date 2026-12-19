package browser

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestIncrementalLayoutRandom applies random changes to a page with most
// of what layout supports, and checks that each incremental layout is the
// layout computed anew (lyCheck): class toggles that change display,
// positioning, floats, sizes, fonts, generated content and paint-only
// properties; text edits; insertions, removals and moves; attributes that
// layout reads; control values; element scrolling.
func TestIncrementalLayoutRandom(t *testing.T) {
	seeds := 24
	if testing.Short() {
		seeds = 4
	}
	if n, err := strconv.Atoi(os.Getenv("SCOUT_INCR_SEEDS")); err == nil {
		seeds = n // a longer search
	}
	for seed := 1; seed <= seeds; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { incrementalRandom(t, seed, 120) })
	}
}

const incrRandomPage = `<!DOCTYPE html><html><head><style>
body { font: 14px Arial; margin: 8px; width: 700px }
.flex { display: flex; gap: 3px; align-items: baseline }
.grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 2px }
.ib { display: inline-block; vertical-align: middle }
.blk { display: block }
.none { display: none }
.contents { display: contents }
.abs { position: absolute; top: 5px; left: 7px }
.absauto { position: absolute }
.rel { position: relative; top: 3px }
.sticky { position: sticky; top: 0 }
.fixed { position: fixed; bottom: 0; right: 0 }
.fl { float: left; width: 40px }
.fr { float: right }
.clr { clear: both }
.w { width: 120px }
.wp { width: 50% }
.h { height: 30px }
.hp { height: 50% }
.pad { padding: 4px 6px }
.mar { margin: 10px 0 }
.mneg { margin-top: -5px }
.big { font-size: 22px }
.lh { line-height: 2 }
.nowrap { white-space: nowrap }
.pre { white-space: pre }
.ovh { overflow: hidden }
.ova { overflow: auto; max-height: 40px }
.ell { text-overflow: ellipsis; overflow: hidden; white-space: nowrap; width: 60px }
.grow { flex-grow: 1 }
.center { text-align: center }
.col { flex-direction: column }
.wrap { flex-wrap: wrap }
.red { color: red; background: #fee }
.vis { visibility: hidden }
.op { opacity: .5 }
.tf { transform: rotate(5deg) }
.bef::before { content: "[" attr(data-x) "]" }
.aft::after { content: counter(list-item) "!"; display: block }
.cnt::before { content: counter(list-item) ". " }
.li { display: list-item; list-style: decimal inside }
.outside { list-style-position: outside }
.ratio { aspect-ratio: 2; width: 50px }
.minc { width: min-content }
.maxc { width: max-content }
.bb { box-sizing: border-box; border: 3px solid }
.span2 { grid-column: span 2 }
.ord { order: -1 }
.vam { vertical-align: middle }
.vat { vertical-align: top }
.legacy { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden }
.cq { container-type: inline-size }
@container (min-width: 200px) { .cqc { font-weight: bold; padding-left: 5px } }
.par > * { margin: 2px }
.par:hover { padding: 1px }
section > p:first-child { margin-top: 0 }
li:nth-child(odd) { background: #f4f4f4 }
</style></head><body>
<header class="sticky">Header <a href="#">link</a></header>
<section id="s1" class="par"><p>Paragraph with <b>bold</b>, <i>italic</i> and <a href="#">a link</a> that wraps around the
line at some point because it is long enough to do so in this column.</p><p class="bef" data-x="x">Second <span>span <em>em</em></span> text<br>after break</p></section>
<ol start="3"><li>one</li><li value="7">two</li><li>three <ul><li>nested</li><li>nested 2</li></ul></li></ol>
<div class="flex"><div>flex 1</div><div class="grow">flex 2 <span>inner</span></div><span>three</span> loose text <div class="ib">ib</div></div>
<div class="grid"><div>g1</div><div class="span2">g2</div><div>g3</div><div>g4</div><p>g5</p></div>
<table border="1"><tr><td>a</td><td colspan="2">b</td></tr><tr><td>c</td><td>d</td><td>e <div>block in cell</div></td></tr></table>
<div class="rel" style="height: 60px"><div class="abs">absolute</div><span class="absauto">abs auto</span><div class="fl">float</div>text next to a float that wraps around it for a while</div>
<details open><summary>Summary</summary><div>details content</div></details>
<div class="ova"><p>scroll 1</p><p>scroll 2</p><p>scroll 3</p><p>scroll 4</p></div>
<form><input value="input"> <select><option>a</option><option>bb</option></select> <textarea>text area</textarea> <button>Button</button> <input type="checkbox"></form>
<div id="host"><span slot="a">slotted a</span><span>default slot</span></div>
<p><span class="ib w">inline block with text</span> <img width="30" height="20" alt=""> <span class="contents">contents <b>child</b></span></p>
<div class="cq"><div class="cqc">container query</div></div>
<pre>pre
  formatted</pre>
<div class="legacy">legacy box line one and some more text to clamp in two lines of a narrow box</div>
<footer>Footer</footer>
</body></html>`

const incrRandomScript = `(() => {
let state = SEED >>> 0;
const rnd = () => { state |= 0; state = state + 0x6D2B79F5 | 0; let t = Math.imul(state ^ state >>> 15, 1 | state);
  t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t; return ((t ^ t >>> 14) >>> 0) / 4294967296; };
const pick = a => a[Math.floor(rnd() * a.length)];
const classes = ['flex','grid','ib','blk','none','contents','abs','absauto','rel','sticky','fixed','fl','fr','clr','w','wp','h','hp',
  'pad','mar','mneg','big','lh','nowrap','pre','ovh','ova','ell','grow','center','col','wrap','red','vis','op','tf','bef','aft','cnt',
  'li','outside','ratio','minc','maxc','bb','span2','ord','vam','vat','legacy','cq','cqc','par'];
const tags = ['div','span','p','b','a','li','section','em','button'];
const words = ['a','word','some longer words','x','text that is long enough to wrap in a narrow box','', ' ', '\n'];
const host = document.getElementById('host');
if (!host.shadowRoot) {
  const r = host.attachShadow({mode: 'open'});
  r.innerHTML = '<style>:host { display: block; border: 1px solid } .in { padding: 2px }</style><div class="in">shadow <slot name="a"></slot> | <slot></slot></div>';
}
const els = () => [...document.body.querySelectorAll('*')].filter(e => e.tagName != 'SCRIPT' && e.tagName != 'STYLE' && e.tagName != 'OPTION');
const texts = () => { const out = []; const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT); while (w.nextNode()) out.push(w.currentNode); return out };
const make = () => { const e = document.createElement(pick(tags)); if (rnd() < .5) e.className = pick(classes); e.textContent = pick(words);
  if (rnd() < .3) { const k = document.createElement(pick(tags)); k.textContent = pick(words); e.appendChild(k) } return e };
const ops = [
  () => { const e = pick(els()), c = pick(classes); e.classList.toggle(c); return 'toggle ' + c + ' on ' + e.tagName },
  () => { const e = pick(els()), c = pick(classes); e.classList.toggle(c); return 'toggle ' + c + ' on ' + e.tagName },
  () => { const t = pick(texts()); if (!t) return 'no text'; t.data = pick(words); return 'text of ' + (t.parentNode && t.parentNode.nodeName) },
  () => { const p = pick(els()); if (['INPUT','TEXTAREA','SELECT','IMG','BR'].includes(p.tagName)) return 'skip';
    const e = make(); const ref = rnd() < .5 ? null : pick([...p.childNodes, null]); p.insertBefore(e, ref); return 'insert ' + e.tagName + ' in ' + p.tagName },
  () => { const e = pick(els()); if (e.id == 'host' || e.tagName == 'HEADER') return 'skip'; e.remove(); return 'remove ' + e.tagName },
  () => { const e = pick(els()), p = pick(els()); if (e.contains(p) || ['INPUT','TEXTAREA','SELECT','IMG','BR'].includes(p.tagName)) return 'skip';
    p.appendChild(e); return 'move ' + e.tagName + ' to ' + p.tagName },
  () => { const e = pick(els()); const a = pick(['value','start','reversed','colspan','open','hidden','data-x','style','slot']);
    switch (a) {
    case 'reversed': case 'open': case 'hidden': e.toggleAttribute(a); break;
    case 'style': e.setAttribute('style', pick(['width: 80px', 'padding: 3px', 'display: inline', 'color: blue', 'margin-left: 4px', ''])); break;
    case 'slot': e.setAttribute('slot', pick(['a', 'b', ''])); break;
    default: e.setAttribute(a, String(Math.floor(rnd() * 4) + 1)) }
    return 'attr ' + a + ' on ' + e.tagName },
  () => { const f = document.querySelector('input'); if (f) f.value = pick(words); const s = document.querySelector('select'); if (s) s.selectedIndex = Math.floor(rnd() * 2);
    const ta = document.querySelector('textarea'); if (ta) ta.value = pick(words); const cb = document.querySelector('input[type=checkbox]'); if (cb) cb.checked = !cb.checked; return 'controls' },
  () => { const e = pick([...document.querySelectorAll('.ova, .ovh')]); if (!e) return 'no scroller'; e.scrollTop += 7; e.scrollLeft += 3; return 'scroll ' + e.tagName },
  () => { const e = pick(els()); if (['INPUT','TEXTAREA','SELECT','IMG','BR'].includes(e.tagName) || e.id == 'host') return 'skip';
    e.innerHTML = pick(['<b>bold</b> text', '<div class="ib">x</div><div>y</div>', '<li>i1</li><li>i2</li>', 'plain', '<span class="fl">f</span>after']); return 'innerHTML of ' + e.tagName },
  () => { const st = document.createElement('style'); st.textContent = pick(rules); document.head.appendChild(st); return 'add style' },
  () => { const ss = document.querySelectorAll('head style'); if (ss.length < 2) return 'skip'; const st = ss[ss.length - 1];
    if (rnd() < .5) { st.remove(); return 'remove style' } st.textContent = pick(rules); return 'style text' },
  () => { const sh = document.styleSheets[document.styleSheets.length - 1]; sh.insertRule(pick(rules), sh.cssRules.length); return 'insertRule' },
];
const rules = ['.par { font-size: 18px }', 'p { margin: 3px 0 }', 'li { padding-left: 4px }', 'div { line-height: 1.5 }', '.flex > * { flex: 1 }',
  'b { display: block }', 'td { padding: 5px }', 'span { color: green }', '* { box-sizing: border-box }', 'section { display: flex }',
  'a::after { content: " >" }', 'em { float: right }', 'p:first-child { color: blue }', 'ol { padding: 0 }'];
window.step = () => { const d = pick(ops)(); document.body.offsetHeight; const e = pick(els()); if (e) e.getBoundingClientRect(); return d };
})()`

func incrementalRandom(t *testing.T, seed, n int) {
	var failed string
	lyVerify, lyVerifyFailed = true, func(d string) {
		if failed == "" {
			failed = d
		}
	}
	defer func() { lyVerify, lyVerifyFailed = false, nil }()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, incrRandomPage); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, strings.Replace(incrRandomScript, "SEED", fmt.Sprint(seed*7919), 1)+`; document.body.offsetHeight > 0`); got != "true" {
		t.Fatal(got)
	}
	var log []string
	for i := 0; i < n; i++ {
		d := eval(t, p, `step()`)
		log = append(log, d)
		if strings.HasPrefix(d, "ERR") {
			t.Fatalf("step %d: %s", i, d)
		}
		if failed != "" {
			if len(log) > 8 && !testing.Verbose() {
				log = log[len(log)-8:]
			}
			t.Fatalf("seed %d step %d (%s): incremental layout differs: %s\nlast steps: %s", seed, i, d, failed, strings.Join(log, "; "))
		}
	}
}
