package layout

import (
	"math"
	"sort"
)

// Paint order (CSS 2.1 Appendix E) as a display list, shared by painting
// and hit testing: stacking contexts with negative z-index, block
// backgrounds, floats, inline content, positioned descendants (z-index
// auto/0, painted as if they made stacking contexts) and positive z-index.

// ItemKind is the kind of a display item.
type ItemKind uint8

const (
	ItemBox      ItemKind = iota // a box's background and borders
	ItemInline                   // an inline box fragment's background and borders
	ItemText                     // a text fragment
	ItemReplaced                 // a replaced element's content (image, control)
	ItemMarker                   // a list marker
	ItemPushOpacity
	ItemPopOpacity
)

// DisplayItem is one thing to paint.
type DisplayItem struct {
	Kind    ItemKind
	Box     *Box
	Frag    int  // fragment index for ItemInline and ItemText
	Clip    Rect // the clip (from overflow, clip and clip-path), if Clipped, transformed
	Clipped bool
	Opacity float64 // for ItemPushOpacity
	Xform   Xform   // the box's transform (Identity if none)
	// RoundClip is the innermost ancestor (under the same transform)
	// whose overflow clip has rounded corners: the item is also clipped
	// to its padding box curve. nil: none.
	RoundClip *Box
}

type paintList struct {
	items []DisplayItem
}

type clipInfo struct {
	r     Rect
	ok    bool
	xf    Xform // the transform of the boxes below
	round *Box  // the innermost rounded overflow clip, under xf
}

type plBuilder struct {
	items []DisplayItem
	clips map[*Box]clipInfo
	root  *Box
}

// DisplayList returns the document's display items in paint order.
func (t *Tree) DisplayList() []DisplayItem {
	if t == nil || t.Root == nil {
		return nil
	}
	if t.paint == nil {
		pb := &plBuilder{clips: map[*Box]clipInfo{}, root: t.Root}
		pb.computeClips(t.Root, clipInfo{xf: Identity}, clipInfo{xf: Identity})
		pb.stackingContext(t.Root)
		t.paint = &paintList{items: pb.items}
	}
	return t.paint.items
}

// computeClips records the clip of each box: the intersection of the
// clipping padding boxes of the ancestors in its containing block chain
// (an absolutely positioned box escapes the clips of ancestors below its
// containing block, a fixed one all of them), and its own clip or
// clip-path. abs is the clip for absolutely positioned descendants.
func (pb *plBuilder) computeClips(b *Box, flow, abs clipInfo) {
	c := flow
	switch {
	case b.Style.Position == PositionAbsolute:
		c = abs
	case b.Style.Position == PositionFixed && abs.xf.IsIdentity():
		c = clipInfo{xf: Identity} // the viewport is a fixed box's clip
	case b.Style.Position == PositionFixed:
		c = abs // a transformed ancestor is its containing block
	}
	if b.transformed() {
		c.xf = b.ownXform().Then(c.xf)
		c.round = nil // a rounded clip applies under its own transform only
	}
	// clip and clip-path clip the box itself and its descendants
	if r, ok := b.ownClip(); ok {
		r = c.xf.Rect(r)
		if c.ok {
			r = c.r.Intersect(r)
		}
		c.r, c.ok = r, true
	}
	pb.clips[b] = c
	cc := c
	if cx, cy := b.Style.clipsAxes(); (cx || cy) && !b.IsInline() && b.kind != kReplaced {
		r := b.PaddingBox()
		if !cx {
			r.X, r.W = -1e9, 2e9
		}
		if !cy {
			r.Y, r.H = -1e9, 2e9
		}
		r = c.xf.Rect(r)
		if cc.ok {
			r = cc.r.Intersect(r)
		}
		cc.r, cc.ok = r, true
		if b.Style.HasRadius() && cx && cy {
			cc.round = b
		}
	}
	ca := abs
	if b.Style.containsAbs() || b == pb.root {
		ca = cc // b is its absolutely positioned descendants' containing block
	} else {
		ca.xf = cc.xf
	}
	for _, ch := range b.Children {
		pb.computeClips(ch, cc, ca)
	}
}

