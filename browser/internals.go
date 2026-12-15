package browser

import (
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// ElementInternals and form-associated custom elements (HTML §4.13.7,
// §4.10.17).

type internalsState struct {
	el      *html.Node
	obj     *goja.Object
	flags   validity
	message string
	value   goja.Value // submission value; nil means null
	states  *goja.Object
	aria    map[string]string
}

// faceRecord is the last form owner and disabled state reported to a
// form-associated custom element through its callbacks.
type faceRecord struct {
	form     *html.Node
	disabled bool
}

var ariaMixinProps = []string{"role", "ariaActiveDescendantElement", "ariaAtomic", "ariaAutoComplete", "ariaBrailleLabel",
	"ariaBrailleRoleDescription", "ariaBusy", "ariaChecked", "ariaColCount", "ariaColIndex", "ariaColIndexText",
	"ariaColSpan", "ariaCurrent", "ariaDescription", "ariaDisabled", "ariaExpanded", "ariaHasPopup", "ariaHidden",
	"ariaInvalid", "ariaKeyShortcuts", "ariaLabel", "ariaLevel", "ariaLive", "ariaModal", "ariaMultiLine",
	"ariaMultiSelectable", "ariaOrientation", "ariaPlaceholder", "ariaPosInSet", "ariaPressed", "ariaReadOnly",
	"ariaRelevant", "ariaRequired", "ariaRoleDescription", "ariaRowCount", "ariaRowIndex", "ariaRowIndexText",
	"ariaRowSpan", "ariaSelected", "ariaSetSize", "ariaSort", "ariaValueMax", "ariaValueMin", "ariaValueNow",
	"ariaValueText"}

// isFACE reports whether n is a form-associated custom element.
func (c *Context) isFACE(n *html.Node) bool {
	if c.ce.defs == nil || c.customState[n] != "custom" {
		return false
	}
	d := c.ce.defs[n]
	return d != nil && d.formAssociated
}

func (c *Context) internalsOf(this goja.Value) *internalsState {
	o, _ := this.(*goja.Object)
	if o != nil && c.ce.internalsObj != nil {
		if st := c.ce.internalsObj[o]; st != nil {
			return st
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

func (c *Context) faceInternals(this goja.Value, what string) *internalsState {
	st := c.internalsOf(this)
	if !c.isFACE(st.el) {
		c.throwDOM("NotSupportedError", "Failed to execute '"+what+"' on 'ElementInternals': The target element is not a form-associated custom element.")
	}
	return st
}

func (c *Context) installElementInternals(he *class) {
	vm := c.vm
	ei := c.defineClass("ElementInternals", nil, nil)
	he.method("attachInternals", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		c.ceInit()
		fail := func(msg string) {
			c.throwDOM("NotSupportedError", "Failed to execute 'attachInternals' on 'HTMLElement': "+msg)
		}
		if _, ok := c.ce.isValues[n]; ok {
			fail("Unable to attach ElementInternals to a customized built-in element.")
		}
		def := c.lookupCustomDef(c.ownerDocument(n), n.Namespace, n.Data, "")
		if def == nil {
			fail("Unable to attach ElementInternals to non-custom elements.")
		}
		if def.disableInternals {
			fail("ElementInternals is disabled by disabledFeature static field.")
		}
		if c.ce.internals[n] != nil {
			fail("ElementInternals for the specified element was already attached.")
		}
		if s := c.customState[n]; s != "precustomized" && s != "custom" {
			fail("The element is not a custom element.")
		}
		st := &internalsState{el: n, obj: ei.instance(), aria: map[string]string{}}
		c.ce.internals[n] = st
		c.ce.internalsObj[st.obj] = st
		return st.obj
	})

	ei.getter("shadowRoot", func(this goja.Value) goja.Value {
		st := c.internalsOf(this)
		r := c.shadowRoots[st.el]
		if r == nil || !c.shadowOf(r).availableToInternals {
			return goja.Null()
		}
		return c.wrap(r)
	})
	ei.method("setFormValue", func(call goja.FunctionCall) goja.Value {
		st := c.faceInternals(call.This, "setFormValue")
		v := call.Argument(0)
		switch {
		case isNullish(v):
			st.value = nil
		default:
			if o, ok := v.(*goja.Object); ok && c.isFormDataLike(o) {
				st.value = c.copyFormData(o)
			} else if ok && c.isBlobLike(o) {
				st.value = o
			} else {
				st.value = vm.ToValue(v.String())
			}
		}
		return goja.Undefined()
	})
	ei.getter("form", func(this goja.Value) goja.Value {
		st := c.faceInternals(this, "form")
		return c.wrap(c.formOwner(st.el))
	})
	ei.method("setValidity", func(call goja.FunctionCall) goja.Value {
		st := c.faceInternals(call.This, "setValidity")
		var f validity
		if o, ok := call.Argument(0).(*goja.Object); ok {
			get := func(k string) bool { v := o.Get(k); return v != nil && v.ToBoolean() }
			f = validity{valueMissing: get("valueMissing"), typeMismatch: get("typeMismatch"),
				patternMismatch: get("patternMismatch"), tooLong: get("tooLong"), tooShort: get("tooShort"),
				rangeUnderflow: get("rangeUnderflow"), rangeOverflow: get("rangeOverflow"),
				stepMismatch: get("stepMismatch"), badInput: get("badInput"), customError: get("customError")}
		}
		msgArg := call.Argument(1)
		msg := ""
		if !goja.IsUndefined(msgArg) {
			msg = msgArg.String()
		}
		if !f.valid() && msg == "" {
			c.throwType("Failed to execute 'setValidity' on 'ElementInternals': The second argument should not be empty if one or more flags in the first argument are true.")
		}
		if a := call.Argument(2); !goja.IsUndefined(a) {
			an := c.nodeArg(a)
			if an == nil {
				c.throwType("Failed to execute 'setValidity' on 'ElementInternals': parameter 3 is not of type 'HTMLElement'.")
			}
			inside := false
			for p := an; p != nil; p = c.parentOrHost(p) {
				if p == st.el {
					inside = true
					break
				}
			}
			if !inside {
				c.throwDOM("NotFoundError", "Failed to execute 'setValidity' on 'ElementInternals': The validation anchor is not a shadow-including descendant of the element.")
			}
		}
		st.flags = f
		if f.valid() {
			msg = ""
		}
		st.message = msg
		c.mutationVersion++
		return goja.Undefined()
	})
	ei.getter("willValidate", func(this goja.Value) goja.Value {
		return vm.ToValue(c.willValidate(c.faceInternals(this, "willValidate").el))
	})
	ei.getter("validity", func(this goja.Value) goja.Value {
		return c.validityObject(c.faceInternals(this, "validity").el)
	})
	ei.getter("validationMessage", func(this goja.Value) goja.Value {
		return vm.ToValue(c.validationMessage(c.faceInternals(this, "validationMessage").el))
	})
	ei.method("checkValidity", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.checkValidity(c.faceInternals(call.This, "checkValidity").el))
	})
	ei.method("reportValidity", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.checkValidity(c.faceInternals(call.This, "reportValidity").el))
	})
	ei.getter("labels", func(this goja.Value) goja.Value {
		return c.staticNodeList(c.labelsFor(c.faceInternals(this, "labels").el))
	})
	ei.getter("states", func(this goja.Value) goja.Value {
		st := c.internalsOf(this)
		if st.states == nil {
			if mk, ok := goja.AssertFunction(c.native.Get("newCustomStateSet")); ok {
				v, err := mk(goja.Undefined())
				if err != nil {
					panic(err)
				}
				st.states, _ = v.(*goja.Object)
			}
		}
		return st.states
	})
	for _, name := range ariaMixinProps {
		name := name
		ei.accessor(name, func(this goja.Value) goja.Value {
			if v, ok := c.internalsOf(this).aria[name]; ok {
				return vm.ToValue(v)
			}
			return goja.Null()
		}, func(this goja.Value, v goja.Value) {
			st := c.internalsOf(this)
			if isNullish(v) {
				delete(st.aria, name)
			} else {
				st.aria[name] = v.String()
			}
		})
	}
}

