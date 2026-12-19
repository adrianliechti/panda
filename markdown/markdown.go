// Package markdown converts the visible content of a scout document to
// Markdown for language models: headings, paragraphs, lists, links, tables,
// code and quotes. Hidden elements, scripts and styles are skipped and open
// shadow roots are rendered in place of their host's children.
//
// Convert must run on the page's event loop (inside Page.Do).
package markdown

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/browser"
)

// Options select what is rendered.
type Options struct {
	Links  bool // [text](url); otherwise only the text
	Images bool // ![alt](src); otherwise alt text in brackets, if any
	Plain  bool // no Markdown syntax at all: just text with line breaks
}

// Convert renders root (nil means the document body) as Markdown.
func Convert(c *browser.Context, root *html.Node, o Options) string {
	if root == nil {
		root = body(c.Document())
		if root == nil {
			root = c.Document()
		}
	}
	w := &writer{c: c, o: o, base: c.URL()}
	w.block(root)
	return strings.TrimSpace(w.sb.String()) + "\n"
}

func body(doc *html.Node) *html.Node {
	var find func(n *html.Node) *html.Node
	find = func(n *html.Node) *html.Node {
		if n.Type == html.ElementNode && n.Data == "body" {
			return n
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if f := find(ch); f != nil {
				return f
			}
		}
		return nil
	}
	return find(doc)
}

type writer struct {
	c    *browser.Context
	o    Options
	base *url.URL

	sb       strings.Builder
	prefix   []string // line prefixes (blockquote "> ", list indentation)
	pending  int      // newlines owed before the next text
	lineOpen bool     // text has been written on the current line
	space    bool     // a space is owed before the next inline text
	pre      int
}

// ---------------------------------------------------------------------------
// Output primitives

func (w *writer) newlines(n int) {
	if w.sb.Len() == 0 {
		return
	}
	if n > w.pending {
		w.pending = n
	}
	w.space = false
}

func (w *writer) startLine() {
	if w.pending > 0 {
		for i := 0; i < w.pending; i++ {
			w.sb.WriteByte('\n')
			if i < w.pending-1 {
				w.writePrefix(true)
			}
		}
		w.pending = 0
		w.lineOpen = false
	}
	if !w.lineOpen {
		w.writePrefix(false)
		w.lineOpen = true
	}
}

func (w *writer) writePrefix(blank bool) {
	for _, p := range w.prefix {
		if blank {
			p = strings.TrimRight(p, " ")
			if strings.TrimSpace(p) == "" {
				continue
			}
		}
		w.sb.WriteString(p)
	}
}

func (w *writer) raw(s string) {
	if s == "" {
		return
	}
	w.startLine()
	if w.space {
		w.sb.WriteByte(' ')
		w.space = false
	}
	w.sb.WriteString(s)
}

func (w *writer) text(s string) {
	if w.pre > 0 {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			if i > 0 {
				w.sb.WriteByte('\n')
				w.writePrefix(false)
			}
			w.startLine()
			w.sb.WriteString(l)
		}
		return
	}
	lead := len(s) > 0 && isSpace(s[0])
	trail := len(s) > 0 && isSpace(s[len(s)-1])
	f := strings.Fields(s)
	if len(f) == 0 {
		if lead && w.lineOpen && w.pending == 0 {
			w.space = true
		}
		return
	}
	if lead && w.lineOpen && w.pending == 0 {
		w.space = true
	}
	t := strings.Join(f, " ")
	if !w.o.Plain {
		t = escape(t)
	}
	w.raw(t)
	if trail {
		w.space = true
	}
}

func isSpace(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' || b == '\f' }

var mdEscaper = strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "`", "\\`", "[", "\\[", "]", "\\]")

func escape(s string) string {
	s = mdEscaper.Replace(s)
	return s
}

// ---------------------------------------------------------------------------
// Tree walk

