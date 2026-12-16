package browser

// Geometry for the 2D canvas: paths as the context's API builds them,
// flattening, the stroker ("trace a path": pruning, dashes, joins, caps)
// and an antialiasing scanline rasterizer for the nonzero and even-odd
// fill rules.

import (
	"cmp"
	"encoding/binary"
	"image"
	"math"
	"slices"
)

type vec struct{ x, y float64 }

func (a vec) add(b vec) vec       { return vec{a.x + b.x, a.y + b.y} }
func (a vec) sub(b vec) vec       { return vec{a.x - b.x, a.y - b.y} }
func (a vec) mul(k float64) vec   { return vec{a.x * k, a.y * k} }
func (a vec) dot(b vec) float64   { return a.x*b.x + a.y*b.y }
func (a vec) cross(b vec) float64 { return a.x*b.y - a.y*b.x }
func (a vec) len() float64        { return math.Hypot(a.x, a.y) }

// mat6 is a 2D affine transform [a b c d e f] as canvas uses it:
// x' = a x + c y + e, y' = b x + d y + f.
type mat6 [6]float64

var identity6 = mat6{1, 0, 0, 1, 0, 0}

func (m mat6) apply(p vec) vec {
	return vec{m[0]*p.x + m[2]*p.y + m[4], m[1]*p.x + m[3]*p.y + m[5]}
}

// mul returns m·n: n applies first.
func (m mat6) mul(n mat6) mat6 {
	return mat6{
		m[0]*n[0] + m[2]*n[1], m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3], m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4], m[1]*n[4] + m[3]*n[5] + m[5],
	}
}

func (m mat6) invert() (mat6, bool) {
	d := m[0]*m[3] - m[1]*m[2]
	if d == 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return mat6{}, false
	}
	inv := mat6{m[3] / d, -m[1] / d, -m[2] / d, m[0] / d, (m[2]*m[5] - m[3]*m[4]) / d, (m[1]*m[4] - m[0]*m[5]) / d}
	for _, v := range inv {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return mat6{}, false
		}
	}
	return inv, true
}

// maxScale is the largest factor by which m stretches a length.
func (m mat6) maxScale() float64 {
	s1 := m[0]*m[0] + m[1]*m[1]
	s2 := m[2]*m[2] + m[3]*m[3]
	s12 := m[0]*m[2] + m[1]*m[3]
	h := (s1 - s2) / 2
	return math.Sqrt((s1+s2)/2 + math.Sqrt(h*h+s12*s12))
}

// ---------------------------------------------------------------------------
// Paths

// cvSeg is a line (p[0] the end) or a cubic Bézier (p[0], p[1] the control
// points, p[2] the end).
type cvSeg struct {
	cubic bool
	p     [3]vec
}

type cvSub struct {
	start  vec
	segs   []cvSeg
	closed bool
}

// Path commands as canvas.js encodes them in a Float64Array.
const (
	cvMove  = 0 // x y
	cvLine  = 1 // x y
	cvCubic = 2 // x1 y1 x2 y2 x y
	cvClose = 3
)

// parseCvPath decodes the commands in the bytes of a Float64Array.
func parseCvPath(b []byte) []cvSub {
	n := len(b) / 8
	f := func(i int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b[i*8:])) }
	var subs []cvSub
	cur := -1
	for i := 0; i < n; {
		switch int(f(i)) {
		case cvMove:
			if i+2 >= n {
				return subs
			}
			subs = append(subs, cvSub{start: vec{f(i + 1), f(i + 2)}})
			cur = len(subs) - 1
			i += 3
		case cvLine:
			if i+2 >= n {
				return subs
			}
			if cur >= 0 {
				subs[cur].segs = append(subs[cur].segs, cvSeg{p: [3]vec{{f(i + 1), f(i + 2)}}})
			}
			i += 3
		case cvCubic:
			if i+6 >= n {
				return subs
			}
			if cur >= 0 {
				subs[cur].segs = append(subs[cur].segs, cvSeg{cubic: true, p: [3]vec{{f(i + 1), f(i + 2)}, {f(i + 3), f(i + 4)}, {f(i + 5), f(i + 6)}}})
			}
			i += 7
		case cvClose:
			if cur >= 0 {
				subs[cur].closed = true
			}
			i++
		default:
			return subs
		}
	}
	return subs
}

