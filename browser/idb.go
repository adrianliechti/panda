package browser

import "github.com/dop251/goja"

// Script-implemented event targets can have an event parent, the way the
// IndexedDB spec's "get the parent" makes request events propagate to the
// transaction and then to the connection. The event path of a target that is
// not a node follows these links (see eventPath).

// installEventParents adds N.setEventParent(target, parent); a non-object
// parent removes the link.
func (c *Context) installEventParents() {
	_ = c.native.Set("setEventParent", func(call goja.FunctionCall) goja.Value {
		child, ok := call.Argument(0).(*goja.Object)
		if !ok {
			return goja.Undefined()
		}
		if p, ok := call.Argument(1).(*goja.Object); ok && p != child {
			if c.eventParents == nil {
				c.eventParents = map[*goja.Object]*goja.Object{}
			}
			c.eventParents[child] = p
		} else {
			delete(c.eventParents, child)
		}
		return goja.Undefined()
	})
}

// scriptEventPath extends path (holding a non-node target) with the target's
// event parents.
func (c *Context) scriptEventPath(path []*goja.Object) []*goja.Object {
	for p := c.eventParents[path[0]]; p != nil && len(path) < 32; p = c.eventParents[p] {
		path = append(path, p)
	}
	return path
}