var skip = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true, "head": true, "meta": true,
	"link": true, "title": true, "svg": true, "canvas": true, "iframe": true, "object": true, "embed": true,
	"select": true, "datalist": true, "audio": true, "video": true, "map": true,
}

var blocks = map[string]int{ // newlines around the element
	"p": 2, "div": 1, "section": 2, "article": 2, "main": 2, "header": 2, "footer": 2, "nav": 2, "aside": 2,
	"form": 1, "fieldset": 1, "figure": 2, "figcaption": 1, "address": 1, "details": 1, "summary": 1,
	"dl": 2, "dt": 1, "dd": 1, "center": 1, "dialog": 2, "legend": 1, "label": 0, "body": 1, "html": 1,
	"hgroup": 1, "search": 1, "caption": 1, "option": 1, "output": 1,
}

func (w *writer) children(n *html.Node) {
	kids := n.FirstChild
	if root, _ := w.c.ShadowRoot(n); root != nil {
		kids = root.FirstChild
	}
	for ch := kids; ch != nil; ch = ch.NextSibling {
		w.node(ch)
	}
}

func (w *writer) block(n *html.Node) {
	if n.Type == html.DocumentNode || n.Parent == nil && n.Type != html.ElementNode {
		w.children(n)
		return
	}
	w.node(n)
}

func (w *writer) visible(n *html.Node) bool {
	return !w.c.IsConnected(n) || w.c.IsVisible(n)
}

func (w *writer) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return
	case html.ElementNode:
	default:
		return
	}
	tag := strings.ToLower(n.Data)
	if skip[tag] || !w.visible(n) || attr(n, "aria-hidden") == "true" {
		return
	}
	if w.o.Plain {
		w.plain(n, tag)
		return
	}
	switch tag {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		w.newlines(2)
		w.raw(strings.Repeat("#", int(tag[1]-'0')) + " ")
		w.space = false
		w.children(n)
		w.newlines(2)
	case "br":
		w.startLine()
		w.sb.WriteString("  ")
		w.pending = 1
	case "hr":
		w.newlines(2)
		w.raw("---")
		w.newlines(2)
	case "a":
		w.link(n)
	case "img":
		w.image(n)
	case "strong", "b":
		w.wrapInline(n, "**")
	case "em", "i":
		w.wrapInline(n, "*")
	case "del", "s", "strike":
		w.wrapInline(n, "~~")
	case "code", "kbd", "samp", "tt":
		if w.pre > 0 {
			w.children(n)
			return
		}
		t := strings.Join(strings.Fields(textContent(n)), " ")
		if t != "" {
			fence := "`"
			if strings.Contains(t, "`") {
				fence = "``"
			}
			w.raw(fence + t + fence)
		}
	case "pre":
		w.newlines(2)
		w.raw("```")
		w.pending = 1
		w.pre++
		w.startLine()
		w.text(strings.TrimRight(strings.TrimPrefix(textContent(n), "\n"), "\n "))
		w.pre--
		w.pending = 1
		w.raw("```")
		w.newlines(2)
	case "blockquote":
		w.newlines(2)
		w.prefix = append(w.prefix, "> ")
		w.children(n)
		w.prefix = w.prefix[:len(w.prefix)-1]
		w.newlines(2)
	case "ul", "ol", "menu":
		w.list(n, tag == "ol")
	case "li":
		// li outside a list
		w.newlines(1)
		w.raw("- ")
		w.space = false
		w.children(n)
		w.newlines(1)
	case "table":
		w.table(n)
	case "input":
		switch strings.ToLower(attr(n, "type")) {
		case "submit", "button", "reset":
			if v := attr(n, "value"); v != "" {
				w.text(" " + v + " ")
			}
		}
	case "textarea", "button":
		w.text(" ")
		w.children(n)
		w.text(" ")
	default:
		if nl, ok := blocks[tag]; ok {
			w.newlines(nl)
			w.children(n)
			w.newlines(nl)
			return
		}
		w.children(n)
	}
}

