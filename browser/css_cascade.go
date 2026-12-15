package browser

// The cascade: style sheets of each tree scope are flattened into indexed
// rule lists, matched against elements, and the winning declaration of each
// property is found by origin, importance, tree context, element-attached
// styles, layers, specificity and order.

import (
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// cssState is a context's style state.
type cssState struct {
	version int // bumped on any change to sheets, rules or declarations

	// <style>/<link> element -> its current sheet
	elemSheets map[*html.Node]*cssSheet
	links      map[*html.Node]*cssLinkState
	// document or shadow root -> adopted sheets
	adopted    map[*html.Node][]*cssSheet
	adoptedArr map[*html.Node]*goja.Object

	sheetObjs  map[*goja.Object]*cssSheet
	ruleObjs   map[*goja.Object]*cssRule
	listObjs   map[*html.Node]*goja.Object // StyleSheetList per root
	mediaObjs  map[*goja.Object]*cssMediaList
	ruleLists  map[*goja.Object]*cssRuleList
	sheetLists map[*goja.Object]*cssStyleSheetList
	declObjs   map[*goja.Object]*cssStyleDecl
	inlineObjs map[*html.Node]*goja.Object

	// cascade cache
	cacheKey cssCacheKey
	scopes   map[*html.Node]*cssScope
	styles   map[cssStyleKey]*cssElemStyle
	inline   map[*html.Node]*cssInlineCache

	ruleSeq    int
	registered map[string]*cssRegProp
	delays     int // load-event delays held by style sheet loads
	inflight   int // style sheet downloads not applied yet (css_link.go)
	anim       *cssAnimState
	animRules  bool // a sheet or style attribute declares animations
	imports    []*cssImportFetch
}

type cssStyleKey struct {
	n      *html.Node
	pseudo string
}

type cssInlineCache struct {
	text  string
	block *cssDeclBlock
}

type cssCacheKey struct {
	mutation, css                int
	focused, hovered, pressed, t *html.Node
	form, elems                  uint64
	designMode                   string
	vw, vh                       float64
}

func (c *Context) cssState() *cssState {
	if c.css == nil {
		c.css = &cssState{
			elemSheets: map[*html.Node]*cssSheet{},
			links:      map[*html.Node]*cssLinkState{},
			adopted:    map[*html.Node][]*cssSheet{},
			adoptedArr: map[*html.Node]*goja.Object{},
			sheetObjs:  map[*goja.Object]*cssSheet{},
			ruleObjs:   map[*goja.Object]*cssRule{},
			listObjs:   map[*html.Node]*goja.Object{},
			mediaObjs:  map[*goja.Object]*cssMediaList{},
			ruleLists:  map[*goja.Object]*cssRuleList{},
			sheetLists: map[*goja.Object]*cssStyleSheetList{},
			declObjs:   map[*goja.Object]*cssStyleDecl{},
			inlineObjs: map[*html.Node]*goja.Object{},
			inline:     map[*html.Node]*cssInlineCache{},
		}
	}
	return c.css
}

// cssChanged invalidates the cascade after a CSSOM change.
func (c *Context) cssChanged() {
	st := c.cssState()
	st.version++
	c.layoutCache = nil
	c.cssAnimSchedule()
}

// ---------------------------------------------------------------------------
// User-agent style sheet

const cssUASheetText = `
html, address, blockquote, body, center, dialog, div, figure, figcaption, footer, form, header, hr, legend,
listing, main, p, plaintext, pre, search, xmp, details, summary, article, aside, h1, h2, h3, h4, h5, h6, hgroup,
nav, section, dir, dd, dl, dt, menu, ol, ul, fieldset, optgroup, option, frameset, frame { display: block; }
area, base, basefont, datalist, head, link, meta, noembed, noframes, param, rp, script, style, template, title,
noscript { display: none; }
[hidden]:not([hidden=until-found i]) { display: none; }
[hidden=until-found i] { content-visibility: hidden; }
input[type=hidden i] { display: none !important; }
audio:not([controls]) { display: none; }
dialog:not([open]) { display: none; }
[popover]:not(:popover-open):not(dialog[open]) { display: none; }
dialog:popover-open { display: block; }
li { display: list-item; text-align: match-parent; }
table { display: table; box-sizing: border-box; border-spacing: 2px; border-collapse: separate; text-indent: initial; }
caption { display: table-caption; text-align: -webkit-center; }
colgroup { display: table-column-group; }
col { display: table-column; }
thead { display: table-header-group; vertical-align: middle; }
tbody { display: table-row-group; vertical-align: middle; }
tfoot { display: table-footer-group; vertical-align: middle; }
tr { display: table-row; vertical-align: inherit; }
td, th { display: table-cell; vertical-align: inherit; padding: 1px; }
th { font-weight: bold; text-align: -internal-center; }
input, select, button, textarea, meter, progress, marquee, keygen { display: inline-block; }
ruby { display: ruby; }
rt { display: ruby-text; }
details > summary:first-of-type { display: list-item; }
slot { display: contents; }
body { margin: 8px; }
p, blockquote, figure, dl, ul, ol, menu, dir, pre, xmp, listing, plaintext { margin-block: 1em; }
blockquote, figure { margin-inline: 40px; }
dd { margin-inline-start: 40px; }
ul, ol, menu, dir { padding-inline-start: 40px; }
ol { list-style-type: decimal; }
ul ul, ol ul, menu ul, ul menu, ol menu, menu menu { list-style-type: circle; }
h1 { font-size: 2em; margin-block: 0.67em; font-weight: bold; }
h2 { font-size: 1.5em; margin-block: 0.83em; font-weight: bold; }
h3 { font-size: 1.17em; margin-block: 1em; font-weight: bold; }
h4 { margin-block: 1.33em; font-weight: bold; }
h5 { font-size: 0.83em; margin-block: 1.67em; font-weight: bold; }
h6 { font-size: 0.67em; margin-block: 2.33em; font-weight: bold; }
b, strong { font-weight: bolder; }
i, cite, em, var, dfn, address { font-style: italic; }
pre, xmp, listing, plaintext, code, kbd, samp, tt { font-family: monospace; }
pre, xmp, listing, plaintext { white-space: pre; }
textarea { white-space: pre-wrap; }
small { font-size: smaller; }
big { font-size: larger; }
sub { vertical-align: sub; font-size: smaller; }
sup { vertical-align: super; font-size: smaller; }
center { text-align: -webkit-center; }
u, ins { text-decoration: underline; }
s, strike, del { text-decoration: line-through; }
mark { background-color: yellow; color: black; }
a:any-link { color: rgb(0, 0, 238); text-decoration: underline; cursor: pointer; }
hr { color: gray; border-style: inset; border-width: 1px; margin-block: 0.5em; margin-inline: auto; overflow: hidden; }
fieldset { margin-inline: 2px; border: 2px groove rgb(192, 192, 192); padding-block: 0.35em 0.625em; padding-inline: 0.75em; min-inline-size: min-content; }
legend { padding-inline: 2px; }
iframe { border: 2px inset; }
img:is([sizes="auto" i], [sizes^="auto," i]) { contain: size; }
dialog { position: absolute; inset-inline: 0; margin: auto; border: solid; padding: 1em; background-color: white; color: black; width: fit-content; height: fit-content; }
q::before { content: open-quote; }
q::after { content: close-quote; }
bdi, output { unicode-bidi: isolate; }
bdo { unicode-bidi: bidi-override; }
[dir] { unicode-bidi: isolate; }
address, blockquote, center, div, figure, figcaption, footer, form, header, hr, legend, listing, main, p, plaintext, pre, search, xmp { unicode-bidi: isolate; }
button { text-align: center; }
input, textarea, select, button { font: -webkit-small-control; letter-spacing: normal; word-spacing: normal; text-transform: none; text-indent: 0; text-shadow: none; }
`

var (
	cssUAOnce  sync.Once
	cssUASheet *cssSheet
)

func cssUserAgentSheet() *cssSheet {
	cssUAOnce.Do(func() {
		s := &cssSheet{ua: true, loaded: true}
		s.rules = cssParseSheetText(nil, s, cssUASheetText)
		cssUASheet = s
	})
	return cssUASheet
}

// ---------------------------------------------------------------------------
// Sheets of a tree scope

// cssTreeRoot returns the document or shadow root n is in.
func (c *Context) cssTreeRoot(n *html.Node) *html.Node {
	return rootOf(n)
}

// isCSSStyleElement reports whether n is a <style> that has a style sheet.
func cssStyleTypeOK(n *html.Node) bool {
	t, ok := getAttr(n, "type")
	if !ok {
		return true
	}
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "" || t == "text/css"
}

// cssOwnerSheets lists the sheets of a tree root in order: <style> and
// <link> sheets in tree order, then adopted sheets.
func (c *Context) cssOwnerSheets(root *html.Node) []*cssSheet {
	c.cssSettle()
	if root == nil {
		return nil
	}
	var out []*cssSheet
	if c.isConnected(root) || c.shadowHosts[root] != nil {
		walkDescendants(root, func(n *html.Node) bool {
			if n.Type != html.ElementNode {
				return true
			}
			if n.Namespace == "" || n.Namespace == "svg" {
				switch n.Data {
				case "style":
					if s := c.cssStyleSheetFor(n); s != nil {
						out = append(out, s)
					}
					return false
				case "link":
					if n.Namespace == "" {
						if s := c.cssLinkSheet(n); s != nil {
							out = append(out, s)
						}
					}
					return false
				case "template":
					return false
				}
			}
			return true
		})
	}
	return out
}

func (c *Context) cssAllSheets(root *html.Node) []*cssSheet {
	out := c.cssOwnerSheets(root)
	return append(out, c.cssAdoptedSheets(root)...)
}

// ---------------------------------------------------------------------------
// Compiled scopes

type cssLayer struct {
	name     string
	parent   *cssLayer
	children []*cssLayer
	byName   map[string]*cssLayer
	rank     int
}

func newCSSLayer(name string, parent *cssLayer) *cssLayer {
	return &cssLayer{name: name, parent: parent, byName: map[string]*cssLayer{}}
}

func (l *cssLayer) child(name string) *cssLayer {
	if name != "" {
		if ch := l.byName[name]; ch != nil {
			return ch
		}
	}
	ch := newCSSLayer(name, l)
	l.children = append(l.children, ch)
	if name != "" {
		l.byName[name] = ch
	}
	return ch
}

// path resolves a dotted layer name under l, creating the layers.
func (l *cssLayer) path(name string) *cssLayer {
	cur := l
	for _, part := range strings.Split(name, ".") {
		cur = cur.child(part)
	}
	return cur
}

// assignRanks numbers layers in precedence order: sub-layers before their
// parent's own styles, the root (unlayered styles) last.
func (l *cssLayer) assignRanks(next *int) {
	for _, ch := range l.children {
		ch.assignRanks(next)
	}
	l.rank = *next
	*next++
}

type cssEntry struct {
	sel      *cssComplexSel
	compiled *selectorList
	spec     cssSpecificity
	pseudo   string
	block    *cssDeclBlock
	order    int
	layer    *cssLayer
	state    bool
	ua       bool
	host     bool // the selector can match the shadow host (from its own tree)
	slotted  *cssComplexSel
	scope    *cssScopeCond
	base     *url.URL
	starting bool
}

type cssScopeCond struct {
	start, end  []*selectorList
	parent      *cssScopeCond
	rootIsScope bool // @scope without a prelude in a <style>: the parent element
	owner       *html.Node
}

type cssScope struct {
	root       *html.Node
	entries    []*cssEntry
	index      map[string][]int
	other      []int
	hostIdx    []int // entries that may match the host
	slotted    []int
	layers     *cssLayer
	hasState   bool
	hasForm    bool
	fontFaces  []*cssRule
	keyframes  []*cssRule
	properties []*cssRule
	animIdx    []int // entries whose block declares animations (css_anim.go)
	// the sheets it was compiled from, and whether each applied, to reuse
	// it after DOM mutations that leave them alone
	sheets   []*cssSheet
	active   []bool
	mutation int
}

func (c *Context) cssValidateCache() *cssState {
	c.cssSettle()
	st := c.cssState()
	vw, vh := c.viewport()
	key := cssCacheKey{mutation: c.mutationVersion, css: st.version, focused: c.focused, hovered: c.hovered,
		pressed: c.pressed, t: c.target, vw: vw, vh: vh}
	key.form = c.cssFormFingerprint()
	key.elems = c.cssElemStateFingerprint()
	key.designMode = c.designMode
	if st.scopes == nil || key != st.cacheKey {
		// scopes only depend on the tree and the sheets
		// (a DOM mutation is checked per scope: cssScopeFor)
		if st.scopes == nil || key.css != st.cacheKey.css || key.vw != st.cacheKey.vw || key.vh != st.cacheKey.vh {
			st.scopes = map[*html.Node]*cssScope{}
		}
		st.styles = map[cssStyleKey]*cssElemStyle{}
		st.cacheKey = key
	}
	return st
}

// cssUsesDefined is set once a style sheet uses :defined.
var cssUsesDefined atomic.Bool

// cssElemStateFingerprint summarizes element states that selectors read:
// popovers, modal dialogs, custom element definitions.
func (c *Context) cssElemStateFingerprint() uint64 {
	h := uint64(len(c.sel.flags)*13 + len(c.sel.popovers)*7)
	for n, f := range c.sel.flags {
		h += cssNodeHash(n) * uint64(f)
	}
	for n := range c.sel.popovers {
		if c.selPopoverOpen(n) {
			h += cssNodeHash(n) * 3
		}
	}
	if cssUsesDefined.Load() {
		for n := range c.customState {
			if c.isDefinedElement(n) {
				h += cssNodeHash(n) * 5
			}
		}
	}
	return h
}

// cssFormFingerprint summarizes form state selectors may depend on.
func (c *Context) cssFormFingerprint() uint64 {
	h := uint64(len(c.checkedState)*31 + len(c.selectedState)*17 + len(c.values)*7 + len(c.indeterminate)*3 + len(c.userValidity))
	flags := func(m map[*html.Node]bool, salt uint64) {
		for n, v := range m {
			if v {
				h += cssNodeHash(n) * salt
			}
		}
	}
	flags(c.checkedState, 3)
	flags(c.selectedState, 5)
	flags(c.indeterminate, 7)
	flags(c.userValidity, 11)
	for n, v := range c.values {
		x := cssNodeHash(n)
		for i := 0; i < len(v); i++ {
			x = (x ^ uint64(v[i])) * 0x100000001b3
		}
		h += x
	}
	return h
}

// cssNodeHash mixes a node's address (state fingerprints).
func cssNodeHash(n *html.Node) uint64 {
	x := uint64(reflect.ValueOf(n).Pointer())
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return x
}

var cssUAScope struct {
	once  sync.Once
	scope *cssScope
}

func (c *Context) cssUAScope() *cssScope {
	cssUAScope.once.Do(func() {
		cssUAScope.scope = cssCompileScope(nil, nil, []*cssSheet{cssUserAgentSheet()}, true)
	})
	return cssUAScope.scope
}

func (c *Context) cssScopeFor(root *html.Node) *cssScope {
	st := c.cssValidateCache()
	sc := st.scopes[root]
	if sc != nil && sc.mutation == c.mutationVersion {
		return sc
	}
	sheets := c.cssAllSheets(root)
	if sc != nil && len(sc.sheets) == len(sheets) {
		same := true
		for i, s := range sheets {
			if s != sc.sheets[i] || sc.active[i] != (!s.disabled && c.cssMediaMatches(s.media)) {
				same = false
				break
			}
		}
		if same {
			sc.mutation = c.mutationVersion
			return sc
		}
	}
	sc = cssCompileScope(c, root, sheets, false)
	sc.sheets = sheets
	sc.active = make([]bool, len(sheets))
	for i, s := range sheets {
		sc.active[i] = !s.disabled && c.cssMediaMatches(s.media)
	}
	sc.mutation = c.mutationVersion
	st.scopes[root] = sc
	return sc
}

type cssCompiler struct {
	c     *Context
	sc    *cssScope
	ua    bool
	order int
	// layer statements in non-matching conditions must not register: the
	// first pass collects the layer tree from active rules only
	collectOnly bool
}

func cssCompileScope(c *Context, root *html.Node, sheets []*cssSheet, ua bool) *cssScope {
	sc := &cssScope{root: root, index: map[string][]int{}, layers: newCSSLayer("", nil)}
	cc := &cssCompiler{c: c, sc: sc, ua: ua}
	for _, s := range sheets {
		if s.disabled || !c.cssMediaMatches(s.media) {
			continue
		}
		cc.addRules(s.rules, s, sc.layers, nil, nil, 0)
	}
	next := 0
	sc.layers.assignRanks(&next)
	return sc
}

func (cc *cssCompiler) addRules(rules []*cssRule, sheet *cssSheet, layer *cssLayer, parents []*cssComplexSel, scope *cssScopeCond, depth int) {
	if depth > cssMaxNesting {
		return
	}
	for _, r := range rules {
		cc.addRule(r, sheet, layer, parents, scope, depth)
	}
}

func (cc *cssCompiler) addRule(r *cssRule, sheet *cssSheet, layer *cssLayer, parents []*cssComplexSel, scope *cssScopeCond, depth int) {
	switch r.kind {
	case cssRuleStyle:
		resolved := r.resolvedSelectors(parents)
		cc.addStyle(resolved, r, sheet, layer, parents, scope)
		cc.addRules(r.children, sheet, layer, resolved, scope, depth+1)
	case cssRuleNestedDecls:
		if parents == nil {
			// top-level nested declarations act like `:where(:scope)`
			return
		}
		cc.addBlock(parents, r.decls, r, sheet, layer, scope, true)
	case cssRuleMedia:
		if cc.c.cssMediaMatches(r.media) {
			cc.addRules(r.children, sheet, layer, parents, scope, depth+1)
		}
	case cssRuleSupports:
		if cssSupportsCondition(r.condition) {
			cc.addRules(r.children, sheet, layer, parents, scope, depth+1)
		}
	case cssRuleContainer:
		if cc.c.cssContainerMatches(r.condition) {
			cc.addRules(r.children, sheet, layer, parents, scope, depth+1)
		}
	case cssRuleLayerBlock:
		var l *cssLayer
		if r.name == "" {
			l = layer.child("")
		} else {
			l = layer.path(r.name)
		}
		cc.addRules(r.children, sheet, l, parents, scope, depth+1)
	case cssRuleLayerStatement:
		for _, n := range r.layerNames {
			layer.path(n)
		}
	case cssRuleScope:
		cond := &cssScopeCond{parent: scope}
		if r.scopeStart != nil {
			for _, cs := range r.scopeStart.list {
				for _, res := range cs.resolveNesting(parents) {
					if l, err := compileSelector(res.matchText()); err == nil {
						cond.start = append(cond.start, l)
					}
				}
			}
		} else if sheet != nil && sheet.ownerNode != nil {
			cond.owner = sheet.ownerNode.Parent
			cond.rootIsScope = true
		}
		if r.scopeEnd != nil {
			for _, cs := range r.scopeEnd.list {
				if l, err := compileSelector(cs.matchText()); err == nil {
					cond.end = append(cond.end, l)
				}
			}
		}
		cc.addRules(r.children, sheet, layer, nil, cond, depth+1)
	case cssRuleImport:
		if r.importSheet == nil || !r.importSheet.loaded || !cc.c.cssMediaMatches(r.media) {
			return
		}
		if r.supportsText != "" && !cssSupportsCondition(r.supportsText) {
			return
		}
		l := layer
		if r.hasLayer {
			if r.importLayer == "" {
				l = layer.child("")
			} else {
				l = layer.path(r.importLayer)
			}
		}
		cc.addRules(r.importSheet.rules, r.importSheet, l, nil, scope, depth+1)
	case cssRuleFontFace:
		cc.sc.fontFaces = append(cc.sc.fontFaces, r)
	case cssRuleKeyframes:
		cc.sc.keyframes = append(cc.sc.keyframes, r)
	case cssRuleProperty:
		cc.sc.properties = append(cc.sc.properties, r)
	}
}

// resolvedSelectors returns the rule's selectors made absolute (cached).
func (r *cssRule) resolvedSelectors(parents []*cssComplexSel) []*cssComplexSel {
	if parents == nil {
		if r.resolvedFor == r.sel && r.resolved != nil {
			return r.resolved
		}
		var out []*cssComplexSel
		for _, cs := range r.sel.list {
			out = append(out, cs.resolveNesting(nil)...)
		}
		r.resolved, r.resolvedFor = out, r.sel
		return out
	}
	var out []*cssComplexSel
	for _, cs := range r.sel.list {
		out = append(out, cs.resolveNesting(parents)...)
	}
	return out
}

func (cc *cssCompiler) addStyle(sels []*cssComplexSel, r *cssRule, sheet *cssSheet, layer *cssLayer, parents []*cssComplexSel, scope *cssScopeCond) {
	cc.addBlockSels(sels, r.decls, sheet, layer, scope, parents)
}

func (cc *cssCompiler) addBlock(sels []*cssComplexSel, b *cssDeclBlock, r *cssRule, sheet *cssSheet, layer *cssLayer, scope *cssScopeCond, nestedDecls bool) {
	cc.addBlockSels(sels, b, sheet, layer, scope, nil)
}

func (cc *cssCompiler) addBlockSels(sels []*cssComplexSel, b *cssDeclBlock, sheet *cssSheet, layer *cssLayer, scope *cssScopeCond, parents []*cssComplexSel) {
	cc.order++
	if len(b.decls) == 0 {
		return
	}
	var base *url.URL
	if sheet != nil && !sheet.ua {
		base = sheet.baseURL()
	}
	for _, cs := range sels {
		text := cs.matchText()
		compiled, err := compileSelector(text)
		if err != nil {
			continue
		}
		e := &cssEntry{sel: cs, compiled: compiled, pseudo: cs.pseudoElement(), block: b, order: cc.order,
			layer: layer, ua: cc.ua, scope: scope, base: base}
		e.spec = cs.specificity(0)
		if len(compiled.sels) == 1 {
			// the selector engine drops the invalid arguments of :is() and
			// :where(); matchText leaves out pseudo-elements, (0,0,1) each
			x := compiled.sels[0].spec
			pe := 0
			if e.pseudo != "" {
				pe = 1 + strings.Count(e.pseudo, "::")
			}
			e.spec = cssSpec(int(x>>16), int(x>>8&255), int(x&255)+pe)
		}
		if strings.Contains(strings.ToLower(text), ":defined") {
			cssUsesDefined.Store(true)
		}
		e.state = cs.stateDependent()
		if e.state {
			cc.sc.hasState = true
		}
		for _, comp := range cs.compounds {
			for _, s := range comp.simples {
				if s.kind == cssSelPseudo && (s.name == "host" || s.name == "host-context") {
					e.host = true
				}
				if s.kind == cssSelPseudoElt && s.name == "slotted" {
					e.slotted = cs
				}
			}
		}
		idx := len(cc.sc.entries)
		cc.sc.entries = append(cc.sc.entries, e)
		if !cc.ua && cssBlockAnimates(b) {
			cc.sc.animIdx = append(cc.sc.animIdx, idx)
		}
		if e.slotted != nil {
			cc.sc.slotted = append(cc.sc.slotted, idx)
			continue
		}
		if e.host {
			cc.sc.hostIdx = append(cc.sc.hostIdx, idx)
		}
		if k := cs.key(); k != "" {
			cc.sc.index[k] = append(cc.sc.index[k], idx)
		} else {
			cc.sc.other = append(cc.sc.other, idx)
		}
	}
}

// candidates returns the entries whose subject compound may match n, in
// source order.
func (sc *cssScope) candidates(n *html.Node, buf []int) []int {
	buf = append(buf, sc.other...)
	if id, ok := getAttr(n, "id"); ok && id != "" {
		buf = append(buf, sc.index["#"+id]...)
	}
	if cls, ok := getAttr(n, "class"); ok {
		seen := map[string]bool{}
		for _, k := range strings.Fields(cls) {
			if !seen[k] {
				seen[k] = true
				buf = append(buf, sc.index["."+k]...)
			}
		}
	}
	buf = append(buf, sc.index[strings.ToLower(n.Data)]...)
	sort.Ints(buf)
	// dedupe
	out := buf[:0]
	for i, v := range buf {
		if i == 0 || v != buf[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Matching an element

// cssMatched is a declaration block that applies to an element.
type cssMatched struct {
	block  *cssDeclBlock
	ua     bool
	ctx    int // tree context: 0 the element's own tree, 1 an inner (shadow) tree
	inline bool
	layer  int
	spec   cssSpecificity
	order  int
	base   *url.URL
}

type cssElemStyle struct {
	n          *html.Node
	pseudo     string
	matched    []cssMatched
	computed   map[string]string
	custom     map[string]string
	customDone bool
	parent     *cssElemStyle
	inProgress map[string]bool
	customSet  map[string]bool
}

func (c *Context) cssStyleOf(n *html.Node, pseudo string) *cssElemStyle {
	st := c.cssValidateCache()
	key := cssStyleKey{n, pseudo}
	if es := st.styles[key]; es != nil {
		return es
	}
	es := &cssElemStyle{n: n, pseudo: pseudo, computed: map[string]string{}}
	st.styles[key] = es
	es.matched = c.cssMatch(n, pseudo)
	return es
}

func (c *Context) cssMatch(n *html.Node, pseudo string) []cssMatched {
	var out []cssMatched
	connected := c.isConnected(n)
	// user agent rules (HTML elements only)
	if n.Namespace == "" {
		ua := c.cssUAScope()
		m := c.newSelMatcher(n, c.doc)
		for _, i := range ua.candidates(n, nil) {
			e := ua.entries[i]
			if e.pseudo != pseudo {
				continue
			}
			if m.matchList(e.compiled, n) {
				out = append(out, cssMatched{block: e.block, ua: true, spec: e.spec, order: e.order})
			}
		}
	} else if n.Namespace == "svg" {
		if !connected {
			return out
		}
	}
	if !connected {
		return out
	}
	root := rootOf(n)
	sc := c.cssScopeFor(root)
	m := c.newSelMatcher(n, c.doc)
	if c.shadowHosts[root] != nil {
		m.host, m.hostRoot = c.shadowHosts[root], root
	}
	for _, i := range sc.candidates(n, nil) {
		e := sc.entries[i]
		if e.pseudo != pseudo {
			continue
		}
		if c.cssEntryMatches(m, e, n) {
			out = append(out, cssMatched{block: e.block, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base})
		}
	}
	// a shadow host: its shadow tree's :host rules
	if sr := c.shadowRoots[n]; sr != nil {
		inner := c.cssScopeFor(sr)
		hm := c.newSelMatcher(n, c.doc)
		hm.host, hm.hostRoot = n, sr
		for _, i := range inner.hostIdx {
			e := inner.entries[i]
			if e.pseudo != pseudo {
				continue
			}
			if c.cssEntryMatches(hm, e, n) {
				out = append(out, cssMatched{block: e.block, ctx: 1, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base})
			}
		}
	}
	// a slotted element: ::slotted() rules of the host's shadow tree
	if p := n.Parent; p != nil && pseudo == "" {
		if sr := c.shadowRoots[p]; sr != nil {
			if slot := c.cssAssignedSlot(n); slot != nil {
				inner := c.cssScopeFor(sr)
				hm := c.newSelMatcher(slot, c.doc)
				hm.host, hm.hostRoot = p, sr
				for _, i := range inner.slotted {
					e := inner.entries[i]
					if c.cssSlottedMatches(hm, e, n, slot) {
						out = append(out, cssMatched{block: e.block, ctx: 1, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base})
					}
				}
			}
		}
	}
	// the style attribute
	if b := c.cssInlineBlock(n); b != nil && pseudo == "" {
		out = append(out, cssMatched{block: b, inline: true, layer: 1 << 30})
	}
	return out
}

func (c *Context) cssEntryMatches(m *selMatcher, e *cssEntry, n *html.Node) bool {
	if !m.matchList(e.compiled, n) {
		return false
	}
	if e.scope != nil {
		return c.cssInScope(e.scope, n, m)
	}
	return true
}

// cssInScope checks an @scope condition: n must be a descendant (or self) of
// a scoping root and not below a scoping limit.
func (c *Context) cssInScope(sc *cssScopeCond, n *html.Node, m *selMatcher) bool {
	var roots []*html.Node
	if sc.rootIsScope {
		if sc.owner != nil && sc.owner.Type == html.ElementNode {
			roots = append(roots, sc.owner)
		} else {
			roots = append(roots, documentElement(c.doc))
		}
	}
	for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
		for _, l := range sc.start {
			if m.matchList(l, p) {
				roots = append(roots, p)
				break
			}
		}
	}
	for _, r := range roots {
		if r == nil || !containsNode(r, n) {
			continue
		}
		limited := false
		for p := n; p != nil && p != r; p = p.Parent {
			for _, l := range sc.end {
				if m.matchList(l, p) {
					limited = true
				}
			}
		}
		if !limited {
			if sc.parent != nil && !c.cssInScope(sc.parent, r, m) {
				continue
			}
			return true
		}
	}
	return false
}

func (c *Context) cssSlottedMatches(m *selMatcher, e *cssEntry, n, slot *html.Node) bool {
	cs := e.slotted
	last := cs.compounds[len(cs.compounds)-1]
	var arg *cssComplexSel
	for _, s := range last.simples {
		if s.kind == cssSelPseudoElt && s.name == "slotted" && len(s.sub) == 1 {
			arg = s.sub[0]
		}
	}
	if arg == nil {
		return false
	}
	// the part before ::slotted matches the slot
	head := &cssComplexSel{compounds: append([]cssCompound(nil), cs.compounds...), combs: cs.combs}
	lastComp := cssCompound{}
	for _, s := range last.simples {
		if s.kind != cssSelPseudoElt {
			lastComp.simples = append(lastComp.simples, s)
		}
	}
	head.compounds[len(head.compounds)-1] = lastComp
	if l, err := compileSelector(head.matchText()); err != nil || !m.matchList(l, slot) {
		return false
	}
	l, err := compileSelector(arg.matchText())
	if err != nil {
		return false
	}
	return c.newSelMatcher(n, c.doc).matchList(l, n)
}

// cssAssignedSlot finds the slot a host's child is assigned to.
func (c *Context) cssAssignedSlot(n *html.Node) *html.Node {
	p := n.Parent
	if p == nil {
		return nil
	}
	sr := c.shadowRoots[p]
	if sr == nil {
		return nil
	}
	name := ""
	if n.Type == html.ElementNode {
		name = attr(n, "slot")
	}
	return findFirst(sr, func(s *html.Node) bool {
		return isTag(s, "slot") && attr(s, "name") == name
	})
}

// cssInlineBlock returns the parsed style attribute of n.
func (c *Context) cssInlineBlock(n *html.Node) *cssDeclBlock {
	s, ok := getAttr(n, "style")
	if !ok || s == "" {
		return nil
	}
	st := c.cssState()
	if ic := st.inline[n]; ic != nil && ic.text == s {
		return ic.block
	}
	b := cssParseInlineStyle(s, c.cssQuirksMode(n))
	st.inline[n] = &cssInlineCache{text: s, block: b}
	return b
}

// ---------------------------------------------------------------------------
// The cascade

type cssWinner struct {
	value     string
	important bool
	m         *cssMatched
	found     bool
	shorthand string
	raw       string
}

// cssKey orders declarations: a greater key wins.
type cssKey struct {
	tier   int
	ctx    int
	inline int
	layer  int
	spec   cssSpecificity
	order  int
}

func (a cssKey) less(b cssKey) bool {
	if a.tier != b.tier {
		return a.tier < b.tier
	}
	if a.ctx != b.ctx {
		return a.ctx < b.ctx
	}
	if a.inline != b.inline {
		return a.inline < b.inline
	}
	if a.layer != b.layer {
		return a.layer < b.layer
	}
	if a.spec != b.spec {
		return a.spec < b.spec
	}
	return a.order < b.order
}

func cssKeyOf(m *cssMatched, important bool) cssKey {
	k := cssKey{spec: m.spec, order: m.order}
	switch {
	case m.ua && !important:
		k.tier = 0
	case !m.ua && !important:
		k.tier = 1
	case !m.ua && important:
		k.tier = 2
	default:
		k.tier = 3
	}
	if important {
		k.ctx = m.ctx
		k.layer = -m.layer
	} else {
		k.ctx = -m.ctx
		k.layer = m.layer
	}
	if m.inline {
		k.inline = 1
	}
	return k
}

// cascaded finds the winning declaration of a longhand (or custom property).
// below, when set, only considers declarations with a smaller key
// (revert/revert-layer).
func (es *cssElemStyle) cascaded(prop string, below *cssKey, layerOnly bool) (cssExpanded, cssKey, *cssMatched, bool) {
	var best cssExpanded
	var bestKey cssKey
	var bestM *cssMatched
	found := false
	for i := range es.matched {
		m := &es.matched[i]
		ex, ok := m.block.lookup(prop)
		if !ok {
			continue
		}
		k := cssKeyOf(m, ex.important)
		if below != nil {
			if layerOnly {
				// revert-layer: an earlier layer (or origin)
				kk := k
				kk.spec, kk.order = 0, 0
				bb := *below
				bb.spec, bb.order = 0, 0
				if !kk.less(bb) {
					continue
				}
			} else if k.tier >= below.tier {
				continue
			}
		}
		if !found || bestKey.less(k) {
			best, bestKey, bestM, found = ex, k, m, true
		}
	}
	return best, bestKey, bestM, found
}

// lookup returns the declaration of a longhand in a block, expanding
// shorthands kept whole (cached per block version).
func (b *cssDeclBlock) lookup(prop string) (cssExpanded, bool) {
	if b.expanded == nil {
		b.expand()
	}
	i, ok := b.expanded[prop]
	if !ok {
		return cssExpanded{}, false
	}
	return b.expandedList[i], true
}

func (b *cssDeclBlock) expand() {
	b.expanded = map[string]int{}
	b.expandedList = b.expandedList[:0]
	put := func(e cssExpanded) {
		if i, ok := b.expanded[e.name]; ok {
			old := b.expandedList[i]
			if old.important && !e.important {
				return
			}
			b.expandedList[i] = e
			return
		}
		b.expanded[e.name] = len(b.expandedList)
		b.expandedList = append(b.expandedList, e)
	}
	for _, d := range b.decls {
		if d.pendingFrom != "" {
			put(cssExpanded{name: d.name, important: d.important, shorthand: d.pendingFrom, raw: d.pendingText})
			continue
		}
		if longs := cssWholeShorthands[d.name]; longs != nil {
			if cssHasVarText(d.value) {
				for _, l := range cssLeafLonghands(d.name) {
					put(cssExpanded{name: l, important: d.important, shorthand: d.name, raw: d.value})
				}
				continue
			}
			exp, ok := cssExpandWholeText(d.name, d.value)
			if !ok {
				continue
			}
			for _, kv := range exp {
				put(cssExpanded{name: kv[0], value: kv[1], important: d.important})
			}
			continue
		}
		put(cssExpanded{name: d.name, value: d.value, important: d.important})
	}
}

func cssHasVarText(s string) bool {
	ls := strings.ToLower(s)
	return strings.Contains(ls, "var(") || strings.Contains(ls, "env(") || strings.Contains(ls, "attr(")
}

// cssBlockAnimates reports whether a block declares animations.
func cssBlockAnimates(b *cssDeclBlock) bool {
	for _, d := range b.decls {
		if d.name == "animation" || d.name == "animation-name" || d.pendingFrom == "animation" {
			return true
		}
	}
	return false
}