// hasCustomState reports whether n's ElementInternals states contain name
// (the :state() pseudo-class).
func (c *Context) hasCustomState(n *html.Node, name string) bool {
	st := c.ce.internals[n]
	if st == nil || st.states == nil {
		return false
	}
	has, ok := goja.AssertFunction(st.states.Get("has"))
	if !ok {
		return false
	}
	v, err := has(st.states, c.vm.ToValue(name))
	return err == nil && v.ToBoolean()
}

func (c *Context) parentOrHost(n *html.Node) *html.Node {
	if n.Parent != nil {
		return n.Parent
	}
	return c.shadowHosts[n]
}

func (c *Context) isFormDataLike(o *goja.Object) bool {
	fd := c.vm.Get("FormData")
	return fd != nil && c.instanceOf(o, fd)
}

func (c *Context) isBlobLike(o *goja.Object) bool {
	b := c.vm.Get("Blob")
	return b != nil && c.instanceOf(o, b)
}

func (c *Context) instanceOf(o *goja.Object, ctor goja.Value) bool {
	co, ok := ctor.(*goja.Object)
	if !ok {
		return false
	}
	proto, ok := co.Get("prototype").(*goja.Object)
	if !ok {
		return false
	}
	for p := o.Prototype(); p != nil; p = p.Prototype() {
		if p == proto {
			return true
		}
	}
	return false
}

