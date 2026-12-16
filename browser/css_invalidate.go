package browser

// Style invalidation: computed styles are kept across DOM mutations, and
// each mutation record drops only the styles it may change, from what the
// selectors of the compiled style sheets can depend on (siblings, :empty,
// :has()...). Changes that are not DOM mutation records (form state,
// slot assignment...), style sheet changes and state changes (focus,
// hover, viewport) drop every style. Dropped styles are kept: cssStyleOf
// takes one back when its element still matches the same declarations
// and inherits from the same style (reuseStyle), with its computed
// values and the layout style mapped from them; children of an element
// whose new style only changes what they do not read keep theirs too
// (cssStandIn).

import (
	"strings"

	"golang.org/x/net/html"
)

// cssFeatures are the selector features that make a style depend on
// more than the element's own attributes and its ancestors.
type cssFeatures uint32

const (
	cssFeatNext        cssFeatures = 1 << iota // '+', :first-child, :only-child: the next element sibling
	cssFeatAllNext                             // '~', :nth-child()...: all following siblings
	cssFeatPrev                                // :last-child, :only-child: the previous element sibling
	cssFeatAllPrev                             // :nth-last-child()...: all preceding siblings
	cssFeatAttrNext                            // '+': a sibling's attributes, next sibling
	cssFeatAttrAllNext                         // '~', nth-child(of S): all following siblings
	cssFeatAttrAllPrev                         // nth-last-child(of S): all preceding siblings
	cssFeatEmpty                               // :empty: the parent's children
	cssFeatHas                                 // :has() whose anchor has no tag, id or class: anything
	cssFeatForm                                // :valid/:invalid/:default of forms: descendants
	cssFeatDir                                 // :dir(): text (dir=auto)
	cssFeatFormState                           // :checked, :placeholder-shown...: form state
)

// cssSelFeatures returns the features of a compiled selector list.
func cssSelFeatures(l *selectorList) cssFeatures {
	if l == nil {
		return 0
	}
	var f cssFeatures
	for _, cs := range l.sels {
		run := 0 // consecutive sibling combinators
		for i, comb := range cs.combs {
			switch comb {
			case '+', '~':
				run++
				if comb == '~' || run > 1 {
					f |= cssFeatAllNext | cssFeatAttrAllNext
				} else {
					f |= cssFeatNext | cssFeatAttrNext
				}
			default:
				run = 0
			}
			_ = i
		}
		if cs.rel == '+' || cs.rel == '~' {
			f |= cssFeatAllNext | cssFeatAttrAllNext
		}
		for _, comp := range cs.comps {
			typ := ""
			for i := range comp.simples {
				if s := &comp.simples[i]; s.kind == skType {
					typ = s.lname
				}
			}
			for i := range comp.simples {
				s := &comp.simples[i]
				if s.kind != skPseudo {
					continue
				}
				switch s.pc {
				case pcFirstChild:
					f |= cssFeatNext
				case pcLastChild:
					f |= cssFeatPrev
				case pcOnlyChild:
					f |= cssFeatNext | cssFeatPrev
				case pcFirstOfType, pcNthOfType:
					f |= cssFeatAllNext
				case pcLastOfType, pcNthLastOfType:
					f |= cssFeatAllPrev
				case pcOnlyOfType:
					f |= cssFeatAllNext | cssFeatAllPrev
				case pcNthChild:
					f |= cssFeatAllNext
					if s.list != nil {
						f |= cssFeatAttrAllNext
					}
				case pcNthLastChild:
					f |= cssFeatAllPrev
					if s.list != nil {
						f |= cssFeatAttrAllPrev
					}
				case pcEmpty:
					f |= cssFeatEmpty
				case pcHas:
					if !cssHasKeyed(comp) {
						f |= cssFeatHas
					}
				case pcValid, pcInvalid, pcUserValid, pcUserInvalid:
					if typ == "" || typ == "form" || typ == "fieldset" {
						f |= cssFeatForm
					}
				case pcDefault:
					if typ != "option" {
						f |= cssFeatForm
					}
				case pcDir:
					f |= cssFeatDir
				}
				switch s.pc {
				case pcChecked, pcDefault, pcIndeterminate, pcPlaceholderShown, pcValid, pcInvalid,
					pcUserValid, pcUserInvalid, pcInRange, pcOutOfRange:
					f |= cssFeatFormState
				}
				f |= cssSelFeatures(s.list)
			}
		}
	}
	return f
}

