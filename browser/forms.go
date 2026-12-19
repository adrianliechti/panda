package browser

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

var inputTypes = map[string]bool{
	"hidden": true, "text": true, "search": true, "tel": true, "url": true, "email": true, "password": true,
	"date": true, "month": true, "week": true, "time": true, "datetime-local": true, "number": true, "range": true,
	"color": true, "checkbox": true, "radio": true, "file": true, "submit": true, "image": true, "reset": true, "button": true,
}

func inputType(n *html.Node) string {
	t := strings.ToLower(strings.TrimSpace(attr(n, "type")))
	if inputTypes[t] {
		return t
	}
	return "text"
}

func valueMode(t string) string {
	switch t {
	case "hidden", "submit", "image", "reset", "button":
		return "default"
	case "checkbox", "radio":
		return "default/on"
	case "file":
		return "filename"
	}
	return "value"
}

func isTextLike(n *html.Node) bool {
	if isTag(n, "textarea") {
		return true
	}
	if !isTag(n, "input") {
		return false
	}
	switch inputType(n) {
	case "text", "search", "tel", "url", "email", "password", "number", "date", "month", "week", "time", "datetime-local":
		return true
	}
	return false
}

func isCheckable(n *html.Node) bool {
	if !isTag(n, "input") {
		return false
	}
	t := inputType(n)
	return t == "checkbox" || t == "radio"
}

func isFormControl(n *html.Node) bool {
	return isTag(n, "button", "input", "select", "textarea", "optgroup", "option", "fieldset")
}

// isDisabled implements "actually disabled" for form controls.
func (c *Context) isDisabled(n *html.Node) bool {
	if !isFormControl(n) && !c.isFACE(n) {
		return false
	}
	if hasAttr(n, "disabled") {
		return true
	}
	if isTag(n, "option") {
		if p := n.Parent; p != nil && isTag(p, "optgroup") && hasAttr(p, "disabled") {
			return true
		}
		return false
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "fieldset") && hasAttr(p, "disabled") {
			if legend := firstChildTag(p, "legend"); legend != nil && containsNode(legend, n) {
				continue
			}
			return true
		}
	}
	return false
}

// controlValue returns the current value of input, textarea or select.
func (c *Context) controlValue(n *html.Node) string {
	switch {
	case isTag(n, "input"):
		t := inputType(n)
		switch valueMode(t) {
		case "value":
			if v, ok := c.values[n]; ok {
				return v
			}
			return c.sanitize(n, t, attr(n, "value"))
		case "default":
			return attr(n, "value")
		case "default/on":
			if v, ok := getAttr(n, "value"); ok {
				return v
			}
			return "on"
		}
		return ""
	case isTag(n, "textarea"):
		if v, ok := c.values[n]; ok {
			return v
		}
		return normalizeNewlines(childTextContent(n))
	case isTag(n, "select"):
		opts := c.selectOptions(n)
		if i := c.selectedIndex(n); i >= 0 && i < len(opts) {
			return c.optionValue(opts[i])
		}
		return ""
	case isTag(n, "button", "option", "output", "data", "li", "param"):
		if isTag(n, "option") {
			return c.optionValue(n)
		}
		if isTag(n, "output") {
			return textContent(n)
		}
		return attr(n, "value")
	}
	return ""
}

// setControlValue sets the value of a form control as a script would.
func (c *Context) setControlValue(n *html.Node, v string) {
	switch {
	case isTag(n, "input"):
		t := inputType(n)
		switch valueMode(t) {
		case "value":
			old := c.controlValue(n)
			v = c.sanitize(n, t, v)
			c.values[n] = v
			delete(c.hstate().cleanValue, n)
			if v != old {
				c.caretToEnd(n)
			}
			c.lyStateChanged(n)
		case "default", "default/on":
			c.setAttribute(n, "value", v)
		case "filename":
			if v != "" {
				c.throwDOM("InvalidStateError", "This input element accepts a filename, which may only be programmatically set to the empty string.")
			}
		}
	case isTag(n, "textarea"):
		old := c.controlValue(n)
		c.values[n] = normalizeNewlines(v)
		if c.values[n] != old {
			c.caretToEnd(n)
		}
		c.lyStateChanged(n)
	case isTag(n, "select"):
		c.syncSelect(n)
		found := false
		hs := c.hstate()
		for _, o := range c.selectOptions(n) {
			sel := !found && c.optionValue(o) == v
			if sel {
				found = true
				hs.optDirty[o] = true
			}
			c.selectedState[o] = sel
		}
		c.lyStateChanged(n)
	}
}

// SetValue sets an input's value (automation helper; no events fired).
func (c *Context) SetValue(n *html.Node, v string) { c.setControlValue(n, v) }

// Value returns the current value of a form control.
func (c *Context) Value(n *html.Node) string { return c.controlValue(n) }

func (c *Context) isChecked(n *html.Node) bool {
	if v, ok := c.checkedState[n]; ok {
		return v
	}
	return hasAttr(n, "checked")
}

// Checked reports a checkbox or radio's checkedness.
func (c *Context) Checked(n *html.Node) bool { return c.isChecked(n) }

func (c *Context) setChecked(n *html.Node, v bool) {
	c.checkedState[n] = v
	c.lyStateChanged(n)
	if v && inputType(n) == "radio" {
		for _, o := range c.radioGroup(n) {
			if o != n {
				c.checkedState[o] = false
			}
		}
	}
}

func (c *Context) radioGroup(n *html.Node) []*html.Node {
	name := attr(n, "name")
	if name == "" {
		return []*html.Node{n}
	}
	form := c.formOwner(n)
	return findAll(rootOf(n), func(o *html.Node) bool {
		return isTag(o, "input") && inputType(o) == "radio" && attr(o, "name") == name && c.formOwner(o) == form
	})
}