// copyFormData snapshots a FormData's entries as an array of [name, value].
func (c *Context) copyFormData(o *goja.Object) goja.Value {
	entries, ok := goja.AssertFunction(c.vm.Get("Array").(*goja.Object).Get("from"))
	if !ok {
		return goja.Undefined()
	}
	v, err := entries(goja.Undefined(), o)
	if err != nil {
		panic(err)
	}
	return v
}

// faceEntries returns the form data set entries of a form-associated
// custom element.
func (c *Context) faceEntries(n *html.Node) []formEntry {
	st := c.ce.internals[n]
	if st == nil || st.value == nil {
		return nil
	}
	if o, ok := st.value.(*goja.Object); ok {
		if arr, ok := o.Export().([]any); ok && !c.isBlobLike(o) {
			var out []formEntry
			for i := range arr {
				pair, _ := o.Get(strconv.Itoa(i)).(*goja.Object)
				if pair == nil {
					continue
				}
				out = append(out, c.faceEntry(pair.Get("0").String(), pair.Get("1")))
			}
			return out
		}
	}
	name := attr(n, "name")
	if name == "" {
		return nil
	}
	return []formEntry{c.faceEntry(name, st.value)}
}

func (c *Context) faceEntry(name string, v goja.Value) formEntry {
	if o, ok := v.(*goja.Object); ok && c.isBlobLike(o) {
		return formEntry{name: name, obj: o}
	}
	return formEntry{name: name, value: v.String()}
}

// faceRefresh resets the form owner and disabled state of the
// form-associated custom elements, enqueueing their callbacks on change.
func (c *Context) faceRefresh() {
	if len(c.ce.face) == 0 || c.ce.faceHold > 0 {
		return
	}
	for _, n := range c.ce.faceList {
		rec := c.ce.face[n]
		if rec == nil || !c.isFACE(n) {
			continue
		}
		if f := c.formOwner(n); f != rec.form {
			rec.form = f
			c.ceEnqueueCallback(n, "formAssociatedCallback", c.wrap(f))
		}
		if d := c.isDisabled(n); d != rec.disabled {
			rec.disabled = d
			c.ceEnqueueCallback(n, "formDisabledCallback", c.vm.ToValue(d))
		}
	}
}

// faceRegister starts tracking a newly upgraded form-associated custom
// element: reset its form owner and report a disabled state.
func (c *Context) faceRegister(n *html.Node) {
	if c.ce.face == nil {
		c.ce.face = map[*html.Node]*faceRecord{}
	}
	rec := &faceRecord{}
	c.mutationVersion++
	if c.ce.face[n] == nil {
		c.ce.faceList = append(c.ce.faceList, n)
	}
	c.ce.face[n] = rec
	if f := c.formOwner(n); f != nil {
		rec.form = f
		c.ceEnqueueCallback(n, "formAssociatedCallback", c.wrap(f))
	}
	if c.isDisabled(n) {
		rec.disabled = true
		c.ceEnqueueCallback(n, "formDisabledCallback", c.vm.ToValue(true))
	}
}

// installARIA reflects the ARIAMixin attributes on Element.
func (c *Context) installARIA(elem *class) {
	for _, prop := range ariaMixinProps {
		if strings.HasSuffix(prop, "Element") || strings.HasSuffix(prop, "Elements") {
			continue
		}
		name := "role"
		if prop != "role" {
			name = "aria-" + strings.ToLower(prop[4:])
		}
		elem.accessor(prop, func(this goja.Value) goja.Value {
			if v, ok := getAttr(c.thisElement(this), name); ok {
				return c.vm.ToValue(v)
			}
			return goja.Null()
		}, func(this goja.Value, v goja.Value) {
			n := c.thisElement(this)
			if goja.IsNull(v) {
				c.removeAttribute(n, name)
				return
			}
			c.setAttribute(n, name, v.String())
		})
	}
}
