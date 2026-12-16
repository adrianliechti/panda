package cdp

import (
	"math"
	"strings"

	"golang.org/x/net/html"
	"panda/js"

	"panda/browser"
)

func init() {
	handlers["DOM.enable"] = func(r *request) (any, error) { r.s.setEnabled("DOM", true); return nil, nil }
	handlers["DOM.getDocument"] = domGetDocument
	handlers["DOM.getFlattenedDocument"] = domGetFlattenedDocument
	handlers["DOM.describeNode"] = domDescribeNode
	handlers["DOM.querySelector"] = domQuerySelector
	handlers["DOM.querySelectorAll"] = domQuerySelectorAll
	handlers["DOM.resolveNode"] = domResolveNode
	handlers["DOM.requestNode"] = domRequestNode
	handlers["DOM.pushNodesByBackendIdsToFrontend"] = domPushBackend
	handlers["DOM.requestChildNodes"] = domRequestChildNodes
	handlers["DOM.getBoxModel"] = domGetBoxModel
	handlers["DOM.getContentQuads"] = domGetContentQuads
	handlers["DOM.scrollIntoViewIfNeeded"] = domScrollIntoView
	handlers["DOM.focus"] = domFocus
	handlers["DOM.getOuterHTML"] = domGetOuterHTML
	handlers["DOM.getAttributes"] = domGetAttributes
	handlers["DOM.setAttributeValue"] = domJSOp(`function (n, v) { this.setAttribute(n, v) }`, "name", "value")
	handlers["DOM.removeAttribute"] = domJSOp(`function (n) { this.removeAttribute(n) }`, "name")
	handlers["DOM.setNodeValue"] = domJSOp(`function (v) { this.nodeValue = v }`, "value")
	handlers["DOM.setOuterHTML"] = domJSOp(`function (h) { this.outerHTML = h }`, "outerHTML")
	handlers["DOM.removeNode"] = domJSOp(`function () { this.remove() }`)
	handlers["DOM.setAttributesAsText"] = domJSOp(`function (text, name) {
		const t = document.createElement('template');
		t.innerHTML = '<div ' + text + '></div>';
		const src = t.content.firstChild;
		if (name) this.removeAttribute(name);
		for (const a of Array.from(src.attributes)) this.setAttribute(a.name, a.value);
	}`, "text", "name")
	handlers["DOM.setFileInputFiles"] = domJSOp(`function (files) {
		if (this.localName !== 'input' || this.type !== 'file') throw new Error('Node is not a file input element');
		const list = files.map(f => new File([], f.split(/[\\/]/).pop()));
		Object.defineProperty(this, 'files', { value: Object.assign(list, { item: i => list[i] || null }), configurable: true });
		this.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
		this.dispatchEvent(new Event('change', { bubbles: true }));
	}`, "files")
	handlers["DOM.getNodeForLocation"] = domNodeForLocation
	handlers["DOM.performSearch"] = domPerformSearch
	handlers["DOM.getSearchResults"] = domGetSearchResults
	handlers["DOM.discardSearchResults"] = func(r *request) (any, error) { return nil, nil }
	handlers["DOM.getFrameOwner"] = func(r *request) (any, error) {
		return nil, serverError("Frame with the given id does not belong to the target.")
	}
	handlers["DOM.collectClassNamesFromSubtree"] = domCollectClassNames
	handlers["DOM.getNodesForSubtreeByStyle"] = func(r *request) (any, error) { return map[string]any{"nodeIds": []int64{}}, nil }
	handlers["DOM.markUndoableState"] = func(r *request) (any, error) { return nil, nil }
	handlers["DOM.undo"] = func(r *request) (any, error) { return nil, nil }
	handlers["DOM.redo"] = func(r *request) (any, error) { return nil, nil }
}

func (s *Session) nodeID(n *html.Node) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.nodeIDs[n]; ok {
		return id
	}
	s.nextNode++
	s.nodeIDs[n] = s.nextNode
	s.nodes[s.nextNode] = n
	return s.nextNode
}

