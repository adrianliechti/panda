package browser

// Text control selection APIs of <input> and <textarea>: selectionStart,
// selectionEnd, selectionDirection, select(), setSelectionRange() and
// setRangeText(), with the queued select and selectionchange events.

import (
	"math"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// selectionAPIApplies reports whether selectionStart, selectionEnd,
// selectionDirection, setRangeText and setSelectionRange apply to n.
func selectionAPIApplies(n *html.Node) bool {
	if isTag(n, "textarea") {
		return true
	}
	if !isTag(n, "input") {
		return false
	}
	switch inputType(n) {
	case "text", "search", "url", "tel", "password":
		return true
	}
	return false
}

// hasSelectableText reports whether select() selects text in n (types
// with no selectable text, such as date or color, do nothing).
func hasSelectableText(n *html.Node) bool {
	if selectionAPIApplies(n) {
		return true
	}
	if isTag(n, "input") {
		switch inputType(n) {
		case "email", "number":
			return true
		}
	}
	return false
}

// textSelection returns n's selection clamped to its value.
func (c *Context) textSelection(n *html.Node) (int, int) {
	l := utf16Len(c.controlValue(n))
	s := c.selection[n]
	end := min(s[1], l)
	return min(s[0], end), end
}

func (c *Context) selectionDirection(n *html.Node) string {
	if d, ok := c.hstate().selDir[n]; ok {
		return d
	}
	return "none"
}

// setSelectionRange implements "set the selection range".
func (c *Context) setTextSelection(n *html.Node, start, end int, dir string) {
	l := utf16Len(c.controlValue(n))
	end = max(0, min(end, l))
	start = max(0, min(start, end))
	if dir != "forward" && dir != "backward" {
		dir = "none"
	}
	os, oe := c.textSelection(n)
	_, had := c.selection[n]
	c.selection[n] = [2]int{start, end}
	c.hstate().selDir[n] = dir
	if !had || os != start || oe != end {
		c.scheduleSelectionChange(n)
	}
}

// caretToEnd moves the text entry cursor to the end of the value,
// unselecting any selected text and resetting the selection direction.
func (c *Context) caretToEnd(n *html.Node) {
	l := utf16Len(c.controlValue(n))
	c.selection[n] = [2]int{l, l}
	delete(c.hstate().selDir, n)
}

// scheduleSelectionChange queues one selectionchange event for n, folding
// changes made before it fires.
func (c *Context) scheduleSelectionChange(n *html.Node) {
	hs := c.hstate()
	if hs.selChange[n] {
		return
	}
	hs.selChange[n] = true
	c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		delete(hs.selChange, n)
		c.dispatchSimple(c.wrap(n), "selectionchange", true, false)
		return goja.Undefined()
	}), 0, false, nil)
}

// selectionOffset converts a selection IDL value (unsigned long?).
func selectionOffset(v goja.Value) int {
	if goja.IsNull(v) {
		return 0
	}
	return int(toUint32(v))
}