// cssFeaturesInUse is the union of the features of the compiled scopes.
func (c *Context) cssFeaturesInUse(st *cssState) cssFeatures {
	f := c.cssUAScope().features
	for _, sc := range st.scopes {
		f |= sc.features
	}
	return f
}

// cssMutation updates the style cache after a DOM mutation record
// (queueMutation, after the change). inert reports that the change is out
// of the rendered tree, or that it changes no style: no selector's result
// changes (an attribute or a text change only).
func (c *Context) cssMutation(rec *mutationRecord) (inert bool) {
	st := c.css
	if st == nil {
		return false
	}
	if rec.target != nil && !c.isConnected(rec.target) {
		// a disconnected tree: no style is cached in it, and its <style>
		// elements are no tree's sheets (building a tree bottom-up must not
		// walk it at each step)
		if st.accounted == c.mutationVersion-1 {
			st.accounted = c.mutationVersion
		}
		return true
	}
	if st.accounted != c.mutationVersion-1 {
		// an earlier change drops every style already
		if c.cssMutationTouchesSheets(rec) {
			st.sheetEpoch++
		}
		return false
	}
	st.accounted = c.mutationVersion
	if len(st.styles) == 0 && len(st.pseudoStyles) == 0 {
		// nothing cached: only sheet changes matter, and every dropped
		// style is matched again (its matched rules may no longer hold)
		st.matchKept = nil
		if c.cssMutationTouchesSheets(rec) {
			st.sheetEpoch++
		}
		return false
	}
	// (past a budget of dropped styles, dropping them all is cheaper)
	inv := cssInvalidator{c: c, st: st, all: st.dropAll, budget: 2*len(st.styles) + 1024}
	inv.record(rec)
	if inv.all {
		st.dropAll = true
	}
	if inv.sheets {
		st.sheetEpoch++
		st.dropAll = true
	}
	return inv.inert && !inv.all && !inv.sheets
}

// cssMutationTouchesSheets reports whether a mutation may change the style
// sheets of a tree.
func (c *Context) cssMutationTouchesSheets(rec *mutationRecord) bool {
	inv := cssInvalidator{c: c, st: c.css, scanOnly: true}
	inv.record(rec)
	return inv.sheets
}

type cssInvalidator struct {
	c        *Context
	st       *cssState
	feat     cssFeatures
	all      bool // drop every style
	sheets   bool // the style sheets of a tree may have changed
	scanOnly bool // only look for sheet changes
	inert    bool // the change cannot change what any selector matches
	ownDecls bool // only the declarations of the element change (no selector's result)
	visits   int  // elements visited to drop styles
	budget   int
}