func (pb *plBuilder) emit(kind ItemKind, b *Box, frag int) {
	c := pb.clips[b]
	pb.items = append(pb.items, DisplayItem{Kind: kind, Box: b, Frag: frag, Clip: c.r, Clipped: c.ok, Xform: c.xf, RoundClip: c.round})
}

// isLayer reports whether a descendant box paints as its own (pseudo)
// stacking context in the enclosing stacking context's positioned phases.
func isLayer(b *Box) bool {
	if b.kind == kText {
		return false // a text run shares its element's style
	}
	return b.Style.isPositioned() || createsSC(b)
}

// createsSC reports whether b establishes a stacking context (css-position
// 4, css-contain, Chrome): its positioned descendants and stacking contexts
// are painted in it, not in the enclosing one.
func createsSC(b *Box) bool {
	st := b.Style
	switch {
	case st.Opacity < 1 || st.Transform != nil || st.Isolated:
		return true
	case st.Position == PositionFixed || st.Position == PositionSticky:
		return true
	case !st.ZAuto && (st.isPositioned() || b.inFlexOrGrid()):
		return true
	case st.contained() && !b.IsInline():
		return true
	}
	return false
}

func zOf(b *Box) int {
	if b.Style.ZAuto {
		return 0
	}
	return b.Style.ZIndex
}

// stackingContext paints a stacking context (or a positioned box or float
// painted as if it were one).
func (pb *plBuilder) stackingContext(b *Box) {
	op := b.Style.Opacity
	if op < 1 {
		pb.items = append(pb.items, DisplayItem{Kind: ItemPushOpacity, Box: b, Opacity: math.Max(0, op)})
	}
	pb.emitBox(b)
	// A box painted as if it made a stacking context (a positioned box with
	// z-index auto, a float, an atomic inline) leaves its positioned
	// descendants and stacking contexts to the enclosing stacking context
	// (CSS 2.1 Appendix E), which collects them through it.
	var layers []*Box
	var collect func(p *Box)
	collect = func(p *Box) {
		for _, ch := range p.Children {
			if isLayer(ch) {
				layers = append(layers, ch)
				if createsSC(ch) {
					continue
				}
			}
			collect(ch)
		}
	}
	if b == pb.root || createsSC(b) {
		collect(b)
	}
	var neg, zero, pos []*Box
	for _, l := range layers {
		switch z := zOf(l); {
		case z < 0:
			neg = append(neg, l)
		case z > 0:
			pos = append(pos, l)
		default:
			zero = append(zero, l)
		}
	}
	sort.SliceStable(neg, func(i, j int) bool { return zOf(neg[i]) < zOf(neg[j]) })
	sort.SliceStable(pos, func(i, j int) bool { return zOf(pos[i]) < zOf(pos[j]) })
	for _, l := range neg {
		pb.stackingContext(l)
	}
	pb.blocks(b)
	pb.floats(b)
	pb.inlines(b)
	for _, l := range zero {
		pb.stackingContext(l)
	}
	for _, l := range pos {
		pb.stackingContext(l)
	}
	if op < 1 {
		pb.items = append(pb.items, DisplayItem{Kind: ItemPopOpacity, Box: b})
	}
}

// emitBox emits a box's own background (and replaced content, marker).
func (pb *plBuilder) emitBox(b *Box) {
	if b.IsInline() {
		// a positioned inline box (or <br>): its content follows in the
		// inline phase
		if b.kind == kInline {
			for i := range b.Frags {
				pb.emit(ItemInline, b, i)
			}
		}
		return
	}
	pb.emit(ItemBox, b, 0)
	if b.kind == kReplaced {
		pb.emit(ItemReplaced, b, 0)
	}
	if b.Marker != nil {
		pb.emit(ItemMarker, b, 0)
	}
}

