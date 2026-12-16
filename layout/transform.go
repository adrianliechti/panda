package layout

import "math"

// Transforms are applied in a simplified form: a uniform scale and a
// translation (x' = K*x + E, y' = K*y + F). Translations and scales are
// exact; a rotation or skew keeps the transform origin in place and scales
// by the square root of the determinant.

// Xform is a simplified 2D transform.
type Xform struct{ K, E, F float64 }

// Identity is the identity transform.
var Identity = Xform{K: 1}

// IsIdentity reports whether x changes nothing.
func (x Xform) IsIdentity() bool { return x.K == 1 && x.E == 0 && x.F == 0 }

// Then returns the transform applying x, then y.
func (x Xform) Then(y Xform) Xform {
	return Xform{K: y.K * x.K, E: y.K*x.E + y.E, F: y.K*x.F + y.F}
}

// Point maps a point.
func (x Xform) Point(px, py float64) (float64, float64) { return x.K*px + x.E, x.K*py + x.F }

// Inverse maps a point back (ok false for a degenerate transform).
func (x Xform) Inverse(px, py float64) (float64, float64, bool) {
	if x.K == 0 {
		return 0, 0, false
	}
	return (px - x.E) / x.K, (py - x.F) / x.K, true
}

// Rect maps a rectangle.
func (x Xform) Rect(r Rect) Rect {
	if x.IsIdentity() {
		return r
	}
	return Rect{x.K*r.X + x.E, x.K*r.Y + x.F, x.K * r.W, x.K * r.H}
}

// ownXform is the transform b's transform property applies, around its
// transform origin.
func (b *Box) ownXform() Xform {
	t := b.Style.Transform
	if t == nil {
		return Identity
	}
	r := b.BorderBox()
	ox, _ := t.Origin[0].Resolve(r.W)
	oy, _ := t.Origin[1].Resolve(r.H)
	if t.Origin == ([2]Length{}) {
		ox, oy = r.W/2, r.H/2
	}
	cx, cy := r.X+ox, r.Y+oy
	tx, ty := t.E+t.PctX/100*r.W, t.F+t.PctY/100*r.H
	k := math.Sqrt(math.Abs(t.A*t.D - t.B*t.C))
	if math.IsNaN(k) || math.IsInf(k, 0) {
		k = 1
	}
	// the origin moves by the translation; the rest scales around it
	return Xform{K: k, E: cx + tx - k*cx, F: cy + ty - k*cy}
}

// Xform returns the accumulated transform of b and its ancestors: the
// mapping from b's layout coordinates to the document.
func (b *Box) Xform() Xform {
	x := Identity
	for p := b; p != nil; p = p.Parent {
		if p.Style != nil && p.Style.Transform != nil {
			x = x.Then(p.ownXform())
		}
	}
	return x
}

// ownClip returns the clip b's clip or clip-path property applies to b
// and its descendants, in b's layout coordinates.
func (b *Box) ownClip() (Rect, bool) {
	st := b.Style
	if st.ClipKind == ClipNone {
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