func (c *Context) formOwner(n *html.Node) *html.Node {
	if id, ok := getAttr(n, "form"); ok && (isFormControl(n) || isTag(n, "output", "object") || c.isFACE(n)) && c.isConnected(n) {
		if f := findFirst(rootOf(n), func(x *html.Node) bool { return attr(x, "id") == id }); f != nil && isTag(f, "form") {
			return f
		}
		return nil
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "form") {
			return p
		}
	}
	return nil
}

// selectOptions returns sel's list of options: its option descendants in
// tree order, except those below an option, hr, datalist or nested select,
// or below a second optgroup.
func (c *Context) selectOptions(sel *html.Node) []*html.Node {
	var out []*html.Node
	var walk func(p *html.Node, inGroup bool)
	walk = func(p *html.Node, inGroup bool) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			if ch.Namespace == "" {
				switch ch.Data {
				case "option":
					out = append(out, ch)
					continue
				case "select", "hr", "datalist":
					continue
				case "optgroup":
					if !inGroup {
						walk(ch, true)
					}
					continue
				}
			}
			walk(ch, inGroup)
		}
	}
	walk(sel, false)
	return out
}

// optionSelectedRaw is an option's selectedness.
func (c *Context) optionSelectedRaw(o *html.Node) bool {
	if v, ok := c.selectedState[o]; ok {
		return v
	}
	return hasAttr(o, "selected")
}

// selectOf returns the select whose list of options contains o.
func (c *Context) selectOf(o *html.Node) *html.Node {
	if o.Parent == nil {
		return nil
	}
	return c.selectContaining(o.Parent)
}

// selectDisplaySize is the select's display size.
func selectDisplaySize(sel *html.Node) int64 {
	if v, ok := parseHTMLNonNegInt(attr(sel, "size")); ok && v > 0 {
		return v
	}
	if hasAttr(sel, "multiple") {
		return 4
	}
	return 1
}

// syncSelect makes sure sel's options have had their selectedness set
// once (the selectedness setting algorithm runs as options are inserted;
// trees built by fragment parsers get it on first use).
func (c *Context) syncSelect(sel *html.Node) {
	if sel == nil {
		return
	}
	if hs := c.hstate(); !hs.selInit[sel] {
		c.selectednessSetting(sel)
	}
}

// selectednessSetting is the select's selectedness setting algorithm.
func (c *Context) selectednessSetting(sel *html.Node) {
	c.hstate().selInit[sel] = true
	if hasAttr(sel, "multiple") {
		return
	}
	opts := c.selectOptions(sel)
	var selected []*html.Node
	for _, o := range opts {
		if c.optionSelectedRaw(o) {
			selected = append(selected, o)
		}
	}
	if len(selected) == 0 {
		if selectDisplaySize(sel) == 1 {
			for _, o := range opts {
				if !c.isDisabled(o) {
					c.selectedState[o] = true
					c.lyStateChanged(o)
					break
				}
			}
		}
		return
	}
	for _, o := range selected[:len(selected)-1] {
		c.selectedState[o] = false
		c.lyStateChanged(o)
	}
}

// optionSelectedAttrChanged runs when an option's selected attribute is
// added or removed.
func (c *Context) optionSelectedAttrChanged(o *html.Node) {
	hs := c.hstate()
	sel := c.selectOf(o)
	c.syncSelect(sel)
	if hs.optDirty[o] {
		return
	}
	on := hasAttr(o, "selected")
	c.selectedState[o] = on
	if sel == nil {
		return
	}
	if on && !hasAttr(sel, "multiple") {
		for _, x := range c.selectOptions(sel) {
			if x != o {
				c.selectedState[x] = false
			}
		}
	}
	c.selectednessSetting(sel)
}

func (c *Context) selectedIndex(sel *html.Node) int {
	c.syncSelect(sel)
	for i, o := range c.selectOptions(sel) {
		if c.optionSelectedRaw(o) {
			return i
		}
	}
	return -1
}

func (c *Context) setSelectedIndex(sel *html.Node, i int) {
	c.syncSelect(sel)
	hs := c.hstate()
	for j, o := range c.selectOptions(sel) {
		c.selectedState[o] = j == i
		if j == i {
			hs.optDirty[o] = true
		}
	}
	c.lyStateChanged(sel)
}

func (c *Context) optionSelected(o *html.Node) bool {
	c.syncSelect(c.selectOf(o))
	return c.optionSelectedRaw(o)
}

// setOptionSelected implements the option's selected setter.
func (c *Context) setOptionSelected(o *html.Node, v bool) {
	sel := c.selectOf(o)
	c.syncSelect(sel)
	old := c.optionSelectedRaw(o)
	c.selectedState[o] = v
	c.hstate().optDirty[o] = true
	c.lyStateChanged(o)
	if sel == nil {
		return
	}
	if v && !hasAttr(sel, "multiple") {
		for _, x := range c.selectOptions(sel) {
			if x != o {
				c.selectedState[x] = false
			}
		}
	}
	if old != v {
		c.selectednessSetting(sel)
	}
}

func (c *Context) optionValue(o *html.Node) string {
	if v, ok := getAttr(o, "value"); ok {
		return v
	}
	return c.optionText(o)
}

func (c *Context) optionText(o *html.Node) string {
	var sb strings.Builder
	walkDescendants(o, func(n *html.Node) bool {
		if isTag(n, "script") || (n.Namespace == "svg" && n.Data == "script") {
			return false
		}
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		return true
	})
	return strings.Join(strings.Fields(sb.String()), " ")
}

