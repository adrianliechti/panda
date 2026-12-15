package browser

// The popover API (HTML §6.12): the popover attribute, showPopover(),
// hidePopover(), togglePopover(), popovertarget invokers and the
// :popover-open state (selector.go reads it via selPopoverOpen).
//
// Not modeled: light dismiss, the top layer's rendering, hint popovers'
// separate stack, and focus restoration.

import (
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// popoverState is a popover element's visibility state.
type popoverState struct {
	showing  bool
	invoker  *html.Node
	toggling bool // the "popover showing or hiding" flag

	// popover toggle task tracker (coalesces toggle events)
	pending    bool
	pendingOld string
	pendingGen int
}

// popoverMode returns the state of n's popover attribute: "auto", "manual",
// "hint" or "" (no popover). Invalid values are "manual".
func popoverMode(n *html.Node) string {
	if n == nil || n.Type != html.ElementNode || n.Namespace != "" {
		return ""
	}
	v, ok := getAttr(n, "popover")
	if !ok {
		return ""
	}
	switch strings.ToLower(v) {
	case "", "auto":
		return "auto"
	case "hint":
		return "hint"
	}
	return "manual"
}

func (c *Context) popoverStateOf(n *html.Node) *popoverState {
	if c.sel.popovers == nil {
		c.sel.popovers = map[*html.Node]*popoverState{}
	}
	st := c.sel.popovers[n]
	if st == nil {
		st = &popoverState{}
		c.sel.popovers[n] = st
	}
	return st
}

// popoverShowing reports whether n's popover visibility state is showing. A
// popover removed from the document is hidden (the removing steps).
func (c *Context) popoverShowing(n *html.Node) bool {
	st := c.sel.popovers[n]
	if st == nil || !st.showing {
		return false
	}
	if !c.isConnected(n) {
		c.popoverSetHidden(n, st)
		return false
	}
	return true
}

func (c *Context) popoverSetHidden(n *html.Node, st *popoverState) {
	st.showing = false
	st.invoker = nil
	for i, p := range c.sel.autoPopovers {
		if p == n {
			c.sel.autoPopovers = append(c.sel.autoPopovers[:i:i], c.sel.autoPopovers[i+1:]...)
			break
		}
	}
}

// checkPopoverValidity implements "check popover validity".
func (c *Context) checkPopoverValidity(n *html.Node, expectShowing, throw bool) bool {
	if popoverMode(n) == "" {
		if throw {
			c.throwDOM("NotSupportedError", "Not supported on elements that do not have a valid value for the 'popover' attribute.")
		}
		return false
	}
	if showing := c.popoverShowing(n); showing != expectShowing {
		return false
	}
	if !c.isConnected(n) || isTag(n, "dialog") && c.selIsModal(n) {
		if throw {
			c.throwDOM("InvalidStateError", "Invalid on disconnected popover elements or modal dialogs.")
		}
		return false
	}
	return true
}

// firePopoverBeforeToggle fires beforetoggle and reports whether it wasn't
// canceled.
func (c *Context) firePopoverBeforeToggle(n *html.Node, oldState, newState string, cancelable bool) bool {
	ev := c.newEventObject("ToggleEvent", "beforetoggle", false, cancelable)
	c.setEventField(ev, "oldState", oldState)
	c.setEventField(ev, "newState", newState)
	return c.dispatch(c.wrap(n).(*goja.Object), ev)
}

// queuePopoverToggle implements "queue a popover toggle event task":
// pending toggle events of the same popover coalesce into one.
func (c *Context) queuePopoverToggle(n *html.Node, oldState, newState string) {
	st := c.popoverStateOf(n)
	if st.pending {
		oldState = st.pendingOld
	}
	st.pending, st.pendingOld = true, oldState
	st.pendingGen++
	gen := st.pendingGen
	c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		if !st.pending || st.pendingGen != gen {
			return goja.Undefined()
		}
		st.pending = false
		ev := c.newEventObject("ToggleEvent", "toggle", false, false)
		c.setEventField(ev, "oldState", oldState)
		c.setEventField(ev, "newState", newState)
		c.dispatch(c.wrap(n).(*goja.Object), ev)
		return goja.Undefined()
	}), 0, false, nil)
}

// showPopover implements "show popover".
func (c *Context) showPopover(n *html.Node, throw bool, invoker *html.Node) {
	if !c.checkPopoverValidity(n, false, throw) {
		return
	}
	st := c.popoverStateOf(n)
	nested := st.toggling
	st.toggling = true
	defer func() {
		if !nested {
			st.toggling = false
		}
	}()
	if !c.firePopoverBeforeToggle(n, "closed", "open", true) {
		return
	}
	if !c.checkPopoverValidity(n, false, throw) {
		return
	}
	if popoverMode(n) == "auto" {
		// close the open auto popovers this one isn't nested in
		for i := len(c.sel.autoPopovers) - 1; i >= 0; i-- {
			if i >= len(c.sel.autoPopovers) {
				continue
			}
			p := c.sel.autoPopovers[i]
			if p == n || c.selFlatContains(p, n) || invoker != nil && c.selFlatContains(p, invoker) {
				break
			}
			c.hidePopover(p, true, false)
		}
		if !c.checkPopoverValidity(n, false, throw) {
			return
		}
		c.sel.autoPopovers = append(c.sel.autoPopovers, n)
	}
	st.showing = true
	st.invoker = invoker
	c.queuePopoverToggle(n, "closed", "open")
}