func (w *writer) plain(n *html.Node, tag string) {
	switch {
	case tag == "br":
		w.pending = max(w.pending, 1)
	case tag == "img":
		if alt := strings.TrimSpace(attr(n, "alt")); alt != "" {
			w.text(" " + alt + " ")
		}
	case tag == "pre":
		w.newlines(1)
		w.pre++
		w.text(textContent(n))
		w.pre--
		w.newlines(1)
	case tag == "td" || tag == "th":
		w.text(" ")
		w.children(n)
		w.text(" ")
	default:
		nl, ok := blocks[tag]
		if !ok {
			switch tag {
			case "h1", "h2", "h3", "h4", "h5", "h6", "li", "tr", "table", "ul", "ol", "blockquote", "hr":
				nl, ok = 1, true
			}
		}
		if ok {
			w.newlines(max(nl, 1))
			w.children(n)
			w.newlines(max(nl, 1))
			return
		}
		w.children(n)
	}
}

func (w *writer) wrapInline(n *html.Node, mark string) {
	t := strings.TrimSpace(textContent(n))
	if t == "" {
		return
	}
	if hasElementChild(n, "a", "img", "br", "code") {
		w.children(n)
		return
	}
	lead := len(textContent(n)) > 0 && isSpace(textContent(n)[0])
	if lead && w.lineOpen {
		w.space = true
	}
	w.raw(mark + escape(strings.Join(strings.Fields(t), " ")) + mark)
	if s := textContent(n); isSpace(s[len(s)-1]) {
		w.space = true
	}
}

func (w *writer) resolve(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || w.base == nil {
		return ref
	}
	u, err := w.base.Parse(ref)
	if err != nil {
		return ref
	}
	return u.String()
}

func (w *writer) link(n *html.Node) {
	href := attr(n, "href")
	if !w.o.Links || href == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "javascript:") {
		w.children(n)
		return
	}
	sub := &writer{c: w.c, o: w.o, base: w.base}
	sub.children(n)
	t := strings.Join(strings.Fields(sub.sb.String()), " ")
	if t == "" {
		t = strings.TrimSpace(attr(n, "aria-label"))
		if t == "" {
			t = strings.TrimSpace(attr(n, "title"))
		}
		if t == "" {
			return
		}
		t = escape(t)
	}
	u := w.resolve(href)
	if lead := textContent(n); len(lead) > 0 && isSpace(lead[0]) && w.lineOpen {
		w.space = true
	}
	w.raw("[" + t + "](" + strings.ReplaceAll(u, ")", "%29") + ")")
	if s := textContent(n); len(s) > 0 && isSpace(s[len(s)-1]) {
		w.space = true
	}
}

func (w *writer) image(n *html.Node) {
	alt := strings.Join(strings.Fields(attr(n, "alt")), " ")
	if w.o.Images {
		if src := attr(n, "src"); src != "" && !strings.HasPrefix(src, "data:") {
			w.raw("![" + escape(alt) + "](" + w.resolve(src) + ")")
			return
		}
	}
	if alt != "" {
		w.raw("[image: " + escape(alt) + "]")
	}
}