func (c *Context) listedElements(form *html.Node) []*html.Node {
	return findAll(rootOf(form), func(n *html.Node) bool {
		if !isTag(n, "button", "fieldset", "input", "object", "output", "select", "textarea") && !c.isFACE(n) {
			return false
		}
		if isTag(n, "input") && inputType(n) == "image" {
			return false
		}
		return c.formOwner(n) == form
	})
}

// ---------------------------------------------------------------------------
// Constraint validation

type validity struct {
	valueMissing, typeMismatch, patternMismatch, tooLong, tooShort     bool
	rangeUnderflow, rangeOverflow, stepMismatch, badInput, customError bool
}

func (v validity) valid() bool {
	return !(v.valueMissing || v.typeMismatch || v.patternMismatch || v.tooLong || v.tooShort ||
		v.rangeUnderflow || v.rangeOverflow || v.stepMismatch || v.badInput || v.customError)
}

func (c *Context) willValidate(n *html.Node) bool {
	if c.isDisabled(n) {
		return false
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if isTag(p, "datalist") {
			return false
		}
	}
	switch {
	case c.isFACE(n):
		return !hasAttr(n, "readonly")
	case isTag(n, "input"):
		switch inputType(n) {
		case "hidden", "reset", "button":
			return false
		}
		return !hasAttr(n, "readonly")
	case isTag(n, "textarea"):
		return !hasAttr(n, "readonly")
	case isTag(n, "select"):
		return true
	case isTag(n, "button"):
		t := strings.ToLower(attr(n, "type"))
		return t == "" || t == "submit"
	}
	return false
}

func (c *Context) validityOf(n *html.Node) validity {
	var v validity
	if c.isFACE(n) {
		if st := c.ce.internals[n]; st != nil && c.willValidate(n) {
			return st.flags
		}
		return v
	}
	if !isTag(n, "input", "select", "textarea", "button", "output", "fieldset", "object") {
		return v
	}
	if msg := c.customValidity[n]; msg != "" {
		v.customError = true
	}
	switch {
	case isTag(n, "input"):
		c.inputValidity(n, &v)
	case isTag(n, "textarea"):
		val := c.controlValue(n)
		v.valueMissing = hasAttr(n, "required") && val == "" && !c.isDisabled(n) && !hasAttr(n, "readonly")
		if c.userValidity[n] {
			if ml, ok := parseHTMLNonNegInt(attr(n, "maxlength")); ok && int64(utf16Len(val)) > ml {
				v.tooLong = true
			}
			if ml, ok := parseHTMLNonNegInt(attr(n, "minlength")); ok && val != "" && int64(utf16Len(val)) < ml {
				v.tooShort = true
			}
		}
	case isTag(n, "select"):
		if hasAttr(n, "required") {
			i := c.selectedIndex(n)
			opts := c.selectOptions(n)
			if i < 0 {
				v.valueMissing = true
			} else if i == 0 && c.optionValue(opts[0]) == "" && !hasAttr(n, "multiple") && opts[0].Parent == n {
				v.valueMissing = true
			}
		}
	}
	return v
}

func anyRequired(nodes []*html.Node) bool {
	for _, n := range nodes {
		if hasAttr(n, "required") {
			return true
		}
	}
	return false
}

