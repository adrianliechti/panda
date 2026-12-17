package layout

import (
	"math"
	"sort"
	"strings"
)

// Grid layout (css-grid-1, basics): explicit tracks with repeat() (counts,
// auto-fill, auto-fit), line names and template areas, line-based and
// automatic placement (sparse, row or column flow), implicit tracks, the
// track sizing algorithm for fixed, fr, auto, min-/max-content and minmax()
// tracks (simplified for spanning items), gaps, justify/align-content and
// justify/align-self.

type gridItem struct {
	b                  *Box
	c0, c1, r0, r1     int // track ranges [c0, c1) and [r0, r1)
	cmin, cmax         float64
	rh                 float64
	jalign, aalign     Align
	fixedCol, fixedRow bool
}

type track struct {
	size        TrackSize
	base, limit float64
	flex        float64
}

type lineNames map[string][]int // name → line indices (0-based)

// expandTracks expands a track list for an available size (-1:
// indefinite), returning the tracks and named lines.
func expandTracks(list []TrackEntry, avail, gap float64) ([]TrackSize, lineNames, int) {
	names := lineNames{}
	var out []TrackSize
	autoRepeatAt := -1
	addNames := func(ns []string, line int) {
		for _, n := range ns {
			names[n] = append(names[n], line)
		}
	}
	for _, e := range list {
		count := e.Count
		if e.Repeat != RepeatCount {
			// auto-fill/fit: as many as fit
			fixedOther := 0.0
			for _, o := range list {
				if o.Repeat == RepeatCount {
					for _, s := range o.Sizes {
						fixedOther += trackFixed(s, avail) * float64(maxInt(o.Count, 1))
					}
				}
			}
			per := 0.0
			for _, s := range e.Sizes {
				per += trackFixed(s, avail)
			}
			count = 1
			if avail > 0 && per > 0 {
				n := len(e.Sizes)
				free := avail - fixedOther
				count = int(math.Floor((free + gap) / (per + gap*float64(n))))
				if count < 1 {
					count = 1
				}
			}
			autoRepeatAt = len(out)
		}
		if count < 1 {
			count = 1
		}
		for r := 0; r < count; r++ {
			for i, s := range e.Sizes {
				if i < len(e.Names) {
					addNames(e.Names[i], len(out))
				}
				out = append(out, s)
			}
		}
		if len(e.Names) > len(e.Sizes) {
			addNames(e.Names[len(e.Sizes)], len(out))
		}
	}
	return out, names, autoRepeatAt
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// trackFixed returns a track's fixed size for auto-repeat counting.
func trackFixed(s TrackSize, avail float64) float64 {
	v := 0.0
	if s.Max.Kind == TrackLength {
		v = s.Max.Len.Or(avail, 0)
	} else if s.Min.Kind == TrackLength {
		v = s.Min.Len.Or(avail, 0)
	}
	return v
}

func (lc *lctx) gridSetup(b *Box, cw, ch float64) (cols, rows []TrackSize, items []*gridItem, colGap, rowGap float64) {
	st := b.Style
	colGap = st.ColumnGap.Or(math.Max(cw, 0), 0)
	rowGap = st.RowGap.Or(math.Max(ch, 0), 0)
	if st.ColumnGap.IsAuto() {
		colGap = 0
	}
	if st.RowGap.IsAuto() {
		rowGap = 0
	}
	cols, cnames, _ := expandTracks(st.GridTemplateColumns, cw, colGap)
	rows, rnames, _ := expandTracks(st.GridTemplateRows, ch, rowGap)
	// template areas: name-start/name-end lines
	if len(st.GridAreas) > 0 {
		nr := len(st.GridAreas)
		nc := 0
		for _, r := range st.GridAreas {
			nc = maxInt(nc, len(r))
		}
		for len(rows) < nr {
			rows = append(rows, TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: TrackBreadth{Kind: TrackAuto}})
		}
		for len(cols) < nc {
			cols = append(cols, TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: TrackBreadth{Kind: TrackAuto}})
		}
		seen := map[string]bool{}
		for ri, r := range st.GridAreas {
			for ci, name := range r {
				if name == "." || name == "" || seen[name] {
					continue
				}
				seen[name] = true
				r1, c1 := ri, ci
				for r1+1 < nr && ci < len(st.GridAreas[r1+1]) && st.GridAreas[r1+1][ci] == name {
					r1++
				}
				for c1+1 < len(r) && r[c1+1] == name {
					c1++
				}
				cnames[name+"-start"] = append(cnames[name+"-start"], ci)
				cnames[name+"-end"] = append(cnames[name+"-end"], c1+1)
				rnames[name+"-start"] = append(rnames[name+"-start"], ri)
				rnames[name+"-end"] = append(rnames[name+"-end"], r1+1)
			}
		}
	}
	colFlow := st.GridAutoFlow == FlowColumn || st.GridAutoFlow == FlowColumnDense
	for _, ib := range flexOrder(b) {
		it := &gridItem{b: ib}
		ist := ib.Style
		it.c0, it.c1, it.fixedCol = resolveLines(ist.GridColumnStart, ist.GridColumnEnd, len(cols), cnames)
		it.r0, it.r1, it.fixedRow = resolveLines(ist.GridRowStart, ist.GridRowEnd, len(rows), rnames)
		items = append(items, it)
	}
	// placement (sparse auto-placement, css-grid-1 §8.5)
	occ := map[[2]int]bool{}
	ncols, nrows := len(cols), len(rows)
	mark := func(it *gridItem) {
		for r := it.r0; r < it.r1; r++ {
			for c := it.c0; c < it.c1; c++ {
				occ[[2]int{r, c}] = true
			}
		}
		ncols = maxInt(ncols, it.c1)
		nrows = maxInt(nrows, it.r1)
	}
	free := func(r0, r1, c0, c1 int) bool {
		for r := r0; r < r1; r++ {
			for c := c0; c < c1; c++ {
				if occ[[2]int{r, c}] {
					return false
				}
			}
		}
		return true
	}
	for _, it := range items {
		if it.fixedCol && it.fixedRow {
			mark(it)
		}
	}
	if ncols == 0 {
		ncols = 1
	}
	if nrows == 0 && colFlow {
		nrows = 1
	}
	// items locked to a row (row flow) or column (column flow)
	cursor := map[int]int{}
	for _, it := range items {
		if !colFlow && it.fixedRow && !it.fixedCol {
			span := it.c1 - it.c0
			c := cursor[it.r0]
			for !free(it.r0, it.r1, c, c+span) {
				c++
			}
			it.c0, it.c1 = c, c+span
			cursor[it.r0] = c + span
			mark(it)
		}
		if colFlow && it.fixedCol && !it.fixedRow {
			span := it.r1 - it.r0
			r := cursor[it.c0]
			for !free(r, r+span, it.c0, it.c1) {
				r++
			}
			it.r0, it.r1 = r, r+span
			cursor[it.c0] = r + span
			mark(it)
		}
	}
	cr, cc := 0, 0
	for _, it := range items {
		if it.fixedCol && it.fixedRow || !colFlow && it.fixedRow && !it.fixedCol || colFlow && it.fixedCol && !it.fixedRow {
			continue
		}
		if !colFlow {
			cspan, rspan := it.c1-it.c0, it.r1-it.r0
			if it.fixedCol {
				// a definite column: the next row where it fits
				if it.c0 < cc {
					cr++
				}
				for !free(cr, cr+rspan, it.c0, it.c1) {
					cr++
				}
				cc = it.c0
				it.r0, it.r1 = cr, cr+rspan
			} else {
				if cspan > ncols {
					ncols = cspan
				}
				for {
					if cc+cspan > ncols {
						cc = 0
						cr++
						continue
					}
					if free(cr, cr+rspan, cc, cc+cspan) {
						break
					}
					cc++
				}
				it.c0, it.c1, it.r0, it.r1 = cc, cc+cspan, cr, cr+rspan
				cc += cspan
			}
		} else {
			cspan, rspan := it.c1-it.c0, it.r1-it.r0
			if it.fixedRow {
				if it.r0 < cr {
					cc++
				}
				for !free(it.r0, it.r1, cc, cc+cspan) {
					cc++
				}
				cr = it.r0
				it.c0, it.c1 = cc, cc+cspan
			} else {
				if rspan > nrows {
					nrows = rspan
				}
				for {
					if cr+rspan > nrows {
						cr = 0
						cc++
						continue
					}
					if free(cr, cr+rspan, cc, cc+cspan) {
						break
					}
					cr++
				}
				it.c0, it.c1, it.r0, it.r1 = cc, cc+cspan, cr, cr+rspan
				cr += rspan
			}
		}
		mark(it)
	}
	// implicit tracks
	autoTrack := func(list []TrackSize, i int) TrackSize {
		if len(list) == 0 {
			return TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: TrackBreadth{Kind: TrackAuto}}
		}
		return list[i%len(list)]
	}
	for i := len(cols); i < ncols; i++ {
		cols = append(cols, autoTrack(st.GridAutoColumns, i-len(st.GridTemplateColumns)))
	}
	for i := len(rows); i < nrows; i++ {
		rows = append(rows, autoTrack(st.GridAutoRows, i))
	}
	for _, it := range items {
		it.jalign = gridSelf(it.b, it.b.Style.JustifySelf, st.JustifyItems)
		it.aalign = gridSelf(it.b, it.b.Style.AlignSelf, st.AlignItems)
	}
	return
}

