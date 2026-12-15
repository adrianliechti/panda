package browser

// HTMLDialogElement: show(), showModal(), close(), requestClose() and the
// dialog focusing steps.

import (
	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// dialogFocusDelegate returns the element the dialog focusing steps focus:
// the first focusable descendant with autofocus, else the first focusable
// descendant, else the dialog itself.
func (c *Context) dialogFocusDelegate(d *html.Node) *html.Node {
	var auto, first *html.Node
	walkDescendants(d, func(x *html.Node) bool {
		if auto != nil || x.Type != html.ElementNode {
			return false
		}
		if x != d && isTag(x, "dialog") {
			return false
		}
		if c.isFocusable(x) {
			if hasAttr(x, "autofocus") {
				auto = x
				return false
			}
			if first == nil {
				first = x
			}
		}
		return true
	})
	switch {
	case auto != nil:
		return auto
	case first != nil:
		return first
	}
	return d
}

// showDialog implements show() and showModal().
func (c *Context) showDialog(d *html.Node, modal bool) {
	if hasAttr(d, "open") {
		if c.hasElemFlag(d, elemFlagModal) == modal {
			return
		}
		c.throwDOM("InvalidStateError", "The dialog is already open as a "+map[bool]string{true: "non-modal", false: "modal"}[modal]+" dialog.")
	}
	if modal {
		if !c.isConnected(d) {
			c.throwDOM("InvalidStateError", "The element is not in a Document.")
		}
		if c.selPopoverOpen(d) {
			c.throwDOM("InvalidStateError", "The dialog is already open as a Popover, and therefore cannot be opened as a modal dialog.")
		}
	}
	c.setAttribute(d, "open", "")
	if modal {
		c.setElemFlag(d, elemFlagModal, true) // :modal (selector.go)
	}
	hs := c.hstate()
	hs.dialogFocus[d] = c.focused
	c.focusTo(c.dialogFocusDelegate(d), true)
}

// closeDialog implements "close the dialog" with an optional result.
func (c *Context) closeDialog(d *html.Node, result *string) {
	if !hasAttr(d, "open") {
		return
	}
	wasModal := c.hasElemFlag(d, elemFlagModal)
	c.removeAttribute(d, "open")
	c.setElemFlag(d, elemFlagModal, false)
	if result != nil {
		c.dialogReturn[d] = *result
	}
	hs := c.hstate()
	if prev, ok := hs.dialogFocus[d]; ok {
		delete(hs.dialogFocus, d)
		within := c.focused != nil && (c.focused == d || isShadowIncludingAncestor(c, d, c.focused))
		if prev != nil && (wasModal || within) {
			c.focusTo(prev, false)
		}
	}
	c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		c.dispatchSimple(c.wrap(d), "close", false, false)
		return goja.Undefined()
	}), 0, false, nil)
}

// isShadowIncludingAncestor reports whether a is a shadow-including
// ancestor of n.
func isShadowIncludingAncestor(c *Context, a, n *html.Node) bool {
	for p := n; p != nil; {
		if p == a {
			return true
		}
		if p.Parent == nil {
			p = c.shadowHosts[p]
		} else {
			p = p.Parent
		}
	}
	return false
}

func (c *Context) installHTMLDialog(dialog *class) {
	vm := c.vm
	dialog.accessor("returnValue", func(this goja.Value) goja.Value {
		return vm.ToValue(c.dialogReturn[c.thisElement(this)])
	}, func(this goja.Value, v goja.Value) { c.dialogReturn[c.thisElement(this)] = v.String() })
	dialog.method("show", func(call goja.FunctionCall) goja.Value {
		c.showDialog(c.thisElement(call.This), false)
		return goja.Undefined()
	})
	dialog.method("showModal", func(call goja.FunctionCall) goja.Value {
		c.showDialog(c.thisElement(call.This), true)
		return goja.Undefined()
	})
	closeWith := func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		var result *string
		if v := call.Argument(0); !goja.IsUndefined(v) {
			s := v.String()
			result = &s
		}
		c.closeDialog(n, result)
		return goja.Undefined()
	}
	dialog.method("close", closeWith)
	dialog.method("requestClose", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		if !hasAttr(n, "open") {
			return goja.Undefined()
		}
		if !c.dispatchSimple(c.wrap(n), "cancel", false, true) {
			return goja.Undefined()
		}
		return closeWith(call)
	})
}

// focusFixup is the focus fixup rule of the rendering update: focus left on
// an element that stopped being focusable (removed, disabled, no longer
// rendered, as in a closed dialog) moves to the viewport.
func (c *Context) focusFixup() {
	n := c.focused
	if n == nil || n.Type != html.ElementNode {
		return
	}
	if !c.isConnected(n) || c.isDisabled(n) || c.inertAttr(n) || !isTag(n, "area") && !c.isRendered(n) {
		c.blur()
	}
}