func (inv *cssInvalidator) record(rec *mutationRecord) {
	c, t := inv.c, rec.target
	if t == nil {
		inv.all = true
		return
	}
	if !inv.scanOnly {
		inv.feat = c.cssFeaturesInUse(inv.st)
		if inv.feat&cssFeatHas != 0 {
			inv.all = true
		} else if !inv.all {
			defer inv.hasAnchors(rec)
		}
	}
	switch rec.typ {
	case "childList":
		if cssIsSheetOwner(t) {
			inv.sheets = true // <style> text
			return
		}
		for _, n := range rec.removed {
			inv.drop(n, true, false)
		}
		for _, n := range rec.added {
			inv.drop(n, true, false)
		}
		if inv.scanOnly || inv.all || inv.sheets {
			return
		}
		if t.Type == html.DocumentNode && c.shadowHosts[t] == nil || c.shadowRoots[t] != nil || isTag(t, "slot") {
			inv.all = true // the root element, slot assignment
			return
		}
		if inv.feat&cssFeatForm != 0 {
			inv.all = true
			return
		}
		// the siblings around the inserted or removed nodes
		var before, after *html.Node
		if len(rec.added) > 0 {
			before = rec.added[0].PrevSibling
			after = rec.added[len(rec.added)-1].NextSibling
		} else {
			before, after = rec.prev, rec.next
			if after == nil && before != nil && before.Parent == t {
				after = before.NextSibling
			}
			if before == nil && after == nil {
				after = t.FirstChild
			}
		}
		inv.siblings(before, after, inv.feat&cssFeatNext != 0, inv.feat&cssFeatAllNext != 0,
			inv.feat&cssFeatPrev != 0, inv.feat&cssFeatAllPrev != 0)
		if inv.feat&cssFeatEmpty != 0 && t.Type == html.ElementNode && cssWasEmpty(rec) != cssIsEmpty(t) {
			inv.elementChanged(t)
		}
	case "attributes":
		if t.Type != html.ElementNode {
			return
		}
		if cssIsSheetOwner(t) {
			inv.sheets = true // media, type, rel, href...
			return
		}
		if inv.scanOnly || inv.all {
			return
		}
		if rec.attrName == "slot" || isTag(t, "slot") || inv.feat&cssFeatForm != 0 ||
			inv.feat&cssFeatFormState != 0 && isTag(t, "input", "select", "option", "textarea", "button", "form", "fieldset") {
			inv.all = true
			return
		}
		if rec.attrName == "style" && !inv.styleAttrRead(t, rec) {
			// only the element's own declarations change
			inv.ownDecls = true
			inv.dropInherited(t)
			return
		}
		if !inv.attrMatters(t, rec) {
			inv.inert = true // no selector reads it, in :has() neither
			return
		}
		inv.elementChanged(t)
	case "characterData":
		p := t.Parent
		if p == nil {
			return
		}
		if cssIsSheetOwner(p) {
			inv.sheets = true
			return
		}
		if inv.scanOnly || inv.all {
			return
		}
		// text is read by :dir() of a dir=auto element, :empty (whether
		// there is any), and form controls
		inv.inert = true
		if a := cssDirAutoOf(t); a != nil && inv.feat&cssFeatDir != 0 {
			inv.inert = false
			inv.elementChanged(a)
		}
		old := ""
		if rec.oldValue != nil {
			old = *rec.oldValue
		}
		if p.Type == html.ElementNode && (inv.feat&cssFeatEmpty != 0 && (old == "") != (t.Data == "") || isTag(p, "textarea", "option")) {
			inv.inert = false
			inv.elementChanged(p)
		}
	default:
		inv.all = true
	}
}

// cssDirAutoOf returns the element whose directionality the data of a text
// node may decide: its nearest ancestor with a dir attribute, when that is
// auto (or a <bdi> without one).
func cssDirAutoOf(t *html.Node) *html.Node {
	for p := t.Parent; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if p.Namespace != "" {
			continue
		}
		switch d := strings.ToLower(strings.TrimSpace(attr(p, "dir"))); {
		case d == "auto" || d == "" && isTag(p, "bdi"):
			return p
		case d == "ltr" || d == "rtl":
			return nil
		}
	}
	return nil
}