func gridSelf(b *Box, self, items Align) Align {
	a := self
	if a == AlignAuto {
		a = items
	}
	switch a {
	case AlignNormal:
		if b.kind == kReplaced || b.Style.AspectRatio > 0 {
			return AlignStart
		}
		return AlignStretch
	case AlignLeft:
		return AlignStart
	case AlignRight:
		return AlignEnd
	}
	return a
}

// resolveLines resolves a grid-*-start/end pair to a track range; ok is
// false for automatic placement (the range is then the span at 0).
func resolveLines(s, e GridLine, explicit int, names lineNames) (int, int, bool) {
	line := func(g GridLine, end bool) (int, bool) {
		if g.Auto || g.Span > 0 {
			return 0, false
		}
		if g.Name != "" {
			suffix := "-start"
			if end {
				suffix = "-end"
			}
			ls := names[g.Name+suffix]
			if len(ls) == 0 {
				ls = names[g.Name]
			}
			if len(ls) == 0 {
				return 0, false
			}
			idx := 0
			if g.Line > 0 {
				idx = g.Line - 1
			}
			if idx >= len(ls) {
				idx = len(ls) - 1
			}
			return ls[idx], true
		}
		if g.Line > 0 {
			return g.Line - 1, true
		}
		if g.Line < 0 {
			l := explicit + 1 + g.Line
			if l < 0 {
				l = 0
			}
			return l, true
		}
		return 0, false
	}
	a, aok := line(s, false)
	b, bok := line(e, true)
	span := 1
	switch {
	case aok && bok:
		if b < a {
			a, b = b, a
		}
		if a == b {
			b = a + 1
		}
		return a, b, true
	case aok:
		if e.Span > 0 {
			span = e.Span
		}
		return a, a + span, true
	case bok:
		if s.Span > 0 {
			span = s.Span
		}
		a = b - span
		if a < 0 {
			a, b = 0, span
		}
		return a, b, true
	}
	if s.Span > 0 {
		span = s.Span
	} else if e.Span > 0 {
		span = e.Span
	}
	return 0, span, false
}