func (s *Session) nodeByID(id int64) *html.Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nodes[id]
}

type nodeRef struct {
	NodeID        int64  `json:"nodeId"`
	BackendNodeID int64  `json:"backendNodeId"`
	ObjectID      string `json:"objectId"`
}

var errNoNode = serverError("Could not find node with given id")

// resolveNodeRef finds the node a request refers to. Runs on the page loop.
func (s *Session) resolveNodeRef(c *browser.Context, ref nodeRef) (*html.Node, error) {
	switch {
	case ref.NodeID != 0:
		if n := s.nodeByID(ref.NodeID); n != nil {
			return n, nil
		}
	case ref.BackendNodeID != 0:
		if n := s.target.nodeByBackend(ref.BackendNodeID); n != nil {
			return n, nil
		}
	case ref.ObjectID != "":
		o := s.target.object(ref.ObjectID)
		if o == nil {
			return nil, serverError("Could not find object with given id")
		}
		if n := c.NodeOf(o.v); n != nil {
			return n, nil
		}
		return nil, serverError("Object id doesn't reference a Node")
	default:
		return nil, serverError("Either nodeId, backendNodeId or objectId must be specified")
	}
	return nil, errNoNode
}

// describe builds a DOM.Node. depth < 0 means the whole subtree.
func (s *Session) describe(c *browser.Context, n *html.Node, depth int, pierce bool) map[string]any {
	t := s.target
	typ := c.NodeType(n)
	name := c.NodeName(n)
	if typ == 11 {
		name = "#document-fragment"
	}
	d := map[string]any{
		"nodeId":        s.nodeID(n),
		"backendNodeId": t.backendID(n),
		"nodeType":      typ,
		"nodeName":      name,
		"localName":     "",
		"nodeValue":     "",
	}
	if n.Parent != nil {
		d["parentId"] = s.nodeID(n.Parent)
	}
	children := 0
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		children++
	}
	d["childNodeCount"] = children
	switch n.Type {
	case html.ElementNode:
		d["localName"] = strings.ToLower(n.Data)
		attrs := make([]string, 0, 2*len(n.Attr))
		for _, a := range n.Attr {
			k := a.Key
			if a.Namespace != "" {
				k = a.Namespace + ":" + k
			}
			attrs = append(attrs, k, a.Val)
		}
		d["attributes"] = attrs
		if n.Namespace == "svg" {
			d["isSVG"] = true
		}
		if root, mode := c.ShadowRoot(n); root != nil {
			sr := s.describe(c, root, childDepth(depth), pierce)
			sr["shadowRootType"] = mode
			d["shadowRoots"] = []any{sr}
		}
		if tc := c.TemplateContent(n); tc != nil {
			d["templateContent"] = s.describe(c, tc, 0, false)
		}
	case html.TextNode, html.CommentNode:
		d["nodeValue"] = n.Data
	case html.DocumentNode:
		if typ == 9 && n == c.Document() {
			u := c.URL().String()
			d["documentURL"] = u
			d["baseURL"] = u
			d["xmlVersion"] = ""
			d["compatibilityMode"] = "NoQuirksMode"
			d["frameId"] = t.id
		}
	case html.DoctypeNode:
		pub, sys := "", ""
		for _, a := range n.Attr {
			switch a.Key {
			case "public":
				pub = a.Val
			case "system":
				sys = a.Val
			}
		}
		d["publicId"] = pub
		d["systemId"] = sys
	}
	if depth != 0 && children > 0 {
		var kids []any
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			kids = append(kids, s.describe(c, ch, childDepth(depth), pierce))
		}
		d["children"] = kids
	}
	return d
}

func childDepth(depth int) int {
	if depth < 0 {
		return depth
	}
	return depth - 1
}