// attrMatters reports whether an attribute change may change styles: a
// class or id that some selector names, an attribute some attribute
// selector names, or one that pseudo-classes and style attributes read.
func (inv *cssInvalidator) attrMatters(t *html.Node, rec *mutationRecord) bool {
	name := rec.attrName
	old := ""
	if rec.oldValue != nil {
		old = *rec.oldValue
	}
	cur, has := getAttr(t, name)
	if rec.oldValue != nil && has && old == cur {
		return false // set to the same value (an empty value is not an absent one)
	}
	switch name {
	case "class":
		changed := false
		cssEachToken(old, func(tok string) {
			if !changed && !cssHasToken(cur, tok) && inv.refHas('.', strings.ToLower(tok)) {
				changed = true
			}
		})
		cssEachToken(cur, func(tok string) {
			if !changed && !cssHasToken(old, tok) && inv.refHas('.', strings.ToLower(tok)) {
				changed = true
			}
		})
		return changed || inv.attrSelsChange("class", old, rec.oldValue != nil, cur, has)
	case "id":
		return inv.refHas('#', strings.ToLower(old)) || inv.refHas('#', strings.ToLower(cur)) ||
			inv.attrSelsChange("id", old, rec.oldValue != nil, cur, has)
	}
	lname := strings.ToLower(name)
	if inv.attrSelsChange(lname, old, rec.oldValue != nil, cur, has) {
		return true
	}
	if strings.HasPrefix(lname, "data-") || strings.HasPrefix(lname, "aria-") || strings.HasPrefix(lname, "on") {
		return false
	}
	switch lname {
	case "role", "title", "alt", "src", "srcset", "sizes", "loading", "decoding", "tabindex", "draggable",
		"translate", "spellcheck", "autocomplete", "autocapitalize", "itemprop", "itemscope", "itemtype",
		"itemid", "itemref", "nonce", "integrity", "crossorigin", "referrerpolicy", "fetchpriority",
		"target", "download", "ping", "rel", "hreflang", "allow", "sandbox", "poster", "preload",
		"autoplay", "controls", "loop", "muted", "playsinline", "enterkeyhint", "inputmode", "accesskey":
		return false
	}
	return true
}

// cssRefs are the class names and ids selectors name, and their attribute
// selectors by attribute name (ASCII-lowercased).
type cssRefs struct {
	classes, ids map[string]bool
	attrs        map[string][]*simpleSel
}

func newCSSRefs() *cssRefs {
	return &cssRefs{classes: map[string]bool{}, ids: map[string]bool{}, attrs: map[string][]*simpleSel{}}
}

// add collects the names of a selector list.
func (r *cssRefs) add(l *selectorList) {
	if l == nil {
		return
	}
	for _, cs := range l.sels {
		for _, comp := range cs.comps {
			for i := range comp.simples {
				s := &comp.simples[i]
				switch s.kind {
				case skClass:
					r.classes[strings.ToLower(s.name)] = true
				case skID:
					r.ids[strings.ToLower(s.name)] = true
				case skAttr:
					ln := strings.ToLower(s.name)
					r.attrs[ln] = append(r.attrs[ln], s)
				}
				r.add(s.list)
			}
		}
	}
}

// refHas reports whether a compiled scope's selectors name a class ('.')
// or an id ('#'), given lowercased.
func (inv *cssInvalidator) refHas(kind byte, name string) bool {
	has := func(r *cssRefs) bool {
		if r == nil {
			return false
		}
		if kind == '.' {
			return r.classes[name]
		}
		return r.ids[name]
	}
	if has(inv.c.cssUAScope().refs) {
		return true
	}
	for _, sc := range inv.st.scopes {
		if has(sc.refs) {
			return true
		}
	}
	return false
}

// attrSelsChange reports whether an attribute selector naming the
// attribute (lname) matches one of its values and not the other: a
// [class*=icon] does not make every class change matter. (The values are
// compared both ways of case, as the element's namespace decides that.)
func (inv *cssInvalidator) attrSelsChange(lname, old string, had bool, cur string, has bool) bool {
	change := func(r *cssRefs) bool {
		if r == nil {
			return false
		}
		for _, s := range r.attrs[lname] {
			for _, ci := range [2]bool{false, true} {
				if (had && selAttrValueMatches(s, old, ci)) != (has && selAttrValueMatches(s, cur, ci)) {
					return true
				}
			}
		}
		return false
	}
	if change(inv.c.cssUAScope().refs) {
		return true
	}
	for _, sc := range inv.st.scopes {
		if change(sc.refs) {
			return true
		}
	}
	return false
}

func cssEachToken(v string, fn func(string)) {
	for i := 0; i < len(v); {
		for i < len(v) && selIsSpace(v[i]) {
			i++
		}
		j := i
		for j < len(v) && !selIsSpace(v[j]) {
			j++
		}
		if j > i {
			fn(v[i:j])
		}
		i = j
	}
}