// sizeTracks runs the track sizing algorithm on one axis. contrib gives an
// item's min- and max-content contributions (margin box) on the axis;
// avail < 0 is an indefinite size.
func sizeTracks(sizes []TrackSize, items []*gridItem, axisCols bool, avail, gap float64, stretch bool,
	contrib func(*gridItem) (float64, float64)) []float64 {
	n := len(sizes)
	tr := make([]track, n)
	for i, s := range sizes {
		t := &tr[i]
		t.size = s
		switch s.Min.Kind {
		case TrackLength:
			t.base = s.Min.Len.Or(avail, 0)
		}
		switch s.Max.Kind {
		case TrackLength:
			t.limit = s.Max.Len.Or(avail, 0)
			if s.Min.Kind != TrackLength && t.base > t.limit {
				t.base = t.limit
			}
		case TrackFr:
			t.flex = s.Max.Fr
			t.limit = math.Inf(1)
		default:
			t.limit = 0
		}
		if s.Max.Kind == TrackLength && !s.Max.Len.Fixed() {
			t.limit = math.Inf(1)
		}
		if s.Min.Kind == TrackLength && s.Max.Kind == TrackLength && avail < 0 && (s.Max.Len.HasPct() || s.Min.Len.HasPct()) {
			// a percentage of an indefinite size: auto
			t.base, t.limit = 0, 0
			tr[i].size = TrackSize{Min: TrackBreadth{Kind: TrackAuto}, Max: TrackBreadth{Kind: TrackAuto}}
		}
	}
	span := func(it *gridItem) (int, int) {
		if axisCols {
			return it.c0, it.c1
		}
		return it.r0, it.r1
	}
	intrinsicMin := func(t *track) bool {
		k := t.size.Min.Kind
		return k == TrackAuto || k == TrackMinContent || k == TrackMaxContent || k == TrackFitContent
	}
	intrinsicMax := func(t *track) bool {
		k := t.size.Max.Kind
		return k == TrackAuto || k == TrackMinContent || k == TrackMaxContent || k == TrackFitContent
	}
	// sort items by span, single spans first
	sorted := append([]*gridItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a0, a1 := span(sorted[i])
		b0, b1 := span(sorted[j])
		return a1-a0 < b1-b0
	})
	for _, it := range sorted {
		s0, s1 := span(it)
		if s1 > n {
			s1 = n
		}
		if s0 >= s1 {
			continue
		}
		mn, mx := contrib(it)
		hasFlex := false
		for i := s0; i < s1; i++ {
			if tr[i].flex > 0 {
				hasFlex = true
			}
		}
		if s1-s0 == 1 {
			t := &tr[s0]
			switch t.size.Min.Kind {
			case TrackAuto, TrackMinContent, TrackFitContent:
				t.base = math.Max(t.base, mn)
			case TrackMaxContent:
				t.base = math.Max(t.base, mx)
			}
			switch t.size.Max.Kind {
			case TrackAuto, TrackMaxContent:
				t.limit = math.Max(t.limit, mx)
			case TrackMinContent:
				t.limit = math.Max(t.limit, mn)
			case TrackFitContent:
				t.limit = math.Max(t.limit, math.Min(mx, math.Max(mn, t.size.Max.Len.Or(avail, mx))))
			case TrackFr:
				t.limit = math.Inf(1)
			}
			continue
		}
		if hasFlex {
			// spanning flexible tracks: raise the intrinsic minimums
			cur := gap * float64(s1-s0-1)
			var targets []int
			for i := s0; i < s1; i++ {
				cur += tr[i].base
				if intrinsicMin(&tr[i]) {
					targets = append(targets, i)
				}
			}
			if extra := mn - cur; extra > 0 && len(targets) > 0 {
				for _, i := range targets {
					tr[i].base += extra / float64(len(targets))
				}
			}
			continue
		}
		cur, curL := gap*float64(s1-s0-1), gap*float64(s1-s0-1)
		var mins, maxs []int
		for i := s0; i < s1; i++ {
			cur += tr[i].base
			curL += math.Max(tr[i].base, tr[i].limit)
			if intrinsicMin(&tr[i]) {
				mins = append(mins, i)
			}
			if intrinsicMax(&tr[i]) {
				maxs = append(maxs, i)
			}
		}
		if extra := mn - cur; extra > 0 && len(mins) > 0 {
			for _, i := range mins {
				tr[i].base += extra / float64(len(mins))
			}
		}
		if extra := mx - curL; extra > 0 && len(maxs) > 0 {
			for _, i := range maxs {
				tr[i].limit = math.Max(tr[i].base, tr[i].limit) + extra/float64(len(maxs))
			}
		}
	}
	for i := range tr {
		if tr[i].limit < tr[i].base {
			tr[i].limit = tr[i].base
		}
	}
	gaps := gap * float64(maxInt(n-1, 0))
	sumBase := func() float64 {
		s := gaps
		for i := range tr {
			s += tr[i].base
		}
		return s
	}
	// maximize tracks
	if avail >= 0 {
		freeSp := avail - sumBase()
		for iter := 0; iter < 10 && freeSp > 0.001; iter++ {
			var grow []int
			for i := range tr {
				if tr[i].flex == 0 && tr[i].limit > tr[i].base && !math.IsInf(tr[i].limit, 1) {
					grow = append(grow, i)
				}
			}
			if len(grow) == 0 {
				break
			}
			each := freeSp / float64(len(grow))
			for _, i := range grow {
				d := math.Min(each, tr[i].limit-tr[i].base)
				tr[i].base += d
				freeSp -= d
			}
		}
	} else {
		for i := range tr {
			if tr[i].flex == 0 && !math.IsInf(tr[i].limit, 1) {
				tr[i].base = tr[i].limit
			}
		}
	}
	// flexible tracks
	sumFlex := 0.0
	for i := range tr {
		sumFlex += tr[i].flex
	}
	if sumFlex > 0 {
		var fr float64
		if avail >= 0 {
			inflex := map[int]bool{}
			for iter := 0; iter < n+1; iter++ {
				left := avail - gaps
				sf := 0.0
				for i := range tr {
					if tr[i].flex > 0 && !inflex[i] {
						sf += tr[i].flex
					} else {
						left -= tr[i].base
					}
				}
				if sf < 1 && sf > 0 {
					sf = math.Max(sf, 1)
				}
				if sf == 0 {
					break
				}
				fr = math.Max(0, left/sf)
				changed := false
				for i := range tr {
					if tr[i].flex > 0 && !inflex[i] && tr[i].flex*fr < tr[i].base {
						inflex[i] = true
						changed = true
					}
				}
				if !changed {
					break
				}
			}
		} else {
			for _, it := range items {
				s0, s1 := span(it)
				_, mx := contrib(it)
				sf, fixed := 0.0, gap*float64(s1-s0-1)
				for i := s0; i < s1 && i < n; i++ {
					if tr[i].flex > 0 {
						sf += tr[i].flex
					} else {
						fixed += tr[i].base
					}
				}
				if sf > 0 {
					fr = math.Max(fr, (mx-fixed)/math.Max(sf, 1))
				}
			}
			for i := range tr {
				if tr[i].flex > 0 {
					fr = math.Max(fr, tr[i].base/tr[i].flex)
				}
			}
		}
		for i := range tr {
			if tr[i].flex > 0 {
				tr[i].base = math.Max(tr[i].base, tr[i].flex*fr)
			}
		}
	}
	// stretch auto tracks
	if stretch && avail >= 0 {
		if freeSp := avail - sumBase(); freeSp > 0.001 {
			var autos []int
			for i := range tr {
				if tr[i].size.Max.Kind == TrackAuto {
					autos = append(autos, i)
				}
			}
			for _, i := range autos {
				tr[i].base += freeSp / float64(len(autos))
			}
		}
	}
	out := make([]float64, n)
	for i := range tr {
		out[i] = tr[i].base
	}
	return out
}

