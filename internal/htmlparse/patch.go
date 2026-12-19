package htmlparse

import (
	"strings"

	"golang.org/x/net/html/atom"
)

// Declarative partial updates (WICG): a <template for=name> start tag
// patches the content at the <?start name=...> or <?marker name=...>
// processing instruction it names, instead of becoming a template. The old
// content between <?start> and its <?end> goes at once, the template's
// children stream in before the <?end> (or the <?marker>), and the markers
// go when the template closes. The template element itself is never
// inserted.

type patch struct {
	parent, ref *Node   // where the template's children go
	markers     []*Node // removed when the template closes
}

// lastChildOf returns the node the next child of n would follow.
func (p *parser) lastChildOf(n *Node) *Node {
	if pt := p.patches[n]; pt != nil {
		if pt.ref != nil {
			return pt.ref.PrevSibling
		}
		return pt.parent.LastChild
	}
	return n.LastChild
}

// startPatch handles the current template start tag as a patch when it
// names a marker in scope: it pushes the (uninserted) template on the stack
// of open elements and reports true.
func (p *parser) startPatch() bool {
	name, ok := "", false
	for _, at := range p.tok.Attr {
		switch at.Key {
		case "for":
			name, ok = at.Val, at.Val != ""
		case "shadowrootmode":
			if v := strings.ToLower(at.Val); v == "open" || v == "closed" {
				return false // a declarative shadow root wins
			}
		}
	}
	if !ok || p.shouldFosterParent() {
		return false
	}
	scope := p.top()
	if pt := p.patches[scope]; pt != nil {
		scope = pt.parent
	}
	if scope.DataAtom == atom.Body && scope.Namespace == "" && p.context == nil &&
		scope.Parent != nil && scope.Parent.Parent == p.doc {
		scope = scope.Parent // the body patches the whole document, <head> included
	}
	marker := findMarker(scope, name)
	if marker == nil {
		return false
	}
	pt := &patch{parent: marker.Parent, ref: marker, markers: []*Node{marker}}
	if marker.Namespace == "start" {
		// Remove the content up to the matching <?end> (or the end of the
		// parent), which stays until the template closes.
		depth := 1
		var end *Node
		for x := marker.NextSibling; x != nil; x = x.NextSibling {
			if x.Type == RawNode && x.Namespace == "start" {
				depth++
			} else if x.Type == RawNode && x.Namespace == "end" {
				if depth--; depth == 0 {
					end = x
					break
				}
			}
		}
		for x := marker.NextSibling; x != end; {
			next := x.NextSibling
			p.removeChild(pt.parent, x)
			x = next
		}
		pt.ref = end
		if end != nil {
			pt.markers = append(pt.markers, end)
		}
	}
	n := &Node{
		Type:     ElementNode,
		DataAtom: p.tok.DataAtom,
		Data:     p.tok.Data,
		Attr:     p.tok.Attr,
	}
	if p.patches == nil {
		p.patches = map[*Node]*patch{}
	}
	p.patches[n] = pt
	p.insertOpenElement(n)
	return true
}

// endPatch finishes the patch of template n, once it is popped.
func (p *parser) endPatch(n *Node) {
	pt := p.patches[n]
	if pt == nil {
		return
	}
	delete(p.patches, n)
	for _, m := range pt.markers {
		if m.Parent != nil {
			p.removeChild(m.Parent, m)
		}
	}
}

// findMarker returns the first <?start> or <?marker> processing
// instruction named name among the descendants of scope, in tree order
// (template contents excluded).
func findMarker(scope *Node, name string) *Node {
	for x := scope.FirstChild; x != nil; {
		if x.Type == RawNode && (x.Namespace == "start" || x.Namespace == "marker") && piName(x.Data) == name {
			return x
		}
		if x.FirstChild != nil && !(x.Type == ElementNode && x.DataAtom == atom.Template && x.Namespace == "") {
			x = x.FirstChild
			continue
		}
		for x != scope && x.NextSibling == nil {
			x = x.Parent
		}
		if x == scope {
			return nil
		}
		x = x.NextSibling
	}
	return nil
}

// piName returns the value of the name pseudo-attribute in processing
// instruction data, or "\x00" when there is none (or the data is not
// well-formed pseudo-attributes).
func piName(data string) string {
	for _, at := range PseudoAttributes(data) {
		if at.Key == "name" {
			return at.Val
		}
	}
	return "\x00"
}