func cssHasToken(v, tok string) bool {
	found := false
	cssEachToken(v, func(t string) {
		if t == tok {
			found = true
		}
	})
	return found
}

// cssHasAnchor is a compound with :has(): the tag, id and classes an
// element needs to be its anchor (ASCII-lowercased).
type cssHasAnchor struct {
	tag, id string
	classes []string
	// how far a relative selector reaches along the following siblings
	// (+ + is 2): 0 none, -1 all (~)
	reach int
}

// cssHasKeyed reports whether a compound with :has() names a tag, an id or
// a class, which find its anchors.
func cssHasKeyed(comp *compoundSel) bool {
	for i := range comp.simples {
		switch s := &comp.simples[i]; s.kind {
		case skID, skClass:
			return true
		case skType:
			if s.lname != "" && s.lname != "*" {
				return true
			}
		}
	}
	return false
}

// cssCollectHas adds the anchors of the :has() of a selector list.
func cssCollectHas(l *selectorList, out []cssHasAnchor) []cssHasAnchor {
	if l == nil {
		return out
	}
	for _, cs := range l.sels {
		for _, comp := range cs.comps {
			var a *cssHasAnchor
			for i := range comp.simples {
				s := &comp.simples[i]
				if s.kind == skPseudo && s.pc == pcHas && cssHasKeyed(comp) {
					if a == nil {
						a = &cssHasAnchor{}
						for j := range comp.simples {
							switch k := &comp.simples[j]; k.kind {
							case skType:
								if k.lname != "*" {
									a.tag = k.lname
								}
							case skID:
								a.id = strings.ToLower(k.name)
							case skClass:
								a.classes = append(a.classes, strings.ToLower(k.name))
							}
						}
					}
					if s.list != nil {
						for _, rel := range s.list.sels {
							if r := cssSiblingReach(rel); r < 0 || a.reach < 0 {
								a.reach = -1
							} else if r > a.reach {
								a.reach = r
							}
						}
					}
				}
				out = cssCollectHas(s.list, out)
			}
			if a != nil {
				out = append(out, *a)
			}
		}
	}
	return out
}

// cssSiblingReach returns how far a relative selector reaches along the
// anchor's following siblings: its leading sibling combinators (combinators
// after a descendant one reach into a sibling's or the anchor's subtree).
func cssSiblingReach(rel *complexSel) int {
	n := 0
	for i := -1; i < len(rel.combs); i++ {
		c := rel.rel
		if i >= 0 {
			c = rel.combs[i]
		}
		switch c {
		case '+':
			n++
		case '~':
			return -1
		default:
			return n
		}
	}
	return n
}

// matches reports whether e may be the anchor.
func (a *cssHasAnchor) matches(e *html.Node) bool {
	if a.tag != "" && !selEqualFold(selLocalName(e), a.tag) {
		return false
	}
	if a.id != "" && !selEqualFold(attr(e, "id"), a.id) {
		return false
	}
	if len(a.classes) > 0 {
		cls := attr(e, "class")
		for _, k := range a.classes {
			if !selHasToken(cls, k, true) {
				return false
			}
		}
	}
	return true
}