func (lc *lctx) layoutGrid(b *Box, c cons) {
	st := b.Style
	b.W = lc.resolveWidth(b, c)
	cw := math.Max(0, b.W-b.bpH())
	defH, hasDefH := lc.definiteH(b, c)
	ch := -1.0
	if hasDefH {
		ch = math.Max(0, defH-b.bpV())
	}
	ox, oy := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	for _, x := range b.Children {
		if x.isOutOfFlow() {
			x.static = staticPos{x: ox, y: oy, set: true}
		}
	}
	colsT, rowsT, items, colGap, rowGap := lc.gridSetup(b, cw, ch)
	for _, it := range items {
		it.b.edges(cw)
	}
	stretchCols := st.JustifyContent == AlignNormal || st.JustifyContent == AlignStretch
	cols := sizeTracks(colsT, items, true, cw, colGap, stretchCols, func(it *gridItem) (float64, float64) {
		mn, mx := lc.intrinsic(it.b)
		m := it.b.mH()
		if it.b.kind == kReplaced && !it.b.Style.Width.Fixed() {
			lc.layout(it.b, cons{cbW: cw, cbH: -1, w: -1, h: -1, shrink: true, availW: cw}, nil, 0, 0)
			mn, mx = it.b.W, it.b.W
		}
		if it.b.Style.isScrollContainer() && it.b.Style.MinWidth.IsAuto() {
			mn = 0
		}
		return mn + m, mx + m
	})
	colPos := trackPositions(cols, colGap, cw, st.JustifyContent)
	areaW := func(it *gridItem) float64 {
		c1 := minInt(it.c1, len(cols))
		w := colGap * float64(c1-it.c0-1)
		for i := it.c0; i < c1; i++ {
			w += cols[i]
		}
		return math.Max(0, w)
	}
	// item widths, then heights
	itemW := func(it *gridItem) (float64, bool) {
		aw := areaW(it)
		if it.jalign == AlignStretch && it.b.Style.Width.IsAuto() && !it.b.Style.Margin[Left].IsAuto() && !it.b.Style.Margin[Right].IsAuto() {
			return it.b.clampW(math.Max(0, aw-it.b.mH()), aw), true
		}
		return -1, false
	}
	for _, it := range items {
		aw := areaW(it)
		w, _ := itemW(it)
		lc.layout(it.b, cons{cbW: aw, cbH: -1, w: w, h: -1, shrink: w < 0, availW: aw}, nil, 0, 0)
		it.rh = it.b.H + it.b.mV()
	}
	stretchRows := st.AlignContent == AlignNormal || st.AlignContent == AlignStretch
	rows := sizeTracks(rowsT, items, false, ch, rowGap, stretchRows, func(it *gridItem) (float64, float64) {
		return it.rh, it.rh
	})
	b.gridCols, b.gridRows = cols, rows
	sumRows := rowGap * float64(maxInt(len(rows)-1, 0))
	for _, r := range rows {
		sumRows += r
	}
	contentH := sumRows
	if hasDefH {
		b.H = defH
	} else {
		b.H = b.clampH(contentH+b.bpV(), c.cbH)
	}
	rowPos := trackPositions(rows, rowGap, b.H-b.bpV(), st.AlignContent)
	b.hasBaseline, b.hasFirstBL = false, false
	for _, it := range items {
		c1, r1 := minInt(it.c1, len(cols)), minInt(it.r1, len(rows))
		ax, ay := colPos[it.c0], rowPos[it.r0]
		aw := areaW(it)
		ah := rowGap * float64(r1-it.r0-1)
		for i := it.r0; i < r1; i++ {
			ah += rows[i]
		}
		ah = math.Max(0, ah)
		w, _ := itemW(it)
		var h float64 = -1
		if it.aalign == AlignStretch && it.b.Style.Height.IsAuto() && !it.b.Style.Margin[Top].IsAuto() && !it.b.Style.Margin[Bottom].IsAuto() {
			h = it.b.clampH(math.Max(0, ah-it.b.mV()), ah)
		}
		lc.layout(it.b, cons{cbW: aw, cbH: ah, w: w, h: h, shrink: w < 0, availW: aw, defH: h >= 0}, nil, 0, 0)
		ib := it.b
		fx := aw - ib.W - ib.mH()
		fy := ah - ib.H - ib.mV()
		x := ax + ib.Margin[Left]
		y := ay + ib.Margin[Top]
		switch {
		case ib.Style.Margin[Left].IsAuto() && ib.Style.Margin[Right].IsAuto():
			x += math.Max(0, fx) / 2
		case ib.Style.Margin[Left].IsAuto():
			x += math.Max(0, fx)
		case it.jalign == AlignEnd:
			x += fx
		case it.jalign == AlignCenter:
			x += fx / 2
		}
		switch {
		case ib.Style.Margin[Top].IsAuto() && ib.Style.Margin[Bottom].IsAuto():
			y += math.Max(0, fy) / 2
		case ib.Style.Margin[Top].IsAuto():
			y += math.Max(0, fy)
		case it.aalign == AlignEnd:
			y += fy
		case it.aalign == AlignCenter:
			y += fy / 2
		}
		ib.x, ib.y = ox+x, oy+y
		_ = c1
		if !b.hasFirstBL && it.r0 == 0 {
			if v, ok := flexItemBaseline(ib); ok {
				b.firstBL = ib.y + v
			} else {
				b.firstBL = ib.y + ib.H
			}
			b.hasFirstBL = true
			b.baseline, b.hasBaseline = b.firstBL, true
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// trackPositions returns the start offsets of tracks with content
// distribution.
func trackPositions(sizes []float64, gap, avail float64, a Align) []float64 {
	pos := make([]float64, len(sizes)+1)
	total := gap * float64(maxInt(len(sizes)-1, 0))
	for _, s := range sizes {
		total += s
	}
	start, between := 0.0, 0.0
	if avail >= 0 {
		start, between = distribute(a, avail-total, len(sizes), true, true)
	}
	p := start
	for i, s := range sizes {
		pos[i] = p
		p += s + gap + between
	}
	pos[len(sizes)] = p
	return pos
}

// gridIntrinsic returns a grid container's min- and max-content widths.
func (lc *lctx) gridIntrinsic(b *Box) (float64, float64) {
	colsT, _, items, colGap, _ := lc.gridSetup(b, -1, -1)
	contrib := func(it *gridItem) (float64, float64) {
		mn, mx := lc.intrinsic(it.b)
		m := fixedM(it.b.Style)
		return mn + m, mx + m
	}
	sum := func(s []float64) float64 {
		t := colGap * float64(maxInt(len(s)-1, 0))
		for _, x := range s {
			t += x
		}
		return t
	}
	mx := sum(sizeTracks(colsT, items, true, -1, colGap, false, contrib))
	mn := sum(sizeTracks(colsT, items, true, -1, colGap, false, func(it *gridItem) (float64, float64) {
		a, _ := contrib(it)
		return a, a
	}))
	_ = strings.TrimSpace
	return math.Min(mn, mx), mx
}
