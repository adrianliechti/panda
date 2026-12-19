package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Relayout benchmarks: one small change, then a geometry read, as scripts
// interleave them. A layout that does work in proportion to the document
// for each change shows here.

// relayoutAppPage is an application-like page: 2000 flex rows of three
// cells, a grid and a table (about 9000 elements).
func relayoutAppPage() string {
	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html><head><style>
body { font: 14px Arial; margin: 8px }
.row { display: flex; gap: 4px; padding: 2px; border-bottom: 1px solid #ddd }
.row:nth-child(odd) { background: #f8f8f8 }
.cell { flex: 1; color: #333 }
.wide { width: 300px }
.grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 2px }
td { padding: 2px 4px }
</style></head><body><div id="list">`)
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&sb, `<div class="row" id="r%d"><span class="cell">Name %d</span><span class="cell">%d</span><span class="cell"><a href="/x/%d">link</a></span></div>`, i, i, i*7, i)
	}
	sb.WriteString(`</div><div class="grid">`)
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&sb, `<div>item %d</div>`, i)
	}
	sb.WriteString(`</div><table>`)
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&sb, `<tr><td>%d</td><td>cell text %d</td><td>more</td></tr>`, i, i)
	}
	sb.WriteString(`</table><div id="last">end</div></body></html>`)
	return sb.String()
}

// relayoutDocPage is a document-like page: sections of paragraphs with
// inline markup in plain block containers, lists and headings.
func relayoutDocPage() string {
	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html><head><style>
body { font: 16px Arial; margin: 0 auto; max-width: 900px }
section { margin: 1em 0 }
h2 { font-size: 20px }
.note { color: #555 }
</style></head><body><article>`)
	for s := 0; s < 60; s++ {
		fmt.Fprintf(&sb, `<section><h2>Section %d</h2>`, s)
		for p := 0; p < 8; p++ {
			fmt.Fprintf(&sb, `<p id="p%d_%d">Paragraph %d of section %d with <a href="#">a link</a>, <b>bold</b> and <i>italic</i> text that wraps over more than one line in the column of the article, so line breaking does some work.</p>`, s, p, p, s)
		}
		sb.WriteString(`<ul><li>one</li><li>two</li><li>three</li></ul>`)
		sb.WriteString(`</section>`)
	}
	sb.WriteString(`</article><div id="last">end</div></body></html>`)
	return sb.String()
}

func benchRelayout(b *testing.B, page, setup string) {
	br := New(Options{})
	defer br.Close()
	p := br.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, page); err != nil {
		b.Fatal(err)
	}
	err := p.Do(func(c *Context) {
		if _, err := c.Evaluate(setup + `; document.getElementById('last').offsetTop`); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := c.Evaluate(fmt.Sprintf("step(%d)", i)); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		if testing.Verbose() {
			ly := c.lyState()
			b.Logf("N=%d layouts=%d restyles=%d", b.N, ly.layouts, ly.restyles)
		}
	})
	if err != nil {
		b.Fatal(err)
	}
}

const relayoutLast = `const last = document.getElementById('last');`

// a geometry property of one row
func BenchmarkRelayoutPadding(b *testing.B) {
	benchRelayout(b, relayoutAppPage(), relayoutLast+`
const rows = document.getElementById('list').children;
function step(i) { rows[i % 2000].style.paddingLeft = (i % 7) + 'px'; return last.offsetTop }`)
}

// a paint-only property of one row
func BenchmarkRelayoutColor(b *testing.B) {
	benchRelayout(b, relayoutAppPage(), relayoutLast+`
const rows = document.getElementById('list').children;
function step(i) { rows[i % 2000].style.color = i % 2 ? 'red' : 'blue'; return last.offsetTop }`)
}

// a class that changes a row's width
func BenchmarkRelayoutClass(b *testing.B) {
	benchRelayout(b, relayoutAppPage(), relayoutLast+`
const rows = document.getElementById('list').children;
function step(i) { rows[i % 2000].classList.toggle('wide'); return last.offsetTop }`)
}

// the text of one cell
func BenchmarkRelayoutText(b *testing.B) {
	benchRelayout(b, relayoutAppPage(), relayoutLast+`
const rows = document.getElementById('list').children;
function step(i) { rows[i % 2000].firstChild.firstChild.data = 'Changed ' + i; return last.offsetTop }`)
}

// a row added and one removed
func BenchmarkRelayoutAppend(b *testing.B) {
	benchRelayout(b, relayoutAppPage(), relayoutLast+`
const list = document.getElementById('list');
function step(i) {
	const r = document.createElement('div'); r.className = 'row';
	r.innerHTML = '<span class="cell">new ' + i + '</span><span class="cell">x</span>';
	list.appendChild(r); list.firstElementChild.remove();
	return last.offsetTop
}`)
}

// the text of one paragraph of a document
func BenchmarkRelayoutDocText(b *testing.B) {
	benchRelayout(b, relayoutDocPage(), relayoutLast+`
const ps = document.querySelectorAll('p');
function step(i) { ps[(i * 37) % ps.length].firstChild.data = 'Paragraph ' + i + ' changed '; return last.offsetTop }`)
}

// a class on one paragraph of a document (paint-only)
func BenchmarkRelayoutDocColor(b *testing.B) {
	benchRelayout(b, relayoutDocPage(), relayoutLast+`
const ps = document.querySelectorAll('p');
function step(i) { ps[(i * 37) % ps.length].classList.toggle('note'); return last.offsetTop }`)
}

// no change: the cost of a step itself (evaluating it, reading the cached
// geometry)
func BenchmarkRelayoutNone(b *testing.B) {
	benchRelayout(b, relayoutAppPage(), relayoutLast+`
function step(i) { return last.offsetTop }`)
}