// onPage runs fn on the session's page loop and returns its result.
func (s *Session) onPage(fn func(c *browser.Context) (any, error)) (any, error) {
	var res any
	var ferr error
	err := s.target.page.Do(func(c *browser.Context) { res, ferr = fn(c) })
	if err != nil {
		return nil, serverError(err.Error())
	}
	return res, ferr
}

func domGetDocument(r *request) (any, error) {
	p := struct {
		Depth  *int
		Pierce bool
	}{}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	depth := 1
	if p.Depth != nil {
		depth = *p.Depth
	}
	r.s.setEnabled("DOM", true)
	return r.s.onPage(func(c *browser.Context) (any, error) {
		return map[string]any{"root": r.s.describe(c, c.Document(), depth, p.Pierce)}, nil
	})
}

func domGetFlattenedDocument(r *request) (any, error) {
	return r.s.onPage(func(c *browser.Context) (any, error) {
		var nodes []any
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			d := r.s.describe(c, n, 0, false)
			nodes = append(nodes, d)
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				walk(ch)
			}
		}
		walk(c.Document())
		return map[string]any{"nodes": nodes}, nil
	})
}

func domDescribeNode(r *request) (any, error) {
	var p struct {
		nodeRef
		Depth  *int
		Pierce bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	depth := 0
	if p.Depth != nil {
		depth = *p.Depth
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p.nodeRef)
		if err != nil {
			return nil, err
		}
		return map[string]any{"node": r.s.describe(c, n, depth, p.Pierce)}, nil
	})
}

func domQuerySelector(r *request) (any, error) {
	var p struct {
		NodeID   int64
		Selector string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		root := r.s.nodeByID(p.NodeID)
		if root == nil {
			return nil, errNoNode
		}
		n, err := c.QuerySelector(root, p.Selector)
		if err != nil {
			return nil, serverError("DOM Error while querying")
		}
		if n == nil {
			return map[string]any{"nodeId": 0}, nil
		}
		return map[string]any{"nodeId": r.s.nodeID(n)}, nil
	})
}

func domQuerySelectorAll(r *request) (any, error) {
	var p struct {
		NodeID   int64
		Selector string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		root := r.s.nodeByID(p.NodeID)
		if root == nil {
			return nil, errNoNode
		}
		ns, err := c.QuerySelectorAll(root, p.Selector)
		if err != nil {
			return nil, serverError("DOM Error while querying")
		}
		ids := make([]int64, 0, len(ns))
		for _, n := range ns {
			ids = append(ids, r.s.nodeID(n))
		}
		return map[string]any{"nodeIds": ids}, nil
	})
}

func domResolveNode(r *request) (any, error) {
	var p struct {
		nodeRef
		ObjectGroup        string
		ExecutionContextID int64
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p.nodeRef)
		if err != nil {
			return nil, err
		}
		ec := t.defaultExec(c)
		if p.ExecutionContextID != 0 {
			if e := t.exec(p.ExecutionContextID); e != nil && e.ctx.MainWorld() == c.MainWorld() {
				ec = e
			}
		}
		if ec == nil {
			return nil, serverError("Cannot find context with specified id")
		}
		ro, err := ec.remote(ec.ctx.Wrap(n), false, p.ObjectGroup)
		if err != nil {
			return nil, err
		}
		return map[string]any{"object": ro}, nil
	})
}

func domRequestNode(r *request) (any, error) {
	var p struct{ ObjectID string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, nodeRef{ObjectID: p.ObjectID})
		if err != nil {
			return nil, err
		}
		return map[string]any{"nodeId": r.s.nodeID(n)}, nil
	})
}

func domPushBackend(r *request) (any, error) {
	var p struct{ BackendNodeIDs []int64 }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(p.BackendNodeIDs))
	for _, b := range p.BackendNodeIDs {
		if n := r.s.target.nodeByBackend(b); n != nil {
			ids = append(ids, r.s.nodeID(n))
		} else {
			ids = append(ids, 0)
		}
	}
	return map[string]any{"nodeIds": ids}, nil
}

