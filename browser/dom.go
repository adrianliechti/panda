package browser

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The DOM is stored as golang.org/x/net/html nodes. These helpers implement
// tree operations that the parser package does not provide.

const (
	nsHTML   = "http://www.w3.org/1999/xhtml"
	nsSVG    = "http://www.w3.org/2000/svg"
	nsMathML = "http://www.w3.org/1998/Math/MathML"
)

func isElement(n *html.Node) bool { return n != nil && n.Type == html.ElementNode }

func isTag(n *html.Node, tags ...string) bool {
	if !isElement(n) || n.Namespace != "" {
		return false
	}
	for _, t := range tags {
		if n.Data == t {
			return true
		}
	}
	return false
}

func getAttr(n *html.Node, name string) (string, bool) {
	if n == nil {
		return "", false
	}
	for _, a := range n.Attr {
		if a.Key == name && a.Namespace == "" {
			return a.Val, true
		}
	}
	return "", false
}

func attr(n *html.Node, name string) string {
	v, _ := getAttr(n, name)
	return v
}

func hasAttr(n *html.Node, name string) bool {
	_, ok := getAttr(n, name)
	return ok
}

func setAttrRaw(n *html.Node, name, val string) {
	for i, a := range n.Attr {
		if a.Key == name && a.Namespace == "" {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: name, Val: val})
}

func removeAttrRaw(n *html.Node, name string) bool {
	for i, a := range n.Attr {
		if a.Key == name && a.Namespace == "" {
			n.Attr = append(n.Attr[:i:i], n.Attr[i+1:]...)
			return true
		}
	}
	return false
}

// textContent concatenates the data of all descendant text nodes.
func textContent(n *html.Node) string {
	switch n.Type {
	case html.TextNode, html.CommentNode:
		return n.Data
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				sb.WriteString(c.Data)
			case html.ElementNode, html.DocumentNode:
				walk(c)
			}
		}
	}
	walk(n)
	return sb.String()
}

func childNodes(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

func elementChildren(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			out = append(out, c)
		}
	}
	return out
}

// walkDescendants visits n's descendants in tree order. fn returns false to
// skip a node's children.
func walkDescendants(n *html.Node, fn func(*html.Node) bool) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if fn(c) {
			walkDescendants(c, fn)
		}
	}
}

// idIndex maps the ids under one root (a document or a fragment) to their
// first element in tree order, as of one tree version.
type idIndex struct {
	root    *html.Node
	version int
	lookups int
	m       map[string]*html.Node
}

// elementByID is getElementById: the first element under root, in tree
// order, whose id is id. The second lookup without a DOM change in between
// indexes the root's ids, so pages that look up many ids pay one tree walk;
// a lookup after every change walks the tree as before.
func (c *Context) elementByID(root *html.Node, id string) *html.Node {
	x := &c.ids
	if x.root != root || x.version != c.treeVersion {
		*x = idIndex{root: root, version: c.treeVersion}
	}
	if x.m == nil {
		if x.lookups++; x.lookups < 2 {
			return findFirst(root, func(n *html.Node) bool { return attr(n, "id") == id })
		}
		x.m = map[string]*html.Node{}
		walkDescendants(root, func(n *html.Node) bool {
			if n.Type == html.ElementNode {
				if v := attr(n, "id"); v != "" {
					if _, ok := x.m[v]; !ok {
						x.m[v] = n
					}
				}
			}
			return true
		})
	}
	return x.m[id]
}

// findFirst returns the first descendant element matching pred.
func findFirst(n *html.Node, pred func(*html.Node) bool) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && pred(c) {
			return c
		}
		if r := findFirst(c, pred); r != nil {
			return r
		}
	}
	return nil
}

func findAll(n *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	walkDescendants(n, func(c *html.Node) bool {
		if c.Type == html.ElementNode && pred(c) {
			out = append(out, c)
		}
		return true
	})
	return out
}

// containsNode reports whether b is a or a descendant of a.
func containsNode(a, b *html.Node) bool {
	for ; b != nil; b = b.Parent {
		if b == a {
			return true
		}
	}
	return false
}

func rootOf(n *html.Node) *html.Node {
	for n.Parent != nil {
		n = n.Parent
	}
	return n
}

func detach(n *html.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

func cloneNode(n *html.Node, deep bool) *html.Node {
	c := &html.Node{
		Type:      n.Type,
		DataAtom:  n.DataAtom,
		Data:      n.Data,
		Namespace: n.Namespace,
	}
	if len(n.Attr) > 0 {
		c.Attr = append([]html.Attribute(nil), n.Attr...)
	}
	if deep {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			c.AppendChild(cloneNode(ch, true))
		}
	}
	return c
}