// hidePopover implements "hide popover" (focus restoration not modeled).
func (c *Context) hidePopover(n *html.Node, fireEvents, throw bool) {
	if !c.checkPopoverValidity(n, true, throw) {
		return
	}
	st := c.popoverStateOf(n)
	nested := st.toggling
	st.toggling = true
	defer func() {
		if !nested {
			st.toggling = false
		}
	}()
	if popoverMode(n) == "auto" {
		// auto popovers opened after this one close first
		for i := len(c.sel.autoPopovers) - 1; i >= 0; i-- {
			if i >= len(c.sel.autoPopovers) {
				continue
			}
			p := c.sel.autoPopovers[i]
			if p == n {
				break
			}
			c.hidePopover(p, fireEvents, false)
		}
	}
	if fireEvents {
		c.firePopoverBeforeToggle(n, "open", "closed", false)
		if !c.checkPopoverValidity(n, true, throw) {
			return
		}
	}
	c.popoverSetHidden(n, st)
	if fireEvents {
		c.queuePopoverToggle(n, "open", "closed")
	}
}

// popoverTargetElement returns the popover an invoker button controls.
func (c *Context) popoverTargetElement(node *html.Node) *html.Node {
	switch {
	case isTag(node, "button"):
	case isTag(node, "input"):
		switch inputType(node) {
		case "button", "submit", "reset", "image":
		default:
			return nil
		}
	default:
		return nil
	}
	if c.isDisabled(node) || c.formOwner(node) != nil && c.isSubmitButton(node) {
		return nil
	}
	id, ok := getAttr(node, "popovertarget")
	if !ok || id == "" {
		return nil
	}
	pop := findFirst(rootOf(node), func(x *html.Node) bool { return attr(x, "id") == id })
	if popoverMode(pop) == "" {
		return nil
	}
	return pop
}

// popoverTargetActivation implements the popover target attribute
// activation behavior of a button whose click (on target) wasn't canceled.
func (c *Context) popoverTargetActivation(node, target *html.Node) {
	pop := c.popoverTargetElement(node)
	if pop == nil {
		return
	}
	if target != nil && c.selFlatContains(pop, target) && c.selFlatContains(node, pop) {
		return
	}
	action := strings.ToLower(attr(node, "popovertargetaction"))
	showing := c.popoverShowing(pop)
	switch {
	case action == "show" && showing, action == "hide" && !showing:
		return
	case showing:
		c.hidePopover(pop, true, false)
	case c.checkPopoverValidity(pop, false, false):
		c.showPopover(pop, false, node)
	}
}

// installPopoverAPI defines the popover methods on HTMLElement.prototype.
func (c *Context) installPopoverAPI(he *class) {
	vm := c.vm
	source := func(v goja.Value) *html.Node {
		if o, ok := v.(*goja.Object); ok {
			if s := o.Get("source"); s != nil && !isNullish(s) {
				return c.nodeArg(s)
			}
		}
		return nil
	}
	he.method("showPopover", func(call goja.FunctionCall) goja.Value {
		c.showPopover(c.thisElement(call.This), true, source(call.Argument(0)))
		return goja.Undefined()
	})
	he.method("hidePopover", func(call goja.FunctionCall) goja.Value {
		c.hidePopover(c.thisElement(call.This), true, true)
		return goja.Undefined()
	})
	he.method("togglePopover", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		arg := call.Argument(0)
		var force *bool
		var invoker *html.Node
		if o, ok := arg.(*goja.Object); ok {
			if f := o.Get("force"); f != nil && !goja.IsUndefined(f) {
				b := f.ToBoolean()
				force = &b
			}
			invoker = source(arg)
		} else if !goja.IsUndefined(arg) {
			b := arg.ToBoolean()
			force = &b
		}
		showing := c.popoverShowing(n)
		switch {
		case showing && (force == nil || !*force):
			c.hidePopover(n, true, true)
		case force == nil || *force:
			c.showPopover(n, true, invoker)
		default:
			c.checkPopoverValidity(n, showing, true)
		}
		return vm.ToValue(c.popoverShowing(n))
	})
	c.selSetLength(he.proto, "showPopover", 0)
	c.selSetLength(he.proto, "hidePopover", 0)
	c.selSetLength(he.proto, "togglePopover", 0)
}