func domRequestChildNodes(r *request) (any, error) {
	var p struct {
		NodeID int64
		Depth  *int
		Pierce bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	depth := 1
	if p.Depth != nil {
		depth = *p.Depth
	}
	_, err := r.s.onPage(func(c *browser.Context) (any, error) {
		n := r.s.nodeByID(p.NodeID)
		if n == nil {
			return nil, errNoNode
		}
		kids := []any{}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			kids = append(kids, r.s.describe(c, ch, childDepth(depth), p.Pierce))
		}
		r.s.event("DOM.setChildNodes", map[string]any{"parentId": p.NodeID, "nodes": kids})
		return nil, nil
	})
	return nil, err
}

func quadOf(x, y, w, h float64) []float64 {
	return []float64{x, y, x + w, y, x + w, y + h, x, y + h}
}

func domGetBoxModel(r *request) (any, error) {
	var p nodeRef
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p)
		if err != nil {
			return nil, err
		}
		if n.Type == html.TextNode && n.Parent != nil {
			n = n.Parent
		}
		if n.Type != html.ElementNode {
			return nil, serverError("Could not compute box model.")
		}
		content, padding, border, margin, ok := c.BoxModel(n)
		if !ok {
			return nil, serverError("Could not compute box model.")
		}
		q := func(r [4]float64) []float64 { return quadOf(r[0], r[1], r[2], r[3]) }
		return map[string]any{"model": map[string]any{
			"content": q(content), "padding": q(padding), "border": q(border), "margin": q(margin),
			"width": int(math.Round(border[2])), "height": int(math.Round(border[3])),
		}}, nil
	})
}

func domGetContentQuads(r *request) (any, error) {
	var p nodeRef
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p)
		if err != nil {
			return nil, err
		}
		if n.Type == html.TextNode && n.Parent != nil {
			n = n.Parent
		}
		if n.Type != html.ElementNode {
			return nil, serverError("Could not compute content quads.")
		}
		rects := c.ContentQuads(n)
		if len(rects) == 0 {
			return nil, serverError("Could not compute content quads.")
		}
		quads := make([][]float64, len(rects))
		for i, r := range rects {
			quads[i] = quadOf(r[0], r[1], r[2], r[3])
		}
		return map[string]any{"quads": quads}, nil
	})
}

func domScrollIntoView(r *request) (any, error) {
	var p nodeRef
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p)
		if err != nil {
			return nil, err
		}
		if !c.IsConnected(n) {
			return nil, serverError("Node is detached from document")
		}
		c.ScrollIntoView(n)
		return nil, nil
	})
}

func domFocus(r *request) (any, error) {
	var p nodeRef
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p)
		if err != nil {
			return nil, err
		}
		c.Focus(n)
		return nil, nil
	})
}

func domGetOuterHTML(r *request) (any, error) {
	var p nodeRef
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n, err := r.s.resolveNodeRef(c, p)
		if err != nil {
			return nil, err
		}
		if n == c.Document() {
			return map[string]any{"outerHTML": c.DocumentHTML()}, nil
		}
		return map[string]any{"outerHTML": c.OuterHTML(n)}, nil
	})
}

func domGetAttributes(r *request) (any, error) {
	var p struct{ NodeID int64 }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n := r.s.nodeByID(p.NodeID)
		if n == nil {
			return nil, errNoNode
		}
		attrs := []string{}
		for _, a := range n.Attr {
			attrs = append(attrs, a.Key, a.Val)
		}
		return map[string]any{"attributes": attrs}, nil
	})
}