func (c *Context) installSelectionAPI(cl *class) {
	vm := c.vm
	check := func(n *html.Node) {
		if !selectionAPIApplies(n) {
			c.throwDOM("InvalidStateError", "The input element's type ('"+inputType(n)+"') does not support selection.")
		}
	}
	cl.accessor("selectionStart", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if !selectionAPIApplies(n) {
			return goja.Null()
		}
		s, _ := c.textSelection(n)
		return vm.ToValue(s)
	}, func(this goja.Value, v goja.Value) {
		n := c.thisElement(this)
		check(n)
		start := selectionOffset(v)
		_, end := c.textSelection(n)
		c.setTextSelection(n, start, max(start, end), c.selectionDirection(n))
	})
	cl.accessor("selectionEnd", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if !selectionAPIApplies(n) {
			return goja.Null()
		}
		_, e := c.textSelection(n)
		return vm.ToValue(e)
	}, func(this goja.Value, v goja.Value) {
		n := c.thisElement(this)
		check(n)
		start, _ := c.textSelection(n)
		c.setTextSelection(n, start, selectionOffset(v), c.selectionDirection(n))
	})
	cl.accessor("selectionDirection", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if !selectionAPIApplies(n) {
			return goja.Null()
		}
		return vm.ToValue(c.selectionDirection(n))
	}, func(this goja.Value, v goja.Value) {
		n := c.thisElement(this)
		check(n)
		s, e := c.textSelection(n)
		dir := ""
		if !goja.IsNull(v) {
			dir = v.String()
		}
		c.setTextSelection(n, s, e, dir)
	})
	cl.method("select", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		if !hasSelectableText(n) {
			return goja.Undefined()
		}
		c.setTextSelection(n, 0, math.MaxInt32, "none")
		c.addTimer(vm.ToValue(func(goja.FunctionCall) goja.Value {
			c.dispatchSimple(c.wrap(n), "select", true, false)
			return goja.Undefined()
		}), 0, false, nil)
		return goja.Undefined()
	})
	cl.method("setSelectionRange", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		start, end := selectionOffset(call.Argument(0)), selectionOffset(call.Argument(1))
		dir := ""
		if d := call.Argument(2); !goja.IsUndefined(d) {
			dir = d.String()
		}
		check(n)
		c.setTextSelection(n, start, end, dir)
		return goja.Undefined()
	})
	cl.method("setRangeText", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		if len(call.Arguments) == 2 {
			c.throwType("Failed to execute 'setRangeText': 2 arguments is not a valid overload.")
		}
		repl := argString(call, 0)
		explicit := len(call.Arguments) >= 3
		var start, end int
		mode := "preserve"
		if explicit {
			start, end = int(toUint32(call.Argument(1))), int(toUint32(call.Argument(2)))
			if m := call.Argument(3); !goja.IsUndefined(m) {
				switch ms := m.String(); ms {
				case "select", "start", "end", "preserve":
					mode = ms
				default:
					c.throwType("Failed to execute 'setRangeText': The provided value '" + ms + "' is not a valid enum value of type SelectionMode.")
				}
			}
		}
		check(n)
		if explicit && start > end {
			c.throwDOM("IndexSizeError", "The provided start value is larger than the end value.")
		}
		selStart, selEnd := c.textSelection(n)
		if !explicit {
			start, end = selStart, selEnd
		}
		u := toUTF16(c.controlValue(n))
		start, end = min(start, len(u)), min(end, len(u))
		ru := toUTF16(repl)
		nv := fromUTF16(u[:start]) + repl + fromUTF16(u[end:])
		c.setRawValue(n, nv)
		newEnd := start + len(ru)
		switch mode {
		case "select":
			selStart, selEnd = start, newEnd
		case "start":
			selStart, selEnd = start, start
		case "end":
			selStart, selEnd = newEnd, newEnd
		default:
			delta := len(ru) - (end - start)
			if selStart > end {
				selStart += delta
			} else if selStart > start {
				selStart = start
			}
			if selEnd > end {
				selEnd += delta
			} else if selEnd > start {
				selEnd = newEnd
			}
		}
		c.setTextSelection(n, selStart, selEnd, c.selectionDirection(n))
		return goja.Undefined()
	})
}

// setRawValue sets the value of an input or textarea as an edit (dirty,
// sanitized) without moving the text entry cursor.
func (c *Context) setRawValue(n *html.Node, v string) {
	if isTag(n, "textarea") {
		c.values[n] = normalizeNewlines(v)
	} else {
		c.values[n] = c.sanitize(n, inputType(n), v)
		delete(c.hstate().cleanValue, n)
	}
	c.mutationVersion++
}

// normalizeNewlines replaces CRLF pairs and lone CRs with LF.
func normalizeNewlines(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// childTextContent concatenates n's Text children.
func childTextContent(n *html.Node) string {
	var b strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.TextNode {
			b.WriteString(ch.Data)
		}
	}
	return b.String()
}