// hasAnchors drops the styles that :has() may change after a mutation:
// those of the anchors whose descendants (or siblings) changed, with their
// subtrees and following siblings.
func (inv *cssInvalidator) hasAnchors(rec *mutationRecord) {
	if inv.all || inv.scanOnly || inv.inert || inv.ownDecls {
		return
	}
	var anchors []cssHasAnchor
	anchors = append(anchors, inv.c.cssUAScope().hasAnchors...)
	for _, sc := range inv.st.scopes {
		anchors = append(anchors, sc.hasAnchors...)
	}
	if len(anchors) == 0 {
		return
	}
	sibling := false
	for i := range anchors {
		sibling = sibling || anchors[i].reach != 0
	}
	// check drops e when it may be an anchor whose :has() changed: e an
	// ancestor of the change (dist 0), or a previous sibling of the
	// change or of one of its ancestors, dist elements before it
	check := func(e *html.Node, dist int) {
		for i := range anchors {
			a := &anchors[i]
			if dist > 0 && (a.reach == 0 || a.reach > 0 && dist > a.reach) {
				continue
			}
			if a.matches(e) {
				inv.dropTree(e)
				for s := e.NextSibling; s != nil; s = s.NextSibling {
					if s.Type == html.ElementNode {
						inv.dropTree(s)
					}
				}
				return
			}
		}
	}
	checkPrev := func(s *html.Node) {
		for dist := 1; s != nil; s = s.PrevSibling {
			if s.Type == html.ElementNode {
				check(s, dist)
				dist++
			}
		}
	}
	// the changed node: the parent of inserted or removed nodes, the
	// element whose attributes or text changed
	t := rec.target
	var first *html.Node // the node whose ancestors (and their previous siblings) may anchor
	switch rec.typ {
	case "childList":
		if t.Type == html.ElementNode {
			check(t, 0)
		}
		if sibling {
			prev := rec.prev
			if len(rec.added) > 0 {
				prev = rec.added[0].PrevSibling
			}
			checkPrev(prev)
		}
		first = t
	case "attributes":
		first = t
	default:
		first = t.Parent
		if first != nil && first.Type == html.ElementNode {
			check(first, 0)
		}
	}
	for x := first; x != nil && x.Type == html.ElementNode; x = x.Parent {
		if x != first {
			check(x, 0)
		}
		if sibling {
			checkPrev(x.PrevSibling)
		}
	}
}

// elementChanged drops the styles that depend on an element's attributes
// or children: its subtree and, for sibling selectors, its siblings'.
func (inv *cssInvalidator) elementChanged(e *html.Node) {
	inv.dropTree(e)
	f := inv.feat
	inv.siblings(e, e, f&cssFeatAttrNext != 0, f&cssFeatAttrAllNext != 0, false, f&cssFeatAttrAllPrev != 0)
}

// siblings drops the subtrees of the element siblings after `after`
// (inclusive) and before `before` (inclusive).
func (inv *cssInvalidator) siblings(before, after *html.Node, next, allNext, prev, allPrev bool) {
	if allNext || next {
		for s := after; s != nil; s = s.NextSibling {
			if s == before && before == after {
				continue // the changed element itself
			}
			if s.Type != html.ElementNode {
				continue
			}
			inv.dropTree(s)
			if !allNext {
				break
			}
		}
	}
	if allPrev || prev {
		for s := before; s != nil; s = s.PrevSibling {
			if s == after && before == after {
				continue
			}
			if s.Type != html.ElementNode {
				continue
			}
			inv.dropTree(s)
			if !allPrev {
				break
			}
		}
	}
}

// cssIsEmpty reports whether :empty matches an element: no element and no
// non-empty text child.
func cssIsEmpty(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !cssEmptyChild(ch) {
			return false
		}
	}
	return true
}

func cssEmptyChild(ch *html.Node) bool {
	return ch.Type != html.ElementNode && (ch.Type != html.TextNode || ch.Data == "")
}

// cssWasEmpty reports whether the target of a childList record was empty
// before it: its children but the added ones, and the removed ones.
func cssWasEmpty(rec *mutationRecord) bool {
	added := map[*html.Node]bool{}
	for _, n := range rec.added {
		added[n] = true
	}
	for ch := rec.target.FirstChild; ch != nil; ch = ch.NextSibling {
		if !added[ch] && !cssEmptyChild(ch) {
			return false
		}
	}
	for _, n := range rec.removed {
		if !cssEmptyChild(n) {
			return false
		}
	}
	return true
}

// dropTree drops the cached styles of a subtree (with its shadow trees).
func (inv *cssInvalidator) dropTree(root *html.Node) { inv.drop(root, false, false) }

// dropInherited drops the cached styles of a subtree after a change of the
// root's own declarations: below the root, the matched rules still hold
// (only what the elements inherit may change), so cssStyleOf does not
// match them again.
func (inv *cssInvalidator) dropInherited(root *html.Node) { inv.drop(root, false, true) }