// domJSOp builds a handler that calls fn with this = node and the named
// params as arguments.
func domJSOp(fn string, names ...string) handler {
	return func(r *request) (any, error) {
		var raw map[string]any
		if err := r.decode(&raw); err != nil {
			return nil, err
		}
		var ref nodeRef
		r.decode(&ref)
		return r.s.onPage(func(c *browser.Context) (any, error) {
			n, err := r.s.resolveNodeRef(c, ref)
			if err != nil {
				return nil, err
			}
			vm := c.VM()
			args := make([]js.Value, 0, len(names))
			for _, k := range names {
				if v, ok := raw[k]; ok {
					args = append(args, toValue(vm, v))
				} else {
					args = append(args, js.Undefined)
				}
			}
			if _, err := c.CallFunction(fn, c.Wrap(n), args...); err != nil {
				return nil, serverError(err.Error())
			}
			return nil, nil
		})
	}
}

func domNodeForLocation(r *request) (any, error) {
	var p struct{ X, Y float64 }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		n := c.HitTest(p.X, p.Y)
		if n == nil {
			return nil, serverError("No node found at given location")
		}
		return map[string]any{"backendNodeId": r.s.target.backendID(n), "nodeId": r.s.nodeID(n), "frameId": r.s.target.id}, nil
	})
}

var searchResults = struct {
	m map[string][]*html.Node
}{m: map[string][]*html.Node{}}

func domPerformSearch(r *request) (any, error) {
	var p struct{ Query string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		var found []*html.Node
		if ns, err := c.QuerySelectorAll(c.Document(), p.Query); err == nil {
			found = ns
		} else if v, err := c.CallFunction(`function (q) {
			if (typeof document.evaluate !== 'function') return null;
			try {
				const r = document.evaluate(q, document, null, 7, null);
				const out = []; for (let i = 0; i < r.snapshotLength; i++) out.push(r.snapshotItem(i));
				return out;
			} catch (e) { return null; }
		}`, js.Undefined, js.Str(p.Query)); err == nil && !v.IsUndefined() && !v.IsNull() {
			arr := v.Object()
			for _, k := range keysOf(arr) {
				if n := c.NodeOf(jsGet(arr, k)); n != nil {
					found = append(found, n)
				}
			}
		}
		if found == nil {
			q := strings.ToLower(p.Query)
			var walk func(n *html.Node)
			walk = func(n *html.Node) {
				if n.Type == html.TextNode && strings.Contains(strings.ToLower(n.Data), q) && n.Parent != nil {
					found = append(found, n.Parent)
				}
				for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
					walk(ch)
				}
			}
			walk(c.Document())
		}
		id := randomID()
		r.s.target.mu.Lock()
		searchResults.m[id] = found
		r.s.target.mu.Unlock()
		return map[string]any{"searchId": id, "resultCount": len(found)}, nil
	})
}

func domGetSearchResults(r *request) (any, error) {
	var p struct {
		SearchID           string
		FromIndex, ToIndex int
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	r.s.target.mu.Lock()
	found := searchResults.m[p.SearchID]
	r.s.target.mu.Unlock()
	if p.FromIndex < 0 || p.ToIndex > len(found) || p.FromIndex > p.ToIndex {
		return nil, serverError("Invalid search result range")
	}
	ids := []int64{}
	for _, n := range found[p.FromIndex:p.ToIndex] {
		ids = append(ids, r.s.nodeID(n))
	}
	return map[string]any{"nodeIds": ids}, nil
}

func domCollectClassNames(r *request) (any, error) {
	var p struct{ NodeID int64 }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	n := r.s.nodeByID(p.NodeID)
	if n == nil {
		return nil, errNoNode
	}
	seen := map[string]bool{}
	names := []string{}
	_, err := r.s.onPage(func(c *browser.Context) (any, error) {
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			for _, a := range n.Attr {
				if a.Key == "class" {
					for _, cl := range strings.Fields(a.Val) {
						if !seen[cl] {
							seen[cl] = true
							names = append(names, cl)
						}
					}
				}
			}
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				walk(ch)
			}
		}
		walk(n)
		return nil, nil
	})
	return map[string]any{"classNames": names}, err
}
