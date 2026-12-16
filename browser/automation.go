package browser

import "golang.org/x/net/html"

// Read-only node helpers for automation front-ends (CDP DOM domain, MCP).
// Call them on the page's event loop.

// NodeType returns the DOM nodeType of n (1 element, 3 text, 9 document, ...).
func (c *Context) NodeType(n *html.Node) int { return c.nodeType(n) }

// NodeName returns the DOM nodeName of n ("DIV", "#text", ...).
func (c *Context) NodeName(n *html.Node) string { return nodeName(n) }

// ShadowRoot returns the shadow root attached to host and its mode
// ("open" or "closed"), or nil.
func (c *Context) ShadowRoot(host *html.Node) (*html.Node, string) {
	r := c.shadowRoots[host]
	if r == nil {
		return nil, ""
	}
	return r, c.shadowModes[r]
}

// TemplateContent returns the content fragment of a template element.
func (c *Context) TemplateContent(n *html.Node) *html.Node { return c.templateContent[n] }

// IsConnected reports whether n is in the document (through shadow hosts).
func (c *Context) IsConnected(n *html.Node) bool { return c.isConnected(n) }

// MutationVersion increases with every DOM mutation of this document. Agents
// compare it before and after an action to tell whether the page changed.
func (c *Context) MutationVersion() uint64 { return uint64(c.mutationVersion) }

// LoadState reports whether a navigation is pending, whether the current
// document has fired load, and how many requests are in flight.
func (c *Context) LoadState() (navigating, loaded bool, inflight int) {
	p := c.page
	return p.pendingNav != nil, p.loaded, p.inflight
}

// Title returns the document's title.
func (c *Context) Title() string { return c.documentTitle() }

// LoopContext returns the page's current document context. Only call it on
// the page loop, e.g. from an event subscriber (subscribers run on the loop,
// where Page.Do would deadlock).
func (p *Page) LoopContext() *Context { return p.ctx }

// InnerText returns the innerText of an element (the rendered text).
func (c *Context) InnerText(n *html.Node) string { return c.innerText(n) }

// ShadowHost returns the host of a shadow root (nil if root is not one).
func (c *Context) ShadowHost(root *html.Node) *html.Node { return c.shadowHosts[root] }

// Origin returns the serialized origin of the document ("null" if opaque).
func (c *Context) Origin() string { return c.origin() }