func transformSubs(subs []cvSub, m mat6) []cvSub {
	if m == identity6 {
		return subs
	}
	out := make([]cvSub, len(subs))
	for i, s := range subs {
		t := cvSub{start: m.apply(s.start), closed: s.closed, segs: make([]cvSeg, len(s.segs))}
		for j, sg := range s.segs {
			t.segs[j] = cvSeg{cubic: sg.cubic, p: [3]vec{m.apply(sg.p[0]), m.apply(sg.p[1]), m.apply(sg.p[2])}}
		}
		out[i] = t
	}
	return out
}

// polyline is a flattened subpath.
type polyline struct {
	pts    []vec
	closed bool
}

// flatten turns curves into lines no further than tol from them.
func flatten(subs []cvSub, tol float64) []polyline {
	out := make([]polyline, 0, len(subs))
	for _, s := range subs {
		pts := []vec{s.start}
		cur := s.start
		for _, sg := range s.segs {
			if !sg.cubic {
				pts = append(pts, sg.p[0])
				cur = sg.p[0]
				continue
			}
			p0, p1, p2, p3 := cur, sg.p[0], sg.p[1], sg.p[2]
			dd := math.Max(p0.sub(p1.mul(2)).add(p2).len(), p1.sub(p2.mul(2)).add(p3).len())
			n := int(math.Ceil(math.Sqrt(0.75 * dd / tol)))
			if n < 1 || math.IsNaN(dd) {
				n = 1
			}
			if n > 1000 {
				n = 1000
			}
			for i := 1; i <= n; i++ {
				t := float64(i) / float64(n)
				u := 1 - t
				a, b, c, d := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
				pts = append(pts, vec{a*p0.x + b*p1.x + c*p2.x + d*p3.x, a*p0.y + b*p1.y + c*p2.y + d*p3.y})
			}
			cur = p3
		}
		out = append(out, polyline{pts: pts, closed: s.closed})
	}
	return out
}

// ---------------------------------------------------------------------------
// Stroking

type cvStrokeStyle struct {
	width      float64
	cap        string // butt, round, square
	join       string // round, bevel, miter
	miterLimit float64
	dash       []float64
	dashOffset float64
}

// strokeOutline returns polygons whose nonzero union is the stroke of the
// polylines (all in the same space; tol is the flattening tolerance).
func strokeOutline(lines []polyline, st cvStrokeStyle, tol float64) [][]vec {
	subs := pruneLines(lines)
	if len(st.dash) > 0 {
		subs = pruneLines(dashLines(subs, st.dash, st.dashOffset))
	}
	hw := st.width / 2
	var out [][]vec
	add := func(pts []vec) {
		area := 0.0
		for i := range pts {
			j := (i + 1) % len(pts)
			area += pts[i].cross(pts[j])
		}
		if area == 0 || math.IsNaN(area) {
			return
		}
		if area < 0 {
			for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
				pts[i], pts[j] = pts[j], pts[i]
			}
		}
		out = append(out, pts)
	}
	disc := func(c vec) {
		n := 8
		if hw > tol {
			n = int(math.Ceil(math.Pi / math.Acos(1-tol/hw)))
		}
		n = max(8, min(n, 360))
		pts := make([]vec, n)
		for i := range pts {
			a := 2 * math.Pi * float64(i) / float64(n)
			pts[i] = vec{c.x + hw*math.Cos(a), c.y + hw*math.Sin(a)}
		}
		add(pts)
	}
	normal := func(d vec) vec { return vec{-d.y, d.x}.mul(hw) }
	join := func(p, d0, d1 vec) {
		cross := d0.cross(d1)
		dot := d0.dot(d1)
		if st.join == "round" {
			if cross != 0 || dot < 0 {
				disc(p)
			}
			return
		}
		if cross == 0 {
			return // straight on, or a reversal whose bevel is empty
		}
		s := 1.0
		if cross > 0 {
			s = -1
		}
		n0, n1 := normal(d0).mul(s), normal(d1).mul(s)
		o0, o1 := p.add(n0), p.add(n1)
		if st.join == "miter" {
			ratio := 1 / math.Sqrt((1+dot)/2)
			if ratio <= st.miterLimit {
				b := n0.add(n1)
				if l := b.len(); l > 0 {
					m := p.add(b.mul(hw * ratio / l))
					add([]vec{p, o0, m, o1})
					return
				}
			}
		}
		add([]vec{p, o0, o1})
	}
	capAt := func(p, d vec) { // d points away from the line
		switch st.cap {
		case "round":
			disc(p)
		case "square":
			n := normal(d)
			e := d.mul(hw)
			add([]vec{p.add(n), p.add(n).add(e), p.sub(n).add(e), p.sub(n)})
		}
	}
	for _, s := range subs {
		pts := s.pts
		k := len(pts)
		nseg := k - 1
		if s.closed {
			nseg = k
		}
		dir := func(i int) vec { // direction of segment i
			a, b := pts[i], pts[(i+1)%k]
			d := b.sub(a)
			return d.mul(1 / d.len())
		}
		for i := 0; i < nseg; i++ {
			a, b := pts[i], pts[(i+1)%k]
			n := normal(dir(i))
			add([]vec{a.add(n), b.add(n), b.sub(n), a.sub(n)})
		}
		for i := 1; i < nseg; i++ {
			join(pts[i], dir(i-1), dir(i))
		}
		if s.closed {
			join(pts[0], dir(nseg-1), dir(0))
		} else {
			capAt(pts[0], dir(0).mul(-1))
			capAt(pts[k-1], dir(nseg-1))
		}
	}
	return out
}