func newElement(tag, ns string) *html.Node {
	if ns == "" {
		tag = strings.ToLower(tag)
	}
	return &html.Node{Type: html.ElementNode, Data: tag, DataAtom: atom.Lookup([]byte(tag)), Namespace: ns}
}

func newText(s string) *html.Node { return &html.Node{Type: html.TextNode, Data: s} }

func documentElement(doc *html.Node) *html.Node {
	for c := doc.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			return c
		}
	}
	return nil
}

func childTag(n *html.Node, tag string) *html.Node {
	if n == nil {
		return nil
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isTag(c, tag) {
			return c
		}
	}
	return nil
}

func docHead(doc *html.Node) *html.Node { return childTag(documentElement(doc), "head") }

func docBody(doc *html.Node) *html.Node {
	de := documentElement(doc)
	if de == nil {
		return nil
	}
	for c := de.FirstChild; c != nil; c = c.NextSibling {
		if isTag(c, "body", "frameset") {
			return c
		}
	}
	return nil
}

func renderNode(n *html.Node) string {
	var sb strings.Builder
	_ = html.Render(&sb, n)
	return sb.String()
}

func renderChildren(n *html.Node) string {
	var sb strings.Builder
	if isTag(n, "template") || n.Type == html.DocumentNode {
		// fallthrough to children rendering
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&sb, c)
	}
	return sb.String()
}

func renderDocument(doc *html.Node) string {
	var sb strings.Builder
	for c := doc.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&sb, c)
		if c.Type == html.DoctypeNode {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func namespaceURI(n *html.Node) string {
	switch n.Namespace {
	case "":
		return nsHTML
	case "svg":
		return nsSVG
	case "math":
		return nsMathML
	}
	return n.Namespace
}

func nsFromURI(uri string) string {
	switch uri {
	case nsHTML, "":
		return ""
	case nsSVG:
		return "svg"
	case nsMathML:
		return "math"
	}
	return uri
}

// tagName returns the DOM tagName: upper-cased for HTML elements.
func tagName(n *html.Node) string {
	if n.Namespace == "" {
		return strings.ToUpper(n.Data)
	}
	return n.Data
}

func classes(n *html.Node) []string { return strings.Fields(attr(n, "class")) }

func hasClass(n *html.Node, cls string) bool {
	for _, c := range classes(n) {
		if c == cls {
			return true
		}
	}
	return false
}

// precedingInTree returns the node before n in tree order (or nil).
func documentPosition(a, b *html.Node) int {
	// Returns -1 if a precedes b, 1 if a follows b, 0 if same, 2 disconnected.
	if a == b {
		return 0
	}
	if rootOf(a) != rootOf(b) {
		return 2
	}
	pa := ancestorsInclusive(a)
	pb := ancestorsInclusive(b)
	// Walk from root down to the divergence point.
	i, j := len(pa)-1, len(pb)-1
	for i >= 0 && j >= 0 && pa[i] == pb[j] {
		i--
		j--
	}
	if i < 0 {
		return -1 // a is ancestor of b
	}
	if j < 0 {
		return 1 // b is ancestor of a
	}
	ca, cb := pa[i], pb[j]
	for s := ca.NextSibling; s != nil; s = s.NextSibling {
		if s == cb {
			return -1
		}
	}
	return 1
}

func ancestorsInclusive(n *html.Node) []*html.Node {
	var out []*html.Node
	for ; n != nil; n = n.Parent {
		out = append(out, n)
	}
	return out
}

var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true,
	"input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true,
	"basefont": true, "bgsound": true, "frame": true, "keygen": true, "param": true,
}

var blockElements = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "details": true, "dialog": true,
	"dd": true, "div": true, "dl": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true,
	"footer": true, "form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hgroup": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true, "p": true,
	"pre": true, "section": true, "table": true, "ul": true, "tr": true, "summary": true, "body": true, "html": true,
	"caption": true, "thead": true, "tbody": true, "tfoot": true, "menu": true, "legend": true, "option": true,
}

// nonRenderedTags never produce boxes.
var nonRenderedTags = map[string]bool{
	"head": true, "script": true, "style": true, "template": true, "noscript": true, "title": true,
	"meta": true, "link": true, "base": true, "param": true, "source": true, "track": true, "datalist": true,
}