var emailRe = mustRe(`^[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

func (c *Context) jsRegexMatch(pattern, s string) bool {
	re, err := jsConstruct(jsGet(c.realm.Global(), "RegExp"), js.Str(pattern), js.Str("u"))
	if err != nil {
		return true
	}
	test, ok := assertFunction(jsGet(re, "test"))
	if !ok {
		return true
	}
	r, err := test(re.Value(), js.Str(s))
	return err != nil || r.Truthy()
}

func (c *Context) validationMessage(n *html.Node) string {
	if c.isFACE(n) {
		if st := c.ce.internals[n]; st != nil && c.willValidate(n) {
			return st.message
		}
		return ""
	}
	if !c.willValidate(n) {
		return ""
	}
	v := c.validityOf(n)
	switch {
	case v.customError:
		return c.customValidity[n]
	case v.valueMissing:
		if isCheckable(n) && inputType(n) == "checkbox" {
			return "Please check this box if you want to proceed."
		}
		if isTag(n, "select") || inputType(n) == "radio" {
			return "Please select an item in the list."
		}
		return "Please fill out this field."
	case v.typeMismatch:
		if inputType(n) == "email" {
			return "Please enter an email address."
		}
		return "Please enter a URL."
	case v.patternMismatch:
		return "Please match the requested format."
	case v.rangeUnderflow:
		return "Value must be greater than or equal to " + attr(n, "min") + "."
	case v.rangeOverflow:
		return "Value must be less than or equal to " + attr(n, "max") + "."
	case v.tooLong:
		return "Please shorten this text."
	case v.tooShort:
		return "Please lengthen this text."
	case v.stepMismatch:
		return "Please enter a valid value."
	}
	return ""
}

// checkValidity fires invalid on an invalid control and reports validity.
func (c *Context) checkValidity(n *html.Node) bool {
	if !c.willValidate(n) || c.validityOf(n).valid() {
		return true
	}
	c.dispatchSimple(c.wrap(n), "invalid", false, true)
	return false
}

// validityObject returns n's ValidityState, a live view of its validity.
func (c *Context) validityObject(n *html.Node) js.Value {
	if c.validityObjs == nil {
		c.validityObjs = map[*html.Node]*js.Object{}
		c.validityNodes = map[*js.Object]*html.Node{}
	}
	if o := c.validityObjs[n]; o != nil {
		return o.Value()
	}
	o := c.classes["ValidityState"].instance()
	c.validityObjs[n] = o
	c.validityNodes[o] = n
	return o.Value()
}

func (c *Context) installValidityState() {
	vs := c.defineClass("ValidityState", nil, nil)
	flag := func(name string, get func(v validity) bool) {
		vs.getter(name, func(this js.Value) (js.Value, error) {
			o, _ := asObj(this)
			n := c.validityNodes[o]
			if n == nil {
				return js.Undefined, js.TypeError("Illegal invocation")
			}
			return js.Bool(get(c.validityOf(n))), nil
		})
	}
	flag("valueMissing", func(v validity) bool { return v.valueMissing })
	flag("typeMismatch", func(v validity) bool { return v.typeMismatch })
	flag("patternMismatch", func(v validity) bool { return v.patternMismatch })
	flag("tooLong", func(v validity) bool { return v.tooLong })
	flag("tooShort", func(v validity) bool { return v.tooShort })
	flag("rangeUnderflow", func(v validity) bool { return v.rangeUnderflow })
	flag("rangeOverflow", func(v validity) bool { return v.rangeOverflow })
	flag("stepMismatch", func(v validity) bool { return v.stepMismatch })
	flag("badInput", func(v validity) bool { return v.badInput })
	flag("customError", func(v validity) bool { return v.customError })
	flag("valid", func(v validity) bool { return v.valid() })
}

// ---------------------------------------------------------------------------
// Form submission

type formEntry struct {
	name, value string
	file        bool       // an (unselected) file input: an empty File
	obj         *js.Object // a Blob/File value (form-associated custom elements)
}

func (c *Context) formDataSet(form, submitter *html.Node) []formEntry {
	var out []formEntry
	for _, n := range c.submittableElements(form) {
		if c.isDisabled(n) {
			continue
		}
		for p := n.Parent; p != nil; p = p.Parent {
			if isTag(p, "datalist") {
				goto skip
			}
		}
		if isTag(n, "button") || (isTag(n, "input") && (inputType(n) == "submit" || inputType(n) == "image" || inputType(n) == "reset" || inputType(n) == "button")) {
			if n != submitter {
				continue
			}
		}
		if isCheckable(n) && !c.isChecked(n) {
			continue
		}
		if isTag(n, "object", "fieldset", "output") {
			continue
		}
		if c.isFACE(n) {
			out = append(out, c.faceEntries(n)...)
			continue
		}
		{
			name := attr(n, "name")
			if isTag(n, "input") && inputType(n) == "image" {
				if name != "" {
					name += "."
				}
				out = append(out, formEntry{name: name + "x", value: "0"}, formEntry{name: name + "y", value: "0"})
				continue
			}
			if name == "" {
				continue
			}
			switch {
			case isTag(n, "select"):
				for _, o := range c.selectOptions(n) {
					if c.optionSelected(o) && !c.isDisabled(o) {
						out = append(out, formEntry{name: name, value: c.optionValue(o)})
					}
				}
			case isTag(n, "input") && inputType(n) == "file":
				out = append(out, formEntry{name: name, file: true})
			case isTag(n, "textarea"):
				out = append(out, formEntry{name: name, value: strings.ReplaceAll(c.controlValue(n), "\n", "\r\n")})
			default:
				out = append(out, formEntry{name: name, value: c.controlValue(n)})
			}
			if dn := attr(n, "dirname"); dn != "" && (isTag(n, "textarea") || isTextLike(n)) {
				out = append(out, formEntry{name: dn, value: "ltr"})
			}
		}
	skip:
	}
	return out
}

// FormData returns a form's data set as name/value pairs.
func (c *Context) FormData(form *html.Node) [][2]string {
	var out [][2]string
	for _, e := range c.formDataSet(form, nil) {
		out = append(out, [2]string{e.name, e.value})
	}
	return out
}

// requestSubmit validates the form, fires submit and submits.
func (c *Context) requestSubmit(form, submitter *html.Node) {
	if c.submitting[form] {
		return
	}
	noValidate := hasAttr(form, "novalidate") || (submitter != nil && hasAttr(submitter, "formnovalidate"))
	if !noValidate {
		valid := true
		for _, n := range c.listedElements(form) {
			if !c.checkValidity(n) {
				valid = false
			}
		}
		if !valid {
			return
		}
	}
	ev := c.newEventObject("SubmitEvent", "submit", true, true)
	if submitter != nil {
		c.setEventField(ev, "submitter", c.wrap(submitter))
	}
	c.submitting[form] = true
	ok := c.dispatch(c.wrap(form).Object(), ev)
	delete(c.submitting, form)
	if !ok {
		return
	}
	c.submitForm(form, submitter)
}

func (c *Context) submitForm(form, submitter *html.Node) {
	if !c.isConnected(form) {
		return
	}
	pick := func(formAttr, attrName string) (string, bool) {
		if submitter != nil {
			if v, ok := getAttr(submitter, formAttr); ok {
				return v, true
			}
		}
		return getAttr(form, attrName)
	}
	method, _ := pick("formmethod", "method")
	method = strings.ToLower(method)
	if method != "post" && method != "dialog" {
		method = "get"
	}
	if method == "dialog" {
		for p := form.Parent; p != nil; p = p.Parent {
			if isTag(p, "dialog") {
				var result *string
				if submitter != nil {
					if isTag(submitter, "input") && inputType(submitter) == "image" {
						s := "0,0"
						result = &s
					} else if v, ok := getAttr(submitter, "value"); ok {
						result = &v
					}
				}
				c.closeDialog(p, result)
				break
			}
		}
		return
	}
	action, ok := pick("formaction", "action")
	var target *url.URL
	if !ok || strings.TrimSpace(action) == "" {
		u := *c.url
		target = &u
	} else {
		u, err := c.resolve(action)
		if err != nil {
			return
		}
		target = u
	}
	enctype, _ := pick("formenctype", "enctype")
	enctype = strings.ToLower(enctype)
	entries := c.formDataSet(form, submitter)
	fd := c.realm.NewObject()
	_ = fd
	ev := c.newEventObject("Event", "formdata", true, false)
	c.dispatch(c.wrap(form).Object(), ev)

	// The browsing context the form targets (formtarget/target/<base target>).
	navTarget := c.hyperlinkTarget(form, "target")
	if submitter != nil {
		if t, ok := getAttr(submitter, "formtarget"); ok {
			navTarget = t
		}
	}
	if target.Scheme == "javascript" {
		c.navigateTarget(navTarget, &navRequest{url: target, histIndex: -1})
		return
	}
	req := &navRequest{method: http.MethodGet, referrer: c.url.String(), histIndex: -1,
		initiator: c, source: form, formEntries: entries} // the navigate event's (navigation.go)
	if submitter != nil {
		req.source = submitter
	}
	if method == "get" {
		vals := url.Values{}
		var parts []string
		for _, e := range entries {
			parts = append(parts, url.QueryEscape(e.name)+"="+url.QueryEscape(e.value))
		}
		_ = vals
		target.RawQuery = strings.Join(parts, "&")
		req.url = target
	} else {
		req.method = http.MethodPost
		req.url = target
		switch enctype {
		case "multipart/form-data":
			var buf bytes.Buffer
			w := multipart.NewWriter(&buf)
			for _, e := range entries {
				_ = w.WriteField(e.name, e.value)
			}
			_ = w.Close()
			req.body = buf.Bytes()
			req.contentType = w.FormDataContentType()
		case "text/plain":
			var sb strings.Builder
			for _, e := range entries {
				fmt.Fprintf(&sb, "%s=%s\r\n", e.name, e.value)
			}
			req.body = []byte(sb.String())
			req.contentType = "text/plain"
		default:
			var parts []string
			for _, e := range entries {
				parts = append(parts, url.QueryEscape(e.name)+"="+url.QueryEscape(e.value))
			}
			req.body = []byte(strings.Join(parts, "&"))
			req.contentType = "application/x-www-form-urlencoded"
		}
	}
	c.navigateTarget(navTarget, req)
}

func (c *Context) resetForm(form *html.Node) {
	hs := c.hstate()
	if hs.resetting[form] {
		return
	}
	hs.resetting[form] = true
	ok := c.dispatchSimple(c.wrap(form), "reset", true, true)
	delete(hs.resetting, form)
	if !ok {
		return
	}
	for _, n := range c.listedElements(form) {
		delete(c.values, n)
		delete(hs.cleanValue, n)
		delete(c.checkedState, n)
		delete(c.customValidity, n)
		delete(c.userValidity, n)
		if isTag(n, "select") {
			for _, o := range c.selectOptions(n) {
				delete(c.selectedState, o)
				delete(c.hstate().optDirty, o)
			}
			c.selectednessSetting(n)
		}
		if isTag(n, "output") {
			c.resetOutput(n)
		}
		if c.isFACE(n) {
			c.ceEnqueueCallback(n, "formResetCallback")
		}
	}
	c.mutationVersion++
}

// ---------------------------------------------------------------------------
// Bindings

func (c *Context) installFormElements() {
	vm := c.realm
	c.installValidityState()
	controls := []string{"HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement", "HTMLButtonElement",
		"HTMLFieldSetElement", "HTMLOutputElement", "HTMLObjectElement"}
	for _, name := range controls {
		cl := c.classes[name]
		cl.getter("form", func(this js.Value) (js.Value, error) { return c.wrap(c.formOwner(c.thisElement(this))), nil })
		cl.getter("validity", func(this js.Value) (js.Value, error) { return c.validityObject(c.thisElement(this)), nil })
		cl.getter("willValidate", func(this js.Value) (js.Value, error) { return js.Bool(c.willValidate(c.thisElement(this))), nil })
		cl.getter("validationMessage", func(this js.Value) (js.Value, error) {
			return js.Str(c.validationMessage(c.thisElement(this))), nil
		})
		cl.method("checkValidity", func(call *js.Call) (js.Value, error) {
			return js.Bool(c.checkValidity(c.thisElement(call.This()))), nil
		})
		cl.method("reportValidity", func(call *js.Call) (js.Value, error) {
			return js.Bool(c.checkValidity(c.thisElement(call.This()))), nil
		})
		cl.method("setCustomValidity", func(call *js.Call) (js.Value, error) {
			c.customValidity[c.thisElement(call.This())] = call.String(0)
			return js.Undefined, nil
		})
		if name != "HTMLFieldSetElement" && name != "HTMLObjectElement" && name != "HTMLOutputElement" {
			cl.getter("labels", func(this js.Value) (js.Value, error) {
				n := c.thisElement(this)
				return c.staticNodeList(c.labelsFor(n)), nil
			})
		}
		c.reflectString(cl, "name", "name")
		if name != "HTMLOutputElement" && name != "HTMLObjectElement" {
			c.reflectBool(cl, "disabled", "disabled")
		}
	}
	for _, name := range []string{"HTMLInputElement", "HTMLButtonElement"} {
		cl := c.classes[name]
		c.reflectURL(cl, "formAction", "formaction")
		c.reflectString(cl, "formEnctype", "formenctype")
		c.reflectString(cl, "formMethod", "formmethod")
		c.reflectBool(cl, "formNoValidate", "formnovalidate")
		c.reflectString(cl, "formTarget", "formtarget")
	}

	// <input>
	input := c.classes["HTMLInputElement"]
	input.accessor("type", func(this js.Value) (js.Value, error) { return js.Str(inputType(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "type", toStr(v))
			return nil
		})
	input.accessor("value", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if inputType(n) == "file" {
			return js.Str(""), nil
		}
		return js.Str(c.controlValue(n)), nil
	}, func(this js.Value, v js.Value) error {
		s := ""
		if !v.IsNull() {
			s = toStr(v)
		}
		c.setControlValue(c.thisElement(this), s)
		return nil
	})
	c.reflectString(input, "defaultValue", "value")
	input.accessor("checked", func(this js.Value) (js.Value, error) { return js.Bool(c.isChecked(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setChecked(c.thisElement(this), v.Truthy())
			return nil
		})
	c.reflectBool(input, "defaultChecked", "checked")
	input.accessor("indeterminate", func(this js.Value) (js.Value, error) { return js.Bool(c.indeterminate[c.thisElement(this)]), nil },
		func(this js.Value, v js.Value) error {
			if n := c.thisElement(this); v.Truthy() {
				c.indeterminate[n] = true
			} else {
				delete(c.indeterminate, n)
			}
			c.lyStateChanged(c.thisElement(this))
			return nil
		})
	for _, a := range []string{"placeholder", "min", "max", "step", "pattern", "accept", "alt", "autocomplete", "dirName"} { // inputMode: HTMLElement's
		c.reflectString(input, a, strings.ToLower(a))
	}
	c.reflectURL(input, "src", "src")
	c.reflectBool(input, "readOnly", "readonly")
	c.reflectBool(input, "required", "required")
	c.reflectBool(input, "multiple", "multiple")
	c.reflectInt(input, "maxLength", "maxlength", -1, true)
	c.reflectInt(input, "minLength", "minlength", -1, true)
	c.reflectULong(input, "size", "size", 20, true)
	c.installInputImageSize(input) // width, height (html_input_image.go)
	input.getter("list", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		id := attr(n, "list")
		if id == "" {
			return js.Null, nil
		}
		return c.wrap(findFirst(rootOf(n), func(x *html.Node) bool { return isTag(x, "datalist") && attr(x, "id") == id })), nil
	})
	input.accessor("files", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if inputType(n) != "file" {
			return js.Null, nil
		}
		hs := c.hstate()
		if l, ok := hs.files[n]; ok {
			return l, nil
		}
		var l js.Value = js.Null
		if mk, ok := assertFunction(jsGet(c.native, "makeFileList")); ok {
			if v, err := mk(js.Undefined, vm.NewArray().Value()); err == nil {
				l = v
			}
		}
		hs.files[n] = l
		return l, nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		if inputType(n) != "file" || v.IsNull() || v.IsUndefined() {
			return nil
		}
		if o, ok := asObj(v); ok {
			if fl, ok := asObj(jsGet(vm.Global(), "FileList")); ok && protoOf(o) != nil {
				if p, ok := asObj(jsGet(fl, "prototype")); ok && p == protoOf(o) {
					c.hstate().files[n] = o.Value()
				} else if c.foreignBrand(o.Value()) == "FileList" { // another realm's (membrane.go)
					c.hstate().files[n] = o.Value()
				}
			}
		}
		return nil
	})
	c.installInputValueAs(input)
	c.installSelectionAPI(input)
	input.method("stepUp", func(call *js.Call) (js.Value, error) {
		c.stepInput(c.thisElement(call.This()), 1, call.Arg(0))
		return js.Undefined, nil
	})
	input.method("stepDown", func(call *js.Call) (js.Value, error) {
		c.stepInput(c.thisElement(call.This()), -1, call.Arg(0))
		return js.Undefined, nil
	})
	input.method("showPicker", func(call *js.Call) (js.Value, error) { return js.Undefined, nil })

	// <textarea>
	ta := c.classes["HTMLTextAreaElement"]
	ta.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(c.controlValue(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setControlValue(c.thisElement(this), htmlString(v))
			return nil
		})
	ta.accessor("defaultValue", func(this js.Value) (js.Value, error) { return js.Str(childTextContent(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	ta.getter("textLength", func(this js.Value) (js.Value, error) {
		return js.Int(int64(utf16Len(c.controlValue(c.thisElement(this))))), nil
	})
	ta.getter("type", func(this js.Value) (js.Value, error) { return js.Str("textarea"), nil })
	for _, a := range []string{"placeholder", "wrap", "autocomplete", "dirName"} {
		c.reflectString(ta, a, strings.ToLower(a))
	}
	c.reflectBool(ta, "readOnly", "readonly")
	c.reflectBool(ta, "required", "required")
	c.reflectULong(ta, "rows", "rows", 2, true)
	c.reflectULong(ta, "cols", "cols", 20, true)
	c.reflectInt(ta, "maxLength", "maxlength", -1, true)
	c.reflectInt(ta, "minLength", "minlength", -1, true)
	c.installSelectionAPI(ta)

	// <select>
	sel := c.classes["HTMLSelectElement"]
	sel.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(c.controlValue(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setControlValue(c.thisElement(this), htmlString(v))
			return nil
		})
	sel.accessor("selectedIndex", func(this js.Value) (js.Value, error) { return js.Int(int64(c.selectedIndex(c.thisElement(this)))), nil },
		func(this js.Value, v js.Value) error {
			c.setSelectedIndex(c.thisElement(this), int(toInt32(v)))
			return nil
		})
	sel.getter("type", func(this js.Value) (js.Value, error) {
		if hasAttr(c.thisElement(this), "multiple") {
			return js.Str("select-multiple"), nil
		}
		return js.Str("select-one"), nil
	})
	optionsOf := func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		if v := c.selectOptionLists[o]; !v.IsUndefined() {
			return v, nil
		}
		v := c.newOptionsCollection(n)
		c.selectOptionLists[o] = v
		c.optionListOwner[v.Object()] = n
		return v, nil
	}
	sel.getter("options", optionsOf)
	sel.getter("selectedOptions", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		hs := c.hstate()
		if v := hs.selectedOpts[o]; !v.IsUndefined() {
			return v, nil
		}
		v := c.liveCollection(func() []*html.Node {
			var out []*html.Node
			for _, o := range c.selectOptions(n) {
				if c.optionSelected(o) {
					out = append(out, o)
				}
			}
			return out
		})
		hs.selectedOpts[o] = v
		return v, nil
	})
	sel.accessor("length", func(this js.Value) (js.Value, error) {
		return js.Int(int64(len(c.selectOptions(c.thisElement(this))))), nil
	},
		func(this js.Value, v js.Value) error {
			c.setOptionsLength(c.thisElement(this), v)
			return nil
		})
	c.reflectBool(sel, "multiple", "multiple")
	c.reflectBool(sel, "required", "required")
	c.reflectULong(sel, "size", "size", 0, false)
	c.reflectString(sel, "autocomplete", "autocomplete")
	sel.method("item", func(call *js.Call) (js.Value, error) {
		opts := c.selectOptions(c.thisElement(call.This()))
		i := int64(toUint32(call.Arg(0)))
		if i >= int64(len(opts)) {
			return js.Null, nil
		}
		return c.wrap(opts[i]), nil
	})
	sel.method("namedItem", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		for _, o := range c.selectOptions(c.thisElement(call.This())) {
			if attr(o, "id") == name || attr(o, "name") == name {
				return c.wrap(o), nil
			}
		}
		return js.Null, nil
	})
	sel.method("add", func(call *js.Call) (js.Value, error) {
		c.addOption(c.thisElement(call.This()), call)
		return js.Undefined, nil
	})
	sel.method("remove", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if call.Len() == 0 {
			c.removeNode(n)
			return js.Undefined, nil
		}
		c.removeOptionAt(n, call.Arg(0))
		return js.Undefined, nil
	})
	sel.method("showPicker", func(call *js.Call) (js.Value, error) { return js.Undefined, nil })
	oc := c.classes["HTMLOptionsCollection"]
	ownerOf := func(this js.Value) *html.Node {
		o, _ := asObj(this)
		if n := c.optionListOwner[o]; n != nil {
			return n
		}
		c.throwType("Illegal invocation")
		return nil
	}
	oc.method("add", func(call *js.Call) (js.Value, error) {
		c.addOption(ownerOf(call.This()), call)
		return js.Undefined, nil
	})
	oc.method("remove", func(call *js.Call) (js.Value, error) {
		c.removeOptionAt(ownerOf(call.This()), call.Arg(0))
		return js.Undefined, nil
	})
	oc.accessor("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(c.selectOptions(ownerOf(this))))), nil },
		func(this js.Value, v js.Value) error {
			c.setOptionsLength(ownerOf(this), v)
			return nil
		})
	oc.accessor("selectedIndex", func(this js.Value) (js.Value, error) { return js.Int(int64(c.selectedIndex(ownerOf(this)))), nil },
		func(this js.Value, v js.Value) error {
			c.setSelectedIndex(ownerOf(this), int(toInt32(v)))
			return nil
		})

	// <option>
	opt := c.classes["HTMLOptionElement"]
	opt.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(c.optionValue(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "value", toStr(v))
			return nil
		})
	opt.accessor("text", func(this js.Value) (js.Value, error) { return js.Str(c.optionText(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	opt.accessor("label", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "label"); ok {
			return js.Str(v), nil
		}
		return js.Str(c.optionText(n)), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "label", toStr(v))
		return nil
	})
	opt.accessor("selected", func(this js.Value) (js.Value, error) { return js.Bool(c.optionSelected(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setOptionSelected(c.thisElement(this), v.Truthy())
			return nil
		})
	c.reflectBool(opt, "defaultSelected", "selected")
	c.reflectBool(opt, "disabled", "disabled")
	opt.getter("index", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if s := c.selectOf(n); s != nil {
			for i, o := range c.selectOptions(s) {
				if o == n {
					return js.Int(int64(i)), nil
				}
			}
		}
		return js.Int(0), nil
	})
	opt.getter("form", func(this js.Value) (js.Value, error) {
		if s := c.selectOf(c.thisElement(this)); s != nil {
			return c.wrap(c.formOwner(s)), nil
		}
		return js.Null, nil
	})
	og := c.classes["HTMLOptGroupElement"]
	c.reflectBool(og, "disabled", "disabled")
	c.reflectString(og, "label", "label")
	dl := c.classes["HTMLDataListElement"]
	dl.getter("options", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		return c.liveCollection(func() []*html.Node { return findAll(n, func(x *html.Node) bool { return isTag(x, "option") }) }), nil
	})

	// <button>
	btn := c.classes["HTMLButtonElement"]
	c.reflectEnum(btn, "type", "type", []string{"submit", "reset", "button"}, "submit", "submit")
	c.reflectString(btn, "value", "value")
	// PopoverInvokerElement
	for _, cl := range []*class{btn, c.classes["HTMLInputElement"]} {
		c.reflectElement(cl, "popoverTargetElement", "popovertarget") // popover.go
		c.reflectEnum(cl, "popoverTargetAction", "popovertargetaction", []string{"toggle", "show", "hide"}, "toggle", "toggle")
	}

	// <form>
	form := c.classes["HTMLFormElement"]
	form.accessor("action", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "action"); ok && v != "" {
			return js.Str(c.resolveAttrURL(n, "action")), nil
		}
		return js.Str(c.url.String()), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "action", toStr(v))
		return nil
	})
	c.reflectEnum(form, "method", "method", []string{"get", "post", "dialog"}, "get", "get")
	c.reflectEnum(form, "enctype", "enctype", []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"},
		"application/x-www-form-urlencoded", "application/x-www-form-urlencoded")
	c.reflectEnum(form, "encoding", "enctype", []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"},
		"application/x-www-form-urlencoded", "application/x-www-form-urlencoded")
	c.reflectString(form, "name", "name")
	c.reflectString(form, "target", "target")
	c.reflectString(form, "rel", "rel")
	c.reflectString(form, "acceptCharset", "accept-charset")
	c.reflectString(form, "autocomplete", "autocomplete")
	c.reflectBool(form, "noValidate", "novalidate")
	form.getter("relList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "rel"), nil })
	form.getter("elements", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		if v := c.formElementLists[o]; !v.IsUndefined() {
			return v, nil
		}
		v := c.newFormControls(n, func() []*html.Node { return c.listedElements(n) })
		c.formElementLists[o] = v
		return v, nil
	})
	form.getter("length", func(this js.Value) (js.Value, error) {
		return js.Int(int64(len(c.listedElements(c.thisElement(this))))), nil
	})
	form.method("submit", func(call *js.Call) (js.Value, error) {
		c.submitForm(c.thisElement(call.This()), nil)
		return js.Undefined, nil
	})
	form.method("requestSubmit", func(call *js.Call) (js.Value, error) {
		f := c.thisElement(call.This())
		var submitter *html.Node
		if !isNullish(call.Arg(0)) {
			submitter = c.nodeArg(call.Arg(0))
			if submitter == nil || !c.isSubmitButton(submitter) {
				return js.Undefined, js.TypeError("Failed to execute 'requestSubmit' on 'HTMLFormElement': The specified element is not a submit button.")
			}
			if c.formOwner(submitter) != f {
				return js.Undefined, js.DOMException("NotFoundError", "The specified element is not owned by this form element.")
			}
		}
		c.requestSubmit(f, submitter)
		return js.Undefined, nil
	})
	form.method("reset", func(call *js.Call) (js.Value, error) {
		c.resetForm(c.thisElement(call.This()))
		return js.Undefined, nil
	})
	for _, name := range []string{"checkValidity", "reportValidity"} {
		form.method(name, func(call *js.Call) (js.Value, error) {
			ok := true
			for _, n := range c.listedElements(c.thisElement(call.This())) {
				if !c.checkValidity(n) {
					ok = false
				}
			}
			return js.Bool(ok), nil
		})
	}

	// <label>
	label := c.classes["HTMLLabelElement"]
	c.reflectString(label, "htmlFor", "for")
	label.getter("control", func(this js.Value) (js.Value, error) { return c.wrap(c.labelControl(c.thisElement(this))), nil })
	label.getter("form", func(this js.Value) (js.Value, error) {
		if ctl := c.labelControl(c.thisElement(this)); ctl != nil {
			return c.wrap(c.formOwner(ctl)), nil
		}
		return js.Null, nil
	})
	fs := c.classes["HTMLFieldSetElement"]
	fs.getter("type", func(this js.Value) (js.Value, error) { return js.Str("fieldset"), nil })
	fs.getter("elements", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		o := this.Object()
		hs := c.hstate()
		if v := hs.fieldsetLists[o]; !v.IsUndefined() {
			return v, nil
		}
		v := c.liveCollection(func() []*html.Node {
			return findAll(n, func(x *html.Node) bool {
				return x != n && (isTag(x, "button", "fieldset", "input", "object", "output", "select", "textarea") || c.isFACE(x))
			})
		})
		hs.fieldsetLists[o] = v
		return v, nil
	})
	c.classes["HTMLLegendElement"].getter("form", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if p := n.Parent; p != nil && isTag(p, "fieldset") {
			return c.wrap(c.formOwner(p)), nil
		}
		return js.Null, nil
	})
	out := c.classes["HTMLOutputElement"]
	out.accessor("value", func(this js.Value) (js.Value, error) { return js.Str(textContent(c.thisElement(this))), nil },
		func(this js.Value, v js.Value) error {
			c.setTextContent(c.thisElement(this), toStr(v))
			return nil
		})
	out.getter("type", func(this js.Value) (js.Value, error) { return js.Str("output"), nil })
	out.getter("htmlFor", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "for"), nil })
}

func (c *Context) isSubmitButton(n *html.Node) bool {
	if isTag(n, "button") {
		t := strings.ToLower(attr(n, "type"))
		return t == "" || t == "submit" || (t != "reset" && t != "button")
	}
	if isTag(n, "input") {
		t := inputType(n)
		return t == "submit" || t == "image"
	}
	return false
}

func (c *Context) labelControl(l *html.Node) *html.Node {
	labelable := func(n *html.Node) bool { return isLabelable(n) || c.isFACE(n) }
	if id, ok := getAttr(l, "for"); ok {
		// for resolves in a document or shadow tree only (as Chrome does),
		// against the first element with that id.
		root := rootOf(l)
		if root.Type != html.DocumentNode && c.shadowHosts[root] == nil {
			return nil
		}
		n := findFirst(root, func(x *html.Node) bool { return x.Type == html.ElementNode && attr(x, "id") == id })
		if n != nil && labelable(n) {
			return n
		}
		return nil
	}
	return findFirst(l, labelable)
}

func isLabelable(n *html.Node) bool {
	if isTag(n, "input") {
		return inputType(n) != "hidden"
	}
	return isTag(n, "button", "meter", "output", "progress", "select", "textarea")
}

func (c *Context) labelsFor(n *html.Node) []*html.Node {
	if isTag(n, "input") && inputType(n) == "hidden" {
		return nil
	}
	root := rootOf(n)
	if root.Type != html.DocumentNode && c.shadowHosts[root] == nil {
		return nil
	}
	return findAll(root, func(l *html.Node) bool { return isTag(l, "label") && c.labelControl(l) == n })
}