func (w *writer) list(n *html.Node, ordered bool) {
	w.newlines(1)
	if len(w.prefix) == 0 {
		w.newlines(2)
	}
	i := 1
	if s := attr(n, "start"); s != "" {
		var v int
		for _, r := range s {
			if r < '0' || r > '9' {
				v = 1
				break
			}
			v = v*10 + int(r-'0')
		}
		if v > 0 {
			i = v
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		if !strings.EqualFold(ch.Data, "li") {
			w.node(ch)
			continue
		}
		if !w.visible(ch) {
			continue
		}
		marker := "- "
		if ordered {
			marker = itoa(i) + ". "
			i++
		}
		w.newlines(1)
		w.raw(marker)
		w.space = false
		w.prefix = append(w.prefix, strings.Repeat(" ", len(marker)))
		// The first line already carries the marker.
		w.lineOpen = true
		w.children(ch)
		w.prefix = w.prefix[:len(w.prefix)-1]
		w.newlines(1)
	}
	if len(w.prefix) == 0 {
		w.newlines(2)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}

func (w *writer) table(n *html.Node) {
	var rows [][]string
	var header = -1
	var walk func(x *html.Node, inHead bool)
	walk = func(x *html.Node, inHead bool) {
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode || !w.visible(ch) {
				continue
			}
			switch strings.ToLower(ch.Data) {
			case "thead":
				walk(ch, true)
			case "tbody", "tfoot":
				walk(ch, false)
			case "caption":
				sub := &writer{c: w.c, o: Options{Links: w.o.Links}, base: w.base}
				sub.children(ch)
				w.newlines(2)
				w.raw(strings.Join(strings.Fields(sub.sb.String()), " "))
				w.newlines(1)
			case "tr":
				var cells []string
				allTH := true
				for td := ch.FirstChild; td != nil; td = td.NextSibling {
					if td.Type != html.ElementNode || (!strings.EqualFold(td.Data, "td") && !strings.EqualFold(td.Data, "th")) {
						continue
					}
					if !strings.EqualFold(td.Data, "th") {
						allTH = false
					}
					sub := &writer{c: w.c, o: w.o, base: w.base}
					sub.children(td)
					cell := strings.Join(strings.Fields(sub.sb.String()), " ")
					cells = append(cells, strings.ReplaceAll(cell, "|", "\\|"))
					if span := attr(td, "colspan"); span != "" {
						for k := 1; k < atoi(span) && k < 50; k++ {
							cells = append(cells, "")
						}
					}
				}
				if len(cells) == 0 {
					continue
				}
				if header < 0 && (inHead || (allTH && len(rows) == 0)) {
					header = len(rows)
				}
				rows = append(rows, cells)
			}
		}
	}
	walk(n, false)
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	// Layout tables (one column) read better as text.
	if cols == 1 {
		w.newlines(2)
		for _, r := range rows {
			w.raw(r[0])
			w.newlines(1)
		}
		w.newlines(2)
		return
	}
	if header < 0 {
		header = 0
	}
	w.newlines(2)
	emit := func(r []string) {
		for len(r) < cols {
			r = append(r, "")
		}
		w.raw("| " + strings.Join(r, " | ") + " |")
		w.newlines(1)
	}
	emit(rows[header])
	sep := make([]string, cols)
	for i := range sep {
		sep[i] = "---"
	}
	w.raw("| " + strings.Join(sep, " | ") + " |")
	w.newlines(1)
	for i, r := range rows {
		if i != header {
			emit(r)
		}
	}
	w.newlines(2)
}

func atoi(s string) int {
	v := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			break
		}
		v = v*10 + int(r-'0')
	}
	return v
}

// ---------------------------------------------------------------------------
// Helpers

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val
		}
	}
	return ""
}

func textContent(n *html.Node) string {
	var sb strings.Builder
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			sb.WriteString(x.Data)
			return
		}
		if x.Type == html.ElementNode && (x.Data == "script" || x.Data == "style") {
			return
		}
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return sb.String()
}

func hasElementChild(n *html.Node, tags ...string) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			for _, t := range tags {
				if strings.EqualFold(ch.Data, t) {
					return true
				}
			}
			if hasElementChild(ch, tags...) {
				return true
			}
		}
	}
	return false
}

// Chunk returns s[start:] cut to at most max bytes at a line break when
// possible, and the offset where the next chunk starts (0 at the end).
func Chunk(s string, start, max int) (chunk string, next int) {
	if start < 0 {
		start = 0
	}
	if start >= len(s) {
		return "", 0
	}
	for start > 0 && start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	end := start + max
	if max <= 0 || end >= len(s) {
		return s[start:], 0
	}
	if i := strings.LastIndexByte(s[start:end], '\n'); i > max/2 {
		end = start + i + 1
	}
	for end > start && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[start:end], end
}