// styleAttrRead reports whether a change of the style attribute changes
// what a selector matches ([style] selectors).
func (inv *cssInvalidator) styleAttrRead(t *html.Node, rec *mutationRecord) bool {
	old := ""
	if rec.oldValue != nil {
		old = *rec.oldValue
	}
	cur, has := getAttr(t, "style")
	return inv.attrSelsChange("style", old, rec.oldValue != nil, cur, has)
}

// drop drops the cached styles of a subtree; for inserted and removed
// trees (sheets), it also looks for <style> and <link> elements. kept
// keeps the matched rules of the elements below the root (dropInherited).
func (inv *cssInvalidator) drop(root *html.Node, sheets, kept bool) {
	if !sheets && (inv.all || inv.scanOnly) {
		return
	}
	c, st := inv.c, inv.st
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if !sheets && inv.all {
			return
		}
		if n.Type == html.ElementNode {
			if sheets && cssIsSheetOwner(n) {
				inv.sheets = true
			}
			if !inv.scanOnly && !inv.all {
				if isTag(n, "slot") {
					inv.all = true // slotted elements inherit from it
				}
				if kept && n != root {
					st.dropKept(n)
				} else {
					st.dropStyles(n)
				}
				delete(st.blooms, n)
				inv.visits++
				if inv.visits > inv.budget {
					inv.all = true
				}
			}
			if sr := c.shadowRoots[n]; sr != nil {
				walk(sr)
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(root)
}

// cssMaxStale bounds the dropped styles kept for reuse (removed elements
// add to them; layoutTree clears them after each layout pass).
const cssMaxStale = 1 << 17

// dropStyles moves the styles of n (and of its pseudo-elements, which
// inherit from it) to the dropped styles cssStyleOf may reuse.
func (st *cssState) dropStyles(n *html.Node) {
	delete(st.matchKept, n)
	st.moveStale(n)
}

// dropKept drops the styles of n keeping their matched rules: an
// ancestor's declarations changed, n's are the same (dropInherited). The
// mark covers every dropped style of n: one dropped by an earlier change
// that changed what matches leaves them all to be matched again.
func (st *cssState) dropKept(n *html.Node) {
	_, had := st.staleStyles[n]
	had = had || len(st.stalePseudo[n]) > 0
	if !st.moveStale(n) || had && !st.matchKept[n] {
		return
	}
	if st.matchKept == nil {
		st.matchKept = map[*html.Node]bool{}
	}
	st.matchKept[n] = true
}

// moveStale moves the styles of n to the dropped styles, reporting whether
// it had any.
func (st *cssState) moveStale(n *html.Node) bool {
	es, ps := st.styles[n], st.pseudoStyles[n]
	if es == nil && ps == nil {
		return false
	}
	if st.staleStyles == nil || len(st.staleStyles) >= cssMaxStale {
		st.clearStale()
		st.staleStyles = map[*html.Node]*cssElemStyle{}
		st.stalePseudo = map[*html.Node]map[string]*cssElemStyle{}
	}
	if es != nil {
		st.staleStyles[n] = es
		delete(st.styles, n)
	}
	if ps != nil {
		st.stalePseudo[n] = ps
		delete(st.pseudoStyles, n)
	}
	return true
}

// clearStale forgets the dropped styles.
func (st *cssState) clearStale() {
	st.staleStyles, st.stalePseudo, st.standIns, st.matchKept = nil, nil, nil, nil
}

// keepStyles drops every cached style, keeping them for reuse.
func (st *cssState) keepStyles() {
	st.matchKept = nil // (a state or a sheet changes what matches)
	for n := range st.styles {
		st.dropStyles(n)
	}
	for n := range st.pseudoStyles {
		st.dropStyles(n)
	}
}

// cssIsSheetOwner reports whether n is a <style> or <link> element.
func cssIsSheetOwner(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.Namespace {
	case "":
		return n.Data == "style" || n.Data == "link"
	case "svg":
		return n.Data == "style"
	}
	return false
}
