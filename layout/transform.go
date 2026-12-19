package layout

import "math"

// Transforms are 2D affine maps (CSS Transforms 1 §6): a transform list
// flattened to matrix(a, b, c, d, e, f) applied around the transform
// origin. 3D transforms are flattened to their 2D part (no perspective).

// Xform is a 2D affine transform: x' = A*x + C*y + E, y' = B*x + D*y + F.
type Xform struct{ A, B, C, D, E, F float64 }

// Identity is the identity transform.
var Identity = Xform{A: 1, D: 1}

// IsIdentity reports whether x changes nothing.
func (x Xform) IsIdentity() bool {
	return x.A == 1 && x.B == 0 && x.C == 0 && x.D == 1 && x.E == 0 && x.F == 0
}

// Uniform returns k when x is a uniform positive scale by k plus a
// translation (axis-aligned, no reflection).
func (x Xform) Uniform() (k float64, ok bool) {
	if x.B != 0 || x.C != 0 || x.A != x.D || !(x.A > 0) {
		return 0, false
	}
	return x.A, true
}

// Det returns the determinant of the linear part.
func (x Xform) Det() float64 { return x.A*x.D - x.B*x.C }

// Then returns the transform applying x, then y.
func (x Xform) Then(y Xform) Xform {
	return Xform{
		A: y.A*x.A + y.C*x.B,
		B: y.B*x.A + y.D*x.B,
		C: y.A*x.C + y.C*x.D,
		D: y.B*x.C + y.D*x.D,
		E: y.A*x.E + y.C*x.F + y.E,
		F: y.B*x.E + y.D*x.F + y.F,
	}
}

// Point maps a point.
func (x Xform) Point(px, py float64) (float64, float64) {
	return x.A*px + x.C*py + x.E, x.B*px + x.D*py + x.F
}

// Inverse maps a point back (ok false for a degenerate transform).
func (x Xform) Inverse(px, py float64) (float64, float64, bool) {
	det := x.Det()
	if math.Abs(det) < 1e-12 || math.IsNaN(det) || math.IsInf(det, 0) {
		return 0, 0, false
	}
	dx, dy := px-x.E, py-x.F
	return (x.D*dx - x.C*dy) / det, (-x.B*dx + x.A*dy) / det, true
}

// Invert returns the inverse transform (ok false when degenerate).
func (x Xform) Invert() (Xform, bool) {
	det := x.Det()
	if math.Abs(det) < 1e-12 || math.IsNaN(det) || math.IsInf(det, 0) {
		return Xform{}, false
	}
	a, b, c, d := x.D/det, -x.B/det, -x.C/det, x.A/det
	return Xform{A: a, B: b, C: c, D: d, E: -(a*x.E + c*x.F), F: -(b*x.E + d*x.F)}, true
}

// Rect maps a rectangle: the axis-aligned bounding box of its corners (as
// getBoundingClientRect reports a transformed box).
func (x Xform) Rect(r Rect) Rect {
	if x.IsIdentity() {
		return r
	}
	if k, ok := x.Uniform(); ok {
		return Rect{k*r.X + x.E, k*r.Y + x.F, k * r.W, k * r.H}
	}
	return x.Quad(r).Bounds()
}

// Quad is a quadrilateral: the corners of a transformed rectangle in the
// order top-left, top-right, bottom-right, bottom-left.
type Quad [4][2]float64

// Quad maps the corners of a rectangle.
func (x Xform) Quad(r Rect) Quad {
	var q Quad
	for i, c := range [4][2]float64{{r.X, r.Y}, {r.Right(), r.Y}, {r.Right(), r.Bottom()}, {r.X, r.Bottom()}} {
		q[i][0], q[i][1] = x.Point(c[0], c[1])
	}
	return q
}

// Bounds returns the axis-aligned bounding box of a quad.
func (q Quad) Bounds() Rect {
	x0, y0, x1, y1 := q[0][0], q[0][1], q[0][0], q[0][1]
	for _, p := range q[1:] {
		x0, x1 = math.Min(x0, p[0]), math.Max(x1, p[0])
		y0, y1 = math.Min(y0, p[1]), math.Max(y1, p[1])
	}
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// ownXform is the transform b's transform property applies, around its
// transform origin: translate(origin) · matrix · translate(-origin).
func (b *Box) ownXform() Xform {
	if !b.transformed() {
		return Identity
	}
	if b.kind == kText {
		r := b.Parent.ContentBox()
		return Xform{B: 1, C: -1, E: r.Right() + r.Y, F: r.Y - r.X}
	}
	t := b.Style.Transform
	r := b.BorderBox()
	ox, _ := t.Origin[0].Resolve(r.W)
	oy, _ := t.Origin[1].Resolve(r.H)
	if t.Origin == ([2]Length{}) {
		ox, oy = r.W/2, r.H/2
	}
	cx, cy := r.X+ox, r.Y+oy
	// translation percentages are of the border box
	tx := t.E + t.PctX/100*r.W + t.PctYX/100*r.H
	ty := t.F + t.PctY/100*r.H + t.PctXY/100*r.W
	m := Xform{A: t.A, B: t.B, C: t.C, D: t.D}
	for _, v := range [6]float64{m.A, m.B, m.C, m.D, tx, ty} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Identity
		}
	}
	m.E = cx + tx - (m.A*cx + m.C*cy)
	m.F = cy + ty - (m.B*cx + m.D*cy)
	return m
}

// transformed reports whether b has a transform of its own: a text run
// shares its element's style, but not its transform.
func (b *Box) transformed() bool {
	if b.kind == kText {
		return b.Parent != nil && b.Parent.verticalText()
	}
	return b.Style.Transform != nil
}

// Xform returns the accumulated transform of b and its ancestors: the
// mapping from b's layout coordinates to the document.
func (b *Box) Xform() Xform {
	x := Identity
	for p := b; p != nil; p = p.Parent {
		if p.Style != nil && p.transformed() {
			x = x.Then(p.ownXform())
		}
	}
	return x
}

// ownClip returns the clip b's clip or clip-path property applies to b
// and its descendants, in b's layout coordinates.
func (b *Box) ownClip() (Rect, bool) {
	st := b.Style
	if st.ClipKind == ClipNone || b.kind == kText {
		return Rect{}, false
	}
	r := b.BorderBox()
	v := func(i int, base float64) (float64, bool) {
		l := st.ClipBox[i]
		if l.IsAuto() {
			return 0, false
		}
		return l.Resolve(base)
	}
	switch st.ClipKind {
	case ClipRectKind:
		// clip: rect(top, right, bottom, left), offsets from the top left
		// border corner; auto is the border edge
		if !st.isPositioned() || st.Position == PositionRelative || st.Position == PositionSticky {
			return Rect{}, false
		}
		x0, y0, x1, y1 := r.X, r.Y, r.Right(), r.Bottom()
		if t, ok := v(0, r.H); ok {
			y0 = r.Y + t
		}
		if rr, ok := v(1, r.W); ok {
			x1 = r.X + rr
		}
		if bb, ok := v(2, r.H); ok {
			y1 = r.Y + bb
		}
		if l, ok := v(3, r.W); ok {
			x0 = r.X + l
		}
		return Rect{x0, y0, math.Max(0, x1-x0), math.Max(0, y1-y0)}, true
	case ClipInset:
		t, _ := v(0, r.H)
		rr, _ := v(1, r.W)
		bb, _ := v(2, r.H)
		l, _ := v(3, r.W)
		return Rect{r.X + l, r.Y + t, math.Max(0, r.W-l-rr), math.Max(0, r.H-t-bb)}, true
	}
	return Rect{}, false
}