// pruneLines drops zero-length segments and subpaths without lines.
func pruneLines(lines []polyline) []polyline {
	var subs []polyline
	for _, l := range lines {
		pts := make([]vec, 0, len(l.pts))
		for _, p := range l.pts {
			if len(pts) == 0 || p != pts[len(pts)-1] {
				pts = append(pts, p)
			}
		}
		if l.closed && len(pts) > 1 && pts[len(pts)-1] == pts[0] {
			pts = pts[:len(pts)-1]
		}
		if len(pts) < 2 {
			continue
		}
		subs = append(subs, polyline{pts: pts, closed: l.closed})
	}
	return subs
}

// dashLines splits polylines into the open dashes of the pattern.
func dashLines(subs []polyline, pattern []float64, offset float64) []polyline {
	total := 0.0
	for _, v := range pattern {
		total += v
	}
	if total <= 0 || math.IsInf(total, 0) || math.IsNaN(total) {
		return subs
	}
	var out []polyline
	for _, s := range subs {
		pts := s.pts
		if s.closed {
			pts = append(pts[:len(pts):len(pts)], pts[0])
		}
		// Find where the pattern starts.
		pos := math.Mod(offset, total)
		if pos < 0 {
			pos += total
		}
		idx := 0
		for pos >= pattern[idx] {
			pos -= pattern[idx]
			idx = (idx + 1) % len(pattern)
		}
		remaining := pattern[idx] - pos
		on := idx%2 == 0
		var cur []vec
		if on {
			cur = []vec{pts[0]}
		}
		for i := 0; i+1 < len(pts); i++ {
			a, b := pts[i], pts[i+1]
			seg := b.sub(a)
			l := seg.len()
			t := 0.0
			for l-t > remaining {
				t += remaining
				p := a.add(seg.mul(t / l))
				if on {
					cur = append(cur, p)
					if len(cur) > 1 {
						out = append(out, polyline{pts: cur})
					}
					cur = nil
				} else {
					cur = []vec{p}
				}
				on = !on
				idx = (idx + 1) % len(pattern)
				remaining = pattern[idx]
			}
			remaining -= l - t
			if on {
				cur = append(cur, b)
			}
		}
		if on && len(cur) > 1 {
			out = append(out, polyline{pts: cur})
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Rasterization

const cvSubsamples = 16

type cvEdge struct {
	x0, y0, x1, y1 float64 // y0 < y1
	dir            int
}

// polysBounds returns the pixel bounds of the polygons.
func polysBounds(polys [][]vec) image.Rectangle {
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range polys {
		for _, v := range p {
			minX, minY = math.Min(minX, v.x), math.Min(minY, v.y)
			maxX, maxY = math.Max(maxX, v.x), math.Max(maxY, v.y)
		}
	}
	if minX > maxX || minY > maxY {
		return image.Rectangle{}
	}
	clamp := func(v float64) int { return int(math.Max(-1<<30, math.Min(1<<30, v))) }
	return image.Rect(clamp(math.Floor(minX)), clamp(math.Floor(minY)), clamp(math.Ceil(maxX)), clamp(math.Ceil(maxY)))
}

// rasterize returns the antialiased coverage (0-1) of the polygons in r,
// row by row. Each polygon is implicitly closed.
func rasterize(polys [][]vec, evenOdd bool, r image.Rectangle) []float32 {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	cov := getF32(w * h)
	var edges []cvEdge
	const lim = 1 << 24 // keeps far-away coordinates finite and exact enough
	clampc := func(v float64) float64 { return math.Max(-lim, math.Min(lim, v)) }
	for _, p := range polys {
		for i := range p {
			a, b := p[i], p[(i+1)%len(p)]
			if math.IsNaN(a.x) || math.IsNaN(a.y) || math.IsNaN(b.x) || math.IsNaN(b.y) || a.y == b.y {
				continue
			}
			e := cvEdge{x0: clampc(a.x), y0: clampc(a.y), x1: clampc(b.x), y1: clampc(b.y), dir: 1}
			if e.y0 > e.y1 {
				e.x0, e.y0, e.x1, e.y1, e.dir = e.x1, e.y1, e.x0, e.y0, -1
			}
			if e.y1 <= float64(r.Min.Y) || e.y0 >= float64(r.Max.Y) || e.y0 == e.y1 {
				continue
			}
			edges = append(edges, e)
		}
	}
	if len(edges) == 0 {
		return cov
	}
	slices.SortFunc(edges, func(a, b cvEdge) int { return cmp.Compare(a.y0, b.y0) })
	acc := make([]float32, w+1)
	diff := make([]float32, w+1)
	type xing struct {
		x   float64
		dir int
	}
	var xs []xing
	var active []int
	next := 0
	const inv = float32(1.0 / cvSubsamples)
	ox := float64(r.Min.X)
	for row := r.Min.Y; row < r.Max.Y; row++ {
		top, bottom := float64(row), float64(row+1)
		for next < len(edges) && edges[next].y0 < bottom {
			active = append(active, next)
			next++
		}
		// Drop edges that ended above this row.
		k := 0
		for _, i := range active {
			if edges[i].y1 > top {
				active[k] = i
				k++
			}
		}
		active = active[:k]
		if len(active) == 0 {
			if next >= len(edges) {
				break
			}
			continue
		}
		clear(acc)
		clear(diff)
		any := false
		for s := 0; s < cvSubsamples; s++ {
			sy := top + (float64(s)+0.5)/cvSubsamples
			xs = xs[:0]
			for _, i := range active {
				e := &edges[i]
				if sy >= e.y0 && sy < e.y1 {
					x := e.x0 + (sy-e.y0)*(e.x1-e.x0)/(e.y1-e.y0)
					xs = append(xs, xing{x - ox, e.dir})
				}
			}
			if len(xs) < 2 {
				continue
			}
			// Insertion sort: there are few crossings, mostly in order.
			for j := 1; j < len(xs); j++ {
				for k := j; k > 0 && xs[k].x < xs[k-1].x; k-- {
					xs[k], xs[k-1] = xs[k-1], xs[k]
				}
			}
			wind := 0
			for j := 0; j < len(xs)-1; j++ {
				wind += xs[j].dir
				inside := wind != 0
				if evenOdd {
					inside = wind&1 != 0
				}
				if !inside {
					continue
				}
				xa, xb := math.Max(xs[j].x, 0), math.Min(xs[j+1].x, float64(w))
				if xb <= xa {
					continue
				}
				any = true
				ia, ib := int(xa), int(xb)
				if ia == ib {
					acc[ia] += float32(xb-xa) * inv
					continue
				}
				acc[ia] += float32(float64(ia+1)-xa) * inv
				diff[ia+1] += inv
				diff[ib] -= inv
				if ib < w {
					acc[ib] += float32(xb-float64(ib)) * inv
				}
			}
		}
		if !any {
			continue
		}
		run := float32(0)
		line := cov[(row-r.Min.Y)*w:]
		for x := 0; x < w; x++ {
			run += diff[x]
			v := run + acc[x]
			if v > 1 {
				v = 1
			}
			if v > 0 {
				line[x] = v
			}
		}
	}
	return cov
}

// windingAt is the winding number of the polygons around p; onEdge reports
// whether p lies on one of their edges.
func windingAt(polys [][]vec, p vec, evenOdd bool) (inside bool) {
	wind := 0
	for _, poly := range polys {
		for i := range poly {
			a, b := poly[i], poly[(i+1)%len(poly)]
			// On the edge?
			d := b.sub(a)
			if math.Abs(d.cross(p.sub(a))) <= 1e-9*math.Max(1, d.len()) {
				if l2 := d.dot(d); l2 > 0 {
					t := p.sub(a).dot(d) / l2
					if t >= 0 && t <= 1 {
						return true
					}
				} else if p == a {
					return true
				}
			}
			if a.y <= p.y {
				if b.y > p.y && d.cross(p.sub(a)) > 0 {
					wind++
				}
			} else if b.y <= p.y && d.cross(p.sub(a)) < 0 {
				wind--
			}
		}
	}
	if evenOdd {
		return wind&1 != 0
	}
	return wind != 0
}