// blocks emits the backgrounds of in-flow block-level descendants.
func (pb *plBuilder) blocks(p *Box) {
	for _, ch := range p.Children {
		if isLayer(ch) || ch.isFloat() || ch.IsInline() || ch.inlineLevel {
			continue
		}
		pb.emit(ItemBox, ch, 0)
		if ch.kind == kReplaced {
			pb.emit(ItemReplaced, ch, 0)
		}
		if ch.Marker != nil {
			pb.emit(ItemMarker, ch, 0)
		}
		pb.blocks(ch)
	}
}

// floats paints non-positioned floats as pseudo stacking contexts.
func (pb *plBuilder) floats(p *Box) {
	for _, ch := range p.Children {
		if isLayer(ch) {
			continue
		}
		if ch.isFloat() {
			pb.stackingContext(ch)
			continue
		}
		if ch.inlineLevel && !ch.IsInline() {
			continue // atomic inlines paint their floats themselves
		}
		pb.floats(ch)
	}
}

// inlines emits the inline content of block containers in tree order.
func (pb *plBuilder) inlines(p *Box) {
	for _, ch := range p.Children {
		if isLayer(ch) || ch.isFloat() {
			continue
		}
		if ch.IsInline() {
			pb.inlineBox(ch)
			continue
		}
		if ch.inlineLevel {
			pb.stackingContext(ch) // atomic inline
			continue
		}
		pb.inlines(ch)
	}
}

func (pb *plBuilder) inlineBox(b *Box) {
	switch b.kind {
	case kText:
		for i := range b.Frags {
			pb.emit(ItemText, b, i)
		}
		return
	case kBreak:
		return
	}
	for i := range b.Frags {
		pb.emit(ItemInline, b, i)
	}
	for _, ch := range b.Children {
		if isLayer(ch) || ch.isFloat() {
			continue
		}
		if ch.IsInline() {
			pb.inlineBox(ch)
		} else {
			pb.stackingContext(ch)
		}
	}
}

// itemRect returns the area an item covers, in document coordinates.
func (it *DisplayItem) Rect() Rect {
	switch it.Kind {
	case ItemInline, ItemText:
		if it.Frag < len(it.Box.Frags) {
			return it.Box.Frags[it.Frag].Rect
		}
		return Rect{}
	case ItemMarker:
		return Rect{}
	}
	return it.Box.BorderBox()
}

// HitTest returns the topmost box at a point in viewport coordinates, the
// viewport scrolled by (sx, sy): the deepest box in paint order whose
// border box (or line fragment) contains it. Text runs are returned as
// such; their element is their parent. nil: nothing (outside the
// document).
func (t *Tree) HitTest(x, y, sx, sy float64) *Box {
	hits := t.hitTest(x, y, sx, sy, true)
	if len(hits) == 0 {
		return nil
	}
	return hits[0]
}

// HitTestAll returns all boxes at a point, topmost first.
func (t *Tree) HitTestAll(x, y, sx, sy float64) []*Box {
	return t.hitTest(x, y, sx, sy, false)
}

func (t *Tree) hitTest(x, y, sx, sy float64, first bool) []*Box {
	if math.IsNaN(x) || math.IsNaN(y) {
		return nil
	}
	items := t.DisplayList()
	var out []*Box
	seen := map[*Box]bool{}
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.Kind == ItemPushOpacity || it.Kind == ItemPopOpacity || it.Kind == ItemMarker || it.Kind == ItemReplaced {
			continue
		}
		b := it.Box
		if !b.Style.PointerEvents || b.Style.Visibility != Visible {
			continue
		}
		px, py := x, y
		if !b.fixed {
			px, py = x+sx, y+sy
		}
		if it.Clipped && !it.Clip.Contains(px, py) {
			continue
		}
		if !it.Xform.IsIdentity() {
			var ok bool
			if px, py, ok = it.Xform.Inverse(px, py); !ok {
				continue
			}
		}
		r := it.Rect()
		if r.W <= 0 && r.H <= 0 {
			continue
		}
		if !(px >= r.X && px < r.X+r.W && py >= r.Y && py < r.Y+r.H) {
			continue
		}
		if seen[b] {
			continue
		}
		seen[b] = true
		out = append(out, b)
		if first {
			return out
		}
	}
	return out
}
